// Package freight imports the Freight resources that releases before Freight
// moved to the database kept in Kubernetes. Each resource is written to the
// database and then deleted, so the importer has work only while such
// resources remain: those found on the first start after an upgrade, and any
// that components of the previous release write while the upgrade rolls out.
//
// The import is a one-way migration, not a mirror. Freight is not
// configuration anyone would manage through GitOps, so nothing keeps the
// resources in step with the database afterwards. Remove this package once
// upgrading from a release that kept Freight in Kubernetes is no longer
// supported; the Freight CRD must stay installed until then, or Kubernetes
// would delete the resources before they are imported.
package freight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/management/dbsync/internal/syncapi"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/namer"
	"github.com/akuity/kargo/pkg/reconciler"
	"github.com/akuity/kargo/pkg/reconciler/kube"
)

const (
	// idConstraint is the freight table's primary key. Its violation means a
	// row with the resource's UID exists but is no longer live: the Freight
	// was imported and has since been deleted from the database.
	idConstraint = "freight_pkey"
	// aliasConstraint is the unique index on a Project's live aliases.
	aliasConstraint = "freight_alias_idx"
	// projectConstraint is the foreign key to the projects table. Its
	// violation means the Project has no mirrored row yet.
	projectConstraint = "freight_project_name_fkey"
	// maxAliasAttempts bounds how many generated aliases are tried for a
	// resource whose alias another piece of the Project's Freight has taken.
	maxAliasAttempts = 10
)

type freightStore interface {
	ImportFreight(context.Context, database.ImportFreightParams) (uuid.UUID, error)
}

type importer struct {
	client  client.Client
	store   freightStore
	aliases namer.Namer
}

// NewImporter creates the Freight importer. Diff lists Freight resources
// through c, which may be the manager's cached client, and Sync deletes them
// through it once imported. aliases names a piece of Freight whose alias is
// already taken in the database.
func NewImporter(c client.Client, store freightStore, aliases namer.Namer) syncapi.Syncer {
	return &importer{client: c, store: store, aliases: aliases}
}

func (*importer) NewObject() client.Object { return &kargoapi.Freight{} }

func (*importer) Sources(c cache.Cache) []reconciler.Source[reconcile.Request] {
	return []reconciler.Source[reconcile.Request]{kube.Objects(c, &kargoapi.Freight{})}
}

// Diff returns every Freight resource that remains: each one is yet to be
// imported, since a resource is deleted as soon as it has been.
func (i *importer) Diff(ctx context.Context) ([]reconcile.Request, error) {
	list := &kargoapi.FreightList{}
	if err := i.client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("error listing Freight resources to import: %w", err)
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for idx := range list.Items {
		reqs = append(reqs, reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(&list.Items[idx]),
		})
	}
	return reqs, nil
}

// Sync writes the Freight resource to the database and, once that has
// committed, deletes it. A resource already being deleted is left alone:
// whoever deleted it did not want it kept.
func (i *importer) Sync(ctx context.Context, obj client.Object) error {
	freight, ok := obj.(*kargoapi.Freight)
	if !ok {
		return fmt.Errorf("expected a Freight, got %T", obj)
	}
	if !freight.DeletionTimestamp.IsZero() {
		return nil
	}
	key := client.ObjectKeyFromObject(freight)
	logger := logging.LoggerFromContext(ctx).WithValues("freight", key)
	params, err := toImportParams(freight)
	if err != nil {
		return err
	}
	if err = i.importFreight(ctx, logger, params); err != nil {
		return err
	}
	// Deleted only if it is still the resource that was imported. Another
	// of the same name is imported in turn when its own event arrives.
	uid := freight.UID
	if err = i.client.Delete(
		ctx,
		freight,
		client.Preconditions{UID: &uid},
	); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return fmt.Errorf("error deleting imported Freight resource: %w", err)
	}
	logger.Debug("imported Freight resource into the database")
	return nil
}

func (i *importer) importFreight(
	ctx context.Context,
	logger *logging.Logger,
	params database.ImportFreightParams,
) error {
	for attempt := 1; ; attempt++ {
		_, err := i.store.ImportFreight(ctx, params)
		switch {
		case err == nil:
			return nil
		case isUniqueViolation(err, idConstraint):
			// Imported before, and deleted from the database since. All that
			// is left to do is delete the resource.
			return nil
		case isUniqueViolation(err, aliasConstraint) && attempt < maxAliasAttempts:
			// Another piece of the Project's Freight, which a Warehouse wrote
			// to the database after the upgrade, has the alias.
			alias := i.aliases.Name()
			logger.Info(
				"alias of imported Freight is taken; assigning a new one",
				"alias", *params.Alias,
				"newAlias", alias,
			)
			params.Alias = &alias
		case isForeignKeyViolation(err, projectConstraint):
			// The Project syncer, which writes independently, has not recorded
			// the Project yet. The retry that follows finds it once it has.
			// nolint:staticcheck
			err = fmt.Errorf("Project %q: %w", params.ProjectName, database.ErrNotMirrored)
			return fmt.Errorf("error importing Freight: %w", err)
		default:
			return fmt.Errorf("error importing Freight: %w", err)
		}
	}
}

// Delete has nothing to do: a resource that is gone has either been imported
// already or was deleted by someone who did not want it kept.
func (*importer) Delete(context.Context, client.ObjectKey) error { return nil }

// currentStage, verifiedStage and approvedStage are the JSON objects
// ImportFreight reads the Stage records from, named after the columns.
type currentStage struct {
	StageName string    `json:"stage_name"`
	Since     time.Time `json:"since"`
}

type verifiedStage struct {
	StageName  string    `json:"stage_name"`
	VerifiedAt time.Time `json:"verified_at"`
	// LongestSoak is in PostgreSQL's interval syntax; nil is NULL.
	LongestSoak *string `json:"longest_soak"`
}

type approvedStage struct {
	StageName  string    `json:"stage_name"`
	ApprovedAt time.Time `json:"approved_at"`
}

func toImportParams(freight *kargoapi.Freight) (database.ImportFreightParams, error) {
	key := client.ObjectKeyFromObject(freight)
	if freight.Namespace == "" || freight.Name == "" || freight.UID == "" ||
		freight.CreationTimestamp.IsZero() {
		return database.ImportFreightParams{}, fmt.Errorf(
			"freight %q has incomplete identity metadata", key,
		)
	}
	// Recorded at PostgreSQL's precision.
	created := freight.CreationTimestamp.UTC().Truncate(time.Microsecond)
	stored, err := freightstore.FromAPI(withStageTimes(freight, created))
	if err != nil {
		return database.ImportFreightParams{}, fmt.Errorf("error converting Freight %q: %w", key, err)
	}
	params := database.ImportFreightParams{
		ID:            stored.ID,
		ProjectName:   stored.ProjectName,
		Name:          stored.Name,
		Alias:         alias(freight),
		OriginKind:    stored.OriginKind,
		OriginName:    stored.OriginName,
		ArtifactsData: stored.ArtifactsData,
		DiscoveredAt:  stored.DiscoveredAt,
		CreatedAt:     created,
		Metadata:      stored.Metadata,
	}
	current := make([]currentStage, 0, len(stored.CurrentStages))
	for _, row := range stored.CurrentStages {
		current = append(current, currentStage{StageName: row.StageName, Since: row.Since})
	}
	verified := make([]verifiedStage, 0, len(stored.VerifiedStages))
	for _, row := range stored.VerifiedStages {
		stage := verifiedStage{StageName: row.StageName, VerifiedAt: row.VerifiedAt}
		if row.LongestSoak != nil {
			soak := fmt.Sprintf("%d microseconds", row.LongestSoak.Microseconds())
			stage.LongestSoak = &soak
		}
		verified = append(verified, stage)
	}
	approved := make([]approvedStage, 0, len(stored.ApprovedStages))
	for _, row := range stored.ApprovedStages {
		approved = append(approved, approvedStage{StageName: row.StageName, ApprovedAt: row.ApprovedAt})
	}
	if params.CurrentStages, err = json.Marshal(current); err != nil {
		return database.ImportFreightParams{}, fmt.Errorf("error encoding Stages of Freight %q: %w", key, err)
	}
	if params.VerifiedStages, err = json.Marshal(verified); err != nil {
		return database.ImportFreightParams{}, fmt.Errorf("error encoding Stages of Freight %q: %w", key, err)
	}
	if params.ApprovedStages, err = json.Marshal(approved); err != nil {
		return database.ImportFreightParams{}, fmt.Errorf("error encoding Stages of Freight %q: %w", key, err)
	}
	return params, nil
}

// alias returns the resource's alias. Releases that kept Freight in
// Kubernetes kept it in a label as well as the field, and the label alone on
// resources older than the field.
func alias(freight *kargoapi.Freight) *string {
	name := freight.Alias
	if name == "" {
		name = freight.Labels[kargoapi.LabelKeyAlias]
	}
	if name == "" {
		return nil
	}
	return &name
}

// withStageTimes returns the Freight with every Stage record's time set. A
// record written by an older release may have none, and every record in the
// database has one, so it is taken to be the time the Freight was created:
// the earliest it could have been.
func withStageTimes(freight *kargoapi.Freight, created time.Time) *kargoapi.Freight {
	freight = freight.DeepCopy()
	fallback := &metav1.Time{Time: created}
	for name, stage := range freight.Status.CurrentlyIn {
		if stage.Since == nil {
			stage.Since = fallback
			freight.Status.CurrentlyIn[name] = stage
		}
	}
	for name, stage := range freight.Status.VerifiedIn {
		if stage.VerifiedAt == nil {
			stage.VerifiedAt = fallback
			freight.Status.VerifiedIn[name] = stage
		}
	}
	for name, stage := range freight.Status.ApprovedFor {
		if stage.ApprovedAt == nil {
			stage.ApprovedAt = fallback
			freight.Status.ApprovedFor[name] = stage
		}
	}
	return freight
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

func isForeignKeyViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == constraint
}

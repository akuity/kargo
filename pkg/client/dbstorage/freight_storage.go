package dbstorage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/user"
)

var _ freightclient.FreightClient = (*Client)(nil)

var freightGR = kargoapi.GroupVersion.WithResource("freights").GroupResource()

var freightGK = schema.GroupKind{Group: kargoapi.GroupVersion.Group, Kind: "Freight"}

const (
	// nameConstraint is the unique constraint on a piece of Freight's name
	// within its Project. Its violation is how the database reports that the
	// Freight already exists.
	nameConstraint = "freight_project_name_name_idx"
	// aliasConstraint is the unique constraint on a piece of Freight's alias
	// across all Projects. Its violation is how the database reports that
	// another piece of Freight has the alias.
	aliasConstraint = "freight_alias_idx"
	// projectConstraint is the reference from a piece of Freight to its
	// Project. Its violation is how the database reports that the Project
	// does not exist.
	projectConstraint = "freight_project_name_fkey"
	// maxAliasAttempts bounds how many generated aliases CreateFreight tries
	// before giving up.
	maxAliasAttempts = 10
)

func (storage *Client) CreateFreight(
	ctx context.Context,
	freight *kargoapi.Freight,
) (*kargoapi.Freight, bool, error) {
	aliasGenerated := storage.createDefaults(freight)
	if err := storage.validateCreate(ctx, freight); err != nil {
		return nil, false, err
	}

	stored, err := freightstore.FromAPI(freight)
	if err != nil {
		return nil, false, fmt.Errorf("create freight: %w", err)
	}
	// Metadata is the only status field read from the freight on create.
	// TODO: freight API type needs to be updated to move metadata to the top level
	metadata := freight.Status.Metadata
	data := []byte("{}")
	if len(metadata) > 0 {
		if data, err = json.Marshal(metadata); err != nil {
			return nil, false, fmt.Errorf("encode freight metadata: %w", err)
		}
	}

	// TODO: The Warehouse is checked to exist by validateCreate only. It can
	// be checked by the insert below once Warehouses are kept in the database.
	for attempt := 1; ; attempt++ {
		var row database.FreightRow
		row, err = storage.db.CreateFreight(ctx, database.CreateFreightParams{
			ProjectName:   stored.ProjectName,
			Name:          stored.Name,
			Alias:         stored.Alias,
			OriginKind:    stored.OriginKind,
			OriginName:    stored.OriginName,
			ArtifactsData: stored.ArtifactsData,
			DiscoveredAt:  stored.DiscoveredAt,
			Metadata:      data,
		})
		var current *kargoapi.Freight
		switch {
		case err == nil:
			if current, err = storage.toAPIOne(ctx, row); err != nil {
				return nil, false, fmt.Errorf("get freight: %w", err)
			}
			return current, true, nil
		case isUniqueViolation(err, nameConstraint):
			// The Freight already exists. It is returned as it is, metadata
			// included.
			if current, err = storage.GetFreight(ctx, freight.Namespace, freight.Name); err != nil {
				return nil, false, fmt.Errorf("get freight: %w", err)
			}
			if current == nil {
				return nil, false, fmt.Errorf("get freight: %w", apierrors.NewNotFound(freightGR, freight.Name))
			}
			return current, false, nil
		case isUniqueViolation(err, aliasConstraint):
			if !aliasGenerated {
				return nil, false, apierrors.NewInvalid(freightGK, freight.Name, field.ErrorList{
					field.Invalid(
						field.NewPath("alias"),
						freight.Alias,
						"alias already used by another piece of Freight",
					),
				})
			}
			if attempt == maxAliasAttempts {
				return nil, false, fmt.Errorf(
					"create freight: no available alias after %d attempts",
					maxAliasAttempts,
				)
			}
			freight.Alias = storage.aliasNamer.Name()
			stored.Alias = &freight.Alias
		case isForeignKeyViolation(err, projectConstraint):
			return nil, false, projectNotFound(freight.Namespace)
		default:
			return nil, false, fmt.Errorf("create freight: %w", err)
		}
	}
}

// createDefaults does the defaulting done by the Freight admission webhook,
// which does not run for Freight written to the database. It reports whether
// it generated the Freight's alias.
func (storage *Client) createDefaults(freight *kargoapi.Freight) bool {
	// Re-calculate ID in case it wasn't set correctly to begin with -- possible
	// when users create their own Freight.
	freight.Name = api.GenerateFreightID(freight)
	if freight.DiscoveredAt == nil {
		if !freight.CreationTimestamp.IsZero() {
			freight.DiscoveredAt = &freight.CreationTimestamp
		} else {
			freight.DiscoveredAt = new(metav1.Now())
		}
	}
	if freight.Alias != "" {
		return false
	}
	// Whether the alias is in use is left to the database to report, so that
	// CreateFreight can try another.
	freight.Alias = storage.aliasNamer.Name()
	return true
}

// DeleteFreight deletes existing freight.
// If freight does not exist, it returns apierrors.NotFound error - caller should handle idempotency, if necessary
func (storage *Client) DeleteFreight(ctx context.Context, project string, nameOrAlias string) error {
	freight, err := storage.GetFreightByNameOrAlias(ctx, project, nameOrAlias)
	if err != nil {
		return err
	}
	if freight == nil {
		return apierrors.NewNotFound(freightGR, nameOrAlias)
	}

	deleted, err := storage.db.DeleteFreight(ctx, database.DeleteFreightParams{
		ProjectName: project,
		Name:        freight.Name,
	})
	if err != nil {
		return err
	}
	if deleted == 0 {
		return apierrors.NewNotFound(freightGR, nameOrAlias)
	}
	return nil
}

func (storage *Client) GetFreight(ctx context.Context, project string, name string) (*kargoapi.Freight, error) {
	row, err := storage.db.GetFreight(ctx, database.GetFreightParams{ProjectName: project, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return storage.toAPIOne(ctx, row)
}

func (storage *Client) GetFreightByAlias(
	ctx context.Context,
	project string, alias string,
) (*kargoapi.Freight, error) {
	row, err := storage.db.GetFreightByAlias(ctx, database.GetFreightByAliasParams{
		ProjectName: project,
		Alias:       &alias,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return storage.toAPIOne(ctx, row)
}

func (storage *Client) GetFreightByNameOrAlias(
	ctx context.Context,
	project, nameOrAlias string,
) (*kargoapi.Freight, error) {
	freight, err := storage.GetFreight(ctx, project, nameOrAlias)
	if err != nil {
		return nil, err
	}
	if freight == nil {
		return storage.GetFreightByAlias(ctx, project, nameOrAlias)
	}
	return freight, nil
}

func (storage *Client) PatchFreightAlias(
	ctx context.Context,
	project string,
	nameOrAlias string, newAlias string,
) error {
	freight, err := storage.GetFreightByNameOrAlias(ctx, project, nameOrAlias)
	if err != nil {
		return err
	}
	if freight == nil {
		return apierrors.NewNotFound(freightGR, nameOrAlias)
	}

	// An empty alias is no alias.
	var alias *string
	if newAlias != "" {
		alias = &newAlias
	}
	if _, err = storage.db.UpdateFreightAlias(ctx, database.UpdateFreightAliasParams{
		ProjectName: project,
		Name:        freight.Name,
		Alias:       alias,
	}); err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return apierrors.NewNotFound(freightGR, nameOrAlias)
		case isUniqueViolation(err, aliasConstraint):
			// Make sure this alias isn't already used by some other piece of
			// Freight
			return apierrors.NewConflict(freightGR, nameOrAlias, fmt.Errorf(
				"alias %q already used by another piece of Freight",
				newAlias,
			))
		}
		return err
	}
	return nil
}

func (storage *Client) PatchFreightMetadata(
	ctx context.Context,
	project string, freightName string,
	metadata map[string]apiextensionsv1.JSON,
) error {
	data, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("encode freight metadata: %w", err)
	}
	if _, err = storage.db.MergeFreightMetadata(ctx, database.MergeFreightMetadataParams{
		ProjectName: project,
		Name:        freightName,
		Metadata:    data,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return apierrors.NewNotFound(freightGR, freightName)
		}
		return fmt.Errorf("patch freight status: %w", err)
	}
	return nil
}

func (storage *Client) ApproveFreight(ctx context.Context,
	project, stageName, nameOrAlias string) error {
	freight, err := storage.GetFreightByNameOrAlias(ctx, project, nameOrAlias)
	if err != nil {
		return err
	}

	if freight == nil {
		return apierrors.NewNotFound(freightGR, nameOrAlias)
	}

	stage := &kargoapi.Stage{}
	if err = storage.client.Get(
		ctx,
		client.ObjectKey{Name: stageName, Namespace: project},
		stage,
	); err != nil {
		return err
	}

	// Approval bypasses verification and soak requirements, but not origin
	// membership: an approval for a Stage that doesn't request Freight from the
	// Freight's origin could never be acted upon and is certainly a mistake.
	if !stage.RequestsFreightFromOrigin(freight.Origin) {
		return apierrors.NewBadRequest(fmt.Sprintf(
			"Stage %q does not request Freight from origin %q",
			stageName, freight.Origin.String(),
		))
	}

	if freight.IsApprovedFor(stageName) {
		return nil
	}

	if _, err = storage.db.AddFreightApprovedStage(ctx, database.AddFreightApprovedStageParams{
		ProjectName: project,
		Name:        freight.Name,
		StageName:   stageName,
		ApprovedAt:  time.Now(),
	}); err != nil {
		return fmt.Errorf("patch freight status: %w", err)
	}

	var actor string
	eventMsg := fmt.Sprintf("Freight approved for Stage %q", stageName)
	if u, ok := user.IdentityFromContext(ctx); ok {
		actor = u.Actor()
		eventMsg += fmt.Sprintf(" by %q", actor)
	}

	if storage.eventSender != nil {
		evt, err := event.NewFreightApproved(eventMsg, actor, stageName, freight)
		if err == nil {
			err = storage.eventSender.Send(ctx, evt)
		}
		if err != nil {
			logging.LoggerFromContext(ctx).Error(err,
				"error sending Freight approved event")
		}
	}
	return nil
}

func (storage *Client) ListFreightFromOrigin(
	ctx context.Context,
	project string, origin kargoapi.FreightOrigin,
	opts *freightclient.ListFreightFromOriginOptions,
) ([]kargoapi.Freight, error) {
	if opts == nil {
		opts = &freightclient.ListFreightFromOriginOptions{}
	}
	if origin.Kind != kargoapi.FreightOriginKindWarehouse {
		// TODO: handle other origins when implemented
		return nil, fmt.Errorf("unsupported origin kind %q", origin.Kind)
	}
	switch opts.AvailabilityStrategy {
	case kargoapi.FreightAvailabilityStrategyAll,
		kargoapi.FreightAvailabilityStrategyOneOf,
		"":
	default:
		return nil, fmt.Errorf(
			"unsupported AvailabilityStrategy: %s",
			opts.AvailabilityStrategy,
		)
	}

	// The Origin's Freight is read whole and filtered here, by the same rules
	// as the field selectors of the Kubernetes implementation.
	rows, err := storage.db.ListOriginFreight(ctx, database.ListOriginFreightParams{
		ProjectName: project,
		OriginKind:  string(origin.Kind),
		OriginName:  origin.Name,
	})
	if err != nil {
		return nil, fmt.Errorf(
			"error listing Freight for Origin %v in namespace %q: %w",
			origin,
			project,
			err,
		)
	}
	all, err := storage.toAPI(ctx, rows)
	if err != nil {
		return nil, err
	}
	return filterFreightForOrigin(all, opts), nil
}

// filterFreightForOrigin returns, in name order, the Freight that ListFreightFromOrigin
// selects from all of an origin's Freight by the given options.
func filterFreightForOrigin(
	all []kargoapi.Freight,
	opts *freightclient.ListFreightFromOriginOptions,
) []kargoapi.Freight {
	freight := make([]kargoapi.Freight, 0, len(all))
	for _, f := range all {
		// FIXME: this should be a DB query
		if matchesListOptions(&f, opts) {
			freight = append(freight, f)
		}
	}
	slices.SortFunc(freight, func(lhs, rhs kargoapi.Freight) int {
		return strings.Compare(lhs.Name, rhs.Name)
	})

	if len(opts.VerifiedIn) == 0 || opts.RequiredSoakTime == nil {
		// Nothing left to do
		return freight
	}

	// Filter out Freight whose soak time has not yet elapsed
	filtered := make([]kargoapi.Freight, 0, len(freight))
	for _, f := range freight {
		if opts.ApprovedFor != "" {
			if f.IsApprovedFor(opts.ApprovedFor) {
				filtered = append(filtered, f)
				continue
			}
		}

		// Track set of VerifiedIn Stages in which the Freight has passed the
		// verification soak time.
		verifiedStages := sets.New[string]()
		for _, stage := range opts.VerifiedIn {
			if f.HasSoakedIn(stage, opts.RequiredSoakTime) {
				verifiedStages.Insert(stage)
			}
		}

		// Filter out Freight that has passed its verification soak time in ALL
		// the specified VerifiedIn Stages if AvailabilityStrategy is set to All.
		// Otherwise, include Freight if it has passed the soak time in a single
		// Stage.
		if opts.AvailabilityStrategy == kargoapi.FreightAvailabilityStrategyAll {
			// If Freight is verified in ALL upstream Stages, then it is
			// available.
			if verifiedStages.Equal(sets.New(opts.VerifiedIn...)) {
				filtered = append(filtered, f)
			}
			continue
		}

		// If Freight is verified in ANY upstream Stage, then it is available.
		if verifiedStages.Len() > 0 {
			filtered = append(filtered, f)
		}
	}
	return filtered
}

// matchesListOptions reports whether ListFreightFromOrigin's field selectors
// would have selected the Freight: it is currently in opts.CurrentlyIn, if
// given, and it is approved for opts.ApprovedFor or verified in the
// opts.VerifiedIn Stages as the AvailabilityStrategy requires, or neither of
// those is given. Verification in ALL of no Stages selects every piece of
// Freight, as the Kubernetes implementation does.
func matchesListOptions(
	freight *kargoapi.Freight,
	opts *freightclient.ListFreightFromOriginOptions,
) bool {
	if opts.CurrentlyIn != "" && !freight.IsCurrentlyIn(opts.CurrentlyIn) {
		return false
	}
	if opts.ApprovedFor == "" && len(opts.VerifiedIn) == 0 {
		return true
	}
	if opts.ApprovedFor != "" && freight.IsApprovedFor(opts.ApprovedFor) {
		return true
	}
	if opts.AvailabilityStrategy == kargoapi.FreightAvailabilityStrategyAll {
		for _, stage := range opts.VerifiedIn {
			if !freight.IsVerifiedIn(stage) {
				return false
			}
		}
		return true
	}
	for _, stage := range opts.VerifiedIn {
		if freight.IsVerifiedIn(stage) {
			return true
		}
	}
	return false
}

func (storage *Client) ClearStageFreights(ctx context.Context, project string, stageName string) error {
	if err := storage.db.ClearStageFreight(ctx, database.ClearStageFreightParams{
		ProjectName: project,
		StageName:   stageName,
	}); err != nil {
		return fmt.Errorf(
			"error clearing Freight referencing Stage %q in namespace %q: %w",
			stageName, project, err,
		)
	}
	return nil
}

func (storage *Client) MarkFreightsCurrentlyInStage(
	ctx context.Context,
	project string, stageName string,
	freightNames []string,
) error {
	logger := logging.LoggerFromContext(ctx)

	// FIXME: rework that to:
	// - UPDATE .. SET currently_in with time.Now() WHERE name IN freightNames,
	// UNSET currently_in WHERE name NOT IN freightNames

	freights := []*kargoapi.Freight{}
	freightNamesSet := map[string]struct{}{}
	for _, freightName := range freightNames {
		freightNamesSet[freightName] = struct{}{}
		freight, err := storage.GetFreight(ctx, project, freightName)
		if err != nil {
			return err
		}
		if freight == nil {
			logger.Error(err, "freight is current but not found", "freightName", freightName)
			continue
		}
		freights = append(freights, freight)
	}

	// Unmark other Freight before marking the new one.
	// Only one freight should be Current per origin at a time.
	// Caller ensures that FreightNames are one per origin.
	rows, err := storage.db.ListFreightCurrentlyInStage(ctx, database.ListFreightCurrentlyInStageParams{
		ProjectName: project,
		StageName:   stageName,
	})
	if err != nil {
		return fmt.Errorf(
			"error listing Freight in namespace %q with current stage %q: %w",
			project,
			stageName,
			err,
		)
	}
	current, err := storage.toAPI(ctx, rows)
	if err != nil {
		return err
	}
	for i := range current {
		other := &current[i]
		if _, ok := freightNamesSet[other.Name]; ok {
			// Freight will be set as current, skipping clean
			continue
		}
		if err = storage.removeCurrentStage(ctx, other, stageName); err != nil {
			return fmt.Errorf("patch status of freight %q: %w", other.Name, err)
		}
	}

	for _, freight := range freights {
		// Evaluated before the write so the event is emitted only on the first
		// transition, not on every re-mark.
		newlyCurrentlyIn := !freight.IsCurrentlyIn(stageName)

		if _, err = storage.db.AddFreightCurrentStage(ctx, database.AddFreightCurrentStageParams{
			ProjectName: project,
			Name:        freight.Name,
			StageName:   stageName,
			Since:       time.Now(),
		}); err != nil {
			return fmt.Errorf("patch status of freight %q: %w", freight.Name, err)
		}

		if newlyCurrentlyIn {
			// Include verifiedIn information in the CurrentlyIn event
			emitFreightCurrentlyInStage(
				ctx, storage.eventSender, freight, stageName, freight.IsVerifiedIn(stageName))
		}
	}

	return nil
}

// removeCurrentStage records that the Freight is no longer in the Stage. If
// the Freight was verified in the Stage, the longest completed soak time is
// raised to the time the Freight spent in it, if that is longer, as
// kargoapi.FreightStatus.RemoveCurrentStage does.
func (storage *Client) removeCurrentStage(
	ctx context.Context,
	freight *kargoapi.Freight,
	stageName string,
) error {
	record, in := freight.Status.CurrentlyIn[stageName]
	if !in {
		return nil
	}
	if record.Since != nil && freight.IsVerifiedIn(stageName) {
		// This request updates verified_stages, RemoveFreightCurrentStage updates current_stages
		if _, err := storage.db.UpdateFreightVerifiedStageLongestSoak(
			ctx,
			database.UpdateFreightVerifiedStageLongestSoakParams{
				ProjectName: freight.Namespace,
				Name:        freight.Name,
				StageName:   stageName,
				LongestSoak: time.Since(record.Since.Time),
			},
		); err != nil {
			return err
		}
	}
	_, err := storage.db.RemoveFreightCurrentStage(ctx, database.RemoveFreightCurrentStageParams{
		ProjectName: freight.Namespace,
		Name:        freight.Name,
		StageName:   stageName,
	})
	return err
}

// emitFreightCurrentlyInStage sends a FreightCurrentlyInStage event for the
// Freight. It is a no-op when no event sender is configured.
func emitFreightCurrentlyInStage(
	ctx context.Context,
	eventSender event.Sender,
	freight *kargoapi.Freight,
	stageName string,
	verifiedInStage bool,
) {
	if eventSender == nil {
		return
	}

	var actor string
	msg := fmt.Sprintf("Freight currently in Stage %q", stageName)
	if u, ok := user.IdentityFromContext(ctx); ok {
		actor = u.Actor()
		msg += fmt.Sprintf(" by %q", actor)
	}

	evt, err := event.NewFreightCurrentlyInStage(msg, actor, stageName, verifiedInStage, freight)
	if err == nil {
		err = eventSender.Send(ctx, evt)
	}
	if err != nil {
		logging.LoggerFromContext(ctx).Error(err,
			"error sending Freight currently in Stage event")
	}
}

func (storage *Client) MarkFreightsVerifiedInStage(
	ctx context.Context,
	project string, stageName string,
	freightNames []string,
	verifiedAtTime time.Time,
) error {
	logger := logging.LoggerFromContext(ctx)

	// FIXME: change that to mass update with return for the freights which were newly set

	for _, freightName := range freightNames {

		freight, err := storage.GetFreight(ctx, project, freightName)
		if err != nil {
			return err
		}
		if freight == nil {
			logger.Error(err, "freight is verified but not found", "freightName", freightName)
			continue
		}

		// Evaluated before the write so the event is emitted only on the first
		// transition, not on every re-mark.
		newlyVerified := !freight.IsVerifiedIn(stageName)

		if _, err = storage.db.AddFreightVerifiedStage(ctx, database.AddFreightVerifiedStageParams{
			ProjectName: project,
			Name:        freight.Name,
			StageName:   stageName,
			VerifiedAt:  verifiedAtTime,
		}); err != nil {
			return fmt.Errorf("patch freight status: %w", err)
		}

		if newlyVerified {
			emitFreightVerifiedInStage(ctx, storage.eventSender, freight, stageName)
		}
	}

	return nil
}

// emitFreightVerifiedInStage sends a FreightVerifiedInStage event for the
// Freight. It is a no-op when no event sender is configured.
func emitFreightVerifiedInStage(
	ctx context.Context,
	eventSender event.Sender,
	freight *kargoapi.Freight,
	stageName string,
) {
	if eventSender == nil {
		return
	}

	var actor string
	msg := fmt.Sprintf("Freight verified in Stage %q", stageName)
	if u, ok := user.IdentityFromContext(ctx); ok {
		actor = u.Actor()
		msg += fmt.Sprintf(" by %q", actor)
	}

	evt, err := event.NewFreightVerifiedInStage(msg, actor, stageName, freight)
	if err == nil {
		err = eventSender.Send(ctx, evt)
	}
	if err != nil {
		logging.LoggerFromContext(ctx).Error(err,
			"error sending Freight verified in Stage event")
	}
}

// toAPIOne presents one row as a Freight resource, with its Stage records.
func (storage *Client) toAPIOne(
	ctx context.Context,
	row database.FreightRow,
) (*kargoapi.Freight, error) {
	freight, err := storage.toAPI(ctx, []database.FreightRow{row})
	if err != nil {
		return nil, err
	}
	return &freight[0], nil
}

// toAPI presents rows as Freight resources, in the order given. The Stage
// records of all the rows are read at once.
func (storage *Client) toAPI(
	ctx context.Context,
	rows []database.FreightRow,
) ([]kargoapi.Freight, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	currentRows, err := storage.db.ListFreightCurrentStages(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("error listing Freight current stages: %w", err)
	}
	verifiedRows, err := storage.db.ListFreightVerifiedStages(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("error listing Freight verified stages: %w", err)
	}
	approvedRows, err := storage.db.ListFreightApprovedStages(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("error listing Freight approved stages: %w", err)
	}
	stored := make(map[uuid.UUID]*freightstore.Freight, len(rows))
	for _, row := range rows {
		stored[row.ID] = &freightstore.Freight{FreightRow: row}
	}
	for _, row := range currentRows {
		stored[row.FreightID].CurrentStages = append(stored[row.FreightID].CurrentStages, row)
	}
	for _, row := range verifiedRows {
		stored[row.FreightID].VerifiedStages = append(stored[row.FreightID].VerifiedStages, row)
	}
	for _, row := range approvedRows {
		stored[row.FreightID].ApprovedStages = append(stored[row.FreightID].ApprovedStages, row)
	}
	freight := make([]kargoapi.Freight, len(rows))
	for i, row := range rows {
		f, err := freightstore.ToAPI(*stored[row.ID])
		if err != nil {
			return nil, err
		}
		freight[i] = *f
	}
	return freight, nil
}

// isUniqueViolation reports whether err is the database's report of a
// violation of the named unique constraint.
func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

func isForeignKeyViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == constraint
}

// ListFreightForWatchSeed returns all freight for project and continueToken to be used in ListFreightWatch.
// It is used to initiate a watch of freight updates.
func (storage *Client) ListFreightForWatchSeed(
	ctx context.Context,
	project string,
) ([]kargoapi.Freight, string, error) {
	var timeZero time.Time
	freight, latestUpdate, err := storage.listFreightUpdatesSince(ctx, project, timeZero)
	if err != nil {
		return nil, "", fmt.Errorf(
			"error listing Freight for Project %q: %w",
			project,
			err,
		)
	}
	continueToken := strconv.FormatInt(latestUpdate.UnixMicro(), 10)
	return freight, continueToken, nil
}

// FreightDBWatchEvent is an event generated by ListFreightWatch
type FreightDBWatchEvent struct {
	Type   watch.EventType
	Object *kargoapi.Freight
	Err    error
}

// ListFreightWatch returns freights updated since continueToken and a new continueToken.
// continueToken is a string representation of a unix timestamp (can be negative), opaque to the callers.
// If continueToken is "0", "" or "-62135596800000000" (go 0 time in unix),
// it returns all non-deleted freights as created.
// If continueToken is not "0", "" or "-62135596800000000" (go 0 time in unix),
// it returns freights created, updated or deleted after the continueToken time.
func (storage *Client) ListFreightWatch(
	ctx context.Context,
	project string,
	continueToken string,
) ([]FreightDBWatchEvent, string, error) {
	continueTime, err := parseContinueToken(continueToken)
	if err != nil {
		return nil, "", &ContinueTokenError{Token: continueToken, Err: err}
	}

	freight, latestUpdate, err := storage.listFreightUpdatesSince(ctx, project, *continueTime)
	if err != nil {
		return nil, "", fmt.Errorf(
			"error listing Freight for Project %q: %w",
			project,
			err,
		)
	}

	newContinueToken := strconv.FormatInt(latestUpdate.UnixMicro(), 10)

	events := []FreightDBWatchEvent{}

	// We treat all freight returned from zero time as created
	if continueTime.IsZero() {
		for _, fr := range freight {
			events = append(events, FreightDBWatchEvent{
				Type:   watch.Added,
				Object: &fr,
			})
		}
		return events, newContinueToken, nil
	}

	for _, fr := range freight {
		switch {
		case fr.DeletionTimestamp != nil:
			events = append(events, FreightDBWatchEvent{
				Type:   watch.Deleted,
				Object: &fr,
			})
		case fr.CreationTimestamp.After(*continueTime):
			events = append(events, FreightDBWatchEvent{
				Type:   watch.Added,
				Object: &fr,
			})
		default:
			events = append(events, FreightDBWatchEvent{
				Type:   watch.Modified,
				Object: &fr,
			})
		}
	}
	return events, newContinueToken, nil
}

// listFreightUpdatesSince lists freights updates after `since` time.
// If `since` is zero time, it returns all NON DELETED freight in project.
// If `since` is not zero, it returns all freight updated OR DELETED after `since` time.
func (storage *Client) listFreightUpdatesSince(
	ctx context.Context,
	project string,
	since time.Time,
) ([]kargoapi.Freight, time.Time, error) {
	var rows []database.FreightRow
	var err error
	if since.IsZero() {
		// If `since` is 0, we list all freight for project. This would not return deletes
		rows, err = storage.db.ListProjectFreight(ctx, project)
	} else {
		// If continutToken is not 0, we list updates since `since`. This would include deletes
		rows, err = storage.db.ListProjectFreightNext(ctx, database.ListProjectFreightNextParams{
			ProjectName: project, ContinueTime: since,
		})
	}

	if err != nil {
		return nil, since, fmt.Errorf(
			"error listing Freight for Project %q: %w",
			project,
			err,
		)
	}

	// FIXME: we might return that from the SQL query directly
	latestUpdate := since
	for _, row := range rows {
		if row.UpdatedAt.After(latestUpdate) {
			latestUpdate = row.UpdatedAt
		}
		if row.DeletedAt != nil && row.DeletedAt.After(latestUpdate) {
			latestUpdate = *row.DeletedAt
		}
	}

	all, err := storage.toAPI(ctx, rows)
	if err != nil {
		return nil, since, err
	}

	return all, latestUpdate, nil
}

type ContinueTokenError struct {
	Token string
	Err   error
}

func (e *ContinueTokenError) Error() string {
	return fmt.Sprintf("cannot parse continue token %q: %v", e.Token, e.Err)
}

func parseContinueToken(continueToken string) (*time.Time, error) {
	// Some legacy clients can specifically request version "0".
	// In such cases we assume time is 0.
	// It clashes with unix epoch 0 time, but we're way past that.
	if continueToken == "0" || continueToken == "" {
		var notime time.Time
		return new(notime), nil
	}
	timestamp, err := strconv.ParseInt(continueToken, 10, 64)
	if err != nil {
		return nil, err
	}
	return new(time.UnixMicro(timestamp)), nil
}

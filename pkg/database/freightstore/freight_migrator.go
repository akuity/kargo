package freightstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/namer"
)

// Migrator implements a freightstore provider
// which needs to migrate resources from k8s before making
// freightstore accessible.
type Migrator interface {
	Migrate(ctx context.Context) (Store, error)
}

type MigratingStore struct {
	k8sClient    client.Client
	apiReader    client.Reader
	db           *database.Queries
	backingStore Store
}

// NewMigrator returns a Migrator which provides a freightstore ensuring migration of
// k8s resources to DB with Migrate method.
// eventSender is optional, events will not be emitted if it's nil.
// aliasNamer is optional, default alias namer will be used if it's nil.
func NewMigrator(
	cl client.Client,
	apiReader client.Reader,
	eventSender event.Sender,
	db *database.Queries,
	aliasNamer namer.Namer,
) *MigratingStore {
	return &MigratingStore{
		k8sClient:    cl,
		apiReader:    apiReader,
		db:           db,
		backingStore: newFreightStore(cl, eventSender, db, aliasNamer),
	}
}

var ErrSkipMigration = errors.New("skip migration")

func (migrator *MigratingStore) Migrate(ctx context.Context) (Store, error) {
	logger := logging.LoggerFromContext(ctx)
	// Pre-check that migration is not already done.
	done, err := migrationDone(ctx, migrator.db)
	if err != nil {
		return nil, err
	}
	if done {
		logger.Info("K8s freights are already migrated to DB")
		return migrator.backingStore, nil
	}

	logger.Info("Attempting migration of k8s freights to DB")
	err = migrator.migrateFreight(ctx)
	if err != nil {
		if errors.Is(err, ErrSkipMigration) {
			// Migration finished during or before migration. Store is good to go.
			return migrator.backingStore, nil
		}
		return nil, err
	}

	// Double check that migration is properly updated. !done should not be reachable.
	done, err = migrationDone(ctx, migrator.db)
	if err != nil {
		return nil, err
	}
	if !done {
		return nil, fmt.Errorf("migration of 'freight' ended without updating k8s_migrations. Unexpected")
	}

	logger.Info("Migration of k8s freights to DB is finished")
	return migrator.backingStore, nil
}

const migrationKeyFreight = "freight"
const scanAttempts = 10

func migrationDone(ctx context.Context, db *database.Queries) (bool, error) {
	migration, err := db.GetK8sMigration(ctx, migrationKeyFreight)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// No migration record - not done.
			return false, nil
		}
		return false, fmt.Errorf("cannot get k8s_migration for 'freight': %w", err)
	}
	switch migration.Status {
	case database.K8sMigrationStatusDone:
		return true, nil
	case database.K8sMigrationStatusInProgress:
		return false, nil
	default:
		return false, fmt.Errorf("unknown migration status %v", migration.Status)
	}
}

// maybeStartMigration will create a k8s_migration lock row in the database.
// If it creates a new one or it already exists with "in_progress" status, it returns nil.
// If it exists with "done" status, it returns ErrSkipMigration.
func (migrator *MigratingStore) maybeStartMigration(ctx context.Context) error {
	migration, err := migrator.db.StartK8sMigration(ctx, migrationKeyFreight)
	if err != nil {
		return fmt.Errorf("cannot start k8s_migration for 'freight': %w", err)
	}
	switch migration.Status {
	case database.K8sMigrationStatusDone:
		return ErrSkipMigration
	case database.K8sMigrationStatusInProgress:
		return nil
	default:
		return fmt.Errorf("unknown migration status %v", migration.Status)
	}
}

const waitForPolicyBindingInterval = time.Second * 5

func (migrator *MigratingStore) migrateFreight(ctx context.Context) error {
	logger := logging.LoggerFromContext(ctx)
	// Wait for ValidatingAdmissionPolicy to block freight operaions in k8s.
	// This prevents races between old deployments still capable of updating k8s resources
	// while migration is running (or even finished).
	logger.Info("Waiting for freight k8s operations to be blocked")
	err := wait.PollUntilContextCancel(
		ctx,
		waitForPolicyBindingInterval,
		true,
		func(ctx context.Context) (bool, error) {
			binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
			err := migrator.apiReader.Get(
				ctx,
				client.ObjectKey{Name: "kargo-block-freight-writes"},
				binding,
			)
			if err != nil {
				if apierrors.IsNotFound(err) {
					return false, nil
				}
				return false, err
			}
			return true, nil
		})
	if err != nil {
		return err
	}

	logger.Info("Freight k8s operations are blocked. Starting migration")

	err = migrator.maybeStartMigration(ctx)
	if err != nil {
		return err
	}

	err = migrator.scanK8sResources(ctx, migrator.importFreight)
	if err != nil {
		return err
	}

	noMore, err := migrator.noK8sResourcesToMigrate(ctx)
	if err != nil {
		return err
	}

	if noMore {
		logger.Info("No more k8s freights found. Finishing migration")
		// Migration succeeded, needs to be marked as finished
		_, err = migrator.db.FinishK8sMigration(ctx, migrationKeyFreight)
		if err != nil {
			return err
		}

		return nil
	}

	return fmt.Errorf(
		"freight migration scan performed %v times, but but there are still freights in k8s,"+
			" manual intervention required", scanAttempts)
}

func (migrator *MigratingStore) noK8sResourcesToMigrate(ctx context.Context) (bool, error) {
	// Check if there's anything. Batch size is 1.
	list := &kargoapi.FreightList{}
	err := migrator.apiReader.List(ctx, list, client.Limit(1))
	if err != nil {
		return false, err
	}

	if len(list.Items) == 0 && list.Continue == "" {
		return true, nil
	}
	return false, nil
}

type processFunc func(ctx context.Context, freight *kargoapi.Freight) error

func (migrator *MigratingStore) scanK8sResources(ctx context.Context, process processFunc) error {
	next := ""
	var err error
	for {
		next, err = migrator.processBatch(ctx, next, process)
		// processBatch should only return critical errors.
		if err != nil {
			return fmt.Errorf("error migrating freight to DB: %w", err)
		}
		if migrator.finishedScan(next) {
			break
		}
	}
	return nil
}

func (migrator *MigratingStore) finishedScan(next string) bool {
	return next == ""
}

const batchSize = 100

func (migrator *MigratingStore) processBatch(ctx context.Context, next string, process processFunc) (string, error) {
	listOpts := []client.ListOption{
		client.Limit(batchSize),
	}
	if next != "" {
		listOpts = append(listOpts, client.Continue(next))
	}

	list := &kargoapi.FreightList{}
	err := migrator.apiReader.List(ctx, list, listOpts...)
	if err != nil {
		return "", err
	}

	for _, freight := range list.Items {
		err := process(ctx, &freight)
		if err != nil {
			return "", err
		}
	}

	return list.Continue, nil
}

// importFreight creates a freight record out of existing k8s freight resource.
// It ignores conflicts but might fail on infrastructure errors.
func (migrator *MigratingStore) importFreight(ctx context.Context, freight *kargoapi.Freight) error {
	// Skip already deleted freight
	if freight.DeletionTimestamp != nil {
		return nil
	}

	err := migrator.importFreightRow(ctx, freight)
	if err != nil {
		return err
	}

	err = migrator.importFreightStages(ctx, freight)
	if err != nil {
		return err
	}

	// At this point we either imported the freight or skipped the ID constraint
	// We delete the freight because there's nothing else to migrate
	err = migrator.k8sClient.Delete(ctx, freight)
	if err != nil {
		logger := logging.LoggerFromContext(ctx)
		logger.Error(err, "DELETE ERROR")
		// We don't expect it to fail a delete.
		// Validating webhook should pass everything if the freight is already in the DB

		// Idempotent delete
		if !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (migrator *MigratingStore) importFreightStages(ctx context.Context, freight *kargoapi.Freight) error {
	for stage, verified := range freight.Status.VerifiedIn {
		verifiedAtTime := time.Now()
		if verified.VerifiedAt != nil {
			verifiedAtTime = verified.VerifiedAt.Time
		}
		var longestSoak *time.Duration
		if verified.LongestCompletedSoak != nil {
			longestSoak = &verified.LongestCompletedSoak.Duration
		}
		numRows, err := migrator.db.ImportFreightVerifiedStage(ctx, database.ImportFreightVerifiedStageParams{
			ProjectName: freight.Namespace,
			Name:        freight.Name,
			StageName:   stage,
			VerifiedAt:  verifiedAtTime,
			LongestSoak: longestSoak,
		})
		if err != nil {
			if isConstraintViolation(err) {
				continue
			}
			return fmt.Errorf("patch freight status: %w", err)
		}
		if numRows == 0 {
			// Import was prohibited by migration status in k8s_migrations lock table
			// Skip migration
			return ErrSkipMigration
		}
	}

	for stage, current := range freight.Status.CurrentlyIn {
		currentSince := time.Now()
		if current.Since != nil {
			currentSince = current.Since.Time
		}
		numRows, err := migrator.db.ImportFreightCurrentStage(ctx, database.ImportFreightCurrentStageParams{
			ProjectName: freight.Namespace,
			Name:        freight.Name,
			StageName:   stage,
			Since:       currentSince,
		})
		if err != nil {
			if isConstraintViolation(err) {
				continue
			}
			return fmt.Errorf("importing currentlyIn status for %q: %w", freight.Name, err)
		}
		if numRows == 0 {
			// Import was prohibited by migration status in k8s_migrations lock table
			// Skip migration
			return ErrSkipMigration
		}
	}

	for stage, approve := range freight.Status.ApprovedFor {

		approvedAt := time.Now()
		if approve.ApprovedAt != nil {
			approvedAt = approve.ApprovedAt.Time
		}
		numRows, err := migrator.db.ImportFreightApprovedStage(ctx, database.ImportFreightApprovedStageParams{
			ProjectName: freight.Namespace,
			Name:        freight.Name,
			StageName:   stage,
			ApprovedAt:  approvedAt,
		})
		if err != nil {
			if isConstraintViolation(err) {
				continue
			}
			return fmt.Errorf("importing approvedFor status for %q: %w", freight.Name, err)
		}
		if numRows == 0 {
			// Import was prohibited by migration status in k8s_migrations lock table
			// Skip migration
			return ErrSkipMigration
		}
	}

	return nil

}

func (migrator *MigratingStore) importFreightRow(ctx context.Context, freight *kargoapi.Freight) error {
	// NOTE: we don't expect metadata or artifacts encoding to fail ever.
	// We treat those errors as terminal for migration.
	metadata, err := formatMetadata(freight)
	if err != nil {
		return fmt.Errorf("encode freight metadata: %w", err)
	}

	artifacts, err := formatArtifacts(freight)
	if err != nil {
		return fmt.Errorf("error encoding artifacts of Freight %q: %w", freight.Name, err)
	}

	var discoveredAt time.Time
	if freight.DiscoveredAt != nil {
		discoveredAt = freight.DiscoveredAt.Time
	} else {
		// Freight without DiscoveredAt should default to creation timestamp time.
		// Important for migrating kargo versions prior to 1.11.
		discoveredAt = freight.CreationTimestamp.Time
	}

	logger := logging.LoggerFromContext(ctx)
	importReq := database.ImportFreightParams{
		ProjectName:   freight.Namespace,
		Name:          freight.Name,
		Alias:         &freight.Alias,
		OriginKind:    string(freight.Origin.Kind),
		OriginName:    freight.Origin.Name,
		ArtifactsData: artifacts,
		DiscoveredAt:  discoveredAt,
		CreatedAt:     freight.CreationTimestamp.Time,
		Metadata:      metadata,
	}
	logger.Info("Migrating freight", "freight", freight, "as", importReq)

	numRows, err := migrator.db.ImportFreight(ctx, database.ImportFreightParams{
		ProjectName:   freight.Namespace,
		Name:          freight.Name,
		Alias:         &freight.Alias,
		OriginKind:    string(freight.Origin.Kind),
		OriginName:    freight.Origin.Name,
		ArtifactsData: artifacts,
		DiscoveredAt:  discoveredAt,
		CreatedAt:     freight.CreationTimestamp.Time,
		Metadata:      metadata,
	})

	switch {
	case err == nil:
		if numRows == 0 {
			// Import was prohibited by migration status in k8s_migrations lock table
			// Skip migration
			return ErrSkipMigration
		}
		return nil
	case isUniqueViolation(err, nameConstraint):
		// If name clashes, the record is already in the DB, skip import
		// We can't ignore that on query level because we want to detect migration progress lock
		return nil
	case isUniqueViolation(err, aliasConstraint):
		// We don't expect alias to clash, however order of constraint evaluation is not
		// guaranteed in all databases. We double-check if name also overlaps.
		// FIXME: ensure alias constraint is scoped by project
		_, err = migrator.db.GetFreight(ctx, database.GetFreightParams{
			ProjectName: freight.Namespace,
			Name:        freight.Name,
		})
		if err == nil {
			// Record exists, skip import
			return nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			// Alias clashed by name does not.
			return fmt.Errorf(
				"error importing freight %q in project %q, same alias exists in the DB %q",
				freight.Name, freight.Namespace, freight.Alias)
		}
		return err
	default:
		return fmt.Errorf("error importing freight %q: %w", freight.Name, err)
	}
}

func isConstraintViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "23503")
}

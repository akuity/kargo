// Package analysisrunbatchstore keeps AnalysisRunBatches, which are
// authored in the database rather than mirrored from Kubernetes.
package analysisrunbatchstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/reconciler/nats"
)

// nameConstraint is the unique constraint on an AnalysisRunBatch's name
// within its Project.
const nameConstraint = "analysis_run_batches_project_name_name_key"

// targetNameColumn is NULL, and refused, when CreateAnalysisRunBatch is given
// a Target that is not in the Project.
const targetNameColumn = "target_name"

// Key identifies an AnalysisRunBatch by its Project and name.
type Key struct {
	Project string
	Name    string
}

func (k Key) String() string { return k.Project + "/" + k.Name }

// TargetStatus is the state of one Target of an AnalysisRunBatch, as
// UpdateStatus records it.
type TargetStatus struct {
	Name string
	// AnalysisRun is the name of the Target's AnalysisRun, empty if none
	// has been created.
	AnalysisRun string
	Phase       string
	Message     string
}

// DefaultPageSize is how many AnalysisRunBatches List returns when its
// options give no limit.
const DefaultPageSize = 50

// Cursor is a position in a list of AnalysisRunBatches, which are ordered by
// creation time and then id.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// CursorOf returns the Cursor at the AnalysisRunBatch.
func CursorOf(batch database.AnalysisRunBatchRow) Cursor {
	return Cursor{CreatedAt: batch.CreatedAt, ID: batch.ID}
}

// ListOptions selects one page of a Stage's AnalysisRunBatches.
type ListOptions struct {
	// Stage is required.
	Stage string
	// FreightCollection, if set, keeps only the verifications of the
	// FreightCollection with that ID.
	FreightCollection string
	// Before, if set, starts the page after the AnalysisRunBatch at the
	// Cursor.
	Before *Cursor
	// Limit is the page size; DefaultPageSize if not positive.
	Limit int32
}

// Store reads and writes AnalysisRunBatches.
type Store interface {
	Create(
		context.Context,
		string,
		database.AnalysisRunBatchRow,
		[]uuid.UUID,
	) (database.AnalysisRunBatchRow, error)
	Get(context.Context, string, string) (database.AnalysisRunBatchRow, error)
	List(context.Context, string, ListOptions) ([]database.AnalysisRunBatchRow, error)
	ListOpen(context.Context) ([]Key, error)
	ListTargets(context.Context, string, string) ([]database.AnalysisRunBatchTargetRow, error)
	UpdateStatus(
		context.Context,
		string,
		database.AnalysisRunBatchRow,
		[]TargetStatus,
	) (database.AnalysisRunBatchRow, error)
	Abort(context.Context, string, string, string) (database.AnalysisRunBatchRow, error)
}

type store struct {
	queries *database.Queries
	// events may be nil, in which case nothing is published.
	events *nats.Publisher
}

// New returns a Store. Events are published as soon as a statement returns,
// so a store bound to a transaction that is rolled back has announced writes
// that never happened.
func New(queries *database.Queries, events *nats.Publisher) Store {
	return &store{queries: queries, events: events}
}

// Create stores a new AnalysisRunBatch in the Project, with one row for each
// of the given Targets, and returns it as stored. Of the argument, only the
// name, Stage, FreightCollection, Promotion, Rollouts controller instance ID,
// limits and creator are read. A non-empty StageID must be the UID of the
// Stage's mirrored row.
//
// It returns database.ErrAlreadyExists for a name already taken,
// database.ErrNotMirrored when the Stage has no matching mirrored row, and
// database.ErrConflict when a Target is not in the Project.
func (s *store) Create(
	ctx context.Context,
	project string,
	batch database.AnalysisRunBatchRow,
	targetIDs []uuid.UUID,
) (database.AnalysisRunBatchRow, error) {
	// A Target given twice would be inserted twice, and fail.
	ids := slices.Clone(targetIDs)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	ids = slices.Compact(ids)
	if ids == nil {
		ids = []uuid.UUID{}
	}
	args := database.CreateAnalysisRunBatchParams{
		ProjectName:                  project,
		Name:                         batch.Name,
		StageName:                    batch.StageName,
		FreightCollectionID:          batch.FreightCollectionID,
		PromotionName:                batch.PromotionName,
		RolloutsControllerInstanceID: batch.RolloutsControllerInstanceID,
		MaxConcurrent:                batch.MaxConcurrent,
		MaxFailures:                  batch.MaxFailures,
		CreatedBy:                    batch.CreatedBy,
		TargetIds:                    ids,
	}
	if batch.StageID != "" {
		args.StageID = &batch.StageID
	}
	created, err := s.queries.CreateAnalysisRunBatch(ctx, args)
	if errors.Is(err, pgx.ErrNoRows) {
		// The statement inserts from the Stage's mirrored row and returns
		// what it inserted. No row back therefore means no mirrored row
		// matched: the Stage is not mirrored yet, or the row is under
		// another UID. Every other failure is an error, not an empty result.
		// nolint:staticcheck
		err = fmt.Errorf("Stage %q: %w", batch.StageName, database.ErrNotMirrored)
	}
	if err != nil {
		return database.AnalysisRunBatchRow{}, batchError(err, project, batch.Name)
	}
	row := database.AnalysisRunBatchRow(created)
	s.publishCreated(ctx, row)
	return row, nil
}

// Get returns the named AnalysisRunBatch, or database.ErrNotFound.
func (s *store) Get(
	ctx context.Context,
	project string,
	name string,
) (database.AnalysisRunBatchRow, error) {
	row, err := s.queries.GetAnalysisRunBatch(ctx, database.GetAnalysisRunBatchParams{
		ProjectName: project,
		Name:        name,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = database.ErrNotFound
		}
		return database.AnalysisRunBatchRow{}, batchError(err, project, name)
	}
	return row, nil
}

// List returns one page of a Stage's AnalysisRunBatches, newest first. A page
// shorter than the limit is the last. A Stage with no mirrored row has none.
func (s *store) List(
	ctx context.Context,
	project string,
	opts ListOptions,
) ([]database.AnalysisRunBatchRow, error) {
	rows, err := s.listPage(ctx, project, opts)
	if err != nil {
		return nil, fmt.Errorf("error listing AnalysisRunBatches in Project %q: %w", project, err)
	}
	return rows, nil
}

func (s *store) listPage(
	ctx context.Context,
	project string,
	opts ListOptions,
) ([]database.AnalysisRunBatchRow, error) {
	if opts.Stage == "" {
		return nil, errors.New("listing AnalysisRunBatches takes a Stage")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	var beforeCreatedAt *time.Time
	var beforeID *uuid.UUID
	if opts.Before != nil {
		beforeCreatedAt = &opts.Before.CreatedAt
		beforeID = &opts.Before.ID
	}
	if opts.FreightCollection != "" {
		return s.queries.ListStageAnalysisRunBatchesOfFreightCollection(
			ctx,
			database.ListStageAnalysisRunBatchesOfFreightCollectionParams{
				ProjectName:         project,
				StageName:           opts.Stage,
				FreightCollectionID: opts.FreightCollection,
				BeforeCreatedAt:     beforeCreatedAt,
				BeforeID:            beforeID,
				PageSize:            limit,
			},
		)
	}
	return s.queries.ListStageAnalysisRunBatches(
		ctx,
		database.ListStageAnalysisRunBatchesParams{
			ProjectName:     project,
			StageName:       opts.Stage,
			BeforeCreatedAt: beforeCreatedAt,
			BeforeID:        beforeID,
			PageSize:        limit,
		},
	)
}

// ListOpen returns the key of every AnalysisRunBatch, in any Project, that
// has not reached a terminal phase.
func (s *store) ListOpen(ctx context.Context) ([]Key, error) {
	rows, err := s.queries.ListOpenAnalysisRunBatches(ctx)
	if err != nil {
		return nil, fmt.Errorf("error listing open AnalysisRunBatches: %w", err)
	}
	keys := make([]Key, len(rows))
	for i, row := range rows {
		keys[i] = Key{Project: row.ProjectName, Name: row.Name}
	}
	return keys, nil
}

// ListTargets returns the Targets of the named AnalysisRunBatch in name
// order. One that does not exist has none, and that is not an error.
func (s *store) ListTargets(
	ctx context.Context,
	project string,
	name string,
) ([]database.AnalysisRunBatchTargetRow, error) {
	rows, err := s.queries.ListAnalysisRunBatchTargets(
		ctx,
		database.ListAnalysisRunBatchTargetsParams{ProjectName: project, Name: name},
	)
	if err != nil {
		return nil, batchError(fmt.Errorf("error listing Targets: %w", err), project, name)
	}
	return rows, nil
}

// UpdateStatus writes the status of the AnalysisRunBatch the argument names
// and, in the same statement, the given Targets. It returns the row as
// stored. Targets it does not verify are ignored.
//
// A non-zero ID or UpdatedAt on the argument is a precondition. If the row
// no longer matches, nothing is written and database.ErrConflict is
// returned. Without either, the update is unconditional.
func (s *store) UpdateStatus(
	ctx context.Context,
	project string,
	batch database.AnalysisRunBatchRow,
	targets []TargetStatus,
) (database.AnalysisRunBatchRow, error) {
	// The Updated event carries the row as it was, so that is read first.
	// With an UpdatedAt precondition, a successful update proves it is the
	// row the update replaced. Without one, another write may have come
	// between.
	var old *database.AnalysisRunBatchRow
	if s.events != nil {
		current, err := s.Get(ctx, project, batch.Name)
		if err != nil {
			return database.AnalysisRunBatchRow{}, err
		}
		old = &current
	}
	updated, err := s.queries.UpdateAnalysisRunBatchStatus(
		ctx,
		statusArgs(project, batch, targets),
	)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.updateMissed(ctx, project, batch)
	}
	if err != nil {
		return database.AnalysisRunBatchRow{}, batchError(err, project, batch.Name)
	}
	row := database.AnalysisRunBatchRow(updated)
	if old != nil {
		s.publishUpdated(ctx, *old, row)
	}
	return row, nil
}

func statusArgs(
	project string,
	batch database.AnalysisRunBatchRow,
	targets []TargetStatus,
) database.UpdateAnalysisRunBatchStatusParams {
	args := database.UpdateAnalysisRunBatchStatusParams{
		ProjectName:      project,
		Name:             batch.Name,
		StatusPhase:      batch.StatusPhase,
		StatusMessage:    batch.StatusMessage,
		StatusStartedAt:  batch.StatusStartedAt,
		StatusFinishedAt: batch.StatusFinishedAt,
		// Empty arrays, not NULLs, when there are no Targets to write.
		TargetNames:            make([]string, len(targets)),
		TargetAnalysisRunNames: make([]string, len(targets)),
		TargetPhases:           make([]string, len(targets)),
		TargetMessages:         make([]string, len(targets)),
	}
	if batch.ID != uuid.Nil {
		args.ID = &batch.ID
	}
	if !batch.UpdatedAt.IsZero() {
		args.UpdatedAt = &batch.UpdatedAt
	}
	for i, target := range targets {
		args.TargetNames[i] = target.Name
		args.TargetAnalysisRunNames[i] = target.AnalysisRun
		args.TargetPhases[i] = target.Phase
		args.TargetMessages[i] = target.Message
	}
	return args
}

// Abort records a request to abort the named AnalysisRunBatch and returns
// the row as stored. A Pending one ends at once, as Aborted. A Running one
// only records the request, for the reconciler to act on. A repeated request
// keeps the first and is not an error.
//
// It returns database.ErrNotFound when there is no such AnalysisRunBatch and
// database.ErrConflict when it has already finished.
func (s *store) Abort(
	ctx context.Context,
	project string,
	name string,
	requestedBy string,
) (database.AnalysisRunBatchRow, error) {
	// The Updated event carries the row as it was, so that is read first.
	var old *database.AnalysisRunBatchRow
	if s.events != nil {
		current, err := s.Get(ctx, project, name)
		if err != nil {
			return database.AnalysisRunBatchRow{}, err
		}
		old = &current
	}
	row, err := s.queries.AbortAnalysisRunBatch(ctx, database.AbortAnalysisRunBatchParams{
		RequestedBy:   requestedBy,
		StatusMessage: abortedMessage(requestedBy),
		ProjectName:   project,
		Name:          name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.abortMissed(ctx, project, name)
	}
	if err != nil {
		return database.AnalysisRunBatchRow{}, batchError(err, project, name)
	}
	// A repeated request changes nothing, so it is not announced.
	if old != nil && old.AbortRequestedAt == nil {
		s.publishUpdated(ctx, *old, row)
	}
	return row, nil
}

// abortedMessage is the status message of an AnalysisRunBatch aborted while
// Pending.
func abortedMessage(requestedBy string) string {
	if requestedBy == "" {
		return "Aborted before it started"
	}
	return fmt.Sprintf("Aborted by %s before it started", requestedBy)
}

// abortMissed explains an abort that matched no row: the AnalysisRunBatch
// does not exist, or it has already finished.
func (s *store) abortMissed(ctx context.Context, project, name string) error {
	current, err := s.queries.GetAnalysisRunBatch(ctx, database.GetAnalysisRunBatchParams{
		ProjectName: project,
		Name:        name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return database.ErrNotFound
	}
	if err != nil {
		return err
	}
	return fmt.Errorf(
		"%w: the AnalysisRunBatch has already finished as %s",
		database.ErrConflict, current.StatusPhase,
	)
}

// updateMissed explains an update that matched no row: the AnalysisRunBatch
// does not exist, or it failed a precondition.
func (s *store) updateMissed(
	ctx context.Context,
	project string,
	batch database.AnalysisRunBatchRow,
) error {
	current, err := s.queries.GetAnalysisRunBatch(ctx, database.GetAnalysisRunBatchParams{
		ProjectName: project,
		Name:        batch.Name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return database.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err = checkPreconditions(batch, current); err != nil {
		return err
	}
	// The row changed again between the update and this read.
	return fmt.Errorf("%w: the AnalysisRunBatch has been modified", database.ErrConflict)
}

// checkPreconditions compares the ID and UpdatedAt a caller asserts, if any,
// against the current row.
func checkPreconditions(batch, current database.AnalysisRunBatchRow) error {
	if batch.ID != uuid.Nil && batch.ID != current.ID {
		return fmt.Errorf(
			"%w: the AnalysisRunBatch was deleted and recreated", database.ErrConflict,
		)
	}
	if !batch.UpdatedAt.IsZero() && !batch.UpdatedAt.Equal(current.UpdatedAt) {
		return fmt.Errorf("%w: the AnalysisRunBatch has been modified", database.ErrConflict)
	}
	return nil
}

// publishCreated publishes a Created event. A failure is logged, not
// returned: the write has committed, and subscribers resync.
func (s *store) publishCreated(ctx context.Context, created database.AnalysisRunBatchRow) {
	key := Key{Project: created.ProjectName, Name: created.Name}
	if err := Events.PublishCreated(ctx, s.events, key, created); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing AnalysisRunBatch created event",
			"project", key.Project, "analysisRunBatch", key.Name,
		)
	}
}

// publishUpdated publishes an Updated event. A failure is logged, not
// returned, as for publishCreated.
func (s *store) publishUpdated(ctx context.Context, old, updated database.AnalysisRunBatchRow) {
	key := Key{Project: updated.ProjectName, Name: updated.Name}
	if err := Events.PublishUpdated(ctx, s.events, key, old, updated); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing AnalysisRunBatch updated event",
			"project", key.Project, "analysisRunBatch", key.Name,
		)
	}
}

// batchError names the AnalysisRunBatch an error concerns and maps database
// errors onto the sentinel errors of pkg/database.
func batchError(err error, project, name string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == nameConstraint:
			err = database.ErrAlreadyExists
		case pgErr.Code == "23502" && pgErr.ColumnName == targetNameColumn:
			err = fmt.Errorf(
				"%w: a Target it was created with no longer exists in the Project",
				database.ErrConflict,
			)
		case pgErr.Code == "23503":
			// A Target or the Stage was deleted while the statement ran.
			err = fmt.Errorf("%w: %s", database.ErrConflict, pgErr.Message)
		case pgErr.Code == "23514" || strings.HasPrefix(pgErr.Code, "22"):
			err = fmt.Errorf("%w: %s", database.ErrInvalid, pgErr.Message)
		}
	}
	// nolint:staticcheck
	return fmt.Errorf("AnalysisRunBatch %q in Project %q: %w", name, project, err)
}

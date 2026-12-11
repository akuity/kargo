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
// within its Project. Its violation is how the database reports a duplicate.
const nameConstraint = "analysis_run_batches_project_name_name_key"

// targetNameColumn is the column that holds the name of a Target an
// AnalysisRunBatch verifies. A NULL refused there is how the database
// reports a Target that could not be found when the AnalysisRunBatch was
// created; see the CreateAnalysisRunBatch query.
const targetNameColumn = "target_name"

// Key identifies an AnalysisRunBatch: the Project it belongs to and its
// name. It is what everything outside the database addresses one by, and the
// request type of a controller that drives them.
type Key struct {
	Project string
	Name    string
}

func (k Key) String() string { return k.Project + "/" + k.Name }

// TargetStatus is what has become of one Target of an AnalysisRunBatch, as
// UpdateStatus records it.
type TargetStatus struct {
	// Name is the name of the Target.
	Name string
	// AnalysisRun is the name of the AnalysisRun verifying the Freight on
	// the Target, empty if none has been created.
	AnalysisRun string
	// Phase is that AnalysisRun's phase, or how the Target's verification
	// ended without one.
	Phase string
	// Message explains the Phase when there is something to explain.
	Message string
}

// DefaultPageSize is how many AnalysisRunBatches List returns when its
// options give no limit.
const DefaultPageSize = 50

// Cursor marks a place in a list of AnalysisRunBatches by the one at it:
// the one a page continues before. They are ordered by creation time, with
// the id breaking ties. CursorOf takes it from a row.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// CursorOf returns the Cursor at the AnalysisRunBatch.
func CursorOf(batch database.AnalysisRunBatchRow) Cursor {
	return Cursor{CreatedAt: batch.CreatedAt, ID: batch.ID}
}

// ListOptions narrows and bounds a List. A Project or a Stage may have had
// any number of AnalysisRunBatches, so a List is always one page, newest
// first.
type ListOptions struct {
	// Stage, if given, narrows the list to the Stage's AnalysisRunBatches.
	Stage string
	// FreightCollection, if given, narrows the list to the Stage's
	// verifications of the FreightCollection with that ID. It requires
	// Stage.
	FreightCollection string
	// Before, if given, lists the AnalysisRunBatches older than the one at
	// the Cursor.
	Before *Cursor
	// Limit is the page size; DefaultPageSize if not positive.
	Limit int32
}

// Store reads and writes AnalysisRunBatches. They are addressed by Project
// name and AnalysisRunBatch name.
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
	// events is where the store publishes an event after each committed
	// write; see Events. It is nil when the store publishes nothing.
	events *nats.Publisher
}

// New returns a Store that runs its statements through queries. No call opens
// a transaction of its own, so a caller may bind queries to one, through
// Queries.WithTx, to make several calls atomic; but an event is published
// as soon as a call's statement returns, so a caller that binds the store
// to a transaction it then rolls back announces a write that never
// happened. The events may be nil, in which case the store publishes
// nothing.
func New(queries *database.Queries, events *nats.Publisher) Store {
	return &store{queries: queries, events: events}
}

// Create stores a new AnalysisRunBatch in the named Project and returns
// it as stored. Only the argument's name, Stage, FreightCollection,
// Promotion, Rollouts controller instance ID, update strategy and creator
// are read; the database assigns the rest. The Project, Stage and
// FreightCollection are not checked: the caller confirms the Stage holds the
// collection.
//
// A non-empty StageID on the argument is a precondition: the UID of the
// Stage the caller read. The Stage's mirrored row must be that Stage's. A
// Stage deleted and created again has a new UID, and until the mirror
// catches up the row under its name is the old Stage's, which is deleted
// with everything attached to it. The AnalysisRunBatch verifies the Targets with the given
// ids, recorded with it under their names; no ids record that it verifies
// none.
//
// Creating one asks the Stage's older AnalysisRunBatches that have not
// finished to abort, in the same statement and in the creator's name: a
// Stage tracks the one it created last. One that had not started ends at
// once, as Aborted.
//
// database.ErrAlreadyExists says an AnalysisRunBatch of that name exists,
// database.ErrNotMirrored that the Stage has no mirrored row yet, or none
// that is the Stage with the given StageID, and database.ErrConflict that a
// Target no longer exists in the Project.
// Nothing is written in any of those cases.
func (s *store) Create(
	ctx context.Context,
	project string,
	batch database.AnalysisRunBatchRow,
	targetIDs []uuid.UUID,
) (database.AnalysisRunBatchRow, error) {
	ids := slices.Clone(targetIDs)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	ids = slices.Compact(ids)
	if ids == nil {
		// A NULL array would insert nothing either, but is not what the
		// column's cast expects.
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
		SupersededMessage:            supersededMessage(batch.Name),
		TargetIds:                    ids,
	}
	if batch.StageID != "" {
		args.StageID = &batch.StageID
	}
	created, err := s.queries.CreateAnalysisRunBatch(ctx, args)
	if errors.Is(err, pgx.ErrNoRows) {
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

// supersededMessage is the message recorded on an AnalysisRunBatch that
// ended, before it started, because its Stage created the named one.
func supersededMessage(name string) string {
	return fmt.Sprintf("Superseded by AnalysisRunBatch %q before it started", name)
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

// List returns one page of the named Project's AnalysisRunBatches, newest
// first, as the options narrow and bound it. A page shorter than the limit is
// the last. Options that do not go together are an error. A Project with no
// AnalysisRunBatches, or none at all, yields an empty page.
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

// listPage runs the query the options call for.
func (s *store) listPage(
	ctx context.Context,
	project string,
	opts ListOptions,
) ([]database.AnalysisRunBatchRow, error) {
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
	switch {
	case opts.FreightCollection != "" && opts.Stage == "":
		return nil, errors.New("listing the verifications of a FreightCollection takes a Stage")
	case opts.FreightCollection != "":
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
	case opts.Stage != "":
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
	default:
		return s.queries.ListProjectAnalysisRunBatches(
			ctx,
			database.ListProjectAnalysisRunBatchesParams{
				ProjectName:     project,
				BeforeCreatedAt: beforeCreatedAt,
				BeforeID:        beforeID,
				PageSize:        limit,
			},
		)
	}
}

// ListOpen returns the key of every AnalysisRunBatch, in any Project,
// that has not reached a terminal phase.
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

// ListTargets returns the Targets the named AnalysisRunBatch verifies,
// with what has become of each, in Target name order: the Stage's Targets
// when it was created, however many of them still exist. An
// AnalysisRunBatch that does not exist has none, and no error says so;
// a caller that needs to tell reads it with Get first.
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

// UpdateStatus replaces the status of the AnalysisRunBatch named by the
// argument -- its phase, message and timestamps -- and, in the same
// statement, records what has become of the given Targets. It returns the
// row as stored. A caller gives only the Targets that changed; none is fine.
// A Target the AnalysisRunBatch does not verify is ignored, and one given
// twice is recorded once, as either.
//
// A non-zero ID or UpdatedAt on the argument is a precondition:
// database.ErrConflict says the row no longer matches it, and then neither
// the status nor any Target is written. Every write to what has become of a
// Target goes through here and advances the row's UpdatedAt, so a caller
// that read the row and its Targets, in that order, and writes with the
// UpdatedAt it read cannot overwrite a Target written since. Deleting a
// Target is not such a write: it clears the reference its row here holds to
// it and leaves the UpdatedAt alone, and the row, which is written by the
// Target's name, is otherwise as the caller read it. Without either, the
// update is unconditional.
func (s *store) UpdateStatus(
	ctx context.Context,
	project string,
	batch database.AnalysisRunBatchRow,
	targets []TargetStatus,
) (database.AnalysisRunBatchRow, error) {
	// The event about the update carries the row as it was, which the
	// argument does not say: it carries the status to write, not the status
	// written over. So the row is read first, only when there is somewhere
	// to publish to. With a version precondition, an update that then
	// succeeds proves the row read is the one it replaced, since any write
	// in between would have advanced the version and failed the update.
	// Without one, a write in between is announced as this update's.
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

// statusArgs are the arguments that write the argument's status to the
// AnalysisRunBatch it names, and the Targets' with it, under the
// preconditions the argument carries.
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
		// The query zips these, so they are lists, not NULLs, even when
		// there are no Targets to record.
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

// Abort records a request, by the named user, to abort the named
// AnalysisRunBatch, and returns the row as stored. A Pending one has
// created no AnalysisRuns, so it ends at once, as Aborted. A Running one
// only records the request, which the reconciler acts on. One asked to abort
// before keeps the first request, and is not an error. database.ErrNotFound
// says there is no such AnalysisRunBatch, and database.ErrConflict that
// it has already finished.
func (s *store) Abort(
	ctx context.Context,
	project string,
	name string,
	requestedBy string,
) (database.AnalysisRunBatchRow, error) {
	// The event about the abort carries the row as it was, so the row is
	// read first, only when there is somewhere to publish to. The abort has
	// no version precondition, so a write in between is announced as the
	// abort's, as for an unconditional UpdateStatus.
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
	// Only the first request changes what the AnalysisRunBatch is asked
	// to do. A repeated one is not announced.
	if old != nil && old.AbortRequestedAt == nil {
		s.publishUpdated(ctx, *old, row)
	}
	return row, nil
}

// abortedMessage is the message recorded on an AnalysisRunBatch that
// ended, before it started, because the named user aborted it.
func abortedMessage(requestedBy string) string {
	if requestedBy == "" {
		return "Aborted before it started"
	}
	return fmt.Sprintf("Aborted by %s before it started", requestedBy)
}

// abortMissed explains an abort that matched no row: either the
// AnalysisRunBatch does not exist, or it has already finished.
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

// updateMissed explains an update that matched no row: either the
// AnalysisRunBatch does not exist, or it no longer satisfies the update's
// preconditions.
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

// checkPreconditions compares the identity and version a caller asserts, if
// any, against the row about to be written. UpdatedAt is the version: the
// schema advances it with every write to the row.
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

// publishCreated announces the AnalysisRunBatch's creation on Events. A
// failure to publish is logged, not returned: the write has committed, and a
// subscriber's resync picks up what its events missed.
func (s *store) publishCreated(ctx context.Context, created database.AnalysisRunBatchRow) {
	key := Key{Project: created.ProjectName, Name: created.Name}
	if err := Events.PublishCreated(ctx, s.events, key, created); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing AnalysisRunBatch created event",
			"project", key.Project, "analysisRunBatch", key.Name,
		)
	}
}

// publishUpdated announces the AnalysisRunBatch's change from old to
// updated on Events. A failure to publish is logged, not returned, as for
// publishCreated.
func (s *store) publishUpdated(ctx context.Context, old, updated database.AnalysisRunBatchRow) {
	key := Key{Project: updated.ProjectName, Name: updated.Name}
	if err := Events.PublishUpdated(ctx, s.events, key, old, updated); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing AnalysisRunBatch updated event",
			"project", key.Project, "analysisRunBatch", key.Name,
		)
	}
}

// batchError names the AnalysisRunBatch an error concerns and
// translates what the database reports into the sentinel errors of
// pkg/database, so that callers can tell a duplicate, a vanished Target or a
// bad value apart from a failure.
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

// Package verificationrolloutstore keeps VerificationRollouts, which are
// authored in the database rather than mirrored from Kubernetes.
package verificationrolloutstore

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

// nameConstraint is the unique constraint on a VerificationRollout's name
// within its Project. Its violation is how the database reports a duplicate.
const nameConstraint = "verification_rollouts_project_name_name_key"

// targetNameColumn is the column that holds the name of a Target a
// VerificationRollout verifies. A NULL refused there is how the database
// reports a Target that could not be found when the VerificationRollout was
// created; see the CreateVerificationRollout query.
const targetNameColumn = "target_name"

// Key identifies a VerificationRollout: the Project it belongs to and its
// name. It is what everything outside the database addresses one by, and the
// request type of a controller that drives them.
type Key struct {
	Project string
	Name    string
}

func (k Key) String() string { return k.Project + "/" + k.Name }

// TargetStatus is what has become of one Target of a VerificationRollout, as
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

// DefaultPageSize is how many VerificationRollouts List returns when its
// options give no limit.
const DefaultPageSize = 50

// Cursor marks a place in a list of VerificationRollouts by the one at it:
// the one a page continues before. They are ordered by creation time, with
// the id breaking ties. CursorOf takes it from a row.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// CursorOf returns the Cursor at the VerificationRollout.
func CursorOf(rollout database.VerificationRolloutRow) Cursor {
	return Cursor{CreatedAt: rollout.CreatedAt, ID: rollout.ID}
}

// ListOptions narrows and bounds a List. A Project or a Stage may have had
// any number of VerificationRollouts, so a List is always one page, newest
// first.
type ListOptions struct {
	// Stage, if given, narrows the list to the Stage's VerificationRollouts.
	Stage string
	// FreightCollection, if given, narrows the list to the Stage's
	// verifications of the FreightCollection with that ID. It requires
	// Stage.
	FreightCollection string
	// Before, if given, lists the VerificationRollouts older than the one at
	// the Cursor.
	Before *Cursor
	// Limit is the page size; DefaultPageSize if not positive.
	Limit int32
}

// Store reads and writes VerificationRollouts. They are addressed by Project
// name and VerificationRollout name.
type Store interface {
	Create(
		context.Context,
		string,
		database.VerificationRolloutRow,
		[]uuid.UUID,
	) (database.VerificationRolloutRow, error)
	Get(context.Context, string, string) (database.VerificationRolloutRow, error)
	List(context.Context, string, ListOptions) ([]database.VerificationRolloutRow, error)
	ListOpen(context.Context) ([]Key, error)
	ListTargets(context.Context, string, string) ([]database.VerificationRolloutTargetRow, error)
	UpdateStatus(
		context.Context,
		string,
		database.VerificationRolloutRow,
		[]TargetStatus,
	) (database.VerificationRolloutRow, error)
	Abort(context.Context, string, string, string) (database.VerificationRolloutRow, error)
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

// Create stores a new VerificationRollout in the named Project and returns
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
// with everything attached to it. The VerificationRollout verifies the Targets with the given
// ids, recorded with it under their names; no ids record that it verifies
// none.
//
// Creating one asks the Stage's older VerificationRollouts that have not
// finished to abort, in the same statement and in the creator's name: a
// Stage tracks the one it created last. One that had not started ends at
// once, as Aborted.
//
// database.ErrAlreadyExists says a VerificationRollout of that name exists,
// database.ErrNotMirrored that the Stage has no mirrored row yet, or none
// that is the Stage with the given StageID, and database.ErrConflict that a
// Target no longer exists in the Project.
// Nothing is written in any of those cases.
func (s *store) Create(
	ctx context.Context,
	project string,
	rollout database.VerificationRolloutRow,
	targetIDs []uuid.UUID,
) (database.VerificationRolloutRow, error) {
	ids := slices.Clone(targetIDs)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	ids = slices.Compact(ids)
	if ids == nil {
		// A NULL array would insert nothing either, but is not what the
		// column's cast expects.
		ids = []uuid.UUID{}
	}
	args := database.CreateVerificationRolloutParams{
		ProjectName:                  project,
		Name:                         rollout.Name,
		StageName:                    rollout.StageName,
		FreightCollectionID:          rollout.FreightCollectionID,
		PromotionName:                rollout.PromotionName,
		RolloutsControllerInstanceID: rollout.RolloutsControllerInstanceID,
		MaxConcurrent:                rollout.MaxConcurrent,
		MaxFailures:                  rollout.MaxFailures,
		CreatedBy:                    rollout.CreatedBy,
		SupersededMessage:            supersededMessage(rollout.Name),
		TargetIds:                    ids,
	}
	if rollout.StageID != "" {
		args.StageID = &rollout.StageID
	}
	created, err := s.queries.CreateVerificationRollout(ctx, args)
	if errors.Is(err, pgx.ErrNoRows) {
		// nolint:staticcheck
		err = fmt.Errorf("Stage %q: %w", rollout.StageName, database.ErrNotMirrored)
	}
	if err != nil {
		return database.VerificationRolloutRow{}, rolloutError(err, project, rollout.Name)
	}
	row := database.VerificationRolloutRow(created)
	s.publishCreated(ctx, row)
	return row, nil
}

// supersededMessage is the message recorded on a VerificationRollout that
// ended, before it started, because its Stage created the named one.
func supersededMessage(name string) string {
	return fmt.Sprintf("Superseded by VerificationRollout %q before it started", name)
}

// Get returns the named VerificationRollout, or database.ErrNotFound.
func (s *store) Get(
	ctx context.Context,
	project string,
	name string,
) (database.VerificationRolloutRow, error) {
	row, err := s.queries.GetVerificationRollout(ctx, database.GetVerificationRolloutParams{
		ProjectName: project,
		Name:        name,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = database.ErrNotFound
		}
		return database.VerificationRolloutRow{}, rolloutError(err, project, name)
	}
	return row, nil
}

// List returns one page of the named Project's VerificationRollouts, newest
// first, as the options narrow and bound it. A page shorter than the limit is
// the last. Options that do not go together are an error. A Project with no
// VerificationRollouts, or none at all, yields an empty page.
func (s *store) List(
	ctx context.Context,
	project string,
	opts ListOptions,
) ([]database.VerificationRolloutRow, error) {
	rows, err := s.listPage(ctx, project, opts)
	if err != nil {
		return nil, fmt.Errorf("error listing VerificationRollouts in Project %q: %w", project, err)
	}
	return rows, nil
}

// listPage runs the query the options call for.
func (s *store) listPage(
	ctx context.Context,
	project string,
	opts ListOptions,
) ([]database.VerificationRolloutRow, error) {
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
		return s.queries.ListStageVerificationRolloutsOfFreightCollection(
			ctx,
			database.ListStageVerificationRolloutsOfFreightCollectionParams{
				ProjectName:         project,
				StageName:           opts.Stage,
				FreightCollectionID: opts.FreightCollection,
				BeforeCreatedAt:     beforeCreatedAt,
				BeforeID:            beforeID,
				PageSize:            limit,
			},
		)
	case opts.Stage != "":
		return s.queries.ListStageVerificationRollouts(
			ctx,
			database.ListStageVerificationRolloutsParams{
				ProjectName:     project,
				StageName:       opts.Stage,
				BeforeCreatedAt: beforeCreatedAt,
				BeforeID:        beforeID,
				PageSize:        limit,
			},
		)
	default:
		return s.queries.ListProjectVerificationRollouts(
			ctx,
			database.ListProjectVerificationRolloutsParams{
				ProjectName:     project,
				BeforeCreatedAt: beforeCreatedAt,
				BeforeID:        beforeID,
				PageSize:        limit,
			},
		)
	}
}

// ListOpen returns the key of every VerificationRollout, in any Project,
// that has not reached a terminal phase.
func (s *store) ListOpen(ctx context.Context) ([]Key, error) {
	rows, err := s.queries.ListOpenVerificationRollouts(ctx)
	if err != nil {
		return nil, fmt.Errorf("error listing open VerificationRollouts: %w", err)
	}
	keys := make([]Key, len(rows))
	for i, row := range rows {
		keys[i] = Key{Project: row.ProjectName, Name: row.Name}
	}
	return keys, nil
}

// ListTargets returns the Targets the named VerificationRollout verifies,
// with what has become of each, in Target name order: the Stage's Targets
// when it was created, however many of them still exist. A
// VerificationRollout that does not exist has none, and no error says so;
// a caller that needs to tell reads it with Get first.
func (s *store) ListTargets(
	ctx context.Context,
	project string,
	name string,
) ([]database.VerificationRolloutTargetRow, error) {
	rows, err := s.queries.ListVerificationRolloutTargets(
		ctx,
		database.ListVerificationRolloutTargetsParams{ProjectName: project, Name: name},
	)
	if err != nil {
		return nil, rolloutError(fmt.Errorf("error listing Targets: %w", err), project, name)
	}
	return rows, nil
}

// UpdateStatus replaces the status of the VerificationRollout named by the
// argument -- its phase, message and timestamps -- and, in the same
// statement, records what has become of the given Targets. It returns the
// row as stored. A caller gives only the Targets that changed; none is fine.
// A Target the VerificationRollout does not verify is ignored, and one given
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
	rollout database.VerificationRolloutRow,
	targets []TargetStatus,
) (database.VerificationRolloutRow, error) {
	// The event about the update carries the row as it was, which the
	// argument does not say: it carries the status to write, not the status
	// written over. So the row is read first, only when there is somewhere
	// to publish to. With a version precondition, an update that then
	// succeeds proves the row read is the one it replaced, since any write
	// in between would have advanced the version and failed the update.
	// Without one, a write in between is announced as this update's.
	var old *database.VerificationRolloutRow
	if s.events != nil {
		current, err := s.Get(ctx, project, rollout.Name)
		if err != nil {
			return database.VerificationRolloutRow{}, err
		}
		old = &current
	}
	updated, err := s.queries.UpdateVerificationRolloutStatus(
		ctx,
		statusArgs(project, rollout, targets),
	)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.updateMissed(ctx, project, rollout)
	}
	if err != nil {
		return database.VerificationRolloutRow{}, rolloutError(err, project, rollout.Name)
	}
	row := database.VerificationRolloutRow(updated)
	if old != nil {
		s.publishUpdated(ctx, *old, row)
	}
	return row, nil
}

// statusArgs are the arguments that write the argument's status to the
// VerificationRollout it names, and the Targets' with it, under the
// preconditions the argument carries.
func statusArgs(
	project string,
	rollout database.VerificationRolloutRow,
	targets []TargetStatus,
) database.UpdateVerificationRolloutStatusParams {
	args := database.UpdateVerificationRolloutStatusParams{
		ProjectName:      project,
		Name:             rollout.Name,
		StatusPhase:      rollout.StatusPhase,
		StatusMessage:    rollout.StatusMessage,
		StatusStartedAt:  rollout.StatusStartedAt,
		StatusFinishedAt: rollout.StatusFinishedAt,
		// The query zips these, so they are lists, not NULLs, even when
		// there are no Targets to record.
		TargetNames:            make([]string, len(targets)),
		TargetAnalysisRunNames: make([]string, len(targets)),
		TargetPhases:           make([]string, len(targets)),
		TargetMessages:         make([]string, len(targets)),
	}
	if rollout.ID != uuid.Nil {
		args.ID = &rollout.ID
	}
	if !rollout.UpdatedAt.IsZero() {
		args.UpdatedAt = &rollout.UpdatedAt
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
// VerificationRollout, and returns the row as stored. A Pending one has
// created no AnalysisRuns, so it ends at once, as Aborted. A Running one
// only records the request, which the reconciler acts on. One asked to abort
// before keeps the first request, and is not an error. database.ErrNotFound
// says there is no such VerificationRollout, and database.ErrConflict that
// it has already finished.
func (s *store) Abort(
	ctx context.Context,
	project string,
	name string,
	requestedBy string,
) (database.VerificationRolloutRow, error) {
	// The event about the abort carries the row as it was, so the row is
	// read first, only when there is somewhere to publish to. The abort has
	// no version precondition, so a write in between is announced as the
	// abort's, as for an unconditional UpdateStatus.
	var old *database.VerificationRolloutRow
	if s.events != nil {
		current, err := s.Get(ctx, project, name)
		if err != nil {
			return database.VerificationRolloutRow{}, err
		}
		old = &current
	}
	row, err := s.queries.AbortVerificationRollout(ctx, database.AbortVerificationRolloutParams{
		RequestedBy:   requestedBy,
		StatusMessage: abortedMessage(requestedBy),
		ProjectName:   project,
		Name:          name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.abortMissed(ctx, project, name)
	}
	if err != nil {
		return database.VerificationRolloutRow{}, rolloutError(err, project, name)
	}
	// Only the first request changes what the VerificationRollout is asked
	// to do. A repeated one is not announced.
	if old != nil && old.AbortRequestedAt == nil {
		s.publishUpdated(ctx, *old, row)
	}
	return row, nil
}

// abortedMessage is the message recorded on a VerificationRollout that
// ended, before it started, because the named user aborted it.
func abortedMessage(requestedBy string) string {
	if requestedBy == "" {
		return "Aborted before it started"
	}
	return fmt.Sprintf("Aborted by %s before it started", requestedBy)
}

// abortMissed explains an abort that matched no row: either the
// VerificationRollout does not exist, or it has already finished.
func (s *store) abortMissed(ctx context.Context, project, name string) error {
	current, err := s.queries.GetVerificationRollout(ctx, database.GetVerificationRolloutParams{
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
		"%w: the VerificationRollout has already finished as %s",
		database.ErrConflict, current.StatusPhase,
	)
}

// updateMissed explains an update that matched no row: either the
// VerificationRollout does not exist, or it no longer satisfies the update's
// preconditions.
func (s *store) updateMissed(
	ctx context.Context,
	project string,
	rollout database.VerificationRolloutRow,
) error {
	current, err := s.queries.GetVerificationRollout(ctx, database.GetVerificationRolloutParams{
		ProjectName: project,
		Name:        rollout.Name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return database.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err = checkPreconditions(rollout, current); err != nil {
		return err
	}
	// The row changed again between the update and this read.
	return fmt.Errorf("%w: the VerificationRollout has been modified", database.ErrConflict)
}

// checkPreconditions compares the identity and version a caller asserts, if
// any, against the row about to be written. UpdatedAt is the version: the
// schema advances it with every write to the row.
func checkPreconditions(rollout, current database.VerificationRolloutRow) error {
	if rollout.ID != uuid.Nil && rollout.ID != current.ID {
		return fmt.Errorf(
			"%w: the VerificationRollout was deleted and recreated", database.ErrConflict,
		)
	}
	if !rollout.UpdatedAt.IsZero() && !rollout.UpdatedAt.Equal(current.UpdatedAt) {
		return fmt.Errorf("%w: the VerificationRollout has been modified", database.ErrConflict)
	}
	return nil
}

// publishCreated announces the VerificationRollout's creation on Events. A
// failure to publish is logged, not returned: the write has committed, and a
// subscriber's resync picks up what its events missed.
func (s *store) publishCreated(ctx context.Context, created database.VerificationRolloutRow) {
	key := Key{Project: created.ProjectName, Name: created.Name}
	if err := Events.PublishCreated(ctx, s.events, key, created); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing VerificationRollout created event",
			"project", key.Project, "verificationRollout", key.Name,
		)
	}
}

// publishUpdated announces the VerificationRollout's change from old to
// updated on Events. A failure to publish is logged, not returned, as for
// publishCreated.
func (s *store) publishUpdated(ctx context.Context, old, updated database.VerificationRolloutRow) {
	key := Key{Project: updated.ProjectName, Name: updated.Name}
	if err := Events.PublishUpdated(ctx, s.events, key, old, updated); err != nil {
		logging.LoggerFromContext(ctx).Error(
			err, "error publishing VerificationRollout updated event",
			"project", key.Project, "verificationRollout", key.Name,
		)
	}
}

// rolloutError names the VerificationRollout an error concerns and
// translates what the database reports into the sentinel errors of
// pkg/database, so that callers can tell a duplicate, a vanished Target or a
// bad value apart from a failure.
func rolloutError(err error, project, name string) error {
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
	return fmt.Errorf("VerificationRollout %q in Project %q: %w", name, project, err)
}

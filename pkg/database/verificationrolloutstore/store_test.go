package verificationrolloutstore

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database"
)

func TestKeyString(t *testing.T) {
	t.Parallel()
	require.Equal(t, "demo/prod.01A.abc", Key{Project: "demo", Name: "prod.01A.abc"}.String())
}

func TestCursorOf(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	created := time.UnixMicro(1623053350123456)
	require.Equal(
		t,
		Cursor{CreatedAt: created, ID: id},
		CursorOf(database.VerificationRolloutRow{ID: id, CreatedAt: created}),
	)
}

func TestSupersededMessage(t *testing.T) {
	t.Parallel()
	require.Equal(
		t,
		`Superseded by VerificationRollout "prod.01B.abc" before it started`,
		supersededMessage("prod.01B.abc"),
	)
}

func TestAbortedMessage(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Aborted before it started", abortedMessage(""))
	require.Equal(t, "Aborted by admin before it started", abortedMessage("admin"))
}

func TestCheckPreconditions(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	updated := time.UnixMicro(1623053350123456)
	current := database.VerificationRolloutRow{ID: id, UpdatedAt: updated}
	testCases := []struct {
		name    string
		rollout database.VerificationRolloutRow
		assert  func(*testing.T, error)
	}{
		{
			name:    "no preconditions",
			rollout: database.VerificationRolloutRow{},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "matching preconditions",
			rollout: database.VerificationRolloutRow{ID: id, UpdatedAt: updated},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "different id",
			rollout: database.VerificationRolloutRow{ID: uuid.New()},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "deleted and recreated")
			},
		},
		{
			name:    "different version",
			rollout: database.VerificationRolloutRow{UpdatedAt: updated.Add(time.Microsecond)},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "has been modified")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, checkPreconditions(testCase.rollout, current))
		})
	}
}

func TestStatusArgs(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	updated := time.UnixMicro(1623053350123456)
	started := updated.Add(-time.Minute)
	testCases := []struct {
		name    string
		rollout database.VerificationRolloutRow
		targets []TargetStatus
		assert  func(*testing.T, database.UpdateVerificationRolloutStatusParams)
	}{
		{
			name: "the status is written to the named VerificationRollout",
			rollout: database.VerificationRolloutRow{
				Name:            "prod.01A.abc",
				StatusPhase:     "Running",
				StatusMessage:   "message",
				StatusStartedAt: &started,
			},
			assert: func(t *testing.T, args database.UpdateVerificationRolloutStatusParams) {
				require.Equal(
					t,
					database.UpdateVerificationRolloutStatusParams{
						ProjectName:            "demo",
						Name:                   "prod.01A.abc",
						StatusPhase:            "Running",
						StatusMessage:          "message",
						StatusStartedAt:        &started,
						TargetNames:            []string{},
						TargetAnalysisRunNames: []string{},
						TargetPhases:           []string{},
						TargetMessages:         []string{},
					},
					args,
				)
			},
		},
		{
			name: "an id and a version are preconditions",
			rollout: database.VerificationRolloutRow{
				ID:        id,
				Name:      "prod.01A.abc",
				UpdatedAt: updated,
			},
			assert: func(t *testing.T, args database.UpdateVerificationRolloutStatusParams) {
				require.Equal(t, &id, args.ID)
				require.Equal(t, &updated, args.UpdatedAt)
			},
		},
		{
			name:    "the Targets are given as lists of equal length, in order",
			rollout: database.VerificationRolloutRow{Name: "prod.01A.abc"},
			targets: []TargetStatus{
				{Name: "us-east", AnalysisRun: "prod.us-east.1", Phase: "Running"},
				{Name: "us-west", Phase: "Error", Message: "no such template"},
			},
			assert: func(t *testing.T, args database.UpdateVerificationRolloutStatusParams) {
				require.Equal(t, []string{"us-east", "us-west"}, args.TargetNames)
				require.Equal(t, []string{"prod.us-east.1", ""}, args.TargetAnalysisRunNames)
				require.Equal(t, []string{"Running", "Error"}, args.TargetPhases)
				require.Equal(t, []string{"", "no such template"}, args.TargetMessages)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, statusArgs("demo", testCase.rollout, testCase.targets))
		})
	}
}

func TestRolloutError(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name   string
		err    error
		assert func(*testing.T, error)
	}{
		{
			name: "duplicate name",
			err:  &pgconn.PgError{Code: "23505", ConstraintName: nameConstraint},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrAlreadyExists)
			},
		},
		{
			name: "other unique violation",
			err:  &pgconn.PgError{Code: "23505", ConstraintName: "something_else"},
			assert: func(t *testing.T, err error) {
				require.NotErrorIs(t, err, database.ErrAlreadyExists)
			},
		},
		{
			name: "a Target that could not be found",
			err:  &pgconn.PgError{Code: "23502", ColumnName: targetNameColumn},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "no longer exists in the Project")
			},
		},
		{
			name: "another missing value",
			err:  &pgconn.PgError{Code: "23502", ColumnName: "name"},
			assert: func(t *testing.T, err error) {
				require.NotErrorIs(t, err, database.ErrConflict)
			},
		},
		{
			name: "a Target deleted while the statement ran",
			err:  &pgconn.PgError{Code: "23503", Message: "violates foreign key constraint"},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "foreign key")
			},
		},
		{
			name: "check constraint",
			err:  &pgconn.PgError{Code: "23514", Message: "violates check constraint"},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrInvalid)
			},
		},
		{
			name: "data exception",
			err:  &pgconn.PgError{Code: "22P02", Message: "invalid input syntax"},
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrInvalid)
			},
		},
		{
			name: "sentinel passes through",
			err:  database.ErrNotFound,
			assert: func(t *testing.T, err error) {
				require.ErrorIs(t, err, database.ErrNotFound)
			},
		},
		{
			name: "unrelated error",
			err:  errors.New("connection reset"),
			assert: func(t *testing.T, err error) {
				require.NotErrorIs(t, err, database.ErrInvalid)
				require.ErrorContains(t, err, "connection reset")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			err := rolloutError(testCase.err, "demo", "prod.01A.abc")
			require.ErrorContains(t, err, `VerificationRollout "prod.01A.abc" in Project "demo"`)
			testCase.assert(t, err)
		})
	}
}

package verification

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// fakeAnalysisRunner is a minimal AnalysisRunner implementation for exercising
// the Verifier's runner-selection and dispatch logic without a Kubernetes
// client.
type fakeAnalysisRunner struct {
	validateErr error
	findRun     *AnalysisRun
	findErr     error
	findCalls   int
	createRun   *AnalysisRun
	createMsg   string
	createErr   error
	status      *AnalysisRunStatus
	statusErr   error
	abortErr    error
}

func (f *fakeAnalysisRunner) Validate(string) error { return f.validateErr }

func (f *fakeAnalysisRunner) GetAnalysisRunStatus(
	context.Context,
	kargoapi.AnalysisRunReference,
) (*AnalysisRunStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeAnalysisRunner) AbortAnalysisRun(
	context.Context,
	kargoapi.AnalysisRunReference,
) error {
	return f.abortErr
}

func (f *fakeAnalysisRunner) FindExistingAnalysisRun(
	context.Context,
	types.NamespacedName,
	string,
) (*AnalysisRun, error) {
	f.findCalls++
	return f.findRun, f.findErr
}

func (f *fakeAnalysisRunner) CreateAnalysisRun(
	context.Context,
	kargoapi.Stage,
	kargoapi.FreightCollection,
	string,
) (*AnalysisRun, string, error) {
	return f.createRun, f.createMsg, f.createErr
}

func (f *fakeAnalysisRunner) ClearAnalysisRunsForStage(context.Context, *kargoapi.Stage) error {
	return nil
}

func TestVerifier_createAnalysisRun(t *testing.T) {
	tests := []struct {
		name         string
		selectRunner func(kargoapi.Stage, map[kargoapi.AnalysisRunKind]AnalysisRunner) (AnalysisRunner, bool, error)
		assertions   func(*testing.T, *AnalysisRun, string, error)
	}{
		{
			name: "runner selection returns ErrInvalid: message without bubbling error",
			selectRunner: func(
				kargoapi.Stage,
				map[kargoapi.AnalysisRunKind]AnalysisRunner,
			) (AnalysisRunner, bool, error) {
				return nil, false, fmt.Errorf("integration disabled: %w", ErrInvalid)
			},
			assertions: func(t *testing.T, run *AnalysisRun, msg string, err error) {
				// ErrInvalid must not be returned as an error, to avoid
				// reconciler restarts, but should surface as a message.
				require.NoError(t, err)
				assert.Nil(t, run)
				assert.Contains(t, msg, "integration disabled")
			},
		},
		{
			name: "runner selection returns generic error: message and error",
			selectRunner: func(
				kargoapi.Stage,
				map[kargoapi.AnalysisRunKind]AnalysisRunner,
			) (AnalysisRunner, bool, error) {
				return nil, false, fmt.Errorf("boom")
			},
			assertions: func(t *testing.T, run *AnalysisRun, msg string, err error) {
				require.ErrorContains(t, err, "boom")
				assert.Nil(t, run)
				assert.Equal(t, "boom", msg)
			},
		},
		{
			name: "no runner found: error returned",
			selectRunner: func(
				kargoapi.Stage,
				map[kargoapi.AnalysisRunKind]AnalysisRunner,
			) (AnalysisRunner, bool, error) {
				return nil, false, nil
			},
			assertions: func(t *testing.T, run *AnalysisRun, msg string, err error) {
				require.ErrorContains(t, err, "analysis runner not found for stage")
				assert.Nil(t, run)
				assert.Empty(t, msg)
			},
		},
		{
			name: "runner found: delegates to runner",
			selectRunner: func(
				_ kargoapi.Stage,
				runners map[kargoapi.AnalysisRunKind]AnalysisRunner,
			) (AnalysisRunner, bool, error) {
				return runners[kargoapi.AnalysisRunKindRun], true, nil
			},
			assertions: func(t *testing.T, run *AnalysisRun, msg string, err error) {
				require.NoError(t, err)
				require.NotNil(t, run)
				assert.Equal(t, "created-run", run.Name)
				assert.Empty(t, msg)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeRunner := &fakeAnalysisRunner{
				createRun: &AnalysisRun{Name: "created-run"},
			}
			ver := Verifier{
				analysisRunners: map[kargoapi.AnalysisRunKind]AnalysisRunner{
					kargoapi.AnalysisRunKindRun: fakeRunner,
				},
				selectRunnerForCreateFn: tt.selectRunner,
			}

			run, msg, err := ver.createAnalysisRun(
				t.Context(),
				kargoapi.Stage{ObjectMeta: metav1.ObjectMeta{Name: "test-stage"}},
				kargoapi.FreightCollection{},
				"",
			)
			tt.assertions(t, run, msg, err)
		})
	}
}

func TestVerifier_findExistingAnalysisRun_invalidRunners(t *testing.T) {
	const otherKind kargoapi.AnalysisRunKind = "other"
	errDisabled := fmt.Errorf("integration disabled: %w", ErrInvalid)

	tests := []struct {
		name       string
		runners    map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner
		assertions func(
			*testing.T,
			map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner,
			*AnalysisRun,
			error,
		)
	}{
		{
			name: "invalid runner is not asked for its runs",
			runners: map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner{
				kargoapi.AnalysisRunKindRun: {
					validateErr: errDisabled,
					// An invalid runner cannot be expected to answer: a
					// runner without its API installed fails to list.
					findErr: fmt.Errorf("no kind is registered"),
				},
			},
			assertions: func(
				t *testing.T,
				runners map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner,
				run *AnalysisRun,
				err error,
			) {
				require.ErrorIs(t, err, ErrInvalid)
				require.ErrorContains(t, err, "integration disabled")
				assert.Nil(t, run)
				assert.Zero(t, runners[kargoapi.AnalysisRunKindRun].findCalls)
			},
		},
		{
			name: "run from a valid runner wins over an invalid runner",
			runners: map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner{
				kargoapi.AnalysisRunKindRun: {
					validateErr: errDisabled,
					findErr:     fmt.Errorf("no kind is registered"),
				},
				otherKind: {findRun: &AnalysisRun{Name: "found-run"}},
			},
			assertions: func(
				t *testing.T,
				runners map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner,
				run *AnalysisRun,
				err error,
			) {
				require.NoError(t, err)
				require.NotNil(t, run)
				assert.Equal(t, "found-run", run.Name)
				assert.Zero(t, runners[kargoapi.AnalysisRunKindRun].findCalls)
				assert.Equal(t, 1, runners[otherKind].findCalls)
			},
		},
		{
			name: "valid runner error is returned",
			runners: map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner{
				kargoapi.AnalysisRunKindRun: {findErr: fmt.Errorf("list error")},
			},
			assertions: func(
				t *testing.T,
				_ map[kargoapi.AnalysisRunKind]*fakeAnalysisRunner,
				run *AnalysisRun,
				err error,
			) {
				require.ErrorContains(t, err, "list error")
				assert.Nil(t, run)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runners := make(map[kargoapi.AnalysisRunKind]AnalysisRunner, len(tt.runners))
			for kind, runner := range tt.runners {
				runners[kind] = runner
			}
			ver := Verifier{analysisRunners: runners}

			run, err := ver.findExistingAnalysisRun(
				t.Context(),
				types.NamespacedName{Namespace: "fake-project", Name: "test-stage"},
				"test-collection",
			)
			tt.assertions(t, tt.runners, run, err)
		})
	}
}

func TestVerifier_startVerification_runnerWithoutRun(t *testing.T) {
	startTime := time.Now()
	endTime := func() time.Time { return startTime.Add(time.Minute) }

	tests := []struct {
		name                        string
		reuseSuccessfulAnalysisRuns bool
		runner                      *fakeAnalysisRunner
		assertions                  func(*testing.T, *kargoapi.VerificationInfo, error)
	}{
		{
			name:   "error without a message: nothing recorded, error returned",
			runner: &fakeAnalysisRunner{createErr: fmt.Errorf("create failed")},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.ErrorContains(t, err, "create failed")
				assert.Nil(t, vi)
			},
		},
		{
			name:   "no run, no message and no error: error returned",
			runner: &fakeAnalysisRunner{},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.ErrorContains(t, err, "returned no AnalysisRun")
				assert.Nil(t, vi)
			},
		},
		{
			name: "transient error with a message: nothing recorded, error returned",
			runner: &fakeAnalysisRunner{
				createMsg: "could not reach the server",
				createErr: fmt.Errorf("timed out: %w", ErrTransient),
			},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.ErrorIs(t, err, ErrTransient)
				assert.Nil(t, vi)
			},
		},
		{
			name:                        "transient error finding an existing run: nothing recorded, error returned",
			reuseSuccessfulAnalysisRuns: true,
			runner:                      &fakeAnalysisRunner{findErr: fmt.Errorf("timed out: %w", ErrTransient)},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.ErrorIs(t, err, ErrTransient)
				assert.Nil(t, vi)
			},
		},
		{
			name:                        "other error finding an existing run: recorded as an error",
			reuseSuccessfulAnalysisRuns: true,
			runner:                      &fakeAnalysisRunner{findErr: fmt.Errorf("list error")},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.NoError(t, err)
				require.NotNil(t, vi)
				assert.Equal(t, kargoapi.VerificationPhaseError, vi.Phase)
				assert.Equal(t, "list error", vi.Message)
			},
		},
		{
			name: "error with a message: recorded as an error",
			runner: &fakeAnalysisRunner{
				createMsg: "could not build",
				createErr: fmt.Errorf("create failed"),
			},
			assertions: func(t *testing.T, vi *kargoapi.VerificationInfo, err error) {
				require.ErrorContains(t, err, "create failed")
				require.NotNil(t, vi)
				assert.Equal(t, kargoapi.VerificationPhaseError, vi.Phase)
				assert.Equal(t, "could not build", vi.Message)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ver := Verifier{
				reuseSuccessfulAnalysisRuns: tt.reuseSuccessfulAnalysisRuns,
				analysisRunners: map[kargoapi.AnalysisRunKind]AnalysisRunner{
					kargoapi.AnalysisRunKindRun: tt.runner,
				},
				selectRunnerForCreateFn: selectRunnerForCreate,
			}

			vi, err := ver.startVerification(
				t.Context(),
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "fake-project",
						Name:      "test-stage",
					},
					Spec: kargoapi.StageSpec{Verification: &kargoapi.Verification{}},
					Status: kargoapi.StageStatus{
						FreightHistory: kargoapi.FreightHistory{
							&kargoapi.FreightCollection{ID: "test-collection"},
						},
					},
				},
				nil,
				startTime,
				endTime,
			)
			tt.assertions(t, vi, err)
		})
	}
}

// TestVerifier_VerifyStageFreight_transientRunnerError covers each point at
// which the Verifier calls an AnalysisRunner. Its Verifier has no client and
// no event sender, so recording an event would panic.
func TestVerifier_VerifyStageFreight_transientRunnerError(t *testing.T) {
	errTimedOut := fmt.Errorf("timed out: %w", ErrTransient)
	runningVI := kargoapi.VerificationInfo{
		ID:    "fake-id",
		Phase: kargoapi.VerificationPhaseRunning,
		AnalysisRun: &kargoapi.AnalysisRunReference{
			Namespace: "fake-project",
			Name:      "fake-run",
		},
	}

	tests := []struct {
		name                        string
		runner                      *fakeAnalysisRunner
		reuseSuccessfulAnalysisRuns bool
		annotations                 map[string]string
		history                     kargoapi.VerificationInfoStack
	}{
		{
			name:                        "finding an existing run",
			reuseSuccessfulAnalysisRuns: true,
			runner:                      &fakeAnalysisRunner{findErr: errTimedOut},
		},
		{
			name:   "creating a run",
			runner: &fakeAnalysisRunner{createErr: errTimedOut},
		},
		{
			name:    "getting the result of a run",
			runner:  &fakeAnalysisRunner{statusErr: errTimedOut},
			history: kargoapi.VerificationInfoStack{runningVI},
		},
		{
			name:   "aborting a run",
			runner: &fakeAnalysisRunner{abortErr: errTimedOut},
			annotations: map[string]string{
				kargoapi.AnnotationKeyAbort: (&kargoapi.VerificationRequest{
					ID: runningVI.ID,
				}).String(),
			},
			history: kargoapi.VerificationInfoStack{runningVI},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stage := &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{
					Namespace:   "fake-project",
					Name:        "test-stage",
					Annotations: tt.annotations,
				},
				Spec: kargoapi.StageSpec{Verification: &kargoapi.Verification{}},
				Status: kargoapi.StageStatus{
					Health: &kargoapi.Health{Status: kargoapi.HealthStateHealthy},
					FreightHistory: kargoapi.FreightHistory{{
						ID: "test-collection",
						Freight: map[string]kargoapi.FreightReference{
							"warehouse": {Name: "test-freight"},
						},
						VerificationHistory: tt.history.DeepCopy(),
					}},
				},
			}
			ver := Verifier{
				reuseSuccessfulAnalysisRuns: tt.reuseSuccessfulAnalysisRuns,
				analysisRunners: map[kargoapi.AnalysisRunKind]AnalysisRunner{
					kargoapi.AnalysisRunKindRun: tt.runner,
				},
				selectRunnerForCreateFn: selectRunnerForCreate,
			}

			startTime := time.Now()
			newStatus, err := ver.VerifyStageFreight(
				t.Context(),
				stage,
				startTime,
				func() time.Time { return startTime.Add(time.Minute) },
			)
			require.ErrorIs(t, err, ErrTransient)
			// Nothing is recorded: the verification stays as it was, to be
			// looked at again.
			require.Equal(
				t,
				tt.history,
				newStatus.FreightHistory.Current().VerificationHistory,
			)
		})
	}
}

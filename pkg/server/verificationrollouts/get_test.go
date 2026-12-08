package verificationrollouts

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestGet(t *testing.T) {
	t.Parallel()

	newStore := func() *fakeStore {
		return (&fakeStore{}).
			add(
				"prod.01A.abc", "prod", "abc", kargoapi.VerificationPhaseRunning,
				"us-west", "us-east",
			).
			withTarget("prod.01A.abc", "us-east", "prod.us-east.1", "Successful")
	}
	forbiddenStore := newStore()
	runsForbiddenStore := newStore()

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			authorize: forbidEverything,
			method:    http.MethodGet,
			url:       collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			name:      "not authorized to list AnalysisRuns",
			store:     runsForbiddenStore,
			authorize: forbidAnalysisRuns,
			method:    http.MethodGet,
			url:       collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, runsForbiddenStore.calls)
			},
		},
		{
			name:   "not found",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("/prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
			},
		},
		{
			name:   "targets is not a boolean",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc?targets=some"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:   "store fails",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:   "served without its Targets unless asked",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				rollout := &kargoapi.VerificationRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.Equal(t, testProject, rollout.Namespace)
				require.Equal(t, "prod.01A.abc", rollout.Name)
				require.Equal(t, "prod", rollout.Spec.Stage)
				require.Equal(t, "abc", rollout.Spec.FreightCollection)
				require.Equal(t, kargoapi.VerificationPhaseRunning, rollout.Status.Phase)
				require.Nil(t, rollout.Status.Targets)
			},
		},
		{
			name:   "served with its Targets when asked",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc?targets=true"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				rollout := &kargoapi.VerificationRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.Equal(
					t,
					[]kargoapi.VerificationRolloutTargetStatus{
						{
							Name:        "us-east",
							AnalysisRun: "prod.us-east.1",
							Phase:       kargoapi.VerificationPhaseSuccessful,
						},
						{Name: "us-west"},
					},
					rollout.Status.Targets,
				)
			},
		},
	})
}

package verificationrollouts

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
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
			name:   "store fails",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:   "served as it is stored",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				row := database.VerificationRolloutRow{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &row))
				require.Equal(t, testProject, row.ProjectName)
				require.Equal(t, "prod.01A.abc", row.Name)
				require.Equal(t, "prod", row.StageName)
				require.Equal(t, "abc", row.FreightCollectionID)
				require.Equal(t, string(kargoapi.VerificationPhaseRunning), row.StatusPhase)
				// The columns are named in camel case.
				require.Contains(t, w.Body.String(), `"freightCollectionID":"abc"`)
				require.Contains(t, w.Body.String(), `"statusPhase":"Running"`)
			},
		},
	})
}

func TestListTargets(t *testing.T) {
	t.Parallel()

	newStore := func() *fakeStore {
		return (&fakeStore{}).
			add(
				"prod.01A.abc", "prod", "abc", kargoapi.VerificationPhaseRunning,
				"us-west", "us-east",
			).
			withTarget("prod.01A.abc", "us-east", "prod.us-east.1", "Successful").
			add("prod.01B.abc", "prod", "abc", kargoapi.VerificationPhasePending)
	}
	forbiddenStore := newStore()
	runsForbiddenStore := newStore()
	targetsURL := func(name string) string { return collectionURL("/" + name + "/targets") }

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodGet,
			url:    targetsURL("prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			authorize: forbidEverything,
			method:    http.MethodGet,
			url:       targetsURL("prod.01A.abc"),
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
			url:       targetsURL("prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, runsForbiddenStore.calls)
			},
		},
		{
			name:   "a VerificationRollout that does not exist is not one with no Targets",
			store:  newStore(),
			method: http.MethodGet,
			url:    targetsURL("prod.01Z.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
			},
		},
		{
			name:   "store fails",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodGet,
			url:    targetsURL("prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:   "one with no Targets has an empty list",
			store:  newStore(),
			method: http.MethodGet,
			url:    targetsURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				require.JSONEq(t, `[]`, w.Body.String())
			},
		},
		{
			name:   "its Targets, by name, each as it is stored",
			store:  newStore(),
			method: http.MethodGet,
			url:    targetsURL("prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				var rows []database.VerificationRolloutTargetRow
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
				require.Len(t, rows, 2)
				require.Equal(t, "us-east", rows[0].TargetName)
				require.Equal(t, "prod.us-east.1", rows[0].AnalysisRunName)
				require.Equal(t, "Successful", rows[0].Phase)
				require.Equal(t, "us-west", rows[1].TargetName)
				require.Empty(t, rows[1].AnalysisRunName)
				require.Empty(t, rows[1].Phase)
				require.Contains(t, w.Body.String(), `"analysisRunName":"prod.us-east.1"`)
			},
		},
	})
}

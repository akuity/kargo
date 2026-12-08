package verificationrollouts

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/user"
)

func TestAbort(t *testing.T) {
	t.Parallel()

	// One of each: not started, in progress, and finished.
	newStore := func() *fakeStore {
		return (&fakeStore{}).
			add("prod.01A.abc", "prod", "abc", kargoapi.VerificationPhaseSuccessful, "us-east").
			add("prod.01B.abc", "prod", "abc", kargoapi.VerificationPhaseRunning, "us-east").
			add("prod.01C.abc", "prod", "abc", kargoapi.VerificationPhasePending, "us-east")
	}
	forbiddenStore := newStore()
	authorizedStore := newStore()
	repeatedStore := newStore()
	var calls []can.Access

	abortURL := func(name string) string { return collectionURL("/" + name + "/abort") }
	decode := func(t *testing.T, w *httptest.ResponseRecorder) *kargoapi.VerificationRollout {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		rollout := &kargoapi.VerificationRollout{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
		return rollout
	}

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodPost,
			url:    abortURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			authorize: forbidEverything,
			method:    http.MethodPost,
			url:       abortURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			name:   "not found",
			store:  newStore(),
			method: http.MethodPost,
			url:    abortURL("prod.01Z.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
			},
		},
		{
			name:   "one that has finished cannot be aborted",
			store:  newStore(),
			method: http.MethodPost,
			url:    abortURL("prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
				require.Contains(t, w.Body.String(), "has already finished as Successful")
			},
		},
		{
			name:   "store fails",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodPost,
			url:    abortURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:      "a Running one is asked to stop, in the caller's name",
			store:     authorizedStore,
			authorize: recordAuthorizations(&calls),
			identity:  user.Admin{},
			method:    http.MethodPost,
			url:       abortURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				rollout := decode(t, w)
				// Aborting one takes update on that one, and nothing of
				// AnalysisRuns: the response says nothing of them.
				require.Equal(
					t,
					[]can.Access{can.Update().VerificationRollout(testProject, "prod.01B.abc")},
					calls,
				)
				require.Equal(t, "prod.01B.abc", rollout.Name)
				require.Equal(t, kargoapi.VerificationPhaseRunning, rollout.Status.Phase)
				require.Nil(t, rollout.Status.FinishedAt)
				require.NotNil(t, rollout.Status.AbortRequest)
				require.Equal(t, kargoapi.EventActorAdmin, rollout.Status.AbortRequest.RequestedBy)
				require.Nil(t, rollout.Status.Targets)
			},
		},
		{
			name:     "a Pending one ends at once",
			store:    newStore(),
			identity: user.Admin{},
			method:   http.MethodPost,
			url:      abortURL("prod.01C.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				rollout := decode(t, w)
				require.Equal(t, kargoapi.VerificationPhaseAborted, rollout.Status.Phase)
				require.NotNil(t, rollout.Status.FinishedAt)
				require.NotNil(t, rollout.Status.AbortRequest)
			},
		},
		{
			name:   "asking again is not an error",
			store:  repeatedStore,
			method: http.MethodPost,
			url:    abortURL("prod.01B.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				first := decode(t, w)
				again := httptest.NewRecorder()
				newRouter(
					repeatedStore, nil, recordAuthorizations(&[]can.Access{}), nil,
				).ServeHTTP(
					again,
					httptest.NewRequest(http.MethodPost, abortURL("prod.01B.abc"), nil),
				)
				second := decode(t, again)
				require.Equal(t, first.Status.AbortRequest, second.Status.AbortRequest)
			},
		},
	})
}

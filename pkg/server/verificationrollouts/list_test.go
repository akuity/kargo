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

func TestList(t *testing.T) {
	t.Parallel()

	// Four VerificationRollouts, oldest first.
	newStore := func() *fakeStore {
		return (&fakeStore{}).
			add("prod.01A.abc", "prod", "abc", kargoapi.VerificationPhaseFailed, "us-east").
			add("staging.01A.abc", "staging", "abc", kargoapi.VerificationPhaseSuccessful, "us-east").
			add("prod.01B.def", "prod", "def", kargoapi.VerificationPhaseSuccessful, "us-east").
			add("prod.01C.abc", "prod", "abc", kargoapi.VerificationPhaseRunning, "us-east")
	}
	forbiddenStore := newStore()
	refusedStore := newStore()

	// decode returns the names listed, in the order listed.
	decode := func(t *testing.T, w *httptest.ResponseRecorder) []string {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code)
		var rows []database.VerificationRolloutRow
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
		names := make([]string, len(rows))
		for i, row := range rows {
			names[i] = row.Name
		}
		return names
	}

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodGet,
			url:    collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			authorize: forbidEverything,
			method:    http.MethodGet,
			url:       collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			name:   "freightCollection without stage",
			store:  refusedStore,
			method: http.MethodGet,
			url:    collectionURL("?freightCollection=abc&continue=prod.01C.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "freightCollection requires stage")
				// The request is refused before its token is read.
				require.Zero(t, refusedStore.calls)
			},
		},
		{
			name:   "limit is not a number",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?limit=few"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:   "limit is not positive",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?limit=0"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:   "unknown continue token",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?continue=prod.01Z.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "unknown continue token")
			},
		},
		{
			name:   "store fails",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodGet,
			url:    collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:   "store fails reading the continue token",
			store:  &fakeStore{err: errors.New("connection reset")},
			method: http.MethodGet,
			url:    collectionURL("?continue=prod.01C.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:   "the Project's, newest first, in one short page",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(
					t,
					[]string{"prod.01C.abc", "prod.01B.def", "staging.01A.abc", "prod.01A.abc"},
					decode(t, w),
				)
			},
		},
		{
			name:   "an empty list is a list",
			store:  &fakeStore{},
			method: http.MethodGet,
			url:    collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.JSONEq(t, `[]`, w.Body.String())
			},
		},
		{
			name:   "a page is no longer than the limit",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?limit=2"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, []string{"prod.01C.abc", "prod.01B.def"}, decode(t, w))
			},
		},
		{
			name:   "a page continues from the last name of the one before",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?limit=3&continue=prod.01B.def"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, []string{"staging.01A.abc", "prod.01A.abc"}, decode(t, w))
			},
		},
		{
			name:   "a Stage's",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?stage=prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(
					t,
					[]string{"prod.01C.abc", "prod.01B.def", "prod.01A.abc"},
					decode(t, w),
				)
			},
		},
		{
			name:   "a Stage's latest verification of a FreightCollection",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?stage=prod&freightCollection=abc&limit=1"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, []string{"prod.01C.abc"}, decode(t, w))
			},
		},
		{
			name:   "a limit above the maximum is the maximum",
			store:  newStore(),
			method: http.MethodGet,
			url:    collectionURL("?limit=100000"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Len(t, decode(t, w), 4)
			},
		},
	})
}

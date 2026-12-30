package targets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/auth/can"
)

func TestUpdate(t *testing.T) {
	t.Parallel()
	newStore := func() *fakeStore {
		store := &fakeStore{}
		store.add(testProject, "us-east-1", map[string]string{"region": "us"})
		return store
	}
	relabeled := func() *kargoapi.Target {
		return &kargoapi.Target{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "us-east-1",
				Labels: map[string]string{"region": "eu"},
			},
			Spec: kargoapi.TargetSpec{TargetSet: testTargetSet},
		}
	}
	var authorizations []can.Access
	forbiddenStore := newStore()
	invalidStore := newStore()

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body:   updateBody(t, relabeled()),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			authorize: forbidEverything,
			method:    http.MethodPut,
			url:       projectURL("/us-east-1"),
			body:      updateBody(t, relabeled()),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			name:   "target is missing",
			store:  invalidStore,
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body:   strings.NewReader(`{}`),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "target is required")
				require.Zero(t, invalidStore.calls)
			},
		},
		{
			name:   "name does not match the URL",
			store:  invalidStore,
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body:   updateBody(t, &kargoapi.Target{ObjectMeta: metav1.ObjectMeta{Name: "us-west-2"}}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "name in body")
				require.Zero(t, invalidStore.calls)
			},
		},
		{
			name:   "invalid Target",
			store:  invalidStore,
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body: updateBody(t, &kargoapi.Target{
				ObjectMeta: metav1.ObjectMeta{
					Name:   "us-east-1",
					Labels: map[string]string{"bad label": "x"},
				},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code)
				require.Contains(t, w.Body.String(), "metadata.labels")
			},
		},
		{
			name:   "Target does not exist",
			store:  &fakeStore{},
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body:   updateBody(t, relabeled()),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
			},
		},
		{
			name:   "stale resource version",
			store:  newStore(),
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body: updateBody(t, &kargoapi.Target{
				ObjectMeta: metav1.ObjectMeta{Name: "us-east-1", ResourceVersion: "stale"},
				Spec:       kargoapi.TargetSpec{TargetSet: testTargetSet},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
			},
		},
		{
			name:   "a TargetSet is required",
			store:  invalidStore,
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body:   updateBody(t, &kargoapi.Target{ObjectMeta: metav1.ObjectMeta{Name: "us-east-1"}}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code)
				require.Contains(t, w.Body.String(), "spec.targetSet")
				require.Zero(t, invalidStore.calls)
			},
		},
		{
			name:   "another TargetSet cannot take the Target over",
			store:  newStore(),
			method: http.MethodPut,
			url:    projectURL("/us-east-1"),
			body: updateBody(t, &kargoapi.Target{
				ObjectMeta: metav1.ObjectMeta{Name: "us-east-1"},
				Spec:       kargoapi.TargetSpec{TargetSet: "other"},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
			},
		},
		{
			name:      "updates the Target, taking its name from the URL",
			store:     newStore(),
			authorize: recordAuthorizations(&authorizations),
			method:    http.MethodPut,
			url:       projectURL("/us-east-1"),
			body: updateBody(t, &kargoapi.Target{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"region": "eu"}},
				Spec:       kargoapi.TargetSpec{TargetSet: testTargetSet},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				target := &kargoapi.Target{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), target))
				require.Equal(t, "us-east-1", target.Name)
				require.Equal(t, map[string]string{"region": "eu"}, target.Labels)
				require.Equal(t, testTargetSet, target.Spec.TargetSet)
				require.Equal(t, []can.Access{can.Update().Target(testProject, "us-east-1")}, authorizations)
			},
		},
	})
}

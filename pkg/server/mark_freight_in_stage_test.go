package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_markFreightsCurrentlyInStage(t *testing.T) {
	const stageName = "fake-stage"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	url := "/v1beta1/projects/" + testProject.Name +
		"/internal/stage-freight/" + stageName + "/current"
	body := func(names ...string) io.Reader {
		return mustJSONBody(markFreightsCurrentlyInStageRequest{FreightNames: names})
	}

	marks := func(context.Context, string, string, []string) error {
		return nil
	}
	invalidBodyStorage := &testutil.MockFreightStorage{MarkFreightsCurrentlyInStageFun: marks}
	forbiddenStorage := &testutil.MockFreightStorage{MarkFreightsCurrentlyInStageFun: marks}
	singleStorage := &testutil.MockFreightStorage{MarkFreightsCurrentlyInStageFun: marks}
	multiStorage := &testutil.MockFreightStorage{MarkFreightsCurrentlyInStageFun: marks}
	emptyStorage := &testutil.MockFreightStorage{MarkFreightsCurrentlyInStageFun: marks}
	notFoundStorage := &testutil.MockFreightStorage{
		MarkFreightsCurrentlyInStageFun: func(context.Context, string, string, []string) error {
			return apierrors.NewNotFound(
				kargoapi.GroupVersion.WithResource("freights").GroupResource(),
				"fake-freight",
			)
		},
	}
	failingStorage := &testutil.MockFreightStorage{
		MarkFreightsCurrentlyInStageFun: func(context.Context, string, string, []string) error {
			return errors.New("something went wrong")
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost, url,
		[]restTestCase{
			{
				name:          "Project not found",
				body:          body("fake-freight"),
				clientBuilder: fake.NewClientBuilder(),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "invalid body",
				body:           strings.NewReader("not json"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: invalidBodyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, invalidBodyStorage.Calls())
				},
			},
			{
				name:           "not authorized to update Freight",
				body:           body("fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: forbiddenStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = denyAllAuthorization
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Empty(t, forbiddenStorage.Calls())
				},
			},
			{
				name:           "marks Freight current",
				body:           body("fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: singleStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, stageName, []string{"fake-freight"}}},
						singleStorage.CallsTo("MarkFreightsCurrentlyInStage"),
					)
				},
			},
			{
				name:           "marks multiple Freight current in the order given",
				body:           body("second-freight", "first-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: multiStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{
							testProject.Name,
							stageName,
							[]string{"second-freight", "first-freight"},
						}},
						multiStorage.CallsTo("MarkFreightsCurrentlyInStage"),
					)
				},
			},
			{
				name:           "empty list is passed on to unmark all Freight",
				body:           body(),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: emptyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					calls := emptyStorage.CallsTo("MarkFreightsCurrentlyInStage")
					require.Len(t, calls, 1)
					require.Equal(t, testProject.Name, calls[0][0])
					require.Equal(t, stageName, calls[0][1])
					require.Empty(t, calls[0][2])
				},
			},
			{
				name:           "storage NotFound error",
				body:           body("fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: notFoundStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "storage fails",
				body:           body("fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: failingStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
		},
	)
}

func Test_server_clearStageFreights(t *testing.T) {
	const stageName = "fake-stage"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	url := "/v1beta1/projects/" + testProject.Name + "/internal/stage-freight/" + stageName

	clearStorageNoProject := &testutil.MockFreightStorage{
		ClearStageFreightsFun: func(context.Context, string, string) error {
			return nil
		},
	}
	clearStorage := &testutil.MockFreightStorage{
		ClearStageFreightsFun: func(context.Context, string, string) error {
			return nil
		},
	}
	failingStorage := &testutil.MockFreightStorage{
		ClearStageFreightsFun: func(context.Context, string, string) error {
			return errors.New("something went wrong")
		},
	}
	forbiddenStorage := &testutil.MockFreightStorage{
		ClearStageFreightsFun: func(context.Context, string, string) error {
			return nil
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodDelete, url,
		[]restTestCase{
			{
				name:           "Project not found is not an error",
				clientBuilder:  fake.NewClientBuilder(),
				freightStorage: clearStorageNoProject,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
				},
			},
			{
				name:           "not authorized to update Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: forbiddenStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = denyAllAuthorization
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Empty(t, forbiddenStorage.Calls())
				},
			},
			{
				name:           "clears the Stage from Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: clearStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, stageName}},
						clearStorage.CallsTo("ClearStageFreights"),
					)
				},
			},
			{
				name:           "storage fails",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: failingStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
		},
	)
}

func Test_server_markFreightsVerifiedInStage(t *testing.T) {
	const stageName = "fake-stage"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	verifiedAt := metav1.NewTime(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	url := "/v1beta1/projects/" + testProject.Name +
		"/internal/stage-freight/" + stageName + "/verified"
	body := func(at *metav1.Time, names ...string) io.Reader {
		return mustJSONBody(markFreightsVerifiedInStageRequest{
			FreightNames: names,
			VerifiedAt:   at,
		})
	}
	testStart := time.Now()

	marks := func(context.Context, string, string, []string, time.Time) error {
		return nil
	}
	invalidBodyStorage := &testutil.MockFreightStorage{MarkFreightsVerifiedInStageFun: marks}
	forbiddenStorage := &testutil.MockFreightStorage{MarkFreightsVerifiedInStageFun: marks}
	verifiedStorage := &testutil.MockFreightStorage{MarkFreightsVerifiedInStageFun: marks}
	multiStorage := &testutil.MockFreightStorage{MarkFreightsVerifiedInStageFun: marks}
	defaultedStorage := &testutil.MockFreightStorage{MarkFreightsVerifiedInStageFun: marks}
	failingStorage := &testutil.MockFreightStorage{
		MarkFreightsVerifiedInStageFun: func(
			context.Context,
			string,
			string,
			[]string,
			time.Time,
		) error {
			return errors.New("something went wrong")
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost, url,
		[]restTestCase{
			{
				name:          "Project not found",
				body:          body(nil, "fake-freight"),
				clientBuilder: fake.NewClientBuilder(),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "invalid body",
				body:           strings.NewReader("not json"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: invalidBodyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, invalidBodyStorage.Calls())
				},
			},
			{
				name:           "not authorized to update Freight",
				body:           body(&verifiedAt, "fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: forbiddenStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = denyAllAuthorization
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Empty(t, forbiddenStorage.Calls())
				},
			},
			{
				name:           "marks Freight verified at the given time",
				body:           body(&verifiedAt, "fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: verifiedStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					calls := verifiedStorage.CallsTo("MarkFreightsVerifiedInStage")
					require.Len(t, calls, 1)
					require.Equal(t, testProject.Name, calls[0][0])
					require.Equal(t, stageName, calls[0][1])
					require.Equal(t, []string{"fake-freight"}, calls[0][2])
					got, ok := calls[0][3].(time.Time)
					require.True(t, ok)
					require.True(t, verifiedAt.Time.Equal(got))
				},
			},
			{
				name:           "marks multiple Freight verified",
				body:           body(&verifiedAt, "fake-freight", "second-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: multiStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					calls := multiStorage.CallsTo("MarkFreightsVerifiedInStage")
					require.Len(t, calls, 1)
					require.Equal(t, []string{"fake-freight", "second-freight"}, calls[0][2])
				},
			},
			{
				name:           "defaults verifiedAt to the time the request is handled",
				body:           body(nil, "fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: defaultedStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					calls := defaultedStorage.CallsTo("MarkFreightsVerifiedInStage")
					require.Len(t, calls, 1)
					got, ok := calls[0][3].(time.Time)
					require.True(t, ok)
					require.False(t, got.Before(testStart))
					require.False(t, got.After(time.Now()))
				},
			},
			{
				name:           "storage fails",
				body:           body(&verifiedAt, "fake-freight"),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: failingStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
		},
	)
}

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_deleteFreight(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject.Name,
			Name:      "fake-freight",
		},
		Alias: "fake-alias",
	}
	testBaseURL := "/v1beta1/projects/" + testProject.Name + "/freight/"

	freightGR := kargoapi.GroupVersion.WithResource("freights").GroupResource()
	deleteSucceeds := func(context.Context, string, string) error { return nil }

	notFoundStorage := &testutil.MockFreightStorage{
		DeleteFreightFun: func(_ context.Context, _, nameOrAlias string) error {
			return apierrors.NewNotFound(freightGR, nameOrAlias)
		},
		GetFreightByNameOrAliasFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
			return nil, nil
		},
	}
	byNameStorage := &testutil.MockFreightStorage{
		DeleteFreightFun: deleteSucceeds,
		GetFreightByNameOrAliasFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
			return testFreight, nil
		},
	}
	byAliasStorage := &testutil.MockFreightStorage{
		DeleteFreightFun: deleteSucceeds,
		GetFreightByNameOrAliasFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
			return testFreight, nil
		},
	}
	forbiddenStorage := &testutil.MockFreightStorage{}
	forbiddenDeleteStorage := &testutil.MockFreightStorage{
		DeleteFreightFun: deleteSucceeds,
		GetFreightByNameOrAliasFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
			return testFreight, nil
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodDelete, testBaseURL+testFreight.Name,
		[]restTestCase{
			{
				name: "Project does not exist",
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "not authorized to get Freight",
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
				name:           "Freight does not exist",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: notFoundStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name}},
						notFoundStorage.CallsTo("GetFreightByNameOrAlias"),
					)
				},
			},
			{
				name:           "not authorized to delete Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: forbiddenDeleteStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = func(
						ctx context.Context,
						verb string,
						gvr schema.GroupVersionResource,
						subresource string,
						key client.ObjectKey,
					) error {
						if verb == "delete" {
							return denyAllAuthorization(ctx, verb, gvr, subresource, key)
						}
						return nil
					}
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Len(t, forbiddenDeleteStorage.CallsTo("GetFreightByNameOrAlias"), 1)
					require.Empty(t, forbiddenDeleteStorage.CallsTo("DeleteFreight"))
				},
			},
			{
				name:          "error deleting Freight",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &testutil.MockFreightStorage{
					DeleteFreightFun: func(context.Context, string, string) error {
						return errors.New("something went wrong")
					},
					GetFreightByNameOrAliasFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
						return testFreight, nil
					},
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "deletes Freight by name",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byNameStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNoContent, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name}},
						byNameStorage.CallsTo("DeleteFreight"),
					)
				},
			},
			{
				name:           "deletes Freight by alias",
				url:            testBaseURL + testFreight.Alias,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byAliasStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNoContent, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name}},
						byAliasStorage.CallsTo("DeleteFreight"),
					)
				},
			},
		},
	)
}

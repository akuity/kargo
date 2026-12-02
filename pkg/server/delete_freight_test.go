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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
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

	notFoundStorage := &mockFreightStorage{
		DeleteFreightFun: func(_ context.Context, _, nameOrAlias string) error {
			return apierrors.NewNotFound(freightGR, nameOrAlias)
		},
	}
	byNameStorage := &mockFreightStorage{DeleteFreightFun: deleteSucceeds}
	byAliasStorage := &mockFreightStorage{DeleteFreightFun: deleteSucceeds}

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
				name:           "Freight does not exist",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: notFoundStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name}},
						notFoundStorage.CallsTo("DeleteFreight"),
					)
				},
			},
			{
				name:          "error deleting Freight",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &mockFreightStorage{
					DeleteFreightFun: func(context.Context, string, string) error {
						return errors.New("something went wrong")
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
						[][]any{{testProject.Name, testFreight.Alias}},
						byAliasStorage.CallsTo("DeleteFreight"),
					)
				},
			},
		},
	)
}

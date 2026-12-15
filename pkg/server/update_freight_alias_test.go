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
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_patchFreightAliasHandler(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	const (
		testOldAlias = "old-alias"
		testNewAlias = "new-alias"
	)
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testProject.Name,
		},
		Alias: testOldAlias,
	}
	testBaseURL := "/v1beta1/projects/" + testProject.Name + "/freight/"

	freightGR := kargoapi.GroupVersion.WithResource("freights").GroupResource()
	patchSucceeds := func(context.Context, string, string, string) error { return nil }

	notFoundStorage := &testutil.MockFreightStorage{
		PatchFreightAliasFun: func(_ context.Context, _, nameOrAlias, _ string) error {
			return apierrors.NewNotFound(freightGR, nameOrAlias)
		},
	}
	byNameStorage := &testutil.MockFreightStorage{PatchFreightAliasFun: patchSucceeds}
	byAliasStorage := &testutil.MockFreightStorage{PatchFreightAliasFun: patchSucceeds}
	missingAliasStorage := &testutil.MockFreightStorage{}
	forbiddenStorage := &testutil.MockFreightStorage{PatchFreightAliasFun: patchSucceeds}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPatch, testBaseURL+testFreight.Name+"/alias?newAlias="+testNewAlias,
		[]restTestCase{
			{
				name: "Project does not exist",
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "newAlias query parameter is required",
				url:            testBaseURL + testFreight.Name + "/alias",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: missingAliasStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, missingAliasStorage.Calls())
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
				name:           "Freight not found",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: notFoundStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name, testNewAlias}},
						notFoundStorage.CallsTo("PatchFreightAlias"),
					)
				},
			},
			{
				name:          "new alias already in use by another piece of Freight",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &testutil.MockFreightStorage{
					PatchFreightAliasFun: func(_ context.Context, _, nameOrAlias, _ string) error {
						return apierrors.NewConflict(
							freightGR,
							nameOrAlias,
							errors.New("alias already used by another piece of Freight"),
						)
					},
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusConflict, w.Code)
				},
			},
			{
				name:          "error patching alias",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &testutil.MockFreightStorage{
					PatchFreightAliasFun: func(context.Context, string, string, string) error {
						return errors.New("something went wrong")
					},
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "updates alias by name",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byNameStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name, testNewAlias}},
						byNameStorage.CallsTo("PatchFreightAlias"),
					)
				},
			},
			{
				name:           "updates alias by old alias",
				url:            testBaseURL + testOldAlias + "/alias?newAlias=" + testNewAlias,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byAliasStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testOldAlias, testNewAlias}},
						byAliasStorage.CallsTo("PatchFreightAlias"),
					)
				},
			},
		},
	)
}

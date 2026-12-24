package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_getFreight(t *testing.T) {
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

	// returnTestFreight serves the Freight fixture from any lookup.
	returnTestFreight := func(context.Context, string, string) (*kargoapi.Freight, error) {
		return testFreight, nil
	}
	returnNoFreight := func(context.Context, string, string) (*kargoapi.Freight, error) {
		return nil, nil
	}

	notFoundStorage := &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnNoFreight}
	byNameOrAliasStorage := &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight}
	nameOnlyStorage := &testutil.MockFreightStorage{GetFreightFun: returnTestFreight}
	aliasOnlyStorage := &testutil.MockFreightStorage{GetFreightByAliasFun: returnTestFreight}
	bothFlagsStorage := &testutil.MockFreightStorage{}
	forbiddenStorage := &testutil.MockFreightStorage{}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodGet, testBaseURL+testFreight.Name,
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
				name:          "error getting Freight",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &testutil.MockFreightStorage{
					GetFreightByNameOrAliasFun: func(
						context.Context,
						string,
						string,
					) (*kargoapi.Freight, error) {
						return nil, errors.New("something went wrong")
					},
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "gets Freight by name or alias",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byNameOrAliasStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[][]any{{testProject.Name, testFreight.Name}},
						byNameOrAliasStorage.CallsTo("GetFreightByNameOrAlias"),
					)

					// Examine the Freight in the response
					freight := &kargoapi.Freight{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), freight))
					require.Equal(t, testProject.Name, freight.Namespace)
					require.Equal(t, testFreight.Name, freight.Name)
					require.Equal(t, testFreight.Alias, freight.Alias)
				},
			},
			{
				name:           "nameOnly gets Freight by name",
				url:            testBaseURL + testFreight.Name + "?nameOnly=true",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: nameOnlyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[]testutil.MockFreightStorageCall{{
							Method: "GetFreight",
							Args:   []any{testProject.Name, testFreight.Name},
						}},
						nameOnlyStorage.Calls(),
					)

					freight := &kargoapi.Freight{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), freight))
					require.Equal(t, testFreight.Name, freight.Name)
				},
			},
			{
				name:           "aliasOnly gets Freight by alias",
				url:            testBaseURL + testFreight.Alias + "?aliasOnly=true",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: aliasOnlyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(
						t,
						[]testutil.MockFreightStorageCall{{
							Method: "GetFreightByAlias",
							Args:   []any{testProject.Name, testFreight.Alias},
						}},
						aliasOnlyStorage.Calls(),
					)

					freight := &kargoapi.Freight{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), freight))
					require.Equal(t, testFreight.Alias, freight.Alias)
				},
			},
			{
				name:           "nameOnly and aliasOnly are mutually exclusive",
				url:            testBaseURL + testFreight.Name + "?nameOnly=true&aliasOnly=true",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: bothFlagsStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, bothFlagsStorage.Calls())
				},
			},
		},
	)
}

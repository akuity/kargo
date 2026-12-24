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

func Test_server_getFreightLinks(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject.Name,
			Name:      "fake-freight",
		},
	}

	// returnTestFreight serves the Freight fixture from any lookup.
	returnTestFreight := func(context.Context, string, string) (*kargoapi.Freight, error) {
		return testFreight, nil
	}
	returnNoFreight := func(context.Context, string, string) (*kargoapi.Freight, error) {
		return nil, nil
	}

	notFoundStorage := &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnNoFreight}
	forbiddenStorage := &testutil.MockFreightStorage{}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodGet,
		"/v1beta1/projects/"+testProject.Name+"/freight/"+testFreight.Name+"/links",
		[]restTestCase{
			{
				name: "project does not exist",
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "not authorized to get freight",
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
				name:           "freight does not exist",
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
				name:          "error getting freight",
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
				name:           "no configs exist returns empty links",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Empty(t, resp.Links)
					require.Empty(t, resp.Errors)
				},
			},
			{
				name:           "cluster config freight links are returned",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					&kargoapi.ClusterConfig{
						ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
						Spec: kargoapi.ClusterConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Cluster Link",
								URL:   "https://example.com/${{ freight.metadata.name }}",
							}},
						},
					},
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Len(t, resp.Links, 1)
					require.Equal(t, "Cluster Link", resp.Links[0].Title)
					require.Equal(t, "https://example.com/fake-freight", resp.Links[0].URL)
				},
			},
			{
				name:           "project config freight links are returned",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					&kargoapi.ProjectConfig{
						ObjectMeta: metav1.ObjectMeta{
							Name:      testProject.Name,
							Namespace: testProject.Name,
						},
						Spec: kargoapi.ProjectConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Project Link",
								URL:   "https://example.com/${{ freight.metadata.name }}",
							}},
						},
					},
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Len(t, resp.Links, 1)
					require.Equal(t, "Project Link", resp.Links[0].Title)
				},
			},
			{
				name:           "cluster and project links are merged",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					&kargoapi.ClusterConfig{
						ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
						Spec: kargoapi.ClusterConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Cluster Link",
								URL:   "https://cluster.example.com/${{ freight.metadata.name }}",
							}},
						},
					},
					&kargoapi.ProjectConfig{
						ObjectMeta: metav1.ObjectMeta{
							Name:      testProject.Name,
							Namespace: testProject.Name,
						},
						Spec: kargoapi.ProjectConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Project Link",
								URL:   "https://project.example.com/${{ freight.metadata.name }}",
							}},
						},
					},
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Len(t, resp.Links, 2)
					require.Equal(t, "Cluster Link", resp.Links[0].Title)
					require.Equal(t, "Project Link", resp.Links[1].Title)
				},
			},
			{
				name:           "links with false conditions are omitted",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					&kargoapi.ClusterConfig{
						ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
						Spec: kargoapi.ClusterConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Conditional Link",
								URL:   "https://example.com",
								If:    `${{ false }}`,
							}},
						},
					},
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Empty(t, resp.Links)
					require.Empty(t, resp.Errors)
				},
			},
			{
				name:           "expression evaluation errors are reported",
				freightStorage: &testutil.MockFreightStorage{GetFreightByNameOrAliasFun: returnTestFreight},
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					&kargoapi.ClusterConfig{
						ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
						Spec: kargoapi.ClusterConfigSpec{
							FreightLinks: []kargoapi.DeepLink{{
								Title: "Bad Template",
								URL:   "https://example.com/${{ freight.metadata.name",
							}},
						},
					},
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getFreightLinksResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Empty(t, resp.Links)
					require.Len(t, resp.Errors, 1)
				},
			},
		},
	)
}

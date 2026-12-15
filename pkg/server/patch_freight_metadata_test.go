package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_patchFreightMetadata(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject.Name, Name: "fake-freight"},
	}
	url := "/v1beta1/projects/" + testProject.Name +
		"/internal/freight/" + testFreight.Name + "/metadata"

	missingBodyStorage := &testutil.MockFreightStorage{}
	emptyMetadataStorage := &testutil.MockFreightStorage{}
	emptyKeyStorage := &testutil.MockFreightStorage{}
	forbiddenStorage := &testutil.MockFreightStorage{}
	notFoundStorage := &testutil.MockFreightStorage{
		PatchFreightMetadataFun: func(
			_ context.Context,
			_, freightName string,
			_ map[string]apiextensionsv1.JSON,
		) error {
			return apierrors.NewNotFound(
				kargoapi.GroupVersion.WithResource("freights").GroupResource(),
				freightName,
			)
		},
	}
	upsertStorage := &testutil.MockFreightStorage{
		PatchFreightMetadataFun: func(
			context.Context,
			string,
			string,
			map[string]apiextensionsv1.JSON,
		) error {
			return nil
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPatch, url,
		[]restTestCase{
			{
				name:           "missing body",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: missingBodyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, missingBodyStorage.Calls())
				},
			},
			{
				name:           "empty metadata",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: emptyMetadataStorage,
				body:           bytes.NewBufferString(`{"metadata":{}}`),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "metadata is required")
					require.Empty(t, emptyMetadataStorage.Calls())
				},
			},
			{
				name:           "empty key",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: emptyKeyStorage,
				body:           bytes.NewBufferString(`{"metadata":{"":"value"}}`),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "must not be empty")
					require.Empty(t, emptyKeyStorage.Calls())
				},
			},
			{
				name:           "not authorized to update Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: forbiddenStorage,
				body:           bytes.NewBufferString(`{"metadata":{"key":"value"}}`),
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
				body:           bytes.NewBufferString(`{"metadata":{"key":"value"}}`),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
					require.Len(t, notFoundStorage.CallsTo("PatchFreightMetadata"), 1)
				},
			},
			{
				name:          "error patching metadata",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &testutil.MockFreightStorage{
					PatchFreightMetadataFun: func(
						context.Context,
						string,
						string,
						map[string]apiextensionsv1.JSON,
					) error {
						return errors.New("something went wrong")
					},
				},
				body: bytes.NewBufferString(`{"metadata":{"key":"value"}}`),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "upserts metadata",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: upsertStorage,
				body: bytes.NewBufferString(
					`{"metadata":{"overwritten":"new","added":{"nested":[1,2]}}}`,
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)

					calls := upsertStorage.CallsTo("PatchFreightMetadata")
					require.Len(t, calls, 1)
					require.Equal(t, testProject.Name, calls[0][0])
					require.Equal(t, testFreight.Name, calls[0][1])
					metadata, ok := calls[0][2].(map[string]apiextensionsv1.JSON)
					require.True(t, ok)
					require.Len(t, metadata, 2)
					require.JSONEq(t, `"new"`, string(metadata["overwritten"].Raw))
					require.JSONEq(t, `{"nested":[1,2]}`, string(metadata["added"].Raw))
				},
			},
		},
	)
}

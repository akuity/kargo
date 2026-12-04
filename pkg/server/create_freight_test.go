package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/config"
)

func Test_server_createFreight(t *testing.T) {
	const project = "fake-project"
	const freightName = "fake-freight"
	const metadataKey = "meta-field"

	testProject := &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: project}}
	newFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Name: freightName},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "test-warehouse",
		},
	}
	// The Freight storage reports as already existing, carrying its original
	// metadata.
	existingFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: freightName},
		Origin:     newFreight.Origin,
		Status: kargoapi.FreightStatus{
			Metadata: map[string]apiextensionsv1.JSON{
				metadataKey: {Raw: []byte(`"original"`)},
			},
		},
	}

	// freightWithMetadata returns newFreight carrying the given metadata value,
	// which is how metadata is passed on create.
	freightWithMetadata := func(value string) *kargoapi.Freight {
		freight := newFreight.DeepCopy()
		freight.Status.Metadata = map[string]apiextensionsv1.JSON{
			metadataKey: {Raw: []byte(value)},
		}
		return freight
	}

	url := "/v1beta1/projects/" + project + "/freight"

	// The Freight storage reports as newly created.
	createdFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: freightName},
		Origin:     newFreight.Origin,
	}
	createSucceeds := func(
		context.Context,
		*kargoapi.Freight,
	) (*kargoapi.Freight, bool, error) {
		return createdFreight.DeepCopy(), true, nil
	}

	missingFreightStorage := &mockFreightStorage{}
	missingNameStorage := &mockFreightStorage{}
	forbiddenStorage := &mockFreightStorage{CreateFreightFun: createSucceeds}
	createStorage := &mockFreightStorage{CreateFreightFun: createSucceeds}
	createWithMetadataStorage := &mockFreightStorage{CreateFreightFun: createSucceeds}
	otherProjectStorage := &mockFreightStorage{CreateFreightFun: createSucceeds}
	existingStorage := &mockFreightStorage{
		CreateFreightFun: func(
			context.Context,
			*kargoapi.Freight,
		) (*kargoapi.Freight, bool, error) {
			return existingFreight.DeepCopy(), false, nil
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost, url,
		[]restTestCase{
			{
				name:           "freight is required",
				body:           mustJSONBody(createFreightRequest{}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: missingFreightStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, missingFreightStorage.Calls())
				},
			},
			{
				name: "freight name is required",
				body: mustJSONBody(createFreightRequest{
					Freight: &kargoapi.Freight{Origin: newFreight.Origin},
				}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: missingNameStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Empty(t, missingNameStorage.Calls())
				},
			},
			{
				name:           "not authorized to create Freight",
				body:           mustJSONBody(createFreightRequest{Freight: newFreight}),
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
				name:          "error creating Freight",
				body:          mustJSONBody(createFreightRequest{Freight: newFreight}),
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: &mockFreightStorage{
					CreateFreightFun: func(
						context.Context,
						*kargoapi.Freight,
					) (*kargoapi.Freight, bool, error) {
						return nil, false, errors.New("something went wrong")
					},
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "creates Freight",
				body:           mustJSONBody(createFreightRequest{Freight: newFreight}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: createStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					calls := createStorage.CallsTo("CreateFreight")
					require.Len(t, calls, 1)
					freight, ok := calls[0][0].(*kargoapi.Freight)
					require.True(t, ok)
					// The Project from the path is authoritative
					require.Equal(t, project, freight.Namespace)
					require.Equal(t, freightName, freight.Name)
					require.Equal(t, newFreight.Origin, freight.Origin)
					require.Empty(t, freight.Status.Metadata)

					got := &kargoapi.Freight{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), got))
					require.Equal(t, project, got.Namespace)
					require.Equal(t, freightName, got.Name)
				},
			},
			{
				name: "creates Freight in the Project from the path",
				body: mustJSONBody(createFreightRequest{
					Freight: &kargoapi.Freight{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: "other-project",
							Name:      freightName,
						},
						Origin: newFreight.Origin,
					},
				}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: otherProjectStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					calls := otherProjectStorage.CallsTo("CreateFreight")
					require.Len(t, calls, 1)
					freight, ok := calls[0][0].(*kargoapi.Freight)
					require.True(t, ok)
					require.Equal(t, project, freight.Namespace)
				},
			},
			{
				name: "creates Freight with metadata",
				body: mustJSONBody(createFreightRequest{
					Freight: freightWithMetadata(`"recorded"`),
				}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: createWithMetadataStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					calls := createWithMetadataStorage.CallsTo("CreateFreight")
					require.Len(t, calls, 1)
					freight, ok := calls[0][0].(*kargoapi.Freight)
					require.True(t, ok)
					require.Len(t, freight.Status.Metadata, 1)
					require.JSONEq(
						t,
						`"recorded"`,
						string(freight.Status.Metadata[metadataKey].Raw),
					)
				},
			},
			{
				name: "returns existing Freight when it already exists",
				body: mustJSONBody(createFreightRequest{
					Freight: freightWithMetadata(`"overwrite-attempt"`),
				}),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: existingStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Len(t, existingStorage.CallsTo("CreateFreight"), 1)

					// The response carries what the storage reports, not what
					// was requested.
					got := &kargoapi.Freight{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), got))
					require.JSONEq(t, `"original"`, string(got.Status.Metadata[metadataKey].Raw))
				},
			},
		},
	)
}

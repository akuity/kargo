package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

const (
	listFreightTestProject   = "fake-project"
	listFreightTestWarehouse = "fake-warehouse"
)

func freightFromWarehouse(name, warehouse string) *kargoapi.Freight {
	return &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Namespace: listFreightTestProject, Name: name},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: warehouse,
		},
	}
}

// freightListNames decodes a FreightList response body and returns the names
// of the Freight it contains, in response order.
func freightListNames(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	list := &kargoapi.FreightList{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), list))
	names := make([]string, 0, len(list.Items))
	for _, f := range list.Items {
		names = append(names, f.Name)
	}
	return names
}

// listFreightFromOriginStorage returns a testutil.MockFreightStorage whose
// ListFreightFromOrigin always returns the given result.
func listFreightFromOriginStorage(
	freight []kargoapi.Freight,
	err error,
) *testutil.MockFreightStorage {
	return &testutil.MockFreightStorage{
		ListFreightFromOriginFun: func(
			context.Context,
			string,
			kargoapi.FreightOrigin,
			*freightclient.ListFreightFromOriginOptions,
		) ([]kargoapi.Freight, error) {
			return freight, err
		},
	}
}

// requireListFreightFromOriginCall asserts that the storage was asked exactly
// once to list the Freight of the given origin, with the given options.
func requireListFreightFromOriginCall(
	t *testing.T,
	storage *testutil.MockFreightStorage,
	origin kargoapi.FreightOrigin,
	opts *freightclient.ListFreightFromOriginOptions,
) {
	t.Helper()
	calls := storage.CallsTo("ListFreightFromOrigin")
	require.Len(t, calls, 1)
	require.Equal(t, []any{listFreightTestProject, origin, opts}, calls[0])
}

func Test_server_listFreightFromOrigin(t *testing.T) {
	const (
		downstreamStage = "downstream"
		upstreamA       = "up-a"
		upstreamB       = "up-b"
	)
	project := &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: listFreightTestProject}}
	warehouseOrigin := kargoapi.FreightOrigin{
		Kind: kargoapi.FreightOriginKindWarehouse,
		Name: listFreightTestWarehouse,
	}

	plain := freightFromWarehouse("plain", listFreightTestWarehouse)
	approved := freightFromWarehouse("approved", listFreightTestWarehouse)

	baseURL := "/v1beta1/projects/" + listFreightTestProject +
		"/internal/origin/" + string(kargoapi.FreightOriginKindWarehouse) +
		"/" + listFreightTestWarehouse + "/freight"

	// Each case that asserts on storage calls gets its own mock.
	noFiltersStorage := listFreightFromOriginStorage([]kargoapi.Freight{*plain, *approved}, nil)
	missingWarehouseStorage := listFreightFromOriginStorage(nil, nil)
	approvedForStorage := listFreightFromOriginStorage([]kargoapi.Freight{*approved}, nil)
	verifiedInStorage := listFreightFromOriginStorage(nil, nil)
	allStrategyStorage := listFreightFromOriginStorage(nil, nil)
	currentlyInStorage := listFreightFromOriginStorage(nil, nil)
	soakStorage := listFreightFromOriginStorage(nil, nil)
	unsupportedStrategyStorage := listFreightFromOriginStorage(
		nil,
		errors.New(`unsupported AvailabilityStrategy "Bogus"`),
	)
	failingStorage := listFreightFromOriginStorage(nil, errors.New("database is down"))
	forbiddenStorage := listFreightFromOriginStorage(nil, nil)

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodGet, baseURL,
		[]restTestCase{
			{
				name: "Project not found",
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name: "unknown origin kind",
				url: "/v1beta1/projects/" + listFreightTestProject +
					"/internal/origin/Bogus/" + listFreightTestWarehouse + "/freight",
				clientBuilder: fake.NewClientBuilder().WithObjects(project),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:          "invalid requiredSoakTime",
				url:           baseURL + "?verifiedIn=" + upstreamA + "&requiredSoakTime=nope",
				clientBuilder: fake.NewClientBuilder().WithObjects(project),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "invalid requiredSoakTime")
				},
			},
			{
				name:           "not authorized to list Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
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
				// The availabilityStrategy is validated by the storage; the
				// endpoint maps its complaint to a 400.
				name:           "unsupported availabilityStrategy",
				url:            baseURL + "?verifiedIn=" + upstreamA + "&availabilityStrategy=Bogus",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: unsupportedStrategyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "unsupported AvailabilityStrategy")
					requireListFreightFromOriginCall(
						t, unsupportedStrategyStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{
							VerifiedIn:           []string{upstreamA},
							AvailabilityStrategy: "Bogus",
						},
					)
				},
			},
			{
				name:           "storage error",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: failingStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				// The endpoint does not resolve the Warehouse resource, so a
				// missing Warehouse yields an empty list rather than a 404.
				name: "missing Warehouse yields an empty list",
				url: "/v1beta1/projects/" + listFreightTestProject +
					"/internal/origin/" + string(kargoapi.FreightOriginKindWarehouse) +
					"/missing-warehouse/freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: missingWarehouseStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Empty(t, freightListNames(t, w))
					requireListFreightFromOriginCall(
						t, missingWarehouseStorage,
						kargoapi.FreightOrigin{
							Kind: kargoapi.FreightOriginKindWarehouse,
							Name: "missing-warehouse",
						},
						&freightclient.ListFreightFromOriginOptions{},
					)
				},
			},
			{
				name:           "no filters returns the Freight from the origin",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: noFiltersStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(t, []string{"plain", "approved"}, freightListNames(t, w))
					requireListFreightFromOriginCall(
						t, noFiltersStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{},
					)
				},
			},
			{
				name:           "approvedFor",
				url:            baseURL + "?approvedFor=" + downstreamStage,
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: approvedForStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(t, []string{"approved"}, freightListNames(t, w))
					requireListFreightFromOriginCall(
						t, approvedForStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{ApprovedFor: downstreamStage},
					)
				},
			},
			{
				name: "approvedFor and verifiedIn",
				url: baseURL + "?approvedFor=" + downstreamStage +
					"&verifiedIn=" + upstreamA + "&verifiedIn=" + upstreamB,
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: verifiedInStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					requireListFreightFromOriginCall(
						t, verifiedInStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{
							ApprovedFor: downstreamStage,
							VerifiedIn:  []string{upstreamA, upstreamB},
						},
					)
				},
			},
			{
				name: "availabilityStrategy",
				url: baseURL + "?verifiedIn=" + upstreamA + "&verifiedIn=" + upstreamB +
					"&availabilityStrategy=" + string(kargoapi.FreightAvailabilityStrategyAll),
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: allStrategyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					requireListFreightFromOriginCall(
						t, allStrategyStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{
							VerifiedIn:           []string{upstreamA, upstreamB},
							AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
						},
					)
				},
			},
			{
				name:           "currentlyIn",
				url:            baseURL + "?verifiedIn=" + upstreamA + "&currentlyIn=" + upstreamA,
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: currentlyInStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					requireListFreightFromOriginCall(
						t, currentlyInStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{
							VerifiedIn:  []string{upstreamA},
							CurrentlyIn: upstreamA,
						},
					)
				},
			},
			{
				name:           "requiredSoakTime",
				url:            baseURL + "?verifiedIn=" + upstreamA + "&requiredSoakTime=1h",
				clientBuilder:  fake.NewClientBuilder().WithObjects(project),
				freightStorage: soakStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					requireListFreightFromOriginCall(
						t, soakStorage, warehouseOrigin,
						&freightclient.ListFreightFromOriginOptions{
							VerifiedIn:       []string{upstreamA},
							RequiredSoakTime: &metav1.Duration{Duration: time.Hour},
						},
					)
				},
			},
		},
	)
}

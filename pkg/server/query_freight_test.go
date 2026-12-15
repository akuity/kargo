package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
)

// queryFreightGroupNames decodes a queryFreightsResponse body and returns the
// names of the Freight in each group, in response order.
func queryFreightGroupNames(
	t *testing.T,
	w *httptest.ResponseRecorder,
) (map[string][]string, string) {
	t.Helper()
	res := struct {
		Groups map[string]struct {
			Items []kargoapi.Freight `json:"items"`
		} `json:"groups"`
		ResourceVersion string `json:"resourceVersion"`
	}{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	groups := make(map[string][]string, len(res.Groups))
	for k, g := range res.Groups {
		names := make([]string, 0, len(g.Items))
		for _, f := range g.Items {
			names = append(names, f.Name)
		}
		groups[k] = names
	}
	return groups, res.ResourceVersion
}

func Test_server_queryFreight(t *testing.T) {
	const testSeedToken = "1700000000000000"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testWarehouse := &kargoapi.Warehouse{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-warehouse",
			Namespace: testProject.Name,
		},
	}
	testOrigin := kargoapi.FreightOrigin{
		Kind: kargoapi.FreightOriginKindWarehouse,
		Name: testWarehouse.Name,
	}
	testFreight1 := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight-1",
			Namespace: testProject.Name,
		},
		Origin: testOrigin,
		Images: []kargoapi.Image{
			{RepoURL: "example.com/image", Tag: "v1.0.0"},
		},
	}
	testFreight2 := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight-2",
			Namespace: testProject.Name,
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "other-warehouse",
		},
		Commits: []kargoapi.GitCommit{
			{RepoURL: "https://github.com/example/repo", ID: "abc123"},
		},
	}
	testStage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-stage",
			Namespace: testProject.Name,
		},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin: testOrigin,
				Sources: kargoapi.FreightSources{
					Stages: []string{"upstream"},
				},
			}},
		},
	}

	// seededStorage serves the watch seed with the given Freight and a fixed
	// continue token.
	seededStorage := func(freight ...*kargoapi.Freight) *testutil.MockFreightStorage {
		items := make([]kargoapi.Freight, 0, len(freight))
		for _, f := range freight {
			items = append(items, *f)
		}
		return &testutil.MockFreightStorage{
			ListFreightForWatchSeedFun: func(
				context.Context,
				string,
			) ([]kargoapi.Freight, string, error) {
				return items, testSeedToken, nil
			},
		}
	}

	listAllStorage := seededStorage(testFreight1, testFreight2)
	originsStorage := seededStorage(testFreight1, testFreight2)
	stageStorage := &testutil.MockFreightStorage{
		ListFreightFromOriginFun: func(
			context.Context,
			string,
			kargoapi.FreightOrigin,
			*freightclient.ListFreightFromOriginOptions,
		) ([]kargoapi.Freight, error) {
			return []kargoapi.Freight{*testFreight1}, nil
		},
	}
	failingSeedStorage := &testutil.MockFreightStorage{
		ListFreightForWatchSeedFun: func(
			context.Context,
			string,
		) ([]kargoapi.Freight, string, error) {
			return nil, "", errors.New("database is down")
		},
	}
	forbiddenStorage := seededStorage(testFreight1, testFreight2)
	failingStageStorage := &testutil.MockFreightStorage{
		ListFreightFromOriginFun: func(
			context.Context,
			string,
			kargoapi.FreightOrigin,
			*freightclient.ListFreightFromOriginOptions,
		) ([]kargoapi.Freight, error) {
			return nil, errors.New("database is down")
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodGet, "/v1beta1/projects/"+testProject.Name+"/freight",
		[]restTestCase{
			{
				name:          "Project not found",
				clientBuilder: fake.NewClientBuilder(),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "not authorized to list freight",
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
				name:           "List all freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: listAllStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					groups, resourceVersion := queryFreightGroupNames(t, w)
					require.Equal(
						t,
						map[string][]string{"": {testFreight1.Name, testFreight2.Name}},
						groups,
					)
					require.Equal(t, testSeedToken, resourceVersion)
					require.Equal(
						t,
						[][]any{{testProject.Name}},
						listAllStorage.CallsTo("ListFreightForWatchSeed"),
					)
				},
			},
			{
				name:           "error listing freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: failingSeedStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "filters freight by origins",
				url:            "/v1beta1/projects/" + testProject.Name + "/freight?origins=" + testWarehouse.Name,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: originsStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					groups, resourceVersion := queryFreightGroupNames(t, w)
					require.Equal(t, map[string][]string{"": {testFreight1.Name}}, groups)
					require.Equal(t, testSeedToken, resourceVersion)
				},
			},
			{
				name:          "Stage not found when filtering by stage",
				url:           "/v1beta1/projects/" + testProject.Name + "/freight?stage=nonexistent-stage",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "lists freight available to a Stage",
				url:            "/v1beta1/projects/" + testProject.Name + "/freight?stage=" + testStage.Name,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
				freightStorage: stageStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					groups, resourceVersion := queryFreightGroupNames(t, w)
					require.Equal(t, map[string][]string{"": {testFreight1.Name}}, groups)
					// The stage-scoped view is not watchable.
					require.Empty(t, resourceVersion)
					require.Equal(
						t,
						[][]any{{
							testProject.Name,
							testOrigin,
							&freightclient.ListFreightFromOriginOptions{
								ApprovedFor: testStage.Name,
								VerifiedIn:  []string{"upstream"},
							},
						}},
						stageStorage.CallsTo("ListFreightFromOrigin"),
					)
					require.Empty(t, stageStorage.CallsTo("ListFreightForWatchSeed"))
				},
			},
			{
				name:           "error listing freight available to a Stage",
				url:            "/v1beta1/projects/" + testProject.Name + "/freight?stage=" + testStage.Name,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
				freightStorage: failingStageStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:          "Invalid groupBy value",
				url:           "/v1beta1/projects/" + testProject.Name + "/freight?groupBy=invalid",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:           "Group by image repository",
				url:            "/v1beta1/projects/" + testProject.Name + "/freight?groupBy=image_repo",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: seededStorage(testFreight1, testFreight2),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					groups, _ := queryFreightGroupNames(t, w)
					require.Equal(
						t,
						map[string][]string{"example.com/image": {testFreight1.Name}},
						groups,
					)
				},
			},
			{
				name:           "Group by git repository",
				url:            "/v1beta1/projects/" + testProject.Name + "/freight?groupBy=git_repo",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: seededStorage(testFreight1, testFreight2),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					groups, _ := queryFreightGroupNames(t, w)
					require.Equal(
						t,
						map[string][]string{"https://github.com/example/repo": {testFreight2.Name}},
						groups,
					)
				},
			},
		},
	)
}

// freightOnFirstPoll returns a testutil.MockFreightStorage whose first
// ListFreightWatch poll returns the given created, updated and deleted Freight
// and whose later polls return nothing, as if the Freight had changed once,
// right after the watch began.
func freightOnFirstPoll(events []freightstore.FreightDBWatchEvent) *testutil.MockFreightStorage {
	m := &testutil.MockFreightStorage{}
	m.ListFreightWatchFun = func(
		_ context.Context,
		_ string,
		continueToken string,
	) ([]freightstore.FreightDBWatchEvent, string, error) {
		if len(m.CallsTo("ListFreightWatch")) > 1 {
			return nil, continueToken, nil
		}
		return events, continueToken, nil
	}
	return m
}

// newTestProject returns a new Project with the given name. Each test case
// should get its own Project, because the fake client's tracker mutates the
// objects it is built with, which races when parallel cases share one.
func newTestProject(name string) *kargoapi.Project { // nolint:unparam // name is kept for reuse by other tests
	return &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}
}

// Freight events are polled from the storage. The first poll is made as soon
// as the watch starts, so the events these cases expect are served by it.
// Because the watch never reaches the Kubernetes client, the harness only
// ends each request after its watch start timeout.
func Test_server_queryFreight_watch(t *testing.T) {
	const projectName = "fake-project"
	since := time.Now().Add(-time.Minute)
	resourceVersion := strconv.FormatInt(since.UnixMicro(), 10)
	baseURL := "/v1beta1/projects/" + projectName + "/freight?watch=true&resourceVersion=" + resourceVersion
	newFreight := func(name, warehouse string) kargoapi.Freight {
		return kargoapi.Freight{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:         projectName,
				Name:              name,
				CreationTimestamp: metav1.Now(),
			},
			Origin: kargoapi.FreightOrigin{
				Kind: kargoapi.FreightOriginKindWarehouse,
				Name: warehouse,
			},
		}
	}

	allStorage := freightOnFirstPoll(
		[]freightstore.FreightDBWatchEvent{
			{Type: watch.Added, Object: new(newFreight("freight-2", "warehouse-1"))},
		},
	)

	changesStorage := freightOnFirstPoll(
		[]freightstore.FreightDBWatchEvent{
			{Type: watch.Added, Object: new(newFreight("created", "warehouse-1"))},
			{Type: watch.Modified, Object: new(newFreight("updated", "warehouse-1"))},
			{Type: watch.Deleted, Object: new(newFreight("deleted", "warehouse-1"))},
		},
	)
	originsStorage := freightOnFirstPoll(
		[]freightstore.FreightDBWatchEvent{
			{Type: watch.Added, Object: new(newFreight("freight-wh1", "warehouse-1"))},
			{Type: watch.Added, Object: new(newFreight("freight-wh2", "warehouse-2"))},
			{Type: watch.Modified, Object: new(newFreight("updated-wh2", "warehouse-2"))},
			{Type: watch.Deleted, Object: new(newFreight("deleted-wh2", "warehouse-2"))},
		})
	emptyStorage := freightOnFirstPoll(nil)
	forbiddenStorage := freightOnFirstPoll(
		[]freightstore.FreightDBWatchEvent{
			{Type: watch.Added, Object: new(newFreight("freight-1", "warehouse-1"))},
		},
	)

	testRESTWatchEndpoint(
		t, &config.ServerConfig{},
		baseURL,
		[]restWatchTestCase{
			{
				name:          "project not found",
				url:           "/v1beta1/projects/non-existent/freight?watch=true&resourceVersion=" + resourceVersion,
				clientBuilder: fake.NewClientBuilder(),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "not authorized to list freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(newTestProject(projectName)),
				freightStorage: forbiddenStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = denyAllAuthorization
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.NotContains(t, w.Body.String(), "freight-1")
					require.Empty(t, forbiddenStorage.Calls())
				},
			},
			{
				name:           "watches all freight successfully",
				clientBuilder:  fake.NewClientBuilder().WithObjects(newTestProject(projectName)),
				freightStorage: allStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)

					// Verify SSE headers
					require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
					require.Equal(t, "no-cache", w.Header().Get("Cache-Control"))
					require.Equal(t, "keep-alive", w.Header().Get("Connection"))

					// The response body should contain an SSE event for the
					// Freight the storage reported
					body := w.Body.String()
					require.Contains(t, body, "data:")
					require.Contains(t, body, "ADDED")
					require.Contains(t, body, "freight-2")

					// The watch polls from the resourceVersion it was given
					calls := allStorage.CallsTo("ListFreightWatch")
					require.NotEmpty(t, calls)
					require.Equal(t, []any{projectName, resourceVersion}, calls[0])
				},
			},
			{
				name:           "streams created, updated and deleted Freight",
				clientBuilder:  fake.NewClientBuilder().WithObjects(newTestProject(projectName)),
				freightStorage: changesStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)

					// Each kind of change is streamed as its own event type,
					// created first, then updated, then deleted
					body := w.Body.String()
					added := strings.Index(body, `"type":"ADDED"`)
					modified := strings.Index(body, `"type":"MODIFIED"`)
					deleted := strings.Index(body, `"type":"DELETED"`)
					require.NotEqual(t, -1, added)
					require.Less(t, added, modified)
					require.Less(t, modified, deleted)
					require.Less(t, added, strings.Index(body, `"name":"created"`))
					require.Less(t, modified, strings.Index(body, `"name":"updated"`))
					require.Less(t, deleted, strings.Index(body, `"name":"deleted"`))
				},
			},
			{
				name:           "filters watch events by origins",
				url:            baseURL + "&origins=warehouse-1",
				clientBuilder:  fake.NewClientBuilder().WithObjects(newTestProject(projectName)),
				freightStorage: originsStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))

					body := w.Body.String()
					require.Contains(t, body, "freight-wh1")
					require.NotContains(t, body, "freight-wh2")
					require.NotContains(t, body, "deleted-wh2")
					// Updated Freight that does not match is sent as deleted,
					// as a Kubernetes selector would, since the client may
					// have had it
					deleted := strings.Index(body, `"type":"DELETED"`)
					require.NotEqual(t, -1, deleted)
					require.Less(t, deleted, strings.Index(body, `"name":"updated-wh2"`))
					require.Equal(t, 1, strings.Count(body, `"type":"DELETED"`))
				},
			},
			{
				name:           "watches empty freight list",
				clientBuilder:  fake.NewClientBuilder().WithObjects(newTestProject(projectName)),
				freightStorage: emptyStorage,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)

					// Verify SSE headers are set
					require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
					require.NotContains(t, w.Body.String(), "data:")
				},
			},
		},
	)
}

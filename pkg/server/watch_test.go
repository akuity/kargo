package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/rbac"
)

const (
	// watchStartTimeout bounds how long a watch test waits for the handler
	// to start watching before it cancels the request.
	watchStartTimeout = 5 * time.Second
	// watchStreamWindow is how long a watch test lets the handler stream
	// after its operations have run.
	watchStreamWindow = 100 * time.Millisecond
)

// restWatchTestCase represents a test case for a REST watch endpoint that uses
// SSE.
type restWatchTestCase struct {
	name          string
	url           string
	headers       map[string]string
	clientBuilder *fake.ClientBuilder
	serverConfig  *config.ServerConfig
	// freightStorage optionally replaces the server's Freight storage. When
	// nil, an empty testutil.MockFreightStorage is used.
	freightStorage freightstore.Store
	// serverSetup is an optional function that can be used to perform additional
	// case-specific server initialization.
	serverSetup func(*testing.T, *server)
	// operations is an optional function that performs operations on the client
	// asynchronously after the watch has been established. This allows tests to
	// trigger events (Create, Update, Delete) that the watch will observe.
	operations func(context.Context, client.Client)
	assertions func(*testing.T, *httptest.ResponseRecorder, client.Client)
}

// testRESTWatchEndpoint tests a REST endpoint that supports SSE watch
// functionality. It follows the same pattern as testRESTEndpoint but is
// specialized for watch/streaming endpoints. Watch endpoints always use GET.
func testRESTWatchEndpoint(
	t *testing.T,
	serverCfg *config.ServerConfig,
	url string,
	testCases []restWatchTestCase,
) {
	testScheme := newTestScheme(t)

	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard

	if serverCfg == nil {
		serverCfg = &config.ServerConfig{}
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			s := &server{cfg: *serverCfg}

			if testCase.serverConfig != nil {
				s.cfg = *testCase.serverConfig
			}
			if testCase.clientBuilder == nil {
				testCase.clientBuilder = fake.NewClientBuilder()
			}
			internalClient := testCase.clientBuilder.
				WithScheme(testScheme).
				WithRESTMapper(testRESTMapper(testScheme)).
				Build()
			started := &watchStarted{ch: make(chan struct{})}
			watching := &watchStartedClient{
				WithWatch:    internalClient,
				watchStarted: started,
			}
			var err error
			s.client, err = kubernetes.NewClient(
				t.Context(),
				&rest.Config{},
				kubernetes.ClientOptions{
					SkipAuthorization: true,
					NewInternalClient: func(
						context.Context,
						*rest.Config,
						*runtime.Scheme,
						string,
					) (client.WithWatch, error) {
						return watching, nil
					},
				},
			)
			require.NoError(t, err)
			s.authorizeFn = s.client.Authorize
			s.rolesDB = rbac.NewKubernetesRolesDatabase(
				s.client,
				s.client,
				rbac.RolesDatabaseConfig{KargoNamespace: testKargoNamespace},
			)
			var storage freightstore.Store = &testutil.MockFreightStorage{}
			if testCase.freightStorage != nil {
				storage = testCase.freightStorage
			}
			s.storageClient = &watchStartedFreightStorage{
				Store:        storage,
				watchStarted: started,
			}

			if testCase.serverSetup != nil {
				testCase.serverSetup(t, s)
			}

			u := url
			if testCase.url != "" {
				u = testCase.url
			}
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, u, nil)
			for key, value := range testCase.headers {
				req.Header.Set(key, value)
			}

			// A watch handler streams until its request is canceled. Operations
			// run only once the handler has started its watch, so that the watch
			// sees them however long routing took, and the request is then given
			// a fixed window to stream the events. A handler that fails before
			// watching returns on its own; the fallback stops one that neither
			// watches nor returns.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req = req.WithContext(ctx)
			go func() {
				defer cancel()
				select {
				case <-started.ch:
				case <-time.After(watchStartTimeout):
					return
				case <-ctx.Done():
					return
				}
				if testCase.operations != nil {
					testCase.operations(ctx, internalClient)
				}
				select {
				case <-time.After(watchStreamWindow):
				case <-ctx.Done():
				}
			}()

			router := setupRESTTestRouter(t, s, req)
			router.ServeHTTP(w, req)

			testCase.assertions(t, w, internalClient)
		})
	}
}

// watchStarted is closed once the handler under test has started its first
// watch, whether of Kubernetes resources or of Freight in the database, so
// that a test's operations are never made before the watch can observe them.
type watchStarted struct {
	once sync.Once
	ch   chan struct{}
}

func (w *watchStarted) signal() {
	w.once.Do(func() { close(w.ch) })
}

// watchStartedClient signals watchStarted once the handler under test has
// registered its first Kubernetes watch.
type watchStartedClient struct {
	client.WithWatch
	*watchStarted
}

func (c *watchStartedClient) Watch(
	ctx context.Context,
	list client.ObjectList,
	opts ...client.ListOption,
) (watch.Interface, error) {
	w, err := c.WithWatch.Watch(ctx, list, opts...)
	c.signal()
	return w, err
}

// watchStartedFreightStorage signals watchStarted once the handler under test
// has polled for Freight changes for the first time, which is when a Freight
// watch backed by the database has started.
type watchStartedFreightStorage struct {
	freightstore.Store
	*watchStarted
}

func (s *watchStartedFreightStorage) ListFreightWatch(
	ctx context.Context,
	project string,
	continueToken string,
) ([]freightstore.FreightDBWatchEvent, string, error) {
	events, nextToken, err := s.Store.ListFreightWatch(ctx, project, continueToken)
	s.signal()
	return events, nextToken, err
}

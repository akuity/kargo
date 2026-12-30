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

	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/rbac"
)

// restWatchTestCase represents a test case for a REST watch endpoint that uses
// SSE.
type restWatchTestCase struct {
	name          string
	url           string
	headers       map[string]string
	clientBuilder *fake.ClientBuilder
	serverConfig  *config.ServerConfig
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
			watching := &watchStartedClient{
				WithWatch: internalClient,
				started:   make(chan struct{}),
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
				case <-watching.started:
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

const (
	// watchStartTimeout bounds how long a watch test waits for the handler
	// to start watching before it cancels the request.
	watchStartTimeout = 5 * time.Second
	// watchStreamWindow is how long a watch test lets the handler stream
	// after its operations have run.
	watchStreamWindow = 100 * time.Millisecond
)

// watchStartedClient closes started once the handler under test has
// registered its first watch, so that a test's operations are never made
// before the watch can observe them.
type watchStartedClient struct {
	client.WithWatch
	once    sync.Once
	started chan struct{}
}

func (c *watchStartedClient) Watch(
	ctx context.Context,
	list client.ObjectList,
	opts ...client.ListOption,
) (watch.Interface, error) {
	w, err := c.WithWatch.Watch(ctx, list, opts...)
	c.once.Do(func() { close(c.started) })
	return w, err
}

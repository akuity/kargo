package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/rbac"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestSetupRESTRouter_tracing(t *testing.T) {
	const callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	// Not parallel: installs a global tracer provider.
	gin.SetMode(gin.TestMode)

	testCases := []struct {
		name       string
		cfg        config.ServerConfig
		categories string
		assert     func(*testing.T, *tracetest.SpanRecorder)
	}{
		{
			name: "tracing disabled",
			cfg:  config.ServerConfig{TracingEnabled: false},
			assert: func(t *testing.T, recorder *tracetest.SpanRecorder) {
				require.Empty(t, recorder.Ended())
			},
		},
		{
			name:       "api category not selected",
			cfg:        config.ServerConfig{TracingEnabled: true},
			categories: "webhooks",
			assert: func(t *testing.T, recorder *tracetest.SpanRecorder) {
				require.Empty(t, recorder.Ended())
			},
		},
		{
			name:       "api category on by default",
			cfg:        config.ServerConfig{TracingEnabled: true},
			categories: "default",
			assert: func(t *testing.T, recorder *tracetest.SpanRecorder) {
				require.Len(t, recorder.Ended(), 1)
			},
		},
		{
			name: "tracing enabled",
			cfg:  config.ServerConfig{TracingEnabled: true},
			assert: func(t *testing.T, recorder *tracetest.SpanRecorder) {
				ended := recorder.Ended()
				require.Len(t, ended, 1)
				span := ended[0]
				// Named after the route pattern, not the concrete path.
				require.Equal(t, "GET /v1beta1/system/server-version", span.Name())
				// The caller's trace context is not trusted: a new trace.
				require.False(t, span.Parent().IsValid())
				require.NotEqual(t, callerTraceID, span.SpanContext().TraceID().String())
				require.Equal(t, trace.SpanKindServer, span.SpanKind())
				require.Subset(
					t,
					span.Attributes(),
					[]any{
						semconv.HTTPRequestMethodGet,
						semconv.HTTPRouteKey.String("/v1beta1/system/server-version"),
						semconv.HTTPResponseStatusCode(http.StatusOK),
					},
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			// Propagates trace context, as telemetry.Setup installs.
			telemetrytest.UseTracerProvider(
				t,
				sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)),
			)
			if testCase.categories != "" {
				telemetrytest.SetCategories(t, testCase.categories)
			}

			w := httptest.NewRecorder()
			req := httptest.NewRequest(
				http.MethodGet,
				"/v1beta1/system/server-version",
				nil,
			)
			req.Header.Set("traceparent", "00-"+callerTraceID+"-00f067aa0ba902b7-01")
			router := testRESTRouter(t, testCase.cfg, req)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			testCase.assert(t, recorder)
		})
	}
}

func TestSetupRESTRouter_tracingCredentials(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	gin.SetMode(gin.TestMode)
	const secretName = "acme-prod-github-token"
	recorder := tracetest.NewSpanRecorder()
	telemetrytest.UseTracerProvider(
		t,
		sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)),
	)
	cfg := config.ServerConfig{
		TracingEnabled:           true,
		SecretManagementEnabled:  true,
		SharedResourcesNamespace: "kargo-shared-resources",
		SystemResourcesNamespace: "kargo-system-resources",
	}
	project := &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: "smoke"}}

	for _, route := range []string{
		"/v1beta1/shared/repo-credentials/:repo-credentials",
		"/v1beta1/shared/generic-credentials/:generic-credentials",
		"/v1beta1/system/generic-credentials/:generic-credentials",
		"/v1beta1/system/api-tokens/:apitoken",
		"/v1beta1/projects/:project/repo-credentials/:repo-credentials",
		"/v1beta1/projects/:project/generic-credentials/:generic-credentials",
		"/v1beta1/projects/:project/api-tokens/:apitoken",
	} {
		t.Run(route, func(t *testing.T) {
			path := strings.Replace(route[:strings.LastIndex(route, "/")+1]+secretName, ":project", "smoke", 1)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			testRESTRouter(t, cfg, req, project).ServeHTTP(w, req)
			// The handler's error names the Secret.
			require.Equal(t, http.StatusNotFound, w.Code)
			require.Contains(t, w.Body.String(), secretName)

			ended := recorder.Ended()
			span := ended[len(ended)-1]
			require.Equal(t, "GET "+route, span.Name())
			require.Contains(t, span.Attributes(), semconv.URLPath(route))
			require.Equal(t, codes.Unset, span.Status().Code)
			for _, attr := range span.Attributes() {
				require.NotContains(t, attr.Value.String(), secretName, attr.Key)
			}
			require.Empty(t, span.Events())
		})
	}
}

// testRESTRouter returns the REST router for cfg and req, with a fake
// Kubernetes client holding objs and authorization skipped.
func testRESTRouter(
	t *testing.T,
	cfg config.ServerConfig,
	req *http.Request,
	objs ...client.Object,
) *gin.Engine {
	t.Helper()
	scheme := newTestScheme(t)
	kubeClient, err := kubernetes.NewClient(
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
				return fake.NewClientBuilder().
					WithScheme(scheme).
					WithRESTMapper(testRESTMapper(scheme)).
					WithObjects(objs...).
					Build(), nil
			},
		},
	)
	require.NoError(t, err)
	s := &server{
		cfg:    cfg,
		client: kubeClient,
		rolesDB: rbac.NewKubernetesRolesDatabase(
			kubeClient,
			kubeClient,
			rbac.RolesDatabaseConfig{KargoNamespace: testKargoNamespace},
		),
	}
	return setupRESTTestRouter(t, s, req)
}

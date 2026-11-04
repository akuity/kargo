package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestTracingMiddleware(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	gin.SetMode(gin.TestMode)
	ended := telemetrytest.RecordSpans(t)
	var handlerCtx context.Context
	router := gin.New()
	router.Use(newTracingMiddlewares()...)
	router.GET("/v1beta1/projects/:project/stages/:stage", func(c *gin.Context) {
		handlerCtx = c.Request.Context()
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1beta1/projects/smoke/stages/dev", nil))
	require.Equal(t, http.StatusOK, w.Code)

	spans := ended()
	require.Len(t, spans, 1)
	require.Equal(t, "GET /v1beta1/projects/:project/stages/:stage", spans[0].Name())
	require.Equal(t, trace.SpanKindServer, spans[0].SpanKind())
	require.Equal(t, codes.Unset, spans[0].Status().Code)
	require.Subset(
		t,
		spans[0].Attributes(),
		[]any{
			semconv.HTTPRequestMethodGet,
			semconv.HTTPRoute("/v1beta1/projects/:project/stages/:stage"),
			semconv.HTTPResponseStatusCode(http.StatusOK),
			telemetry.ProjectKey.String("smoke"),
			telemetry.StageKey.String("dev"),
		},
	)
	// The request's log lines carry the span's IDs.
	require.Equal(t, spans[0].SpanContext(), trace.SpanContextFromContext(handlerCtx))
	// Kubernetes requests made on the request's behalf carry them too.
	require.ElementsMatch(
		t,
		telemetry.AttributesFromContext(handlerCtx),
		[]any{telemetry.ProjectKey.String("smoke"), telemetry.StageKey.String("dev")},
	)
}

func TestTracingMiddleware_urlPath(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	gin.SetMode(gin.TestMode)
	ended := telemetrytest.RecordSpans(t)
	router := gin.New()
	router.Use(newTracingMiddlewares()...)
	router.GET("/v1beta1/projects/:project/repo-credentials/:repo-credentials", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for _, path := range []string{
		"/v1beta1/projects/smoke/repo-credentials/acme-github-token",
		"/v1beta1/projects/smoke/nope/acme-github-token",
	} {
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}

	spans := ended()
	require.Len(t, spans, 2)
	// The route, not the path, which can name a Secret.
	require.Contains(
		t,
		spans[0].Attributes(),
		semconv.URLPath("/v1beta1/projects/:project/repo-credentials/:repo-credentials"),
	)
	require.Contains(t, spans[1].Attributes(), semconv.URLPath(unmatchedRoute))
	// An unmatched request has no route: the span is named after its method.
	require.Equal(t, "GET", spans[1].Name())
	for _, attr := range spans[1].Attributes() {
		require.NotEqual(t, semconv.HTTPRouteKey, attr.Key)
	}
	for _, span := range spans {
		for _, attr := range span.Attributes() {
			require.NotContains(t, attr.Value.String(), "acme-github-token", attr.Key)
		}
	}
}

func TestTracingMiddleware_unknownMethod(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	gin.SetMode(gin.TestMode)
	ended := telemetrytest.RecordSpans(t)
	router := gin.New()
	router.Use(newTracingMiddlewares()...)
	router.GET("/v1beta1/projects/:project", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	testCases := []struct {
		name   string
		method string
	}{
		{
			// The method is the client's, sent before authentication.
			name:   "oversized",
			method: strings.Repeat("A", 20000),
		},
		{
			// Methods are case-sensitive.
			name:   "lowercase",
			method: "get",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			router.ServeHTTP(
				httptest.NewRecorder(),
				httptest.NewRequest(testCase.method, "/v1beta1/projects/smoke", nil),
			)
			span := telemetrytest.EndedSpan(t, ended(), "HTTP")
			require.Contains(t, span.Attributes(), semconv.HTTPRequestMethodOther)
			for _, attr := range span.Attributes() {
				require.NotContains(t, attr.Value.String(), testCase.method)
			}
		})
	}
}

func TestTracingMiddleware_handlerErrors(t *testing.T) {
	const secretName = "otelcheck-secret-name-xyz"
	testCases := []struct {
		name   string
		status int
		assert func(*testing.T, sdktrace.ReadOnlySpan)
	}{
		{
			// A 4xx is the API's answer to the request, not its error.
			name:   "not found",
			status: http.StatusNotFound,
			assert: func(t *testing.T, span sdktrace.ReadOnlySpan) {
				require.Equal(t, codes.Unset, span.Status().Code)
			},
		},
		{
			name:   "server error",
			status: http.StatusInternalServerError,
			assert: func(t *testing.T, span sdktrace.ReadOnlySpan) {
				require.Equal(t, codes.Error, span.Status().Code)
				require.Equal(t, http.StatusText(http.StatusInternalServerError), span.Status().Description)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Not parallel: installs a global tracer provider.
			gin.SetMode(gin.TestMode)
			ended := telemetrytest.RecordSpans(t)
			router := gin.New()
			router.Use(newTracingMiddlewares()...)
			router.GET("/v1beta1/projects/:project/repo-credentials/:repo-credentials", func(c *gin.Context) {
				_ = c.Error(fmt.Errorf("secrets %q not found", secretName))
				c.Status(testCase.status)
			})
			router.ServeHTTP(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodGet, "/v1beta1/projects/smoke/repo-credentials/"+secretName, nil),
			)

			spans := ended()
			require.Len(t, spans, 1)
			span := spans[0]
			require.Contains(t, span.Attributes(), semconv.HTTPResponseStatusCode(testCase.status))
			testCase.assert(t, span)
			// A handler's error can name a Secret: it is not recorded.
			require.NotContains(t, span.Status().Description, secretName)
			for _, attr := range span.Attributes() {
				require.NotContains(t, attr.Value.String(), secretName, attr.Key)
			}
			for _, event := range span.Events() {
				for _, attr := range event.Attributes {
					require.NotContains(t, attr.Value.String(), secretName, attr.Key)
				}
			}
		})
	}
}

// newTracingMiddlewares returns the tracing middleware setupRESTRouter uses,
// with a tracer from the provider installed now.
func newTracingMiddlewares() []gin.HandlerFunc {
	return []gin.HandlerFunc{tracingMiddleware(otel.GetTracerProvider().Tracer(tracerScope))}
}

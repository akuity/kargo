package external

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestServer_Serve_tracing(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	recorder := tracetest.NewSpanRecorder()
	telemetrytest.UseTracerProvider(
		t,
		sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)),
	)
	get := serveForTracing(t)

	// Health checks are not traced.
	require.Equal(t, http.StatusOK, get("/healthz"))
	require.Empty(t, recorder.Ended())

	// Everything else is. A sender's trace context is linked to, not a
	// parent.
	const callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	require.Equal(t, http.StatusInternalServerError, get(
		"/some/receiver",
		"traceparent", "00-"+callerTraceID+"-00f067aa0ba902b7-01",
	))
	ended := recorder.Ended()
	require.Len(t, ended, 1)
	span := ended[0]
	require.Equal(t, webhookSpanName, span.Name())
	require.Equal(t, trace.SpanKindServer, span.SpanKind())
	require.Subset(
		t,
		span.Attributes(),
		[]any{
			semconv.HTTPRequestMethodGet,
			// The receiver's path ends in a hash of its secret.
			semconv.URLPath("/some/{redacted}"),
			semconv.HTTPResponseStatusCode(http.StatusInternalServerError),
		},
	)
	require.False(t, span.Parent().IsValid())
	require.NotEqual(t, callerTraceID, span.SpanContext().TraceID().String())
	require.Len(t, span.Links(), 1)
	require.Equal(t, callerTraceID, span.Links()[0].SpanContext.TraceID().String())
}

// serveForTracing serves a server answering every receiver with a 5xx until t
// ends, and returns a function that GETs path, with headers, for its status.
func serveForTracing(t *testing.T) func(path string, header ...string) int {
	t.Helper()
	testScheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(testScheme))
	// A client that fails every list makes the route handler answer quickly
	// with a server error, which is all this test needs of it.
	testClient := fake.NewClientBuilder().WithScheme(testScheme).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(
				context.Context,
				client.WithWatch,
				client.ObjectList,
				...client.ListOption,
			) error {
				return errors.New("something went wrong")
			},
		}).Build()

	s, ok := NewServer(
		ServerConfig{TracingEnabled: true},
		testClient,
		testClient,
	).(*server)
	require.True(t, ok)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		// The error is irrelevant: canceling the context stops the server.
		_ = s.Serve(ctx, l)
	}()

	return func(path string, header ...string) int {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodGet,
			fmt.Sprintf("http://%s%s", l.Addr().String(), path),
			nil,
		)
		require.NoError(t, err)
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		// Retry a few times in case the server isn't quite ready yet.
		var resp *http.Response
		for range 3 {
			if resp, err = http.DefaultClient.Do(req); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
}

func TestServer_Serve_tracingCategories(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	testCases := []struct {
		categories string
		spans      int
	}{
		// webhooks is on by default.
		{categories: "default", spans: 1},
		{categories: "api"},
		{categories: "none"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.categories, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			telemetrytest.UseTracerProvider(
				t,
				sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)),
			)
			telemetrytest.SetCategories(t, testCase.categories)
			get := serveForTracing(t)
			require.Equal(t, http.StatusInternalServerError, get("/some/receiver"))
			require.Len(t, recorder.Ended(), testCase.spans)
		})
	}
}

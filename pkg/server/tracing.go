package server

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/akuity/kargo/pkg/telemetry"
)

// tracerScope is the instrumentation scope of API request spans.
const tracerScope = "github.com/akuity/kargo/pkg/server"

// tracingAttributes maps route parameters to the attributes that record the
// Kargo objects they name. A Freight may be named by its alias.
var tracingAttributes = map[string]attribute.Key{
	"project":               telemetry.ProjectKey,
	"stage":                 telemetry.StageKey,
	"warehouse":             telemetry.WarehouseKey,
	"promotion":             telemetry.PromotionKey,
	"promotion-request":     telemetry.PromotionRequestKey,
	"freight-name-or-alias": telemetry.FreightKey,
}

// unmatchedRoute is recorded as url.path for a request no route matched.
const unmatchedRoute = "{unmatched}"

// tracingMiddleware records a server span per request, "<method> <route>",
// with the route's Kargo objects, and puts its IDs on the request's log lines.
// Callers' trace context is not trusted. url.path is the route, and handlers'
// errors are not recorded, as either could name a Secret.
func tracingMiddleware(tracer trace.Tracer) gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		route := c.FullPath()
		name, path := method, unmatchedRoute
		attrs := []attribute.KeyValue{semconv.HTTPRequestMethodKey.String(method)}
		if route != "" {
			name, path = method+" "+route, route
			attrs = append(attrs, semconv.HTTPRoute(route))
		}
		attrs = append(attrs, semconv.URLPath(path))
		var kargoAttrs []attribute.KeyValue
		for _, p := range c.Params {
			if key, ok := tracingAttributes[p.Key]; ok && p.Value != "" {
				kargoAttrs = append(kargoAttrs, key.String(p.Value))
			}
		}
		ctx, span := tracer.Start(
			c.Request.Context(),
			name,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attrs...),
			trace.WithAttributes(kargoAttrs...),
		)
		defer span.End()
		ctx = telemetry.ContextWithAttributes(ctx, kargoAttrs...)
		c.Request = c.Request.WithContext(telemetry.ContextWithLogValues(ctx))

		c.Next()

		status := c.Writer.Status()
		span.SetAttributes(semconv.HTTPResponseStatusCode(status))
		if status >= http.StatusInternalServerError {
			span.SetAttributes(semconv.ErrorTypeKey.String(strconv.Itoa(status)))
			span.SetStatus(codes.Error, http.StatusText(status))
		}
	}
}

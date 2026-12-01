package telemetry

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// refreshTokenSeparator separates the traceparent from the refresh token in
// the value of the kargo.akuity.io/refresh-traceparent annotation.
const refreshTokenSeparator = ";refresh="

// Values of LinkKey, naming what a span link points at.
const (
	// LinkFreightCreated links to the span that created a Freight.
	LinkFreightCreated = "freight-created"
	// LinkPromotionCreated links to the span that created a Promotion.
	LinkPromotionCreated = "promotion-created"
	// LinkPromotionRequestCreated links to the span that created a
	// PromotionRequest.
	LinkPromotionRequestCreated = "promotion-request-created"
	// LinkRefreshRequested links to the span that requested an object's
	// refresh.
	LinkRefreshRequested = "refresh-requested"
)

var traceContext = propagation.TraceContext{}

// TraceParent returns the W3C traceparent of ctx's span, or "" when tracing
// is off or the span is unsampled.
func TraceParent(ctx context.Context) string {
	if !Enabled() || !trace.SpanContextFromContext(ctx).IsSampled() {
		return ""
	}
	carrier := propagation.MapCarrier{}
	traceContext.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// SetTraceParentAnnotation records ctx's span on obj, about to be created,
// under kargoapi.AnnotationKeyTraceParent, if CategoryLinks is enabled.
func SetTraceParentAnnotation(ctx context.Context, obj metav1.Object) {
	if !CategoryEnabled(CategoryLinks) {
		return
	}
	tp := TraceParent(ctx)
	if tp == "" {
		return
	}
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[kargoapi.AnnotationKeyTraceParent] = tp
	obj.SetAnnotations(annotations)
}

// LinkFromAnnotation returns a link to the span whose traceparent obj holds
// under key, with attrs and obj's attributes, if CategoryLinks is enabled.
func LinkFromAnnotation(
	obj metav1.Object,
	key string,
	attrs ...attribute.KeyValue,
) (trace.Link, bool) {
	if obj == nil || !CategoryEnabled(CategoryLinks) {
		return trace.Link{}, false
	}
	tp, ok := obj.GetAnnotations()[key]
	if !ok || tp == "" {
		return trace.Link{}, false
	}
	return linkTo(tp, obj, attrs...)
}

// linkTo returns a link to the span traceparent tp names, with attrs and
// obj's own attributes on the link.
func linkTo(tp string, obj metav1.Object, attrs ...attribute.KeyValue) (trace.Link, bool) {
	sc := trace.SpanContextFromContext(
		traceContext.Extract(
			context.Background(),
			propagation.MapCarrier{"traceparent": tp},
		),
	)
	if !sc.IsValid() {
		return trace.Link{}, false
	}
	return trace.Link{
		SpanContext: sc,
		Attributes:  append(attrs, ObjectAttributes(obj)...),
	}, true
}

// CreationLink returns a link to the span that created obj, from its
// kargoapi.AnnotationKeyTraceParent.
func CreationLink(obj metav1.Object, what string) (trace.Link, bool) {
	if !CategoryEnabled(CategoryLinks) {
		return trace.Link{}, false
	}
	return LinkFromAnnotation(obj, kargoapi.AnnotationKeyTraceParent, LinkKey.String(what))
}

// LinkCreation adds CreationLink(obj, what) to ctx's span, if it is
// recording.
func LinkCreation(ctx context.Context, obj metav1.Object, what string) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	if link, ok := CreationLink(obj, what); ok {
		span.AddLink(link)
	}
}

// RefreshTraceParent returns the kargoapi.AnnotationKeyRefreshTraceParent value
// for a refresh with token, or "" unless CategoryLinks is enabled.
func RefreshTraceParent(ctx context.Context, token string) string {
	if !CategoryEnabled(CategoryLinks) {
		return ""
	}
	tp := TraceParent(ctx)
	if tp == "" {
		return ""
	}
	return tp + refreshTokenSeparator + token
}

// LinkRefresh links ctx's span to the span that requested obj's current
// refresh, if CategoryLinks is enabled. A stale value is ignored.
func LinkRefresh(ctx context.Context, obj metav1.Object) {
	span := trace.SpanFromContext(ctx)
	if obj == nil || !span.IsRecording() || !CategoryEnabled(CategoryLinks) {
		return
	}
	annotations := obj.GetAnnotations()
	tp, token, ok := strings.Cut(annotations[kargoapi.AnnotationKeyRefreshTraceParent], refreshTokenSeparator)
	if !ok || tp == "" || token != annotations[kargoapi.AnnotationKeyRefresh] {
		return
	}
	if link, ok := linkTo(tp, obj, LinkKey.String(LinkRefreshRequested)); ok {
		span.AddLink(link)
	}
}

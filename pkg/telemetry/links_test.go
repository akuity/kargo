package telemetry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestSetTraceParentAnnotation_tracingOff(t *testing.T) {
	// Not parallel: reads global state other tests change.
	f := testFreight()
	SetTraceParentAnnotation(context.Background(), f)
	require.Empty(t, f.Annotations)
}

func TestCreationLink(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	tracer := otel.Tracer("test")

	ctx, create := tracer.Start(context.Background(), "Create Freight")
	f := testFreight()
	SetTraceParentAnnotation(ctx, f)
	create.End()
	require.Contains(t, f.Annotations, kargoapi.AnnotationKeyTraceParent)

	ctx, patch := tracer.Start(context.Background(), "Reconcile Stage")
	LinkCreation(ctx, f, LinkFreightCreated)
	patch.End()

	spans := ended()
	require.Len(t, spans, 2)
	links := spans[1].Links()
	require.Len(t, links, 1)
	require.Equal(t, create.SpanContext().TraceID(), links[0].SpanContext.TraceID())
	require.Equal(t, create.SpanContext().SpanID(), links[0].SpanContext.SpanID())
	require.Contains(t, links[0].Attributes, LinkKey.String(LinkFreightCreated))
	require.Contains(t, links[0].Attributes, FreightKey.String("abc123"))

	// No annotation, an unparsable one or no object: no link.
	_, ok := CreationLink(&kargoapi.Freight{}, LinkFreightCreated)
	require.False(t, ok)
	_, ok = CreationLink(
		&kargoapi.Freight{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{kargoapi.AnnotationKeyTraceParent: "nope"},
		}},
		LinkFreightCreated,
	)
	require.False(t, ok)
	_, ok = LinkFromAnnotation(nil, kargoapi.AnnotationKeyTraceParent)
	require.False(t, ok)

	// A span that isn't recording gets no link.
	LinkCreation(context.Background(), f, LinkFreightCreated)
	require.Empty(t, ended()[2:])
}

func TestLinks_categoryNotEnabled(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	tracer := otel.Tracer("test")
	// Annotations written while links were on.
	ctx, create := tracer.Start(context.Background(), "Create Freight")
	f := testFreight()
	SetTraceParentAnnotation(ctx, f)
	refreshTP := RefreshTraceParent(ctx, "t1")
	create.End()
	require.Contains(t, f.Annotations, kargoapi.AnnotationKeyTraceParent)
	require.NotEmpty(t, refreshTP)
	wh := &kargoapi.Warehouse{ObjectMeta: metav1.ObjectMeta{
		Namespace: "smoke",
		Name:      "wh",
		Annotations: map[string]string{
			kargoapi.AnnotationKeyRefresh:            "t1",
			kargoapi.AnnotationKeyRefreshTraceParent: refreshTP,
		},
	}}

	// links is off by default.
	telemetrytest.SetCategories(t, "default")
	ctx, span := tracer.Start(context.Background(), "Reconcile")
	defer span.End()
	t.Run("TraceParent is not gated", func(t *testing.T) {
		require.NotEmpty(t, TraceParent(ctx))
	})
	t.Run("SetTraceParentAnnotation", func(t *testing.T) {
		obj := testFreight()
		SetTraceParentAnnotation(ctx, obj)
		require.Empty(t, obj.Annotations)
	})
	t.Run("RefreshTraceParent", func(t *testing.T) {
		require.Empty(t, RefreshTraceParent(ctx, "t2"))
	})
	t.Run("LinkFromAnnotation and CreationLink", func(t *testing.T) {
		_, ok := LinkFromAnnotation(f, kargoapi.AnnotationKeyTraceParent)
		require.False(t, ok)
		_, ok = CreationLink(f, LinkFreightCreated)
		require.False(t, ok)
		// Nothing is computed for a link that won't be added.
		require.Zero(t, testing.AllocsPerRun(10, func() {
			_, _ = CreationLink(f, LinkFreightCreated)
		}))
	})
	t.Run("LinkCreation and LinkRefresh", func(t *testing.T) {
		reconcileCtx, reconcile := tracer.Start(context.Background(), "Reconcile")
		LinkCreation(reconcileCtx, f, LinkFreightCreated)
		LinkRefresh(reconcileCtx, wh)
		require.Zero(t, testing.AllocsPerRun(10, func() {
			LinkCreation(reconcileCtx, f, LinkFreightCreated)
			LinkRefresh(reconcileCtx, wh)
		}))
		reconcile.End()
		spans := ended()
		require.Empty(t, spans[len(spans)-1].Links())
	})
}

func TestTraceParent_unsampled(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	telemetrytest.UseTracerProvider(
		t,
		sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample())),
	)
	ctx, span := otel.Tracer("test").Start(context.Background(), "unsampled")
	defer span.End()
	// An unsampled span is never exported, so nothing records it.
	require.Empty(t, TraceParent(ctx))
	f := testFreight()
	SetTraceParentAnnotation(ctx, f)
	require.Empty(t, f.Annotations)
}

func TestLinkRefresh(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	ctx, requester := StartSpan(context.Background(), otel.Tracer("test"), "Refresh")
	tp := RefreshTraceParent(ctx, "t1")
	requester.End()
	require.Contains(t, tp, ";refresh=t1")
	// Without a recording span, nothing to bind.
	require.Empty(t, RefreshTraceParent(context.Background(), "t1"))

	link := func(refresh string) int {
		wh := &kargoapi.Warehouse{ObjectMeta: metav1.ObjectMeta{
			Namespace: "smoke",
			Name:      "wh",
			Annotations: map[string]string{
				kargoapi.AnnotationKeyRefresh:            refresh,
				kargoapi.AnnotationKeyRefreshTraceParent: tp,
			},
		}}
		reconcileCtx, span := StartSpan(context.Background(), otel.Tracer("test"), "Reconcile")
		LinkRefresh(reconcileCtx, wh)
		span.End()
		spans := ended()
		return len(spans[len(spans)-1].Links())
	}
	// The refresh the trace context is bound to is linked to...
	require.Equal(t, 1, link("t1"))
	// ...a later one, requested untraced, is not.
	require.Equal(t, 0, link("t2"))
	// Nor is one without a trace context, or with an unparsable one.
	tp = ""
	require.Equal(t, 0, link("t1"))
	tp = "nope;refresh=t1"
	require.Equal(t, 0, link("t1"))
	// No recording span, or no object: no link.
	LinkRefresh(context.Background(), &kargoapi.Warehouse{})
	LinkRefresh(ctx, nil)
}

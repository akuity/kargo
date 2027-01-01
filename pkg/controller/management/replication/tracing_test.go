package replication

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestReconcile_tracing(t *testing.T) {
	kinds := []struct {
		name    string
		fixture reconcilerTestFixture
	}{
		{name: "Secret", fixture: secretFixture()},
		{name: "ConfigMap", fixture: configMapFixture()},
	}
	testCases := []struct {
		name   string
		getErr error
		status codes.Code
	}{
		{
			name:   "error getting the source",
			getErr: errors.New("something went wrong"),
			status: codes.Error,
		},
		{
			// A canceled context is not the span's error.
			name:   "canceled",
			getErr: context.Canceled,
		},
		{
			name: "source not found",
		},
	}
	for _, kind := range kinds {
		for _, testCase := range testCases {
			t.Run(kind.name+"/"+testCase.name, func(t *testing.T) {
				// Not parallel: installs a global tracer provider.
				ended := telemetrytest.RecordSpans(t)
				var getCtx context.Context
				c := fake.NewClientBuilder().
					WithScheme(testScheme(t)).
					WithInterceptorFuncs(interceptor.Funcs{
						Get: func(
							ctx context.Context,
							c client.WithWatch,
							key client.ObjectKey,
							obj client.Object,
							opts ...client.GetOption,
						) error {
							getCtx = ctx
							if testCase.getErr != nil {
								return testCase.getErr
							}
							return c.Get(ctx, key, obj, opts...)
						},
					}).
					Build()
				_, err := doReconcile(t, reconcilerForTest(c, kind.fixture))
				require.ErrorIs(t, err, testCase.getErr)
				span := telemetrytest.EndedSpan(t, ended(), "Reconcile shared "+kind.name)
				require.Equal(t, testCase.status, span.Status().Code)
				attrs := telemetry.AttributesFromContext(getCtx)
				require.Contains(t, attrs, telemetry.KindKey.String(kind.name))
				require.Subset(t, span.Attributes(), attrs)
				// Spans under the reconcile are its children.
				require.Equal(t, span.SpanContext(), trace.SpanContextFromContext(getCtx))
				if kind.name == "Secret" {
					// Secret names are never recorded.
					for _, attr := range append(span.Attributes(), attrs...) {
						require.NotContains(t, attr.Value.String(), testResourceName)
					}
				}
			})
		}
	}
}

func TestReconcile_tracing_secretNameInError(t *testing.T) {
	errBoom := errors.New("something went wrong")
	f := secretFixture()
	src := withFinalizer(withAnnotation(f.newSrc()))
	testCases := []struct {
		name    string
		objects []client.Object
		funcs   interceptor.Funcs
	}{
		{
			name:    "error creating a replica",
			objects: []client.Object{src},
			funcs: interceptor.Funcs{
				Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
					return errBoom
				},
			},
		},
		{
			name:    "error updating a replica",
			objects: []client.Object{f.withUpdatedData(src), f.newReplica(testProject1, src)},
			funcs: interceptor.Funcs{
				Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
					return errBoom
				},
			},
		},
		{
			name:    "error deleting a replica",
			objects: []client.Object{f.withDeletion(src), f.newReplica(testProject1, src)},
			funcs: interceptor.Funcs{
				Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
					return errBoom
				},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Not parallel: installs a global tracer provider.
			ended := telemetrytest.RecordSpans(t)
			c := fake.NewClientBuilder().
				WithScheme(testScheme(t)).
				WithObjects(project(testProject1)).
				WithObjects(testCase.objects...).
				WithInterceptorFuncs(testCase.funcs).
				Build()
			_, err := doReconcile(t, reconcilerForTest(c, f))
			require.ErrorIs(t, err, errBoom)
			span := telemetrytest.EndedSpan(t, ended(), "Reconcile shared Secret")
			require.Equal(t, codes.Error, span.Status().Code)
			require.NotContains(t, span.Status().Description, testResourceName)
			require.NotEmpty(t, span.Events())
			for _, spanEvent := range span.Events() {
				for _, attr := range spanEvent.Attributes {
					require.NotContains(t, attr.Value.String(), testResourceName)
				}
			}
		})
	}
}

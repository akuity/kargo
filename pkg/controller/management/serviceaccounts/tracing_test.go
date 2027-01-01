package serviceaccounts

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestReconcile_tracing(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	attrs := []attribute.KeyValue{
		telemetry.KindKey.String("ServiceAccount"),
		telemetry.NameKey.String("x"),
		telemetry.NamespaceAttribute("kargo"),
	}
	testCases := []struct {
		name   string
		getErr error
		status codes.Code
	}{
		{
			name:   "error getting the ServiceAccount",
			getErr: errors.New("something went wrong"),
			status: codes.Error,
		},
		{
			// A canceled context is not the span's error.
			name:   "canceled",
			getErr: context.Canceled,
		},
		{
			name: "ServiceAccount not found",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Not parallel: installs a global tracer provider.
			ended := telemetrytest.RecordSpans(t)
			var getCtx context.Context
			c := fake.NewClientBuilder().
				WithScheme(scheme).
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
			r := newReconciler(c, ReconcilerConfig{KargoNamespace: "kargo"})
			_, err := r.Reconcile(t.Context(), ctrl.Request{
				NamespacedName: types.NamespacedName{Namespace: "kargo", Name: "x"},
			})
			require.ErrorIs(t, err, testCase.getErr)
			span := telemetrytest.EndedSpan(t, ended(), "Reconcile ServiceAccount")
			require.Equal(t, testCase.status, span.Status().Code)
			require.Subset(t, span.Attributes(), attrs)
			// Spans under the reconcile are its children and carry its objects.
			require.Equal(t, span.SpanContext(), trace.SpanContextFromContext(getCtx))
			require.Subset(t, telemetry.AttributesFromContext(getCtx), attrs)
		})
	}
}

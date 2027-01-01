package dbsync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestReconcile_tracing(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	errBoom := errors.New("something went wrong")
	kinds := []struct {
		name  string
		key   client.ObjectKey
		attrs []attribute.KeyValue
	}{
		{
			name:  "Project",
			key:   client.ObjectKey{Name: "smoke"},
			attrs: []attribute.KeyValue{telemetry.ProjectKey.String("smoke")},
		},
		{
			name: "Stage",
			key:  client.ObjectKey{Namespace: "smoke", Name: "dev"},
			attrs: []attribute.KeyValue{
				telemetry.ProjectKey.String("smoke"),
				telemetry.StageKey.String("dev"),
			},
		},
		{
			name: "Promotion",
			key:  client.ObjectKey{Namespace: "smoke", Name: "dev.1"},
			attrs: []attribute.KeyValue{
				telemetry.ProjectKey.String("smoke"),
				telemetry.PromotionKey.String("dev.1"),
			},
		},
	}
	testCases := []struct {
		name      string
		absent    bool
		readErr   error
		syncErr   error
		deleteErr error
		status    codes.Code
	}{
		{name: "synced"},
		{name: "deleted", absent: true},
		{name: "read error", readErr: errBoom, status: codes.Error},
		{name: "sync error", syncErr: errBoom, status: codes.Error},
		{name: "delete error", absent: true, deleteErr: errBoom, status: codes.Error},
		{
			// The retry finds the Stage once its own syncer records it.
			name:    "Stage not mirrored yet",
			syncErr: fmt.Errorf("error syncing: %w", database.ErrNotMirrored),
		},
		{
			// A canceled context is not the span's error.
			name:    "canceled",
			readErr: context.Canceled,
		},
	}
	for _, kind := range kinds {
		for _, testCase := range testCases {
			t.Run(kind.name+"/"+testCase.name, func(t *testing.T) {
				// Not parallel: installs a global tracer provider.
				ended := telemetrytest.RecordSpans(t)
				s := &fakeSyncer{
					project:   kind.name == "Project",
					promotion: kind.name == "Promotion",
					syncErr:   testCase.syncErr,
					deleteErr: testCase.deleteErr,
				}
				var getCtx context.Context
				builder := fake.NewClientBuilder().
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
							if testCase.readErr != nil {
								return testCase.readErr
							}
							return c.Get(ctx, key, obj, opts...)
						},
					})
				if !testCase.absent {
					obj := s.NewObject()
					obj.SetNamespace(kind.key.Namespace)
					obj.SetName(kind.key.Name)
					builder.WithObjects(obj)
				}
				_, err := newReconciler(builder.Build(), s).Reconcile(
					t.Context(),
					reconcile.Request{NamespacedName: kind.key},
				)
				require.ErrorIs(t, err, cmp.Or(testCase.readErr, testCase.syncErr, testCase.deleteErr))
				span := telemetrytest.EndedSpan(t, ended(), "Sync "+kind.name)
				require.Equal(t, testCase.status, span.Status().Code)
				require.Subset(t, span.Attributes(), kind.attrs)
				// Spans under the sync are its children and carry its objects.
				require.Equal(t, span.SpanContext(), trace.SpanContextFromContext(getCtx))
				require.Subset(t, telemetry.AttributesFromContext(getCtx), kind.attrs)
			})
		}
	}
}

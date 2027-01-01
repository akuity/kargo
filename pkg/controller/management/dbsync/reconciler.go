package dbsync

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"go.opentelemetry.io/otel"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/akuity/kargo/pkg/controller/management/dbsync/internal/syncapi"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/reconciler"
	"github.com/akuity/kargo/pkg/telemetry"
)

// syncTimeout bounds one reconcile, so a blocked query or an unreachable
// database fails the key for retry with backoff instead of holding a worker
// indefinitely.
const syncTimeout = 5 * time.Second

// tracer is the instrumentation scope under which this package's spans
// are recorded.
var tracer = otel.Tracer("github.com/akuity/kargo/pkg/controller/management/dbsync")

// newReconciler returns the reconcile function shared by every mirrored kind.
// It is handed only a key, whichever source pushed it, reads the object fresh
// and upserts its row, or deletes the row once Kubernetes confirms the object
// is gone.
func newReconciler(reader client.Reader, syncer syncapi.Syncer) reconciler.Func[reconcile.Request] {
	return func(ctx context.Context, req reconcile.Request) (_ reconciler.Result, err error) {
		ctx, cancel := context.WithTimeout(ctx, syncTimeout)
		defer cancel()
		obj := syncer.NewObject()
		obj.SetName(req.Name)
		obj.SetNamespace(req.Namespace)
		objKind := reflect.TypeOf(obj).Elem().Name()
		ctx = telemetry.ContextWithAttributes(
			ctx,
			telemetry.ObjectAttributes(obj)...,
		)
		ctx, span := telemetry.StartSpan(ctx, tracer, "Sync "+objKind)
		defer func() {
			if !errors.Is(err, database.ErrNotMirrored) {
				telemetry.RecordErrorCtx(ctx, span, err)
			}
			span.End()
		}()
		if err = reader.Get(ctx, req.NamespacedName, obj); err != nil {
			if !apierrors.IsNotFound(err) {
				return reconciler.Result{}, fmt.Errorf("error reading object to sync: %w", err)
			}
			return reconciler.Result{}, syncer.Delete(ctx, req.NamespacedName)
		}
		return reconciler.Result{}, syncer.Sync(ctx, obj)
	}
}

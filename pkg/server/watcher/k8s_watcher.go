package watcher

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

type storageEventsWatcherK8s[T any] struct {
	watcher watch.Interface
}

func (s *storageEventsWatcherK8s[T]) Stop() {
	s.watcher.Stop()
}
func (s *storageEventsWatcherK8s[T]) ResultChan() <-chan watch.Event {
	return s.watcher.ResultChan()
}

// ErrorFromEvent maps Kubernetes watch.Error events into client-visible
// errors that watch handlers can return or stream.
func (s *storageEventsWatcherK8s[T]) ErrorFromEvent(e watch.Event) error {
	if e.Type != watch.Error {
		return nil
	}

	status, ok := e.Object.(*metav1.Status)
	if !ok {
		return connect.NewError(
			connect.CodeUnknown,
			fmt.Errorf("watch error: unexpected object type %T", e.Object),
		)
	}

	message := status.Message
	if message == "" {
		message = string(status.Reason)
	}
	if status.Code == http.StatusGone || status.Reason == metav1.StatusReasonExpired {
		return connect.NewError(
			connect.CodeOutOfRange,
			fmt.Errorf("watch resource version expired: %s", message),
		)
	}
	return connect.NewError(
		connect.CodeUnknown,
		fmt.Errorf("watch error: %s", message),
	)
}

// ObjectFromEvent converts a watch event's object to the target type.
// It handles both unstructured objects (from real clients) and typed objects
// (from fake clients in tests). Returns the converted object and true if
// successful, or the zero value and false if conversion failed.
func (s *storageEventsWatcherK8s[T]) ObjectFromEvent(ctx context.Context, e watch.Event) (T, bool) {
	logger := logging.LoggerFromContext(ctx)

	var obj T
	switch o := e.Object.(type) {
	case *unstructured.Unstructured:
		// Handle unstructured objects (from real client)
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &obj); err != nil {
			logger.Error(err, "failed to convert from unstructured")
			return obj, false
		}
	default:
		// Handle typed objects (from fake client in tests)
		typed, ok := e.Object.(T)
		if !ok {
			logger.Error(
				fmt.Errorf("unexpected object type: %T", e.Object),
				"failed to convert watch event object",
			)
			return obj, false
		}
		obj = typed
	}
	return obj, true
}

func (s *storageEventsWatcherK8s[T]) EventType(e watch.Event) watch.EventType {
	return e.Type
}

// Assertion that K8s watcher implements the interface
var _ StorageEventsWatcher[any, watch.Event] = (*storageEventsWatcherK8s[any])(nil)

// TODO: review that when switching types to DB
func WatchK8sResources[T any](
	ctx context.Context,
	cl kubernetes.Client,
	list client.ObjectList,
	listOpts ...client.ListOption,
) (StorageEventsWatcher[T, watch.Event], error) {
	w, err := cl.Watch(
		ctx,
		list,
		listOpts...,
	)
	if err != nil {
		return nil, err
	}
	return &storageEventsWatcherK8s[T]{watcher: w}, nil
}

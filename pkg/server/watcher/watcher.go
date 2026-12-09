package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/akuity/kargo/pkg/logging"
)

type StorageEventsWatcher[T any, Event any] interface {
	Stop()
	ResultChan() <-chan Event

	ErrorFromEvent(Event) error
	ObjectFromEvent(context.Context, Event) (T, bool)
	EventType(Event) watch.EventType
}

// SetSSEHeaders configures the standard headers for Server-Sent Events (SSE)
// streaming on a gin context.
func SetSSEHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // Disable proxy buffering
	c.Writer.Flush()
}

// WatchEvent represents a watch event in an SSE stream. It contains the event
// type (ADDED, MODIFIED, DELETED) and the object that was affected.
type WatchEvent[T any] struct {
	Type   string `json:"type"`
	Object T      `json:"object"`
}

// SendSSEWatchStartError sends startup watch errors that are part of the watch
// protocol as SSE error events. It returns true when the error was handled.
func SendSSEWatchStartError(c *gin.Context, err error) bool {
	watchErr := errorFromWatchStartError(err)
	if connect.CodeOf(watchErr) != connect.CodeOutOfRange {
		return false
	}
	SetSSEHeaders(c)
	sendSSEWatchError(c, watchErr)
	return true
}

func WatchResources[T any, Event any](
	c *gin.Context,
	watcher StorageEventsWatcher[T, Event],
	filter func(T) bool,
) {
	ctx := c.Request.Context()
	logger := logging.LoggerFromContext(ctx)

	defer watcher.Stop()

	keepaliveTicker := time.NewTicker(30 * time.Second)
	defer keepaliveTicker.Stop()

	SetSSEHeaders(c)

	for {
		select {
		case <-ctx.Done():
			logger.Debug("watch context done", "error", ctx.Err())
			return

		case <-keepaliveTicker.C:
			if !writeSSEKeepalive(c) {
				return
			}

		case e, ok := <-watcher.ResultChan():
			if !ok {
				logger.Debug("watch channel closed")
				return
			}

			if !convertAndSendWatchEventFiltered(c, watcher, e, filter) {
				return
			}
		}
	}
}

// errorFromWatchStartError maps startup failures from Kubernetes Watch calls
// into the same Connect errors used for watch.Error events.
func errorFromWatchStartError(err error) error {
	if err == nil {
		return nil
	}
	if !apierrors.IsResourceExpired(err) {
		return err
	}
	return connect.NewError(
		connect.CodeOutOfRange,
		fmt.Errorf("watch resource version expired: %s", err.Error()),
	)
}

// sendSSEWatchError sends a watch error as an SSE error event. Watch endpoints
// may have already sent response headers, so HTTP status codes are no longer a
// reliable way to report expired resource versions after streaming begins.
func sendSSEWatchError(c *gin.Context, err error) {
	logger := logging.LoggerFromContext(c.Request.Context())

	message := err.Error()
	if connectErr, ok := errors.AsType[*connect.Error](err); ok {
		message = connectErr.Message()
	}

	event := struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{
		Code:    connect.CodeOf(err).String(),
		Message: message,
	}
	data, marshalErr := json.Marshal(event)
	if marshalErr != nil {
		logger.Error(marshalErr, "failed to marshal watch error event")
		return
	}
	if _, writeErr := fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", data); writeErr != nil {
		logger.Debug("failed to write watch error event", "error", writeErr)
		return
	}
	c.Writer.Flush()
}

// convertAndSendWatchEventFiltered converts a watch event's object to the target type
// and sends it as an SSE event. It handles both unstructured objects (from real
// clients) and typed objects (from fake clients in tests). Returns true if the
// caller should continue processing (including on conversion errors), false if
// the watch should be terminated (write failure or a watch.Error event).
// Only sends events for objects for which filter evaluates to "true", see filteredWatchEventType
func convertAndSendWatchEventFiltered[T any, Event any](
	c *gin.Context,
	watcher StorageEventsWatcher[T, Event],
	e Event,
	filter func(T) bool,
) bool {
	if err := watcher.ErrorFromEvent(e); err != nil {
		sendSSEWatchError(c, err)
		return false
	}
	obj, ok := watcher.ObjectFromEvent(c.Request.Context(), e)
	if !ok {
		return true // continue processing, don't terminate watch
	}

	eventType := watcher.EventType(e)
	var send bool
	if filter != nil {
		// If filter is "true", eventType is unchanged
		eventType, send = filteredWatchEventType(eventType, filter(obj))
		if !send {
			return true
		}
	}
	return sendSSEWatchEvent(c, eventType, obj)
}

// filteredWatchEventType returns the event type to send for a client-side
// filtered watch event. Kubernetes server-side selectors send a DELETED event
// when a previously matching object is modified so it no longer matches; this
// helper mirrors that behavior for filters we must evaluate in-process.
//
// Because we hold no per-client matched set, we cannot tell whether a
// non-matching MODIFIED object previously matched, so we emit a synthetic
// DELETED for every non-matching MODIFIED event — including objects the client
// never received an ADDED for. This over-emits DELETEs relative to a real
// server-side selector, but a DELETE for an object the client is not tracking
// is a harmless no-op. Achieving exact fidelity would require tracking sent
// object identities per client, which is not worth the complexity here.
func filteredWatchEventType(eventType watch.EventType, matches bool) (watch.EventType, bool) {
	if matches {
		return eventType, true
	}
	if eventType == watch.Modified {
		return watch.Deleted, true
	}
	return "", false
}

// sendSSEWatchEvent sends an object as an SSE watch event. Returns true if
// the caller should continue processing, false if the watch should be
// terminated (write failure).
func sendSSEWatchEvent[T any](c *gin.Context, eventType watch.EventType, obj T) bool {
	logger := logging.LoggerFromContext(c.Request.Context())

	event := WatchEvent[T]{
		Type:   string(eventType),
		Object: obj,
	}

	data, err := json.Marshal(event)
	if err != nil {
		logger.Error(err, "failed to marshal event")
		return true // continue processing, don't terminate watch
	}

	// Write as SSE event (format: data: <json>\n\n)
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
		logger.Debug("failed to write event", "error", err)
		return false // terminate watch
	}

	c.Writer.Flush()
	return true // continue processing
}

// writeSSEKeepalive writes a keepalive comment to keep the SSE connection
// alive. Returns true if successful, false if the write failed.
func writeSSEKeepalive(c *gin.Context) bool {
	if _, err := c.Writer.Write([]byte(": keepalive\n\n")); err != nil {
		logger := logging.LoggerFromContext(c.Request.Context())
		logger.Debug("failed to write keepalive", "error", err)
		return false
	}
	c.Writer.Flush()
	return true
}

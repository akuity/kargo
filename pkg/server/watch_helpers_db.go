package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"k8s.io/apimachinery/pkg/watch"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dbstorage"
)

// freightNextLister lists the Freight of a Project that changed after the time
// a continue token stands for, returning the token to continue from.
type freightNextLister interface {
	ListFreightNext(
		ctx context.Context,
		project string,
		continueToken string,
	) ([]kargoapi.Freight, string, error)
}

// freightDBWatchEvent is an event of a storageEventsWatcherFreightDB. Err is
// set for watch.Error events only; Object is set for all the others.
type freightDBWatchEvent struct {
	Type   watch.EventType
	Object *kargoapi.Freight
	Err    error
}

// storageEventsWatcherFreightDB watches the Freight of a Project kept in the
// database by polling it for Freight that changed since the last poll. Freight
// created after the continue token's time is reported ADDED and other changed
// Freight MODIFIED. Deletions are not reported. A failed poll is reported as a
// watch.Error event, after which the watch ends.
type storageEventsWatcherFreightDB struct {
	lister   freightNextLister
	project  string
	interval time.Duration
	events   chan freightDBWatchEvent
	cancel   context.CancelFunc

	// continueToken and since are the token to poll from and the time it stands
	// for. They are only used by the polling goroutine.
	continueToken string
	since         time.Time
}

// newStorageEventsWatcherFreightDB starts watching the Freight of the Project
// that changed after the time continueToken stands for, polling every
// interval. The first poll is made right away. The watch ends when ctx is done
// or Stop is called.
func newStorageEventsWatcherFreightDB(
	ctx context.Context,
	lister freightNextLister,
	project string,
	continueToken string,
	interval time.Duration,
) (*storageEventsWatcherFreightDB, error) {
	since, err := continueTokenTime(continueToken)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &storageEventsWatcherFreightDB{
		lister:        lister,
		project:       project,
		interval:      interval,
		events:        make(chan freightDBWatchEvent),
		cancel:        cancel,
		continueToken: continueToken,
		since:         since,
	}
	go w.run(ctx)
	return w, nil
}

// continueTokenTime returns the time a continue token of the database storage
// stands for: microseconds since the Unix epoch.
func continueTokenTime(continueToken string) (time.Time, error) {
	micros, err := strconv.ParseInt(continueToken, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf(
			"error parsing continue token %q: %w",
			continueToken,
			err,
		)
	}
	return time.UnixMicro(micros), nil
}

func (w *storageEventsWatcherFreightDB) run(ctx context.Context) {
	defer close(w.events)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		if !w.poll(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// poll sends an event for each piece of Freight changed since the last poll
// and advances the continue token. It reports whether polling should go on.
func (w *storageEventsWatcherFreightDB) poll(ctx context.Context) bool {
	freight, continueToken, err := w.lister.ListFreightNext(
		ctx,
		w.project,
		w.continueToken,
	)
	if err != nil {
		if ctx.Err() == nil {
			w.send(ctx, freightDBWatchEvent{Type: watch.Error, Err: err})
		}
		return false
	}
	for i := range freight {
		eventType := watch.Modified
		if freight[i].CreationTimestamp.After(w.since) {
			eventType = watch.Added
		}
		if !w.send(ctx, freightDBWatchEvent{
			Type:   eventType,
			Object: &freight[i],
		}) {
			return false
		}
	}
	since, err := continueTokenTime(continueToken)
	if err != nil {
		w.send(ctx, freightDBWatchEvent{Type: watch.Error, Err: err})
		return false
	}
	w.continueToken = continueToken
	w.since = since
	return true
}

// send sends an event, unless the watch ends first. It reports whether the
// event was sent.
func (w *storageEventsWatcherFreightDB) send(
	ctx context.Context,
	e freightDBWatchEvent,
) bool {
	select {
	case <-ctx.Done():
		return false
	case w.events <- e:
		return true
	}
}

func (w *storageEventsWatcherFreightDB) Stop() {
	w.cancel()
}

func (w *storageEventsWatcherFreightDB) ResultChan() <-chan freightDBWatchEvent {
	return w.events
}

// ErrorFromEvent maps watch.Error events into client-visible errors that watch
// handlers can return or stream.
func (w *storageEventsWatcherFreightDB) ErrorFromEvent(e freightDBWatchEvent) error {
	if e.Type != watch.Error {
		return nil
	}
	if e.Err == nil {
		return connect.NewError(connect.CodeUnknown, errors.New("watch error"))
	}
	if _, ok := errors.AsType[*connect.Error](e.Err); ok {
		return e.Err
	}

	var continueErr *dbstorage.ContinueTokenError
	if errors.Is(e.Err, continueErr) {
		return connect.NewError(
			connect.CodeOutOfRange,
			fmt.Errorf("watch resource version expired: %w", e.Err),
		)
	}
	return connect.NewError(
		connect.CodeUnknown,
		fmt.Errorf("watch error: %w", e.Err),
	)
}

func (w *storageEventsWatcherFreightDB) ObjectFromEvent(
	_ context.Context,
	e freightDBWatchEvent,
) (*kargoapi.Freight, bool) {
	return e.Object, e.Object != nil
}

func (w *storageEventsWatcherFreightDB) EventType(e freightDBWatchEvent) watch.EventType {
	return e.Type
}

// Assertion that the database watcher implements the interface
var _ storageEventsWatcher[*kargoapi.Freight, freightDBWatchEvent] = (*storageEventsWatcherFreightDB)(nil)

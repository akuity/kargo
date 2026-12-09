package watcher

// This file defines a StorageEventsWatcher using freightstore.
// Some patterns could be useful to implement watchers for other database resources,
// but this implementation is speficically for freight and doesn't try to be generic.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"k8s.io/apimachinery/pkg/watch"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore"
)

func WatchFreightEvents(
	ctx context.Context,
	storageClient freightNextLister,
	project string,
	resourceVersion string,
) StorageEventsWatcher[*kargoapi.Freight, freightstore.FreightDBWatchEvent] {
	return newStorageEventsWatcherFreightDB(
		ctx,
		storageClient,
		project,
		resourceVersion,
		5*time.Second)
}

// freightNextLister lists the Freight of a Project that changed after the time
// a continue token stands for, returning the token to continue from.
type freightNextLister interface {
	ListFreightWatch(
		ctx context.Context,
		project string,
		continueToken string,
	) ([]freightstore.FreightDBWatchEvent, string, error)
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
	events   chan freightstore.FreightDBWatchEvent
	cancel   context.CancelFunc

	// continueToken and since are the token to poll from and the time it stands
	// for. They are only used by the polling goroutine.
	continueToken string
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
) *storageEventsWatcherFreightDB {
	ctx, cancel := context.WithCancel(ctx)
	w := &storageEventsWatcherFreightDB{
		lister:        lister,
		project:       project,
		interval:      interval,
		events:        make(chan freightstore.FreightDBWatchEvent),
		cancel:        cancel,
		continueToken: continueToken,
	}
	go w.run(ctx)
	return w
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
	events, continueToken, err := w.lister.ListFreightWatch(
		ctx,
		w.project,
		w.continueToken,
	)
	if err != nil {
		if ctx.Err() == nil {
			w.send(ctx, freightstore.FreightDBWatchEvent{Type: watch.Error, Err: err})
		}
		return false
	}
	for _, event := range events {
		if !w.send(ctx, event) {
			return false
		}
	}
	w.continueToken = continueToken
	return true
}

// send sends an event, unless the watch ends first. It reports whether the
// event was sent.
func (w *storageEventsWatcherFreightDB) send(
	ctx context.Context,
	e freightstore.FreightDBWatchEvent,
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

func (w *storageEventsWatcherFreightDB) ResultChan() <-chan freightstore.FreightDBWatchEvent {
	return w.events
}

// ErrorFromEvent maps watch.Error events into client-visible errors that watch
// handlers can return or stream.
func (w *storageEventsWatcherFreightDB) ErrorFromEvent(e freightstore.FreightDBWatchEvent) error {
	if e.Type != watch.Error {
		return nil
	}
	if e.Err == nil {
		return connect.NewError(connect.CodeUnknown, errors.New("watch error"))
	}
	if _, ok := errors.AsType[*connect.Error](e.Err); ok {
		return e.Err
	}

	if _, ok := errors.AsType[*freightstore.ContinueTokenError](e.Err); ok {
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
	e freightstore.FreightDBWatchEvent,
) (*kargoapi.Freight, bool) {
	return e.Object, e.Object != nil
}

func (w *storageEventsWatcherFreightDB) EventType(e freightstore.FreightDBWatchEvent) watch.EventType {
	return e.Type
}

// Assertion that the database watcher implements the interface
var _ StorageEventsWatcher[*kargoapi.Freight, freightstore.FreightDBWatchEvent] = (*storageEventsWatcherFreightDB)(nil)

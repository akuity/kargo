package watcher

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database/freightstore"
)

// freightNextResult is one result of a fakeFreightNextLister.
type freightNextResult struct {
	events        []freightstore.FreightDBWatchEvent
	continueToken string
	err           error
}

// fakeFreightNextLister returns its results in order, then no Freight and the
// token it is called with. It records the continue tokens it is called with.
type fakeFreightNextLister struct {
	mu      sync.Mutex
	results []freightNextResult
	tokens  []string
}

func (f *fakeFreightNextLister) ListFreightWatch(
	_ context.Context,
	_ string,
	continueToken string,
) ([]freightstore.FreightDBWatchEvent, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, continueToken)
	if len(f.results) == 0 {
		return nil, continueToken, nil
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result.events, result.continueToken, result.err
}

func (f *fakeFreightNextLister) calledTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}

func receiveFreightDBEvent(
	t *testing.T,
	w *storageEventsWatcherFreightDB,
) (freightstore.FreightDBWatchEvent, bool) {
	t.Helper()
	select {
	case e, ok := <-w.ResultChan():
		return e, ok
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watch event")
		return freightstore.FreightDBWatchEvent{}, false
	}
}

// requireFreightDBEvent receives the next event and requires it to be the
// given one, carrying the very same Freight.
func requireFreightDBEvent(
	t *testing.T,
	w *storageEventsWatcherFreightDB,
	want freightstore.FreightDBWatchEvent,
) {
	t.Helper()
	e, ok := receiveFreightDBEvent(t, w)
	require.True(t, ok)
	require.NoError(t, w.ErrorFromEvent(e))
	require.Equal(t, want.Type, w.EventType(e))
	obj, ok := w.ObjectFromEvent(context.Background(), e)
	require.True(t, ok)
	require.Same(t, want.Object, obj)
}

func testFreight(name string, uid types.UID) *kargoapi.Freight {
	return &kargoapi.Freight{ObjectMeta: metav1.ObjectMeta{Name: name, UID: uid}}
}

func Test_newStorageEventsWatcherFreightDB(t *testing.T) {
	t.Parallel()

	const seedToken = "1000"
	const nextToken = "2000"

	// The deleted and re-created Freight share a name, but not a UID.
	updatedEvent := freightstore.FreightDBWatchEvent{
		Type:   watch.Modified,
		Object: testFreight("updated", "uid-updated"),
	}
	deletedEvent := freightstore.FreightDBWatchEvent{
		Type:   watch.Deleted,
		Object: testFreight("recreated", "uid-deleted"),
	}
	recreatedEvent := freightstore.FreightDBWatchEvent{
		Type:   watch.Added,
		Object: testFreight("recreated", "uid-recreated"),
	}
	createdEvent := freightstore.FreightDBWatchEvent{
		Type:   watch.Added,
		Object: testFreight("created", "uid-created"),
	}

	testCases := []struct {
		name    string
		results []freightNextResult
		assert  func(*testing.T, *fakeFreightNextLister, *storageEventsWatcherFreightDB)
	}{
		{
			name: "events are sent in the order listed",
			results: []freightNextResult{{
				// Freight deleted and created again under the same name must
				// reach the client deleted first, or the client drops it
				events: []freightstore.FreightDBWatchEvent{
					updatedEvent,
					deletedEvent,
					recreatedEvent,
					createdEvent,
				},
				continueToken: nextToken,
			}},
			assert: func(
				t *testing.T,
				lister *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
			) {
				requireFreightDBEvent(t, w, updatedEvent)
				requireFreightDBEvent(t, w, deletedEvent)
				requireFreightDBEvent(t, w, recreatedEvent)
				requireFreightDBEvent(t, w, createdEvent)

				// The next polls continue from the returned tokens
				require.Eventually(t, func() bool {
					return len(lister.calledTokens()) >= 3
				}, 5*time.Second, time.Millisecond)
				tokens := lister.calledTokens()
				require.Equal(t, seedToken, tokens[0])
				require.Equal(t, nextToken, tokens[1])
				require.Equal(t, nextToken, tokens[2])
			},
		},
		{
			name: "token returned with no Freight is used",
			results: []freightNextResult{
				{continueToken: nextToken},
				{
					events:        []freightstore.FreightDBWatchEvent{deletedEvent},
					continueToken: nextToken,
				},
			},
			assert: func(
				t *testing.T,
				lister *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
			) {
				requireFreightDBEvent(t, w, deletedEvent)
				tokens := lister.calledTokens()
				require.Equal(t, nextToken, tokens[1])
			},
		},
		{
			name:    "list error",
			results: []freightNextResult{{err: errors.New("connection refused")}},
			assert: func(
				t *testing.T,
				_ *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
			) {
				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Error, w.EventType(e))
				watchErr := w.ErrorFromEvent(e)
				require.Equal(t, connect.CodeUnknown, connect.CodeOf(watchErr))
				require.ErrorContains(t, watchErr, "connection refused")
				_, ok = w.ObjectFromEvent(context.Background(), e)
				require.False(t, ok)

				// The watch ends after an error
				_, ok = receiveFreightDBEvent(t, w)
				require.False(t, ok)
			},
		},
		{
			name: "continue token rejected by the storage",
			results: []freightNextResult{{err: &freightstore.ContinueTokenError{
				Token: seedToken,
				Err:   errors.New("expired"),
			}}},
			assert: func(
				t *testing.T,
				_ *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
			) {
				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Error, w.EventType(e))
				watchErr := w.ErrorFromEvent(e)
				require.Equal(t, connect.CodeOutOfRange, connect.CodeOf(watchErr))
				require.ErrorContains(t, watchErr, "watch resource version expired")
				_, ok = receiveFreightDBEvent(t, w)
				require.False(t, ok)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			lister := &fakeFreightNextLister{results: testCase.results}
			w := newStorageEventsWatcherFreightDB(
				context.Background(),
				lister,
				"demo",
				seedToken,
				time.Millisecond,
			)
			t.Cleanup(w.Stop)
			testCase.assert(t, lister, w)
		})
	}
}

func Test_storageEventsWatcherFreightDB_Stop(t *testing.T) {
	t.Parallel()
	w := newStorageEventsWatcherFreightDB(
		context.Background(),
		&fakeFreightNextLister{},
		"demo",
		"0",
		time.Millisecond,
	)
	w.Stop()
	w.Stop() // Stopping twice is harmless
	_, ok := receiveFreightDBEvent(t, w)
	require.False(t, ok)
}

func Test_storageEventsWatcherFreightDB_ErrorFromEvent(t *testing.T) {
	t.Parallel()
	w := &storageEventsWatcherFreightDB{}
	connectErr := connect.NewError(connect.CodeOutOfRange, errors.New("expired"))

	testCases := []struct {
		name   string
		event  freightstore.FreightDBWatchEvent
		assert func(*testing.T, error)
	}{
		{
			name:  "not an error event",
			event: freightstore.FreightDBWatchEvent{Type: watch.Added, Err: errors.New("ignored")},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "error event without error",
			event: freightstore.FreightDBWatchEvent{Type: watch.Error},
			assert: func(t *testing.T, err error) {
				require.Equal(t, connect.CodeUnknown, connect.CodeOf(err))
			},
		},
		{
			name:  "connect error passes through",
			event: freightstore.FreightDBWatchEvent{Type: watch.Error, Err: connectErr},
			assert: func(t *testing.T, err error) {
				require.Same(t, connectErr, err)
			},
		},
		{
			name:  "other error is wrapped",
			event: freightstore.FreightDBWatchEvent{Type: watch.Error, Err: errors.New("boom")},
			assert: func(t *testing.T, err error) {
				require.Equal(t, connect.CodeUnknown, connect.CodeOf(err))
				require.ErrorContains(t, err, "watch error: boom")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, w.ErrorFromEvent(testCase.event))
		})
	}
}

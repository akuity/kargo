package server

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// freightNextResult is one result of a fakeFreightNextLister.
type freightNextResult struct {
	freight       []kargoapi.Freight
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

func (f *fakeFreightNextLister) ListFreightNext(
	_ context.Context,
	_ string,
	continueToken string,
) ([]kargoapi.Freight, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, continueToken)
	if len(f.results) == 0 {
		return nil, continueToken, nil
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result.freight, result.continueToken, result.err
}

func (f *fakeFreightNextLister) calledTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}

func microsToken(t time.Time) string {
	return strconv.FormatInt(t.UnixMicro(), 10)
}

func receiveFreightDBEvent(
	t *testing.T,
	w *storageEventsWatcherFreightDB,
) (freightDBWatchEvent, bool) {
	t.Helper()
	select {
	case e, ok := <-w.ResultChan():
		return e, ok
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watch event")
		return freightDBWatchEvent{}, false
	}
}

func Test_newStorageEventsWatcherFreightDB(t *testing.T) {
	t.Parallel()

	seed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	before := seed.Add(-time.Hour)
	after := seed.Add(time.Hour)
	next := seed.Add(2 * time.Hour)

	testCases := []struct {
		name    string
		token   string
		results []freightNextResult
		assert  func(*testing.T, *fakeFreightNextLister, *storageEventsWatcherFreightDB, error)
	}{
		{
			name:  "invalid continue token",
			token: "not-a-number",
			assert: func(t *testing.T, _ *fakeFreightNextLister, _ *storageEventsWatcherFreightDB, err error) {
				require.ErrorContains(t, err, "error parsing continue token")
			},
		},
		{
			name:  "created and updated Freight",
			token: microsToken(seed),
			results: []freightNextResult{{
				freight: []kargoapi.Freight{
					{ObjectMeta: metav1.ObjectMeta{
						Name:              "old",
						CreationTimestamp: metav1.NewTime(before),
					}},
					{ObjectMeta: metav1.ObjectMeta{
						Name:              "new",
						CreationTimestamp: metav1.NewTime(after),
					}},
				},
				continueToken: microsToken(next),
			}},
			assert: func(
				t *testing.T,
				lister *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
				err error,
			) {
				require.NoError(t, err)

				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.NoError(t, w.ErrorFromEvent(e))
				require.Equal(t, watch.Modified, w.EventType(e))
				obj, ok := w.ObjectFromEvent(context.Background(), e)
				require.True(t, ok)
				require.Equal(t, "old", obj.Name)

				e, ok = receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Added, w.EventType(e))
				obj, ok = w.ObjectFromEvent(context.Background(), e)
				require.True(t, ok)
				require.Equal(t, "new", obj.Name)

				// The next polls continue from the returned tokens
				require.Eventually(t, func() bool {
					return len(lister.calledTokens()) >= 3
				}, 5*time.Second, time.Millisecond)
				tokens := lister.calledTokens()
				require.Equal(t, microsToken(seed), tokens[0])
				require.Equal(t, microsToken(next), tokens[1])
				require.Equal(t, microsToken(next), tokens[2])
			},
		},
		{
			name:  "Freight created after the token of a later poll",
			token: microsToken(seed),
			results: []freightNextResult{
				{
					freight: []kargoapi.Freight{{ObjectMeta: metav1.ObjectMeta{
						Name:              "first",
						CreationTimestamp: metav1.NewTime(after),
					}}},
					continueToken: microsToken(next),
				},
				{
					freight: []kargoapi.Freight{{ObjectMeta: metav1.ObjectMeta{
						Name:              "first",
						CreationTimestamp: metav1.NewTime(after),
					}}},
					continueToken: microsToken(next.Add(time.Hour)),
				},
			},
			assert: func(
				t *testing.T,
				_ *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
				err error,
			) {
				require.NoError(t, err)
				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Added, w.EventType(e))
				e, ok = receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Modified, w.EventType(e))
			},
		},
		{
			name:  "token returned with no Freight is used",
			token: microsToken(seed),
			results: []freightNextResult{
				{continueToken: microsToken(next)},
				{
					freight: []kargoapi.Freight{{ObjectMeta: metav1.ObjectMeta{
						Name:              "first",
						CreationTimestamp: metav1.NewTime(after),
					}}},
					continueToken: microsToken(next),
				},
			},
			assert: func(
				t *testing.T,
				lister *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
				err error,
			) {
				require.NoError(t, err)
				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Modified, w.EventType(e))
				tokens := lister.calledTokens()
				require.Equal(t, microsToken(next), tokens[1])
			},
		},
		{
			name:    "list error",
			token:   microsToken(seed),
			results: []freightNextResult{{err: errors.New("connection refused")}},
			assert: func(
				t *testing.T,
				_ *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
				err error,
			) {
				require.NoError(t, err)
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
			name:  "invalid returned continue token",
			token: microsToken(seed),
			results: []freightNextResult{{
				freight: []kargoapi.Freight{{ObjectMeta: metav1.ObjectMeta{
					Name:              "first",
					CreationTimestamp: metav1.NewTime(after),
				}}},
				continueToken: "garbage",
			}},
			assert: func(
				t *testing.T,
				_ *fakeFreightNextLister,
				w *storageEventsWatcherFreightDB,
				err error,
			) {
				require.NoError(t, err)
				e, ok := receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.Equal(t, watch.Added, w.EventType(e))
				e, ok = receiveFreightDBEvent(t, w)
				require.True(t, ok)
				require.ErrorContains(t, w.ErrorFromEvent(e), "error parsing continue token")
				_, ok = receiveFreightDBEvent(t, w)
				require.False(t, ok)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			lister := &fakeFreightNextLister{results: testCase.results}
			w, err := newStorageEventsWatcherFreightDB(
				context.Background(),
				lister,
				"demo",
				testCase.token,
				time.Millisecond,
			)
			if w != nil {
				t.Cleanup(w.Stop)
			}
			testCase.assert(t, lister, w, err)
		})
	}
}

func Test_storageEventsWatcherFreightDB_Stop(t *testing.T) {
	t.Parallel()
	w, err := newStorageEventsWatcherFreightDB(
		context.Background(),
		&fakeFreightNextLister{},
		"demo",
		"0",
		time.Millisecond,
	)
	require.NoError(t, err)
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
		event  freightDBWatchEvent
		assert func(*testing.T, error)
	}{
		{
			name:  "not an error event",
			event: freightDBWatchEvent{Type: watch.Added, Err: errors.New("ignored")},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "error event without error",
			event: freightDBWatchEvent{Type: watch.Error},
			assert: func(t *testing.T, err error) {
				require.Equal(t, connect.CodeUnknown, connect.CodeOf(err))
			},
		},
		{
			name:  "connect error passes through",
			event: freightDBWatchEvent{Type: watch.Error, Err: connectErr},
			assert: func(t *testing.T, err error) {
				require.Same(t, connectErr, err)
			},
		},
		{
			name:  "other error is wrapped",
			event: freightDBWatchEvent{Type: watch.Error, Err: errors.New("boom")},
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

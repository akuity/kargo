package nats

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	cloudevents "github.com/cloudevents/sdk-go/v2/event"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/event"
)

func newTestConn(t *testing.T) *nats.Conn {
	t.Helper()
	srv := natstest.RunRandClientPortServer()
	t.Cleanup(srv.Shutdown)
	conn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	return conn
}

func newTestEvent(t *testing.T, id string) cloudevents.Event {
	t.Helper()
	evt, err := event.NewCloudEvent(
		string(kargoapi.EventTypeFreightCreated),
		map[string]string{"foo": "bar"},
	)
	require.NoError(t, err)
	evt.SetID(id)
	evt.SetSource("/kargo/fake-component")
	return evt
}

func publishEvent(t *testing.T, conn *nats.Conn, evt cloudevents.Event) {
	t.Helper()
	data, err := json.Marshal(evt)
	require.NoError(t, err)
	require.NoError(
		t,
		conn.Publish("akuity.kargo.events.freight.created", data),
	)
	require.NoError(t, conn.Flush())
}

func subscribeToChannel(
	ctx context.Context,
	t *testing.T,
	conn *nats.Conn,
	handlerErr error,
) <-chan cloudevents.Event {
	t.Helper()
	received := make(chan cloudevents.Event, 10)
	sub, err := NewNatsSubscriber(conn, event.EventsSubjectPrefix).Subscribe(
		ctx,
		kargoapi.EventTypeFreightCreated,
		func(ce cloudevents.Event) error {
			received <- ce
			return handlerErr
		},
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	require.NoError(t, conn.Flush())
	return received
}

func requireEvent(
	t *testing.T,
	received <-chan cloudevents.Event,
	expectedID string,
) {
	t.Helper()
	select {
	case ce := <-received:
		require.Equal(t, expectedID, ce.ID())
	case <-time.After(time.Second):
		require.Fail(t, "timed out waiting for event")
	}
}

func requireNoEvent(t *testing.T, received <-chan cloudevents.Event) {
	t.Helper()
	select {
	case ce := <-received:
		require.Fail(t, "unexpected event received", "id: %s", ce.ID())
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNatsSubscriber_Subscribe(t *testing.T) {
	conn := newTestConn(t)
	received := subscribeToChannel(t.Context(), t, conn, nil)

	evt := newTestEvent(t, "fake-id")
	publishEvent(t, conn, evt)

	select {
	case ce := <-received:
		require.Equal(t, "fake-id", ce.ID())
		require.Equal(t, evt.Type(), ce.Type())
		require.Equal(t, "/kargo/fake-component", ce.Source())
		require.JSONEq(t, `{"foo":"bar"}`, string(ce.Data()))
	case <-time.After(time.Second):
		require.Fail(t, "timed out waiting for event")
	}
}

func TestNatsSubscriber_SubscribeInvalidType(t *testing.T) {
	conn := newTestConn(t)
	sub, err := NewNatsSubscriber(conn, event.EventsSubjectPrefix).Subscribe(
		t.Context(),
		kargoapi.EventType("Promotion.Created"),
		func(cloudevents.Event) error { return nil },
	)
	require.ErrorIs(t, err, event.ErrInvalidEventType)
	require.Nil(t, sub)
}

func TestNatsSubscriber_SubscribeClosedConnection(t *testing.T) {
	conn := newTestConn(t)
	conn.Close()
	sub, err := NewNatsSubscriber(conn, event.EventsSubjectPrefix).Subscribe(
		t.Context(),
		kargoapi.EventTypeFreightCreated,
		func(cloudevents.Event) error { return nil },
	)
	require.ErrorIs(t, err, nats.ErrConnectionClosed)
	require.Nil(t, sub)
}

func TestNatsSubscriber_DropsNonCloudEvents(t *testing.T) {
	conn := newTestConn(t)
	received := subscribeToChannel(t.Context(), t, conn, nil)

	require.NoError(
		t,
		conn.Publish(
			"akuity.kargo.events.freight.created",
			[]byte("not a cloud event"),
		),
	)
	// Messages on a single subscription are delivered in order, so if the
	// valid event arrives first, the invalid one was dropped
	publishEvent(t, conn, newTestEvent(t, "valid-id"))

	requireEvent(t, received, "valid-id")
	requireNoEvent(t, received)
}

func TestNatsSubscriber_HandlerError(t *testing.T) {
	conn := newTestConn(t)
	received := subscribeToChannel(
		t.Context(),
		t,
		conn,
		errors.New("something went wrong"),
	)

	// A handler error does not stop subsequent events from being delivered
	publishEvent(t, conn, newTestEvent(t, "first-id"))
	publishEvent(t, conn, newTestEvent(t, "second-id"))

	requireEvent(t, received, "first-id")
	requireEvent(t, received, "second-id")
}

func TestNatsSubscriber_CanceledContext(t *testing.T) {
	conn := newTestConn(t)
	ctx, cancel := context.WithCancel(t.Context())
	received := subscribeToChannel(ctx, t, conn, nil)

	cancel()
	publishEvent(t, conn, newTestEvent(t, "fake-id"))

	requireNoEvent(t, received)
}

func TestNatsSubscription_Unsubscribe(t *testing.T) {
	t.Run("stops delivery", func(t *testing.T) {
		conn := newTestConn(t)
		received := make(chan cloudevents.Event, 10)
		sub, err := NewNatsSubscriber(conn, event.EventsSubjectPrefix).Subscribe(
			t.Context(),
			kargoapi.EventTypeFreightCreated,
			func(ce cloudevents.Event) error {
				received <- ce
				return nil
			},
		)
		require.NoError(t, err)

		require.NoError(t, sub.Unsubscribe())
		publishEvent(t, conn, newTestEvent(t, "fake-id"))

		requireNoEvent(t, received)
	})

	t.Run("connection closed", func(t *testing.T) {
		conn := newTestConn(t)
		sub, err := NewNatsSubscriber(conn, event.EventsSubjectPrefix).Subscribe(
			t.Context(),
			kargoapi.EventTypeFreightCreated,
			func(cloudevents.Event) error { return nil },
		)
		require.NoError(t, err)

		conn.Close()
		require.NoError(t, sub.Unsubscribe())
	})

	t.Run("already unsubscribed", func(t *testing.T) {
		conn := newTestConn(t)
		natsSub, err := conn.SubscribeSync("foo")
		require.NoError(t, err)
		sub := NewNatsSubscription(natsSub)

		require.NoError(t, sub.Unsubscribe())
		require.ErrorIs(t, sub.Unsubscribe(), nats.ErrBadSubscription)
	})
}

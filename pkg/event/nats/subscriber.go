package nats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	cloudevents "github.com/cloudevents/sdk-go/v2/event"
	"github.com/nats-io/nats.go"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/logging"
)

type natsSubscription struct {
	sub *nats.Subscription
}

func NewNatsSubscription(sub *nats.Subscription) *natsSubscription {
	return &natsSubscription{
		sub: sub,
	}
}

func (natsSubn *natsSubscription) Unsubscribe() error {
	err := natsSubn.sub.Unsubscribe()
	if err != nil && !errors.Is(err, nats.ErrConnectionClosed) {
		return err
	}
	return nil
}

type natsSubscriber struct {
	client        *nats.Conn
	subjectPrefix string
}

func NewNatsSubscriber(client *nats.Conn, subjectPrefix string) *natsSubscriber {
	return &natsSubscriber{
		client,
		subjectPrefix,
	}
}

func (natsSub *natsSubscriber) Subscribe(
	ctx context.Context,
	eventType kargoapi.EventType,
	handler event.MessageHandler,
) (event.Subscription, error) {
	subject, err := event.SubjectFromType(natsSub.subjectPrefix, string(eventType))
	if err != nil {
		return nil, fmt.Errorf("error building subject for %s events: %w", eventType, err)
	}

	logger := logging.LoggerFromContext(ctx).WithValues("eventType", eventType)

	sub, err := natsSub.client.Subscribe(subject, func(msg *nats.Msg) {
		if ctx.Err() != nil {
			return
		}

		var ce cloudevents.Event
		// TODO: we might decide to do something other than just logging with the errors
		if unmarshalErr := json.Unmarshal(msg.Data, &ce); unmarshalErr != nil {
			logger.Error(unmarshalErr, "dropping message that is not a CloudEvent")
			return
		}

		handleErr := handler(ce)
		if handleErr != nil {
			logger.Error(handleErr, "event handling error")
			return
		}
	})
	if err != nil {
		return nil, err
	}
	return NewNatsSubscription(sub), nil
}

var _ event.Subscriber = (*natsSubscriber)(nil)

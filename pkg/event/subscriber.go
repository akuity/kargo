package event

import (
	"context"

	cloudevents "github.com/cloudevents/sdk-go/v2/event"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

type Subscription interface {
	// We might add Drain() and IsDraining() here as well, but they're not used at the moment
	Unsubscribe() error
}

type MessageHandler func(cloudevents.Event) error

type Subscriber interface {
	Subscribe(
		ctx context.Context,
		eventType kargoapi.EventType,
		handler MessageHandler,
	) (Subscription, error)
}

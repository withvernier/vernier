package events

import (
	"context"
	"sync"
	"time"

	"github.com/tmaxmax/go-sse"
)

// Hub owns one project stream. Publishers do not create a broker if no
// subscriber has connected yet.
type Hub struct {
	mu     sync.Mutex
	broker *EventBroker
}

func WithBroker(b *EventBroker) Hub { return Hub{broker: b} }
func (a *Hub) Ensure() *EventBroker {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.broker == nil {
		a.broker = NewEventBroker(DefaultSSEHeartbeat)
	}
	return a.broker
}

func (a *Hub) Current() *EventBroker {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.broker == nil {
		return nil
	}
	return a.broker
}

func (a *Hub) Publish(ev StreamEvent) {
	if publisher := a.Current(); publisher != nil {
		publisher.Publish(ev)
	}
}

func (a *Hub) Subscribe(ctx context.Context, sub sse.Subscription) error {
	return a.Ensure().Subscribe(ctx, sub)
}

// OperatorSubscriber returns a subscribe function only when a broker is already active.
func (a *Hub) OperatorSubscriber() func(context.Context, sse.MessageWriter) error {
	b := a.Current()
	if b == nil {
		return nil
	}
	return func(ctx context.Context, w sse.MessageWriter) error {
		return b.Subscribe(ctx, sse.Subscription{Client: w, Topics: []string{SseTopicOperator}})
	}
}

func (a *Hub) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	b := a.broker
	a.mu.Unlock()
	if b == nil {
		return nil
	}
	sseCtx := ctx
	var cancel context.CancelFunc
	if sseCtx == nil || sseCtx.Err() != nil {
		sseCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	return b.Shutdown(sseCtx)
}

package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	SseTopicOperator    = "events:operator"
	SseTopicAgent       = "events:agent"
	sseReplayCapacity   = 128
	DefaultSSEHeartbeat = 15 * time.Second
)

type StreamEvent = deskkit.StreamEvent

type safeMessageWriter struct {
	mu     sync.Mutex
	closed bool
	inner  sse.MessageWriter
}

func (s *safeMessageWriter) Send(m *sse.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	return s.inner.Send(m)
}

func (s *safeMessageWriter) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	return s.inner.Flush()
}

func (s *safeMessageWriter) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

type countingMessageWriter struct {
	sse.MessageWriter
	sent int
}

func (w *countingMessageWriter) Send(m *sse.Message) error {
	w.sent++
	return w.MessageWriter.Send(m)
}

type brokerReplayer struct {
	operator *sse.FiniteReplayer
	agent    *sse.FiniteReplayer
	lastRev  *atomic.Int64
}

func (r *brokerReplayer) Put(m *sse.Message, topics []string) (*sse.Message, error) {
	if !m.ID.IsSet() {
		// Heartbeats and ID-less messages are delivered live without polluting replay rings.
		return m, nil
	}
	for _, topic := range topics {
		switch topic {
		case SseTopicOperator:
			if _, err := r.operator.Put(m, []string{SseTopicOperator}); err != nil {
				return nil, err
			}
		case SseTopicAgent:
			if _, err := r.agent.Put(m, []string{SseTopicAgent}); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func (r *brokerReplayer) Replay(sub sse.Subscription) error {
	cw := &countingMessageWriter{MessageWriter: sub.Client}
	if sub.LastEventID.IsSet() {
		wrapped := sub
		wrapped.Client = cw
		for _, topic := range sub.Topics {
			var inner *sse.FiniteReplayer
			switch topic {
			case SseTopicOperator:
				inner = r.operator
			case SseTopicAgent:
				inner = r.agent
			}
			if inner != nil {
				wrapped.Topics = []string{topic}
				if err := inner.Replay(wrapped); err != nil {
					return err
				}
			}
		}
	}
	if cw.sent > 0 {
		return nil
	}
	msg := buildUpdateMessage(StreamEvent{
		Rev:  r.lastRev.Load(),
		Kind: "connected",
		TS:   time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err := sub.Client.Send(msg); err != nil {
		return err
	}
	return sub.Client.Flush()
}

type EventBroker struct {
	joe       *sse.Joe
	server    *sse.Server
	lastRev   atomic.Int64
	closed    atomic.Bool
	stopPing  context.CancelFunc
	pingDone  chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func NewEventBroker(heartbeat time.Duration) *EventBroker {
	if heartbeat <= 0 {
		heartbeat = DefaultSSEHeartbeat
	}
	opReplayer, err := sse.NewFiniteReplayer(sseReplayCapacity, false)
	if err != nil {
		panic(fmt.Sprintf("invalid SSE replay capacity: %v", err))
	}
	agReplayer, err := sse.NewFiniteReplayer(sseReplayCapacity, false)
	if err != nil {
		panic(fmt.Sprintf("invalid SSE replay capacity: %v", err))
	}
	b := &EventBroker{
		pingDone: make(chan struct{}),
	}
	b.joe = &sse.Joe{
		Replayer: &brokerReplayer{
			operator: opReplayer,
			agent:    agReplayer,
			lastRev:  &b.lastRev,
		},
	}
	b.server = &sse.Server{
		Provider: b.joe,
		OnSession: func(_ http.ResponseWriter, r *http.Request) ([]string, bool) {
			p := deskkit.PrincipalFromContext(r.Context())
			if p.IsOperator() {
				return []string{SseTopicOperator}, true
			}
			if p.IsAgent() {
				return []string{SseTopicAgent}, true
			}
			return nil, false
		},
	}
	pingCtx, cancel := context.WithCancel(context.Background())
	b.stopPing = cancel
	go b.runHeartbeat(pingCtx, heartbeat)
	return b
}

func (b *EventBroker) runHeartbeat(ctx context.Context, interval time.Duration) {
	defer close(b.pingDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			b.publishPing(now)
		}
	}
}

func (b *EventBroker) publishPing(now time.Time) {
	if b == nil || b.closed.Load() {
		return
	}
	msg := &sse.Message{Type: sse.Type("ping")}
	msg.AppendData(fmt.Sprintf(`{"ts":%q}`, now.UTC().Format(time.RFC3339Nano)))
	pgops.LogNonFatalErr("sse.publish_ping", b.server.Publish(msg, SseTopicOperator, SseTopicAgent), sse.ErrProviderClosed)
}

func (b *EventBroker) ObserveRev(rev int64) {
	if b == nil || rev <= 0 {
		return
	}
	for {
		cur := b.lastRev.Load()
		if rev <= cur {
			return
		}
		if b.lastRev.CompareAndSwap(cur, rev) {
			return
		}
	}
}

func buildUpdateMessage(ev StreamEvent) *sse.Message {
	if ev.Kind == "" {
		ev.Kind = "revision"
	}
	if ev.TS == "" {
		ev.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(ev)
	pgops.LogNonFatalErr("sse.marshal_stream_event", err)
	msg := &sse.Message{
		Type: sse.Type("update"),
	}
	if ev.Rev > 0 {
		msg.ID = sse.ID(strconv.FormatInt(ev.Rev, 10))
	}
	msg.AppendData(string(raw))
	return msg
}

func (b *EventBroker) Publish(ev StreamEvent) {
	if b == nil || b.closed.Load() {
		return
	}
	b.ObserveRev(ev.Rev)
	msg := buildUpdateMessage(ev)
	if ev.Private {
		pgops.LogNonFatalErr("sse.publish_operator", b.server.Publish(msg, SseTopicOperator), sse.ErrProviderClosed)
		return
	}
	pgops.LogNonFatalErr("sse.publish_all", b.server.Publish(msg, SseTopicOperator, SseTopicAgent), sse.ErrProviderClosed)
}

func (b *EventBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.ServeTopic(w, r, SseTopicOperator)
}

func (b *EventBroker) ServeTopic(w http.ResponseWriter, r *http.Request, topic string) {
	if b == nil || b.closed.Load() {
		http.Error(w, "Поток событий остановлен", http.StatusServiceUnavailable)
		return
	}
	// Clear the server's 25-second WriteTimeout for long-lived SSE streams.
	rc := http.NewResponseController(w)
	pgops.LogNonFatalErr("sse.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)
	w.Header().Set("X-Accel-Buffering", "no")

	sess, err := sse.Upgrade(w, r)
	if err != nil {
		pgops.LogNonFatalErr("sse.upgrade", err)
		http.Error(w, "Поток событий не поддерживается", http.StatusInternalServerError)
		return
	}
	sw := &safeMessageWriter{inner: sess}
	defer sw.close()
	sub := sse.Subscription{
		Client:      sw,
		LastEventID: sess.LastEventID,
		Topics:      []string{topic},
	}
	pgops.LogNonFatalErr("sse.subscribe", b.joe.Subscribe(r.Context(), sub), context.Canceled, sse.ErrProviderClosed)
}

func (b *EventBroker) Shutdown(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		if b.stopPing != nil {
			b.stopPing()
		}
		select {
		case <-b.pingDone:
		case <-ctx.Done():
		}
		err := b.server.Shutdown(ctx)
		if err != nil && err != sse.ErrProviderClosed {
			b.closeErr = err
		}
	})
	return b.closeErr
}

func (b *EventBroker) Subscribe(ctx context.Context, sub sse.Subscription) error {
	return b.joe.Subscribe(ctx, sub)
}

package desk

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

	"vernier/internal/desk/dbgen"
)

const (
	sseTopicOperator    = "events:operator"
	sseTopicAgent       = "events:agent"
	sseReplayCapacity   = 128
	defaultSSEHeartbeat = 15 * time.Second
)

// StreamEvent carries compact revision metadata without letter bodies or secrets.
// Private events are published strictly to events:operator and never to events:agent.
type StreamEvent struct {
	Rev     int64  `json:"rev"`
	Kind    string `json:"kind"`
	Task    string `json:"task,omitempty"`
	Letter  int64  `json:"letter,omitempty"`
	Request int64  `json:"request,omitempty"`
	TS      string `json:"ts"`
	Private bool   `json:"-"`
}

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
		case sseTopicOperator:
			if _, err := r.operator.Put(m, []string{sseTopicOperator}); err != nil {
				return nil, err
			}
		case sseTopicAgent:
			if _, err := r.agent.Put(m, []string{sseTopicAgent}); err != nil {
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
			case sseTopicOperator:
				inner = r.operator
			case sseTopicAgent:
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

type eventBroker struct {
	joe       *sse.Joe
	server    *sse.Server
	lastRev   atomic.Int64
	closed    atomic.Bool
	stopPing  context.CancelFunc
	pingDone  chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func newEventBroker(heartbeat time.Duration) *eventBroker {
	if heartbeat <= 0 {
		heartbeat = defaultSSEHeartbeat
	}
	opReplayer, err := sse.NewFiniteReplayer(sseReplayCapacity, false)
	if err != nil {
		panic(fmt.Sprintf("invalid SSE replay capacity: %v", err))
	}
	agReplayer, err := sse.NewFiniteReplayer(sseReplayCapacity, false)
	if err != nil {
		panic(fmt.Sprintf("invalid SSE replay capacity: %v", err))
	}
	b := &eventBroker{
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
			p := principalFromContext(r.Context())
			if p.IsOperator() {
				return []string{sseTopicOperator}, true
			}
			if p.IsAgent() {
				return []string{sseTopicAgent}, true
			}
			return nil, false
		},
	}
	pingCtx, cancel := context.WithCancel(context.Background())
	b.stopPing = cancel
	go b.runHeartbeat(pingCtx, heartbeat)
	return b
}

func (b *eventBroker) runHeartbeat(ctx context.Context, interval time.Duration) {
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

func (b *eventBroker) publishPing(now time.Time) {
	if b == nil || b.closed.Load() {
		return
	}
	msg := &sse.Message{Type: sse.Type("ping")}
	msg.AppendData(fmt.Sprintf(`{"ts":%q}`, now.UTC().Format(time.RFC3339Nano)))
	logNonFatalErr("sse.publish_ping", b.server.Publish(msg, sseTopicOperator, sseTopicAgent), sse.ErrProviderClosed)
}

func (b *eventBroker) observeRev(rev int64) {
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
	logNonFatalErr("sse.marshal_stream_event", err)
	msg := &sse.Message{
		Type: sse.Type("update"),
	}
	if ev.Rev > 0 {
		msg.ID = sse.ID(strconv.FormatInt(ev.Rev, 10))
	}
	msg.AppendData(string(raw))
	return msg
}

func (b *eventBroker) Publish(ev StreamEvent) {
	if b == nil || b.closed.Load() {
		return
	}
	b.observeRev(ev.Rev)
	msg := buildUpdateMessage(ev)
	if ev.Private {
		logNonFatalErr("sse.publish_operator", b.server.Publish(msg, sseTopicOperator), sse.ErrProviderClosed)
		return
	}
	logNonFatalErr("sse.publish_all", b.server.Publish(msg, sseTopicOperator, sseTopicAgent), sse.ErrProviderClosed)
}

func (b *eventBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.serveTopic(w, r, sseTopicOperator)
}

func (b *eventBroker) serveTopic(w http.ResponseWriter, r *http.Request, topic string) {
	if b == nil || b.closed.Load() {
		http.Error(w, "Поток событий остановлен", http.StatusServiceUnavailable)
		return
	}
	// Clear the server's 25-second WriteTimeout for long-lived SSE streams.
	rc := http.NewResponseController(w)
	logNonFatalErr("sse.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)
	w.Header().Set("X-Accel-Buffering", "no")

	sess, err := sse.Upgrade(w, r)
	if err != nil {
		logNonFatalErr("sse.upgrade", err)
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
	logNonFatalErr("sse.subscribe", b.joe.Subscribe(r.Context(), sub), context.Canceled, sse.ErrProviderClosed)
}

func (b *eventBroker) Shutdown(ctx context.Context) error {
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

func (a *App) ensureBroker() *eventBroker {
	a.brokerMu.Lock()
	defer a.brokerMu.Unlock()
	if a.broker == nil {
		a.broker = newEventBroker(defaultSSEHeartbeat)
	}
	return a.broker
}

func (a *App) publishEvent(ev StreamEvent) {
	a.brokerMu.Lock()
	b := a.broker
	a.brokerMu.Unlock()
	if b != nil {
		b.Publish(ev)
	}
}

// ShutdownEvents terminates active SSE subscriptions and Desk runner processes
// so HTTP server shutdown and App.Close return cleanly without orphaned children.
func (a *App) ShutdownEvents(ctx context.Context) error {
	a.shutdownRunners(ctx)
	a.brokerMu.Lock()
	b := a.broker
	a.brokerMu.Unlock()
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

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	topic := ""
	switch p.Role {
	case RoleOperator:
		topic = sseTopicOperator
	case RoleAgent:
		topic = sseTopicAgent
	default:
		writeSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для подключения к потоку событий.")
		return
	}
	broker := a.ensureBroker()
	if a.db != nil {
		qCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		rev, err := dbgen.New(a.db).GetDeskRev(qCtx)
		cancel()
		if err != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		broker.observeRev(rev)
	}
	broker.serveTopic(w, r, topic)
}

func eventKindForAction(action string) string {
	switch action {
	case "receive", "ask", "critical", "note", "request_sync":
		return "mail"
	case "answer", "take", "link", "dismiss", "decide_critical", "decide", "approve", "return", "plan", "submit":
		return "decision"
	case "verify":
		return "git"
	default:
		return "revision"
	}
}

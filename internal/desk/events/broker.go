package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	sseSubBufferSize    = 64
	sseWriteTimeout     = 10 * time.Second
	DefaultSSEHeartbeat = 15 * time.Second
)

type StreamEvent = deskkit.StreamEvent

var errSubscriberEvicted = errors.New("sse: slow subscriber evicted")

type replayRing struct {
	buf   [sseReplayCapacity]*sse.Message
	head  int
	count int
}

func (r *replayRing) push(msg *sse.Message) {
	if r.count < len(r.buf) {
		r.buf[(r.head+r.count)%len(r.buf)] = msg
		r.count++
		return
	}
	r.buf[r.head] = msg
	r.head = (r.head + 1) % len(r.buf)
}

func (r *replayRing) after(lastID sse.EventID) []*sse.Message {
	if !lastID.IsSet() || r.count == 0 {
		return nil
	}
	match := -1
	for i := range r.count {
		if r.buf[(r.head+i)%len(r.buf)].ID == lastID {
			match = i
			break
		}
	}
	if match < 0 || match+1 >= r.count {
		return nil
	}
	start := match + 1
	out := make([]*sse.Message, r.count-start)
	for i := start; i < r.count; i++ {
		out[i-start] = r.buf[(r.head+i)%len(r.buf)]
	}
	return out
}

type subscriber struct {
	topics    []string
	ch        chan *sse.Message
	evicted   chan struct{}
	evictOnce sync.Once
}

func (s *subscriber) matchesAny(topics []string) bool {
	for _, t := range topics {
		if slices.Contains(s.topics, t) {
			return true
		}
	}
	return false
}

func (s *subscriber) evict() {
	s.evictOnce.Do(func() {
		close(s.evicted)
	})
}

type deadlineMessageWriter struct {
	inner   sse.MessageWriter
	rc      *http.ResponseController
	timeout time.Duration
}

func (w *deadlineMessageWriter) Send(m *sse.Message) error {
	if w.timeout > 0 {
		_ = w.rc.SetWriteDeadline(time.Now().Add(w.timeout))
	}
	return w.inner.Send(m)
}

func (w *deadlineMessageWriter) Flush() error {
	if w.timeout > 0 {
		_ = w.rc.SetWriteDeadline(time.Now().Add(w.timeout))
	}
	err := w.inner.Flush()
	if w.timeout > 0 {
		_ = w.rc.SetWriteDeadline(time.Time{})
	}
	return err
}

type EventBroker struct {
	mu           sync.Mutex
	operatorRing replayRing
	agentRing    replayRing
	subs         map[*subscriber]struct{}
	activeSubs   int
	closedCh     chan struct{}
	subsDone     chan struct{}
	subsDoneOnce sync.Once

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
	b := &EventBroker{
		subs:     make(map[*subscriber]struct{}),
		closedCh: make(chan struct{}),
		subsDone: make(chan struct{}),
		pingDone: make(chan struct{}),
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
	b.publishMessage(msg, false, SseTopicOperator, SseTopicAgent)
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

// LastRev returns the highest desk revision observed by the broker in memory.
func (b *EventBroker) LastRev() int64 {
	if b == nil {
		return 0
	}
	return b.lastRev.Load()
}

// LastRev returns the highest desk revision observed by the active broker.
func (a *Hub) LastRev() int64 {
	if a == nil {
		return 0
	}
	if b := a.Current(); b != nil {
		return b.LastRev()
	}
	return 0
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
		b.publishMessage(msg, true, SseTopicOperator)
		return
	}
	b.publishMessage(msg, true, SseTopicOperator, SseTopicAgent)
}

func (b *EventBroker) publishMessage(msg *sse.Message, storeReplay bool, topics ...string) {
	if b == nil || b.closed.Load() {
		return
	}
	b.mu.Lock()
	if b.closed.Load() {
		b.mu.Unlock()
		return
	}
	if storeReplay && msg.ID.IsSet() {
		for _, topic := range topics {
			if ring := b.ringForTopicLocked(topic); ring != nil {
				ring.push(msg)
			}
		}
	}
	for s := range b.subs {
		if !s.matchesAny(topics) {
			continue
		}
		select {
		case s.ch <- msg:
		default:
			delete(b.subs, s)
			s.evict()
		}
	}
	b.mu.Unlock()
}

func (b *EventBroker) ringForTopicLocked(topic string) *replayRing {
	switch topic {
	case SseTopicOperator:
		return &b.operatorRing
	case SseTopicAgent:
		return &b.agentRing
	default:
		return nil
	}
}

func (b *EventBroker) replayLocked(topics []string, lastID sse.EventID) []*sse.Message {
	if !lastID.IsSet() {
		return nil
	}
	var out []*sse.Message
	for _, topic := range topics {
		if ring := b.ringForTopicLocked(topic); ring != nil {
			out = append(out, ring.after(lastID)...)
		}
	}
	return out
}

func normalizeTopics(topics []string) []string {
	out := make([]string, 0, len(topics))
	for _, t := range topics {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func (b *EventBroker) registerSubscriber(sub sse.Subscription) (*subscriber, []*sse.Message, error) {
	topics := normalizeTopics(sub.Topics)

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed.Load() {
		return nil, nil, sse.ErrProviderClosed
	}

	initial := b.replayLocked(topics, sub.LastEventID)
	if len(initial) == 0 {
		initial = []*sse.Message{buildUpdateMessage(StreamEvent{
			Rev:  b.lastRev.Load(),
			Kind: "connected",
			TS:   time.Now().UTC().Format(time.RFC3339Nano),
		})}
	}

	s := &subscriber{
		topics:  topics,
		ch:      make(chan *sse.Message, sseSubBufferSize),
		evicted: make(chan struct{}),
	}
	b.subs[s] = struct{}{}
	b.activeSubs++
	return s, initial, nil
}

func (b *EventBroker) unregisterSubscriber(s *subscriber) {
	b.mu.Lock()
	delete(b.subs, s)
	b.activeSubs--
	if b.closed.Load() && b.activeSubs == 0 {
		b.markSubsDone()
	}
	b.mu.Unlock()
}

func (b *EventBroker) markSubsDone() {
	b.subsDoneOnce.Do(func() {
		close(b.subsDone)
	})
}

func writeBatch(w sse.MessageWriter, msgs []*sse.Message) error {
	for _, msg := range msgs {
		if err := w.Send(msg); err != nil {
			return err
		}
	}
	return w.Flush()
}

func writeOne(w sse.MessageWriter, msg *sse.Message) error {
	if err := w.Send(msg); err != nil {
		return err
	}
	return w.Flush()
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
	w.Header().Set("Cache-Control", "no-cache")

	sess, err := sse.Upgrade(w, r)
	if err != nil {
		pgops.LogNonFatalErr("sse.upgrade", err)
		http.Error(w, "Поток событий не поддерживается", http.StatusInternalServerError)
		return
	}

	writer := &deadlineMessageWriter{
		inner:   sess,
		rc:      rc,
		timeout: sseWriteTimeout,
	}
	sub := sse.Subscription{
		Client:      writer,
		LastEventID: sess.LastEventID,
		Topics:      []string{topic},
	}
	pgops.LogNonFatalErr("sse.subscribe", b.Subscribe(r.Context(), sub), context.Canceled, sse.ErrProviderClosed)
}

func (b *EventBroker) Shutdown(ctx context.Context) error {
	if b == nil {
		return nil
	}
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed.Store(true)
		close(b.closedCh)
		clear(b.subs)
		if b.activeSubs == 0 {
			b.markSubsDone()
		}
		b.mu.Unlock()

		if b.stopPing != nil {
			b.stopPing()
		}
		select {
		case <-b.pingDone:
		case <-ctxDone:
			b.closeErr = ctx.Err()
			return
		}
		select {
		case <-b.subsDone:
		case <-ctxDone:
			b.closeErr = ctx.Err()
		}
	})
	return b.closeErr
}

func (b *EventBroker) Subscribe(ctx context.Context, sub sse.Subscription) error {
	if b == nil {
		return sse.ErrProviderClosed
	}
	if sub.Client == nil {
		return errors.New("sse: nil message writer")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s, initial, err := b.registerSubscriber(sub)
	if err != nil {
		return err
	}
	defer b.unregisterSubscriber(s)

	if err := writeBatch(sub.Client, initial); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.closedCh:
			return sse.ErrProviderClosed
		case <-s.evicted:
			return errSubscriberEvicted
		default:
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.closedCh:
			return sse.ErrProviderClosed
		case <-s.evicted:
			return errSubscriberEvicted
		case msg := <-s.ch:
			if err := writeOne(sub.Client, msg); err != nil {
				return err
			}
		}
	}
}

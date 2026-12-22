package events_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"
	"go.uber.org/goleak"

	"vernier/internal/desk/events"
)

type blockingSSEResponseWriter struct {
	mu           sync.Mutex
	header       http.Header
	status       int
	buf          bytes.Buffer
	blockOnMatch string
	blockOnce    sync.Once
	blocked      chan struct{}
	release      <-chan struct{}
	readyOnce    sync.Once
	ready        chan struct{}
}

func newBlockingSSEResponseWriter(blockOnMatch string, release <-chan struct{}) *blockingSSEResponseWriter {
	return &blockingSSEResponseWriter{
		header:       make(http.Header),
		blockOnMatch: blockOnMatch,
		blocked:      make(chan struct{}),
		release:      release,
		ready:        make(chan struct{}),
	}
}

func (w *blockingSSEResponseWriter) Header() http.Header {
	return w.header
}

func (w *blockingSSEResponseWriter) WriteHeader(code int) {
	w.mu.Lock()
	if w.status == 0 {
		w.status = code
	}
	w.mu.Unlock()
}

func (w *blockingSSEResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	_, _ = w.buf.Write(p)
	snapshot := w.buf.String()
	w.mu.Unlock()

	if w.blockOnMatch != "" && strings.Contains(snapshot, w.blockOnMatch) {
		w.blockOnce.Do(func() {
			close(w.blocked)
			<-w.release
		})
	}
	return len(p), nil
}

func (w *blockingSSEResponseWriter) Flush() {
	w.mu.Lock()
	hasConnected := strings.Contains(w.buf.String(), `"kind":"connected"`)
	w.mu.Unlock()
	if hasConnected {
		w.readyOnce.Do(func() { close(w.ready) })
	}
}

type channelMessageWriter struct {
	mu      sync.Mutex
	current []StreamEvent
	batches chan []StreamEvent
	hold    <-chan struct{}
	started chan struct{}
	holdRev int64
}

func (w *channelMessageWriter) Send(m *sse.Message) error {
	if w.hold != nil && m.ID.String() == fmt.Sprint(w.holdRev) {
		close(w.started)
		<-w.hold
	}
	var payload string
	for line := range strings.SplitSeq(m.String(), "\n") {
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			payload = v
			break
		}
	}
	var ev StreamEvent
	if payload != "" {
		ev = decodeRawStreamEvent(payload)
	}
	w.mu.Lock()
	w.current = append(w.current, ev)
	w.mu.Unlock()
	return nil
}

func (w *channelMessageWriter) Flush() error {
	w.mu.Lock()
	batch := w.current
	w.current = nil
	w.mu.Unlock()
	w.batches <- batch
	return nil
}

func decodeRawStreamEvent(raw string) StreamEvent {
	var ev StreamEvent
	// Keep helper non-failing inside MessageWriter; tests validate parsed fields.
	_ = json.Unmarshal([]byte(raw), &ev)
	return ev
}

func newTestBroker(t *testing.T) *events.EventBroker {
	t.Helper()
	b := events.NewEventBroker(time.Hour)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := b.Shutdown(ctx); err != nil {
			t.Errorf("broker.Shutdown: %v", err)
		}
	})
	return b
}

func subscribeAndReadInitial(
	t *testing.T,
	b *events.EventBroker,
	w *channelMessageWriter,
	topic string,
	lastEventID string,
) []StreamEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("subscribe cleanup timeout")
		}
	})
	sub := sse.Subscription{Client: w, Topics: []string{topic}}
	if lastEventID != "" {
		sub.LastEventID = sse.ID(lastEventID)
	}
	go func() { done <- b.Subscribe(ctx, sub) }()
	select {
	case batch := <-w.batches:
		return batch
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial SSE batch")
		return nil
	}
}

func registerLeakCheck(t *testing.T) {
	t.Helper()
	opts := sseLeakOptions()
	t.Cleanup(func() {
		goleak.VerifyNone(t, opts...)
	})
}

func newTopicTestServer(t *testing.T, broker *events.EventBroker) (*httptest.Server, *http.Transport) {
	t.Helper()
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	t.Cleanup(tr.CloseIdleConnections)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /operator", func(w http.ResponseWriter, r *http.Request) {
		broker.ServeTopic(w, r, events.SseTopicOperator)
	})
	mux.HandleFunc("GET /agent", func(w http.ResponseWriter, r *http.Request) {
		broker.ServeTopic(w, r, events.SseTopicAgent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, tr
}

func TestReliabilitySlowHTTPSubscriberDoesNotBlockPublishOrFastSubscribers(t *testing.T) {
	registerLeakCheck(t)

	broker := newTestBroker(t)
	srv, tr := newTopicTestServer(t, broker)

	fastOp := openTrackedSSEClient(t, tr, srv.URL+"/operator", "", "", "")
	defer fastOp.Close()
	fastAg := openTrackedSSEClient(t, tr, srv.URL+"/agent", "", "", "")
	defer fastAg.Close()

	if cc := fastOp.res.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control=%q, want no-cache", cc)
	}
	_ = nextEventOfType(t, fastOp.events, "update", 5*time.Second)
	_ = nextEventOfType(t, fastAg.events, "update", 5*time.Second)

	// Attach a slow HTTP subscriber on operator whose ResponseWriter blocks on event #1.
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	slowRW := newBlockingSSEResponseWriter(`"coordinator_turn"`, release)
	slowCtx, slowCancel := context.WithCancel(context.Background())
	defer slowCancel()
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		req := httptest.NewRequestWithContext(slowCtx, http.MethodGet, "/operator", nil)
		broker.ServeTopic(slowRW, req, events.SseTopicOperator)
	}()

	select {
	case <-slowRW.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("slow HTTP subscriber did not receive initial connected event")
	}

	// Event #1 enters slowRW.Write and blocks it.
	broker.Publish(StreamEvent{Rev: 1, Kind: "coordinator_turn", Private: true})
	select {
	case <-slowRW.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("slow HTTP subscriber did not block on event #1")
	}
	// Fast operator client also receives private event #1 promptly.
	if ev := decodeStreamEvent(t, nextEventOfType(t, fastOp.events, "update", 2*time.Second).Data); ev.Rev != 1 {
		t.Fatalf("fast operator got rev=%d, want 1", ev.Rev)
	}

	// While slow subscriber is still blocked, Publish #2 and #3 must return immediately
	// and both fast subscribers (same topic and other topic) must receive them in order.
	pubDone := make(chan struct{})
	go func() {
		broker.Publish(StreamEvent{Rev: 2, Kind: "decision"})
		broker.Publish(StreamEvent{Rev: 3, Kind: "decision"})
		close(pubDone)
	}()
	select {
	case <-pubDone:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Publish blocked on slow HTTP subscriber")
	}

	for _, wantRev := range []int64{2, 3} {
		if ev := decodeStreamEvent(t, nextEventOfType(t, fastOp.events, "update", 2*time.Second).Data); ev.Rev != wantRev {
			t.Fatalf("fast operator got rev=%d, want %d", ev.Rev, wantRev)
		}
		if ev := decodeStreamEvent(t, nextEventOfType(t, fastAg.events, "update", 2*time.Second).Data); ev.Rev != wantRev {
			t.Fatalf("fast agent got rev=%d, want %d", ev.Rev, wantRev)
		}
	}

	// Overflow slow subscriber's bounded channel while still blocked; Publish stays non-blocking.
	overflowDone := make(chan struct{})
	go func() {
		for rev := int64(4); rev <= 120; rev++ {
			broker.Publish(StreamEvent{Rev: rev, Kind: "revision"})
		}
		close(overflowDone)
	}()
	select {
	case <-overflowDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Publish blocked during slow subscriber buffer overflow")
	}

	// Release slow subscriber; because it was evicted, ServeTopic must exit immediately
	// without draining the stale buffered backlog.
	close(release)
	released = true
	select {
	case <-slowDone:
	case <-time.After(3 * time.Second):
		t.Fatal("evicted slow subscriber did not exit promptly after write unblocked")
	}
	slowRW.mu.Lock()
	slowBody := slowRW.buf.String()
	slowRW.mu.Unlock()
	if !strings.Contains(slowBody, `"rev":1`) {
		t.Fatalf("slow subscriber body missing event #1: %s", slowBody)
	}
	if strings.Contains(slowBody, `"rev":2`) || strings.Contains(slowBody, `"rev":4`) {
		t.Fatalf("evicted subscriber unexpectedly drained buffered backlog: %s", slowBody)
	}
}

func TestReliabilitySlowDirectSubscriberEviction(t *testing.T) {
	registerLeakCheck(t)

	broker := newTestBroker(t)
	fast := &channelMessageWriter{batches: make(chan []StreamEvent, 16)}
	_ = subscribeAndReadInitial(t, broker, fast, events.SseTopicAgent, "")

	hold := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(hold)
		}
	}()
	slow := &channelMessageWriter{
		batches: make(chan []StreamEvent, 16),
		hold:    hold,
		started: make(chan struct{}),
		holdRev: 1,
	}

	slowCtx, slowCancel := context.WithCancel(context.Background())
	defer slowCancel()
	slowErrCh := make(chan error, 1)
	go func() {
		slowErrCh <- broker.Subscribe(slowCtx, sse.Subscription{
			Client: slow,
			Topics: []string{events.SseTopicOperator},
		})
	}()
	select {
	case <-slow.batches:
	case <-time.After(2 * time.Second):
		t.Fatal("slow direct subscriber missing connected batch")
	}

	broker.Publish(StreamEvent{Rev: 1, Kind: "coordinator_turn", Private: true})
	select {
	case <-slow.started:
	case <-time.After(2 * time.Second):
		t.Fatal("slow direct subscriber did not enter Send")
	}

	// Event #2 and #3 reach fast agent subscriber before slow subscriber is released.
	broker.Publish(StreamEvent{Rev: 2, Kind: "decision"})
	broker.Publish(StreamEvent{Rev: 3, Kind: "decision"})
	for _, wantRev := range []int64{2, 3} {
		select {
		case got := <-fast.batches:
			if len(got) != 1 || got[0].Rev != wantRev {
				t.Fatalf("fast agent got %+v, want rev %d", got, wantRev)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("fast agent timed out waiting for rev %d while operator blocked", wantRev)
		}
	}

	// Trigger slow subscriber eviction via buffer overflow.
	for rev := int64(4); rev <= 100; rev++ {
		broker.Publish(StreamEvent{Rev: rev, Kind: "revision", Private: true})
	}
	close(hold)
	released = true

	select {
	case err := <-slowErrCh:
		if err == nil {
			t.Fatal("expected non-nil eviction error for overflowed subscriber")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("evicted direct subscriber did not terminate")
	}
}

func TestReliabilityReplayBoundariesOperatorAndAgent(t *testing.T) {
	registerLeakCheck(t)

	for _, n := range []int{127, 128, 129, 255, 256, 257, 384} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			broker := newTestBroker(t)
			for i := 1; i <= n; i++ {
				broker.Publish(StreamEvent{Rev: int64(i), Kind: "decision"})
			}

			for _, topic := range []string{events.SseTopicOperator, events.SseTopicAgent} {
				// Cursor at N-1 must replay exactly one event: N.
				wPrev := &channelMessageWriter{batches: make(chan []StreamEvent, 4)}
				prev := subscribeAndReadInitial(t, broker, wPrev, topic, fmt.Sprint(n-1))
				if len(prev) != 1 || prev[0].Kind != "decision" || prev[0].Rev != int64(n) {
					t.Fatalf("%s cursor=%d: got %+v, want single decision rev=%d", topic, n-1, prev, n)
				}

				// Cursor at latest N must replay 0 old events and emit only connected.
				wLatest := &channelMessageWriter{batches: make(chan []StreamEvent, 4)}
				latest := subscribeAndReadInitial(t, broker, wLatest, topic, fmt.Sprint(n))
				if len(latest) != 1 || latest[0].Kind != "connected" || latest[0].Rev != int64(n) {
					t.Fatalf("%s cursor=%d: got %d events (first=%+v), want single connected rev=%d", topic, n, len(latest), latest[0], n)
				}
			}
		})
	}
}

func TestReliabilityReplayEmptyStaleAndDuplicateRev(t *testing.T) {
	registerLeakCheck(t)

	broker := newTestBroker(t)
	for i := 1; i <= 129; i++ {
		broker.Publish(StreamEvent{Rev: int64(i), Kind: "decision"})
	}

	// Empty Last-Event-ID -> 0 replayed events, only connected.
	wEmpty := &channelMessageWriter{batches: make(chan []StreamEvent, 4)}
	gotEmpty := subscribeAndReadInitial(t, broker, wEmpty, events.SseTopicOperator, "")
	if len(gotEmpty) != 1 || gotEmpty[0].Kind != "connected" || gotEmpty[0].Rev != 129 {
		t.Fatalf("empty Last-Event-ID got %+v, want single connected rev=129", gotEmpty)
	}

	// Evicted/stale Last-Event-ID (1 was pushed out after 129 events) -> only connected.
	wStale := &channelMessageWriter{batches: make(chan []StreamEvent, 4)}
	gotStale := subscribeAndReadInitial(t, broker, wStale, events.SseTopicOperator, "1")
	if len(gotStale) != 1 || gotStale[0].Kind != "connected" || gotStale[0].Rev != 129 {
		t.Fatalf("stale Last-Event-ID got %+v, want single connected rev=129", gotStale)
	}

	// Duplicate Rev (e.g., turn start + turn end with same Rev) must both replay in order.
	broker.Publish(StreamEvent{Rev: 130, Kind: "coordinator_turn", Task: "start"})
	broker.Publish(StreamEvent{Rev: 130, Kind: "coordinator_turn", Task: "end"})
	wDup := &channelMessageWriter{batches: make(chan []StreamEvent, 4)}
	gotDup := subscribeAndReadInitial(t, broker, wDup, events.SseTopicOperator, "129")
	if len(gotDup) != 2 || gotDup[0].Task != "start" || gotDup[1].Task != "end" {
		t.Fatalf("duplicate rev replay got %+v, want [start, end]", gotDup)
	}
}

func TestReliabilityHTTPReplayBoundary128And256(t *testing.T) {
	registerLeakCheck(t)

	broker := newTestBroker(t)
	srv, tr := newTopicTestServer(t, broker)

	for _, boundary := range []int{128, 256} {
		start := boundary - 127
		for i := start; i <= boundary; i++ {
			broker.Publish(StreamEvent{Rev: int64(i), Kind: "decision"})
		}

		for _, path := range []string{"/operator", "/agent"} {
			// Last-Event-ID == boundary -> only connected, no replayed old events.
			cliLatest := openTrackedSSEClient(t, tr, srv.URL+path, fmt.Sprint(boundary), "", "")
			first := nextEventOfType(t, cliLatest.events, "update", 3*time.Second)
			ev := decodeStreamEvent(t, first.Data)
			if ev.Kind != "connected" || ev.Rev != int64(boundary) || first.LastEventID != fmt.Sprint(boundary) {
				cliLatest.Close()
				t.Fatalf("%s Last-Event-ID=%d: got id=%q ev=%+v, want connected rev=%d", path, boundary, first.LastEventID, ev, boundary)
			}
			select {
			case extra, ok := <-cliLatest.events:
				if ok {
					cliLatest.Close()
					t.Fatalf("%s Last-Event-ID=%d: unexpected extra event %+v", path, boundary, extra)
				}
			case <-time.After(50 * time.Millisecond):
			}
			cliLatest.Close()

			// Last-Event-ID == boundary-1 -> exactly one event (boundary).
			cliPrev := openTrackedSSEClient(t, tr, srv.URL+path, fmt.Sprint(boundary-1), "", "")
			rep := nextEventOfType(t, cliPrev.events, "update", 3*time.Second)
			repEv := decodeStreamEvent(t, rep.Data)
			if repEv.Kind != "decision" || repEv.Rev != int64(boundary) || rep.LastEventID != fmt.Sprint(boundary) {
				cliPrev.Close()
				t.Fatalf("%s Last-Event-ID=%d: got id=%q ev=%+v, want decision rev=%d", path, boundary-1, rep.LastEventID, repEv, boundary)
			}
			select {
			case extra, ok := <-cliPrev.events:
				if ok {
					cliPrev.Close()
					t.Fatalf("%s Last-Event-ID=%d: unexpected second event %+v", path, boundary-1, extra)
				}
			case <-time.After(50 * time.Millisecond):
			}
			cliPrev.Close()
		}
	}
}

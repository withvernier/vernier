package events_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/desk/events"
)

type headerSnapshotWriter struct {
	mu          sync.Mutex
	header      http.Header
	sentHeader  http.Header
	wroteHeader bool
	status      int
	readyOnce   sync.Once
	ready       chan struct{}
}

func newHeaderSnapshotWriter() *headerSnapshotWriter {
	return &headerSnapshotWriter{
		header: make(http.Header),
		ready:  make(chan struct{}),
	}
}

func (w *headerSnapshotWriter) Header() http.Header { return w.header }

func (w *headerSnapshotWriter) WriteHeader(code int) {
	w.mu.Lock()
	if !w.wroteHeader {
		w.wroteHeader = true
		w.status = code
		w.sentHeader = w.header.Clone()
	}
	w.mu.Unlock()
}

func (w *headerSnapshotWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return len(p), nil
}

func (w *headerSnapshotWriter) Flush() {
	w.readyOnce.Do(func() { close(w.ready) })
}

func TestEventBrokerLastRevMonotonicAndHub(t *testing.T) {
	t.Parallel()

	var nilBroker *events.EventBroker
	if got := nilBroker.LastRev(); got != 0 {
		t.Fatalf("nil broker LastRev = %d, want 0", got)
	}
	var nilHub *events.Hub
	if got := nilHub.LastRev(); got != 0 {
		t.Fatalf("nil hub LastRev = %d, want 0", got)
	}
	var emptyHub events.Hub
	if got := emptyHub.LastRev(); got != 0 {
		t.Fatalf("empty hub LastRev = %d, want 0", got)
	}

	broker := events.NewEventBroker(time.Hour)
	t.Cleanup(func() { _ = broker.Shutdown(context.Background()) })

	if got := broker.LastRev(); got != 0 {
		t.Fatalf("initial LastRev = %d, want 0", got)
	}
	broker.ObserveRev(-5)
	broker.ObserveRev(0)
	if got := broker.LastRev(); got != 0 {
		t.Fatalf("non-positive ObserveRev changed LastRev to %d", got)
	}

	broker.ObserveRev(12)
	broker.ObserveRev(7)
	if got := broker.LastRev(); got != 12 {
		t.Fatalf("monotonic LastRev = %d, want 12", got)
	}

	broker.Publish(events.StreamEvent{Rev: 42, Kind: "revision"})
	if got := broker.LastRev(); got != 42 {
		t.Fatalf("after Publish LastRev = %d, want 42", got)
	}

	hub := events.WithBroker(broker)
	if got := hub.LastRev(); got != 42 {
		t.Fatalf("hub LastRev = %d, want 42", got)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(base int64) {
			defer wg.Done()
			for step := range int64(25) {
				broker.ObserveRev(base + step)
				_ = hub.LastRev()
			}
		}(int64(100 + i*10))
	}
	wg.Wait()

	const wantMax = 100 + 7*10 + 24
	if got := broker.LastRev(); got != wantMax || hub.LastRev() != wantMax {
		t.Fatalf("concurrent LastRev broker=%d hub=%d, want %d", got, hub.LastRev(), wantMax)
	}
}

func TestEventBrokerServeTopicSetsCacheControlBeforeUpgrade(t *testing.T) {
	t.Parallel()

	broker := events.NewEventBroker(time.Hour)
	t.Cleanup(func() { _ = broker.Shutdown(context.Background()) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "http://desk.local/api/events", nil).WithContext(ctx)
	w := newHeaderSnapshotWriter()

	done := make(chan struct{})
	go func() {
		defer close(done)
		broker.ServeTopic(w, req, events.SseTopicOperator)
	}()

	select {
	case <-w.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSE headers flush")
	}
	cancel()
	<-done

	w.mu.Lock()
	sent := w.sentHeader.Clone()
	status := w.status
	w.mu.Unlock()

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if cc := sent.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("Cache-Control before sse.Upgrade = %q, want no-cache", cc)
	}
	if xab := sent.Get("X-Accel-Buffering"); xab != "no" {
		t.Fatalf("X-Accel-Buffering before sse.Upgrade = %q, want no", xab)
	}
}

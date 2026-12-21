package events_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
	"vernier/internal/desk/events"

	"github.com/tmaxmax/go-sse"
	"go.uber.org/goleak"
)

// sseLeakOptions ignores only TestMain's package-scoped shared PG cluster goroutines
// captured at test entry (and its background prewarm/drop loops if active).
func sseLeakOptions() []goleak.Option {
	return []goleak.Option{
		goleak.IgnoreCurrent(),
		goleak.IgnoreAnyFunction("vernier/internal/desk/desktest.(*Cluster).startBackgroundWorkers"),
	}
}

type trackedSSEClient struct {
	res    *http.Response
	events <-chan sse.Event
	done   <-chan struct{}
	cancel context.CancelFunc
}

func (c *trackedSSEClient) Close() {
	c.cancel()
	_ = c.res.Body.Close()
	<-c.done
}

func openTrackedSSEClient(t *testing.T, tr *http.Transport, rawURL, lastEventID, bearer, actor string) *trackedSSEClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Accept", "text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	hc := &http.Client{Timeout: 0, Transport: tr}
	res, err := hc.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		cancel()
		t.Fatalf("GET %s: HTTP %d", rawURL, res.StatusCode)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	events := make(chan sse.Event, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(events)
		defer func() { _ = res.Body.Close() }()
		for ev, readErr := range sse.Read(res.Body, nil) {
			if readErr != nil {
				return
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return &trackedSSEClient{res: res, events: events, done: done, cancel: cancel}
}

func TestSSELeakBrokerSubscribeCancelAndShutdown(t *testing.T) {
	defer goleak.VerifyNone(t, sseLeakOptions()...)

	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()

	broker := events.NewEventBroker(25 * time.Millisecond)
	broker.ObserveRev(10)
	srv := httptest.NewServer(broker)
	defer srv.Close()

	c1 := openTrackedSSEClient(t, tr, srv.URL, "", "", "")
	c2 := openTrackedSSEClient(t, tr, srv.URL, "", "", "")

	// Wait for initial connected + heartbeat ping on both clients.
	_ = nextEventOfType(t, c1.events, "update", 15*time.Second)
	_ = nextEventOfType(t, c2.events, "update", 15*time.Second)
	_ = nextEventOfType(t, c1.events, "ping", 15*time.Second)

	// Publish live event and verify both clients receive it.
	broker.Publish(StreamEvent{Rev: 11, Kind: "mail", Task: "VRN-450"})
	if ev := decodeStreamEvent(t, nextEventOfType(t, c1.events, "update", 15*time.Second).Data); ev.Rev != 11 {
		t.Fatalf("c1 got rev=%d, want 11", ev.Rev)
	}
	if ev := decodeStreamEvent(t, nextEventOfType(t, c2.events, "update", 15*time.Second).Data); ev.Rev != 11 {
		t.Fatalf("c2 got rev=%d, want 11", ev.Rev)
	}

	// Disconnect c1 early, publish rev 12 to c2, then reconnect c3 with replay from rev 11.
	c1.Close()
	broker.Publish(StreamEvent{Rev: 12, Kind: "decision", Task: "VRN-450"})
	if ev := decodeStreamEvent(t, nextEventOfType(t, c2.events, "update", 15*time.Second).Data); ev.Rev != 12 {
		t.Fatalf("c2 got rev=%d, want 12", ev.Rev)
	}
	c3 := openTrackedSSEClient(t, tr, srv.URL, "11", "", "")
	if ev := decodeStreamEvent(t, nextEventOfType(t, c3.events, "update", 15*time.Second).Data); ev.Rev != 12 {
		t.Fatalf("c3 replay got rev=%d, want 12", ev.Rev)
	}

	// Shutdown broker cleanly and wait for active streams to terminate.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := broker.Shutdown(shutCtx); err != nil {
		t.Fatalf("broker.Shutdown: %v", err)
	}
	c2.Close()
	c3.Close()
}

func TestSSELeakAppEventsOperatorAndAgentLifecycle(t *testing.T) {
	defer goleak.VerifyNone(t, sseLeakOptions()...)

	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	app := &App{stream: events.WithBroker(events.NewEventBroker(30 * time.Millisecond))}
	srv := &http.Server{Handler: app.Handler(host), WriteTimeout: 25 * time.Second}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(l) }()

	eventsURL := "http://" + host + "/api/events"
	opClient := openTrackedSSEClient(t, tr, eventsURL, "", app.OperatorToken(), "")
	agClient := openTrackedSSEClient(t, tr, eventsURL, "", "", "agent")

	_ = nextEventOfType(t, opClient.events, "update", 15*time.Second)
	_ = nextEventOfType(t, agClient.events, "update", 15*time.Second)

	// Private event reaches operator only; public event reaches both.
	app.stream.Publish(StreamEvent{Rev: 2, Kind: "mail", Private: true})
	app.stream.Publish(StreamEvent{Rev: 3, Kind: "revision"})

	if ev := decodeStreamEvent(t, nextEventOfType(t, opClient.events, "update", 15*time.Second).Data); ev.Rev != 2 {
		t.Fatalf("operator expected private rev=2, got %+v", ev)
	}
	if ev := decodeStreamEvent(t, nextEventOfType(t, opClient.events, "update", 15*time.Second).Data); ev.Rev != 3 {
		t.Fatalf("operator expected public rev=3, got %+v", ev)
	}
	if ev := decodeStreamEvent(t, nextEventOfType(t, agClient.events, "update", 15*time.Second).Data); ev.Rev != 3 {
		t.Fatalf("agent expected public rev=3 (skipping private rev=2), got %+v", ev)
	}

	agClient.Close()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := app.ShutdownEvents(shutCtx); err != nil {
		t.Fatalf("ShutdownEvents: %v", err)
	}
	opClient.Close()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("srv.Shutdown: %v", err)
	}
	<-serveDone
}

func TestSSELeakRapidConnectDisconnectBurst(t *testing.T) {
	defer goleak.VerifyNone(t, sseLeakOptions()...)

	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()

	broker := events.NewEventBroker(40 * time.Millisecond)
	srv := httptest.NewServer(broker)
	defer srv.Close()

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cli := openTrackedSSEClient(t, tr, srv.URL, "", "", "")
			_ = nextEventOfType(t, cli.events, "update", 15*time.Second)
			broker.Publish(StreamEvent{Rev: int64(idx + 1), Kind: "revision"})
			cli.Close()
		}(i)
	}
	wg.Wait()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := broker.Shutdown(shutCtx); err != nil {
		t.Fatalf("broker.Shutdown: %v", err)
	}
}

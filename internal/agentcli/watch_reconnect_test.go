package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/ops"
)

func watchReconnectState(rev int64, letterIDs ...int64) state {
	s := state{Project: "proj-watch-reconnect"}
	s.Data.Rev = rev
	s.Data.Tasks = []task{{
		ID: "task-1", Number: 101, Plan: 1, Verdict: "approve", State: "results_due",
		Parts: []part{{Key: "R1", State: "missing"}},
	}}
	for _, id := range letterIDs {
		priv := false
		s.Data.Letters = append(s.Data.Letters, letter{
			ID: id, Thread: "thr-1", Task: "task-1", Private: &priv, Status: "pending",
		})
	}
	return s
}

func startWatchMockDesk(t *testing.T, initial state) (*httptest.Server, int, *atomic.Pointer[state], chan struct{}, chan int64) {
	t.Helper()
	var snap atomic.Pointer[state]
	snap.Store(&initial)
	sseConnected := make(chan struct{}, 4)
	sseNotify := make(chan int64, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := snap.Load()
		switch r.URL.Path {
		case "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cur)
		case "/api/revision":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, cur.Data.Rev)
		case "/api/events":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			_, _ = fmt.Fprintf(w, "id: %d\nevent: update\ndata: {\"rev\":%d,\"kind\":\"connected\"}\n\n", cur.Data.Rev, cur.Data.Rev)
			flusher.Flush()
			select {
			case sseConnected <- struct{}{}:
			default:
			}
			for {
				select {
				case nextRev := <-sseNotify:
					_, _ = fmt.Fprintf(w, "id: %d\nevent: update\ndata: {\"rev\":%d,\"kind\":\"mail\"}\n\n", nextRev, nextRev)
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, testServerPort(t, srv), &snap, sseConnected, sseNotify
}

func configureFastWatchReconnectTimers(t *testing.T) {
	t.Helper()
	origLookup := lookupLivePortFn
	origBackoffs := portRetryBackoffs
	origInitial := watchReconnectInitial
	origMax := watchReconnectMax
	t.Cleanup(func() {
		lookupLivePortFn = origLookup
		portRetryBackoffs = origBackoffs
		watchReconnectInitial = origInitial
		watchReconnectMax = origMax
	})
	portRetryBackoffs = []time.Duration{15 * time.Millisecond, 30 * time.Millisecond}
	watchReconnectInitial = 25 * time.Millisecond
	watchReconnectMax = 80 * time.Millisecond
}

func TestWatchReconnectOnDaemonPortSwitch(t *testing.T) {
	configureFastWatchReconnectTimers(t)
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_PORT", "")
	t.Chdir(t.TempDir())

	srvA, portA, _, sseA, _ := startWatchMockDesk(t, watchReconnectState(10, 1))

	var livePort atomic.Int32
	livePort.Store(int32(portA))
	lookupLivePortFn = func(string) (int, bool) {
		p := int(livePort.Load())
		if p <= 0 {
			return 0, false
		}
		return p, true
	}

	// Read and ack initial state at rev 10 so watch blocks waiting for rev > 10.
	c := local(ops.DefaultDeskPort)
	t.Cleanup(func() {
		c.http.CloseIdleConnections()
		c.stream.CloseIdleConnections()
	})
	initOut, err := c.delivery(t.Context(), "inbox", []string{"-consumer", "watcher"})
	if err != nil {
		t.Fatalf("initial inbox: %v", err)
	}
	initCursor, _ := initOut["cursor"].(string)
	if initCursor == "" {
		t.Fatalf("expected non-empty initial cursor, got %+v", initOut)
	}
	if _, err := c.delivery(t.Context(), "ack", []string{"-consumer", "watcher", "-cursor", initCursor}); err != nil {
		t.Fatalf("initial ack: %v", err)
	}

	type watchResult struct {
		out object
		err error
	}
	resCh := make(chan watchResult, 1)
	go func() {
		out, werr := c.delivery(t.Context(), "watch", []string{"-consumer", "watcher", "-timeout", "15s"})
		resCh <- watchResult{out: out, err: werr}
	}()

	select {
	case <-sseA:
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not attach SSE to server A")
	}

	// Simulate vrn-desk shutdown + brief downtime + restart on a new port B with a new letter.
	livePort.Store(0)
	srvA.CloseClientConnections()
	srvA.Close()

	time.Sleep(60 * time.Millisecond)

	_, portB, _, _, _ := startWatchMockDesk(t, watchReconnectState(11, 1, 2))
	livePort.Store(int32(portB))

	var res watchResult
	select {
	case res = <-resCh:
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not recover after daemon moved to new port")
	}
	if res.err != nil {
		t.Fatalf("watch failed across daemon port switch: %v", res.err)
	}
	changes, ok := res.out["changes"].([]object)
	if !ok || len(changes) != 1 || changes[0]["letter"] != int64(2) {
		t.Fatalf("expected only new letter 2 (cursor preserved), got %+v", res.out["changes"])
	}
	if gotRev, _ := res.out["rev"].(int64); gotRev != 11 {
		t.Fatalf("watch rev = %v, want 11", res.out["rev"])
	}
	newCursor, _ := res.out["cursor"].(string)
	if newCursor == "" || newCursor == initCursor {
		t.Fatalf("expected new cursor after reconnect, got %q", newCursor)
	}

	// Acking on the relocated server must succeed and leave 0 unread changes.
	cAfter := local(ops.DefaultDeskPort)
	if _, err := cAfter.delivery(t.Context(), "ack", []string{"-consumer", "watcher", "-cursor", newCursor}); err != nil {
		t.Fatalf("ack after reconnect: %v", err)
	}
	afterInbox, err := cAfter.delivery(t.Context(), "inbox", []string{"-consumer", "watcher"})
	if err != nil {
		t.Fatalf("inbox after ack: %v", err)
	}
	if rem, _ := afterInbox["changes"].([]object); len(rem) != 0 {
		t.Fatalf("expected 0 unread changes after ack, got %+v", rem)
	}
}

func TestWatchReconnectResumesSSEOnSameRevNewPort(t *testing.T) {
	configureFastWatchReconnectTimers(t)
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_PORT", "")
	t.Chdir(t.TempDir())

	srvA, portA, _, sseA, _ := startWatchMockDesk(t, watchReconnectState(20, 10))
	var livePort atomic.Int32
	livePort.Store(int32(portA))
	lookupLivePortFn = func(string) (int, bool) {
		p := int(livePort.Load())
		if p <= 0 {
			return 0, false
		}
		return p, true
	}

	c := local(ops.DefaultDeskPort)
	initOut, err := c.delivery(t.Context(), "inbox", []string{"-consumer", "sse-watcher"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.delivery(t.Context(), "ack", []string{"-consumer", "sse-watcher", "-cursor", initOut["cursor"].(string)}); err != nil {
		t.Fatal(err)
	}

	type watchResult struct {
		out object
		err error
	}
	resCh := make(chan watchResult, 1)
	go func() {
		out, werr := c.delivery(t.Context(), "watch", []string{"-consumer", "sse-watcher", "-timeout", "15s"})
		resCh <- watchResult{out: out, err: werr}
	}()

	select {
	case <-sseA:
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not attach SSE to server A")
	}

	// Start server B at the SAME revision 20, then shut down server A.
	_, portB, snapB, sseB, notifyB := startWatchMockDesk(t, watchReconnectState(20, 10))
	livePort.Store(int32(portB))
	srvA.CloseClientConnections()
	srvA.Close()

	// Wait until watch re-attaches SSE on server B.
	select {
	case <-sseB:
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not re-attach SSE to relocated server B")
	}

	// Now emit a new event via SSE on server B.
	next := watchReconnectState(21, 10, 11)
	snapB.Store(&next)
	notifyB <- 21

	select {
	case res := <-resCh:
		if res.err != nil {
			t.Fatalf("watch failed on server B SSE event: %v", res.err)
		}
		changes, _ := res.out["changes"].([]object)
		if len(changes) != 1 || changes[0]["letter"] != int64(11) {
			t.Fatalf("expected letter 11 from server B SSE, got %+v", res.out["changes"])
		}
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not receive SSE event from relocated server B")
	}
}

func TestWatchReconnectPinnedPortDoesNotSwitch(t *testing.T) {
	configureFastWatchReconnectTimers(t)
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_PORT", "")
	t.Chdir(t.TempDir())

	srvA, portA, _, sseA, _ := startWatchMockDesk(t, watchReconnectState(30, 1))

	var mu sync.Mutex
	var hitsB int
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsB++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/revision" {
			_, _ = fmt.Fprint(w, 31)
			return
		}
		_ = json.NewEncoder(w).Encode(watchReconnectState(31, 1, 2))
	}))
	t.Cleanup(srvB.Close)
	portB := testServerPort(t, srvB)

	lookupLivePortFn = func(string) (int, bool) {
		return portB, true
	}

	// Explicitly pinned client on portA must NOT migrate to portB.
	c := local(portA)
	if c.autoPort {
		t.Fatalf("expected pinned client for port %d", portA)
	}
	initOut, err := c.delivery(t.Context(), "inbox", []string{"-consumer", "pinned-watcher"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.delivery(t.Context(), "ack", []string{"-consumer", "pinned-watcher", "-cursor", initOut["cursor"].(string)}); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, werr := c.delivery(t.Context(), "watch", []string{"-consumer", "pinned-watcher", "-timeout", "220ms"})
		errCh <- werr
	}()

	select {
	case <-sseA:
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not connect to server A")
	}
	srvA.CloseClientConnections()
	srvA.Close()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded for pinned port, got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("pinned watch did not respect timeout")
	}

	mu.Lock()
	defer mu.Unlock()
	if hitsB != 0 {
		t.Fatalf("pinned watch must not switch to port %s, got %d requests", strconv.Itoa(portB), hitsB)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInvalidDeliveryFlags(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	port := fixture(t, nil)
	for _, line := range []string{
		"inbox -consumer ../x",
		"watch -timeout -1s",
		"ack",
		"ack -cursor unknown",
		"review 0",
		"review 100",
		"inbox -timeout 1s",
		"watch -run 7",
		"inbox -run 7",
		"ack -run 7 -cursor tok",
		"watch -task VRN-102 -run 0",
		"watch -task VRN-102 -run -1",
		"watch -task bad",
		"inbox -task VRN-0",
		"ack -task VRN-102 -run 0 -cursor tok",
	} {
		if _, err := invoke(port, line); err == nil {
			t.Error(line)
		}
	}
	for _, argv := range [][]string{
		{"-port", port, "watch", "-project", ""},
		{"-port", port, "watch", "-project", " local "},
		{"-port", port, "inbox", "-task", ""},
	} {
		if err := run(context.Background(), argv, strings.NewReader(""), &strings.Builder{}); err == nil {
			t.Errorf("expected error for %q", argv)
		}
	}
}

func TestRefusalReasonProblemJSONAndTextPlain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/problem-400":
			w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"title":"Bad Request","status":400,"detail":"R1: путь outside.go выходит за пределы плана."}`))
		case "/problem-422":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"title":"Unprocessable Entity","status":422,"detail":"Подтвердите изменение на странице карточки."}`))
		case "/problem-title-only":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"title":"Conflict","status":409}`))
		case "/text-400":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("R1: legacy plain error\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := client{origin: srv.URL, http: srv.Client()}

	var out object
	if err := c.requestForPart(t.Context(), http.MethodPost, "/problem-400", []byte(`{}`), &out, "R1"); err == nil ||
		err.Error() != "R1: путь outside.go выходит за пределы плана." {
		t.Fatalf("problem 400 = %v", err)
	}
	if err := c.requestForPart(t.Context(), http.MethodPost, "/problem-422", []byte(`{}`), &out, "R1"); err == nil ||
		err.Error() != "R1: Подтвердите изменение на странице карточки." {
		t.Fatalf("problem 422 = %v", err)
	}
	if err := c.requestForPart(t.Context(), http.MethodPost, "/problem-title-only", []byte(`{}`), &out, "R1"); err == nil ||
		err.Error() != "R1: Conflict. Проверьте next" {
		t.Fatalf("problem title fallback = %v", err)
	}
	if err := c.requestForPart(t.Context(), http.MethodPost, "/text-400", []byte(`{}`), &out, "R1"); err == nil ||
		err.Error() != "R1: legacy plain error. Проверьте next" {
		t.Fatalf("text/plain fallback = %v", err)
	}
}

func TestWatchInstantWakeupViaSSE(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	var (
		mu             sync.Mutex
		rev            int64 = 12
		revCalls       atomic.Int32
		sseConnected   = make(chan struct{}, 1)
		seenDeskHeader atomic.Bool
		seenLastID     atomic.Value
	)
	trigger := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/events":
			if r.Header.Get("X-VRN-Desk") == "1" {
				seenDeskHeader.Store(true)
			}
			seenLastID.Store(r.Header.Get("Last-Event-ID"))
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			fmt.Fprint(w, "id: 12\nevent: update\ndata: {\"rev\":12,\"kind\":\"connected\"}\n\n")
			flusher.Flush()
			select {
			case sseConnected <- struct{}{}:
			default:
			}
			// Send a heartbeat ping before the actual update to verify pings are ignored.
			fmt.Fprint(w, "event: ping\ndata: {\"ts\":\"2026-01-01T00:00:00Z\"}\n\n")
			flusher.Flush()
			select {
			case <-trigger:
				fmt.Fprint(w, "id: 13\nevent: update\ndata: {\"rev\":13,\"kind\":\"mail\",\"letter\":28}\n\n")
				flusher.Flush()
			case <-r.Context().Done():
			}
		case "/api/revision":
			revCalls.Add(1)
			mu.Lock()
			cur := rev
			mu.Unlock()
			fmt.Fprint(w, cur)
		case "/api/state":
			mu.Lock()
			cur := rev
			mu.Unlock()
			if cur == 12 {
				fmt.Fprint(w, sample)
				return
			}
			updated := strings.Replace(sample, `"rev":12`, `"rev":13`, 1)
			fmt.Fprint(w, strings.Replace(updated, `"letters":[`, `"letters":[{"id":28,"private":false,"task":"u","parent":22,"status":"linked","body":"sse-only-secret"},`, 1))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	initRaw, err := invoke(port, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	cursor := decodeJSON(t, initRaw)["cursor"].(string)
	if _, err := invoke(port, "ack -cursor "+cursor); err != nil {
		t.Fatal(err)
	}

	type watchResult struct {
		out string
		err error
	}
	resCh := make(chan watchResult, 1)
	go func() {
		out, err := invoke(port, "watch -timeout 3s")
		resCh <- watchResult{out, err}
	}()

	select {
	case <-sseConnected:
	case <-time.After(time.Second):
		t.Fatal("watch did not subscribe to /api/events")
	}

	// Publish update while watch is waiting on SSE and measure wakeup latency.
	start := time.Now()
	mu.Lock()
	rev = 13
	mu.Unlock()
	close(trigger)

	res := <-resCh
	elapsed := time.Since(start)
	if res.err != nil {
		t.Fatalf("watch failed: %v", res.err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("SSE wakeup took %v, expected instant delivery (<500ms)", elapsed)
	}
	if !strings.Contains(res.out, `"letter":28`) || strings.Contains(res.out, "sse-only-secret") {
		t.Fatalf("unexpected watch output: %s", res.out)
	}
	if revCalls.Load() != 0 {
		t.Fatalf("expected 0 /api/revision polls while SSE active, got %d", revCalls.Load())
	}
	if !seenDeskHeader.Load() {
		t.Fatal("missing X-VRN-Desk: 1 header on /api/events")
	}
	if gotID, _ := seenLastID.Load().(string); gotID != "12" {
		t.Fatalf("Last-Event-ID=%q, want 12", gotID)
	}
}

func TestWatchFallbackOnSSE404AndStreamDrop(t *testing.T) {
	cases := []struct {
		name      string
		sseHandle func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name: "404_fallback",
			sseHandle: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
		},
		{
			name: "stream_drop_fallback",
			sseHandle: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher := w.(http.Flusher)
				fmt.Fprint(w, "id: 12\nevent: update\ndata: {\"rev\":12,\"kind\":\"connected\"}\n\n")
				flusher.Flush()
				// Close stream immediately without delivering rev 13.
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
			var (
				sseCalls atomic.Int32
				revCalls atomic.Int32
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/events":
					sseCalls.Add(1)
					tc.sseHandle(w, r)
				case "/api/revision":
					n := revCalls.Add(1)
					if n >= 2 {
						fmt.Fprint(w, 13)
						return
					}
					fmt.Fprint(w, 12)
				case "/api/state":
					if revCalls.Load() < 2 {
						fmt.Fprint(w, sample)
						return
					}
					updated := strings.Replace(sample, `"rev":12`, `"rev":13`, 1)
					fmt.Fprint(w, strings.Replace(updated, `"letters":[`, `"letters":[{"id":28,"private":false,"task":"u","parent":22,"status":"linked","body":"fallback-body"},`, 1))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
			initRaw, err := invoke(port, "inbox")
			if err != nil {
				t.Fatal(err)
			}
			cursor := decodeJSON(t, initRaw)["cursor"].(string)
			if _, err := invoke(port, "ack -cursor "+cursor); err != nil {
				t.Fatal(err)
			}

			out, err := invoke(port, "watch -timeout 4s")
			if err != nil {
				t.Fatalf("watch fallback failed: %v", err)
			}
			if !strings.Contains(out, `"letter":28`) || strings.Contains(out, "fallback-body") {
				t.Fatalf("unexpected fallback output: %s", out)
			}
			if sseCalls.Load() < 1 {
				t.Fatal("expected watch to attempt /api/events before fallback")
			}
			if revCalls.Load() < 2 {
				t.Fatalf("expected fallback polling of /api/revision, got %d calls", revCalls.Load())
			}
		})
	}
}

func decodeJSON(t *testing.T, raw string) object {
	t.Helper()
	var out object
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("bad json %q: %v", raw, err)
	}
	return out
}

func TestScopedWatchIgnoresOtherTaskAndPrivateChanges(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	port, update := startStateServer(t, scopedFixtureState())
	privFalse := false
	excelScope := "-project local -task VRN-102 -run 7 -consumer excel"

	initRaw, err := invoke(port, "inbox "+excelScope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(port, "ack "+excelScope+" -cursor "+decodeJSON(t, initRaw)["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	// Changes in CSV, unlinked proposals, and private Excel letters must NOT wake Excel watch.
	update(func(s *state) {
		s.Data.Rev = 13
		s.Data.Letters[0].Body = "private-edit-only"
		s.Data.Letters = append(s.Data.Letters,
			letter{ID: 29, Task: "v", Parent: 25, Private: &privFalse, Body: "csv-only", Status: "linked"},
			letter{ID: 31, Private: &privFalse, Body: "proposal-only", Status: "pending"},
		)
		s.Data.Tasks[1].Title = "CSV Renamed"
	})
	if out, err := invoke(port, "watch "+excelScope+" -timeout 150ms"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("excel watch woke on unrelated change: err=%v out=%s", err, out)
	}

	// Visible reply on Excel wakes Excel watch immediately.
	update(func(s *state) {
		s.Data.Rev = 14
		s.Data.Letters = append(s.Data.Letters,
			letter{ID: 33, Task: "u", Parent: 22, Private: &privFalse, Body: "excel-answer", Status: "linked"},
		)
	})
	outRaw, err := invoke(port, "watch "+excelScope+" -timeout 2s")
	if err != nil || !strings.Contains(outRaw, `"letter":33`) || strings.Contains(outRaw, "excel-answer") {
		t.Fatalf("excel watch failed: %v %s", err, outRaw)
	}
}

func TestScopedWatchProjectMismatchAndTaskOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", dir)
	port, update := startStateServer(t, scopedFixtureState())

	// Wrong project must fail without writing any cursor file.
	for _, cmd := range []string{
		"inbox -project other -task VRN-102 -run 7",
		"watch -project other -task VRN-102 -run 7 -timeout 1s",
		"ack -project other -task VRN-102 -run 7 -cursor tok",
		"inbox -project local -task VRN-999",
	} {
		if _, err := invoke(port, cmd); err == nil {
			t.Fatalf("expected error for %s", cmd)
		}
	}
	if paths, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(paths) != 0 {
		t.Fatalf("project mismatch created cursor files: %v", paths)
	}

	// Task-only subscription (without -run) works and stays isolated from run-scoped subscription.
	taskOnlyRaw, err := invoke(port, "inbox -project local -task VRN-102")
	if err != nil {
		t.Fatal(err)
	}
	taskOnly := decodeJSON(t, taskOnlyRaw)
	if taskOnly["task"] != "VRN-102" || taskOnly["run"] != nil || taskOnly["run_active"] != nil {
		t.Fatalf("unexpected task-only response: %v", taskOnly)
	}
	if strings.Contains(taskOnlyRaw, "VRN-103") || strings.Contains(taskOnlyRaw, "msg-25") {
		t.Fatalf("task-only leaked other task: %s", taskOnlyRaw)
	}
	if _, err := invoke(port, "ack -project local -task VRN-102 -cursor "+taskOnly["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	// Run-scoped subscription still sees its own unacked initial state.
	runScopedRaw, err := invoke(port, "inbox -project local -task VRN-102 -run 7")
	if err != nil {
		t.Fatal(err)
	}
	if len(decodeJSON(t, runScopedRaw)["changes"].([]any)) == 0 {
		t.Fatalf("task-only ack disturbed run-scoped cursor: %s", runScopedRaw)
	}

	// Demo mode (empty project) rejects explicit -project.
	update(func(s *state) { s.Project = "" })
	if _, err := invoke(port, "inbox -project local -task VRN-102"); err == nil {
		t.Fatal("expected demo project mismatch error")
	}
}

func scopedFixtureState() state {
	privTrue, privFalse := true, false
	var s state
	s.Project = "local"
	s.Data.Rev = 12
	s.Data.Tasks = []task{
		{
			Number: 102, ID: "u", Title: "SecretExcelTitle", Kind: "work", Repo: "local", Branch: "main",
			Plan: 2, Request: 3, Verdict: "approve", State: "results_due",
			Parts: []part{{Key: "R1", Source: 9, Version: 2, State: "returned", Request: 5}},
			Runs:  []binding{{ID: 7, Plan: 2, Part: "R1", Root: "/wt/excel", Branch: "feat/excel", Base: "aaa"}},
			History: []review{
				{ID: 3, Plan: 2, Decision: "approve", Spec: "excel-spec-body"},
				{ID: 5, Plan: 2, Key: "R1", Decision: "return", Reason: "excel-review-note"},
			},
		},
		{
			Number: 103, ID: "v", Title: "SecretCSVTitle", Kind: "work", Repo: "local", Branch: "main",
			Plan: 1, Request: 6, Verdict: "approve", State: "results_due",
			Parts:   []part{{Key: "R1", Source: 10, Version: 1, State: "missing"}},
			Runs:    []binding{{ID: 8, Plan: 1, Part: "R1", Root: "/wt/csv", Branch: "feat/csv", Base: "bbb"}},
			History: []review{{ID: 6, Plan: 1, Decision: "approve", Spec: "csv-spec-body"}},
		},
	}
	s.Data.Letters = []letter{
		{ID: 21, Task: "u", Private: &privTrue, Body: "excel-private-secret", Status: "pending"},
		{ID: 22, Task: "u", Parent: 21, Private: &privFalse, Body: "excel-initial-body", Status: "linked"},
		{ID: 24, Private: &privFalse, Body: "proposal-secret", Status: "pending"},
		{ID: 25, Task: "v", Private: &privFalse, Body: "csv-initial-body", Status: "linked"},
	}
	return s
}

func startStateServer(t *testing.T, initial state) (string, func(func(*state))) {
	t.Helper()
	var mu sync.Mutex
	cur := initial
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
			return
		}
		mu.Lock()
		snap := cur
		mu.Unlock()
		switch r.URL.Path {
		case "/api/events":
			w.WriteHeader(http.StatusNotFound)
		case "/api/revision":
			fmt.Fprint(w, snap.Data.Rev)
		case "/api/state":
			_ = json.NewEncoder(w).Encode(snap)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	update := func(fn func(*state)) {
		mu.Lock()
		defer mu.Unlock()
		fn(&cur)
	}
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), update
}

func TestWatchPreservesIntermediateDecisionWithoutDuplicate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", dir)
	base := scopedFixtureState()
	base.Data.Tasks[0].History[1].Decision = ""
	base.Data.Tasks[0].History[1].Reason = ""
	port, update := startStateServer(t, base)
	scope := "-project local -task VRN-102 -run 7 -consumer excel"

	initRaw, err := invoke(port, "inbox "+scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(port, "ack "+scope+" -cursor "+decodeJSON(t, initRaw)["cursor"].(string)); err != nil {
		t.Fatal(err)
	}

	// Decision 1: intermediate return on review-5; notification is observed, not acked.
	update(func(s *state) {
		s.Data.Rev = 13
		s.Data.Tasks[0].History = append([]review(nil), s.Data.Tasks[0].History...)
		s.Data.Tasks[0].History[1].Decision = "return"
		s.Data.Tasks[0].History[1].Reason = "intermediate-return-secret"
	})
	firstRaw, err := invoke(port, "watch "+scope+" -timeout 2s")
	if err != nil {
		t.Fatal(err)
	}
	first := decodeJSON(t, firstRaw)
	firstCursor := first["cursor"].(string)
	firstChanges := first["changes"].([]any)
	if len(firstChanges) != 1 || firstChanges[0].(map[string]any)["decision"] != "return" {
		t.Fatalf("expected 1 return event, got %v", firstChanges)
	}
	// Redelivering the same event must not create a second decision.
	dupRaw, err := invoke(port, "watch "+scope+" -timeout 2s")
	if err != nil {
		t.Fatal(err)
	}
	dup := decodeJSON(t, dupRaw)
	if dup["cursor"] != firstCursor || len(dup["changes"].([]any)) != 1 {
		t.Fatalf("redelivery duplicated decision: %v", dup)
	}

	// Decision 2 on the same review-5 before ack: approve.
	update(func(s *state) {
		s.Data.Rev = 14
		s.Data.Tasks[0].History = append([]review(nil), s.Data.Tasks[0].History...)
		s.Data.Tasks[0].History[1].Decision = "approve"
		s.Data.Tasks[0].History[1].Reason = "final-approve-secret"
	})
	bothRaw, err := invoke(port, "watch "+scope+" -timeout 2s")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bothRaw, "intermediate-return-secret") || strings.Contains(bothRaw, "final-approve-secret") {
		t.Fatalf("watch output leaked review reason: %s", bothRaw)
	}
	both := decodeJSON(t, bothRaw)
	bothCursor := both["cursor"].(string)
	changes := both["changes"].([]any)
	if len(changes) != 2 ||
		changes[0].(map[string]any)["decision"] != "return" ||
		changes[1].(map[string]any)["decision"] != "approve" {
		t.Fatalf("watch collapsed intermediate return: %v", changes)
	}

	// Unrelated task revision keeps exact 2 events and stable cursor without duplication.
	update(func(s *state) {
		s.Data.Rev = 15
		s.Data.Tasks = append([]task(nil), s.Data.Tasks...)
		s.Data.Tasks[1].Title = "CSV Updated"
	})
	stableRaw, err := invoke(port, "inbox "+scope)
	if err != nil {
		t.Fatal(err)
	}
	stable := decodeJSON(t, stableRaw)
	if stable["cursor"] != bothCursor || len(stable["changes"].([]any)) != 2 {
		t.Fatalf("unrelated rev altered pending sequence: %v", stable)
	}

	// Verify state files on disk stay private and leak no secrets.
	for _, pattern := range []string{"*.json", "*.events"} {
		paths, _ := filepath.Glob(filepath.Join(dir, pattern))
		if len(paths) != 1 {
			t.Fatalf("expected 1 %s file, got %v", pattern, paths)
		}
		info, err := os.Stat(paths[0])
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("file permissions %s: %v", paths[0], err)
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"intermediate-return-secret", "final-approve-secret", "SecretExcelTitle", "excel-private-secret"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("%s persisted %q", paths[0], secret)
			}
		}
	}

	if _, err := invoke(port, "ack "+scope+" -cursor "+firstCursor); err == nil {
		t.Fatal("ack accepted superseded cursor")
	}
	for range 2 {
		ackRaw, err := invoke(port, "ack "+scope+" -cursor "+bothCursor)
		if err != nil || decodeJSON(t, ackRaw)["rev"] != float64(14) {
			t.Fatalf("ack failed: %v %s", err, ackRaw)
		}
	}
	if evPaths, _ := filepath.Glob(filepath.Join(dir, "*.events")); len(evPaths) != 0 {
		t.Fatalf("event log not removed after ack: %v", evPaths)
	}
	afterRaw, err := invoke(port, "inbox "+scope)
	if err != nil || len(decodeJSON(t, afterRaw)["changes"].([]any)) != 0 {
		t.Fatalf("expected empty inbox after ack: %v %s", err, afterRaw)
	}
}

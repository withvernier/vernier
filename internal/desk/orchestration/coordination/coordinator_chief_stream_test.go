package coordination_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/orchestration/coordination"
)

func startChiefStreamTestServer(t *testing.T, f *coordTestFixture) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	srv.Config.Handler = f.app.Handler(host)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, host
}

type chiefSSEReader struct {
	scanner *bufio.Scanner
	closeFn func()
}

func openChiefSSE(t *testing.T, ctx context.Context, rawURL, bearer string, cookies []*http.Cookie, headers map[string]string) (*http.Response, *chiefSSEReader) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("new SSE request: %v", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 4096), 256*1024)
	return resp, &chiefSSEReader{
		scanner: sc,
		closeFn: func() { _ = resp.Body.Close() },
	}
}

func (r *chiefSSEReader) nextEvent(t *testing.T) (string, coordination.ChiefStreamEvent) {
	t.Helper()
	var evName string
	var dataLines []string
	for r.scanner.Scan() {
		line := r.scanner.Text()
		if line == "" {
			if len(dataLines) == 0 {
				continue
			}
			var ev coordination.ChiefStreamEvent
			raw := strings.Join(dataLines, "\n")
			if err := json.Unmarshal([]byte(raw), &ev); err != nil {
				t.Fatalf("unmarshal SSE data %q: %v", raw, err)
			}
			return evName, ev
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "event:"); ok {
			evName = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(rest))
		}
	}
	t.Fatalf("SSE stream ended unexpectedly: err=%v", r.scanner.Err())
	return "", coordination.ChiefStreamEvent{}
}

func emitSampleChiefStreamEvents(onEvent func(coordinator.ParsedEvent)) {
	if onEvent == nil {
		return
	}
	onEvent(coordinator.ParsedEvent{
		Stream: coordinator.StreamStdout, Kind: coordinator.EventThinking,
		Summary: "Inspecting open cards", Delta: "Inspecting open cards",
	})
	onEvent(coordinator.ParsedEvent{
		Stream: coordinator.StreamStdout, Kind: coordinator.EventToolStart,
		ToolName: "Bash", Summary: "tool: Bash",
	})
	onEvent(coordinator.ParsedEvent{
		Stream: coordinator.StreamStdout, Kind: coordinator.EventToolEnd,
		ToolName: "Bash", Summary: "exit 0",
	})
	chunks := []string{
		"```vrn-actions\n",
		`{"turn_summary":"Queue **ready**\`,
		`nNext step","silent":true,`,
		`"action_cards":[]}` + "\n```",
	}
	for _, ch := range chunks {
		onEvent(coordinator.ParsedEvent{Stream: coordinator.StreamStdout, Kind: coordinator.EventDelta, Delta: ch})
	}
	onEvent(coordinator.ParsedEvent{
		Stream: coordinator.StreamStdout, Kind: coordinator.EventUsage, Model: "claude-sonnet-4",
		Usage: &coordinator.TokenUsage{InputTokens: 150, OutputTokens: 42, Model: "claude-sonnet-4"},
	})
}

func assertLiveChiefStreamEvents(t *testing.T, events []coordination.ChiefStreamEvent) {
	t.Helper()
	var sawStart, sawThinking, sawToolStart, sawToolEnd, sawCards, sawUsage, sawEnd bool
	for _, ev := range events {
		switch ev.Type {
		case "turn_start":
			sawStart = true
		case "step":
			switch ev.Kind {
			case "thinking":
				sawThinking = true
			case "tool_start":
				if ev.ToolName == "Bash" {
					sawToolStart = true
				}
			case "tool_end":
				sawToolEnd = true
			case "cards_generating":
				sawCards = true
			}
		case "usage":
			if ev.InputTokens == 150 && ev.OutputTokens == 42 && ev.Model == "claude-sonnet-4" {
				sawUsage = true
			}
		case "turn_end":
			if ev.Status == coordinator.TurnStatusCompleted && ev.TurnSummary == "Queue **ready**\nNext step" {
				sawEnd = true
			}
		}
	}
	if !sawStart || !sawThinking || !sawToolStart || !sawToolEnd || !sawCards || !sawUsage || !sawEnd {
		t.Fatalf("missing expected stream events: start=%v think=%v toolStart=%v toolEnd=%v cards=%v usage=%v end=%v (events=%+v)",
			sawStart, sawThinking, sawToolStart, sawToolEnd, sawCards, sawUsage, sawEnd, events)
	}
}

func TestCoordinatorChiefStreamLiveEndToEndSSE(t *testing.T) {
	f := newChiefFixture(t)
	srv, _ := startChiefStreamTestServer(t, f)

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		emitSampleChiefStreamEvents(req.OnEvent)
		return coordinator.ChiefExecResult{
			SessionID: "sess-stream-1",
			Usage:     coordinator.TokenUsage{InputTokens: 150, OutputTokens: 42, Model: "claude-sonnet-4"},
			Output:    chiefVrnActionsOutput("Queue **ready**\nNext step", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, reader := openChiefSSE(t, ctx, srv.URL+"/api/coordinator/chief/stream", f.app.OperatorToken(), nil, nil)
	defer func() { _ = resp.Body.Close() }()
	defer reader.closeFn()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	evName, first := reader.nextEvent(t)
	if evName != "connected" || first.Type != "connected" {
		t.Fatalf("first event = (%q, %+v), want connected", evName, first)
	}

	wakeErrCh := make(chan error, 1)
	go func() {
		rec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "stream check", IncludeIntake: false})
		if rec.Code != http.StatusOK {
			wakeErrCh <- fmt.Errorf("wake status=%d body=%s", rec.Code, rec.Body.String())
			return
		}
		wakeErrCh <- nil
	}()

	var events []coordination.ChiefStreamEvent
	var streamedText strings.Builder
	for {
		_, ev := reader.nextEvent(t)
		events = append(events, ev)
		if ev.Type == "text_delta" {
			streamedText.WriteString(ev.Delta)
		}
		if ev.Type == "turn_end" {
			break
		}
	}
	if err := <-wakeErrCh; err != nil {
		t.Fatal(err)
	}
	if got := streamedText.String(); got != "Queue **ready**\nNext step" {
		t.Fatalf("streamed text_delta = %q, want %q", got, "Queue **ready**\nNext step")
	}
	assertLiveChiefStreamEvents(t, events)
}

func TestCoordinatorChiefStreamMidTurnReplayAndCoalescing(t *testing.T) {
	f := newChiefFixture(t)
	srv, _ := startChiefStreamTestServer(t, f)

	midReady := make(chan struct{})
	release := make(chan struct{})
	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.OnEvent != nil {
			req.OnEvent(coordinator.ParsedEvent{Stream: coordinator.StreamStdout, Kind: coordinator.EventToolStart, ToolName: "Read", Summary: "tool: Read"})
			for _, part := range []string{`{"turn_summary":"`, "Alpha ", "Beta "} {
				req.OnEvent(coordinator.ParsedEvent{Stream: coordinator.StreamStdout, Kind: coordinator.EventDelta, Delta: part})
			}
		}
		close(midReady)
		<-release
		if req.OnEvent != nil {
			req.OnEvent(coordinator.ParsedEvent{Stream: coordinator.StreamStdout, Kind: coordinator.EventDelta, Delta: `Gamma","action_cards":[]}`})
		}
		return coordinator.ChiefExecResult{
			SessionID: "sess-replay-1",
			Output:    chiefVrnActionsOutput("Alpha Beta Gamma", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	wakeDone := make(chan int, 1)
	go func() {
		rec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "replay test"})
		wakeDone <- rec.Code
	}()

	<-midReady

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, reader := openChiefSSE(t, ctx, srv.URL+"/api/coordinator/chief/stream", f.app.OperatorToken(), nil, nil)
	defer func() { _ = resp.Body.Close() }()
	defer reader.closeFn()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replay SSE status = %d, want 200", resp.StatusCode)
	}

	_, connEv := reader.nextEvent(t)
	if connEv.Type != "connected" || connEv.TurnID <= 0 {
		t.Fatalf("expected connected with active turn_id, got %+v", connEv)
	}
	turnID := connEv.TurnID

	// Read replayed turn_start, tool_start, and coalesced text_delta before releasing turn.
	var replayText strings.Builder
	sawTool := false
	for replayText.String() != "Alpha Beta " {
		_, ev := reader.nextEvent(t)
		if ev.Type == "step" && ev.Kind == "tool_start" && ev.ToolName == "Read" {
			sawTool = true
		}
		if ev.Type == "text_delta" {
			replayText.WriteString(ev.Delta)
		}
	}
	if !sawTool {
		t.Fatal("late-joining client did not receive replayed tool_start step")
	}

	close(release)

	var endEv coordination.ChiefStreamEvent
	for {
		_, ev := reader.nextEvent(t)
		if ev.Type == "text_delta" {
			replayText.WriteString(ev.Delta)
		}
		if ev.Type == "turn_end" {
			endEv = ev
			break
		}
	}
	if code := <-wakeDone; code != http.StatusOK {
		t.Fatalf("wake status = %d, want 200", code)
	}
	if replayText.String() != "Alpha Beta Gamma" || endEv.Status != coordinator.TurnStatusCompleted {
		t.Fatalf("combined replay+live text=%q end=%+v", replayText.String(), endEv)
	}

	// Connecting after turn completion with ?turn_id=<id> replays retained turn including turn_end.
	resp2, reader2 := openChiefSSE(t, ctx, fmt.Sprintf("%s/api/coordinator/chief/stream?turn_id=%d", srv.URL, turnID), f.app.OperatorToken(), nil, nil)
	defer func() { _ = resp2.Body.Close() }()
	defer reader2.closeFn()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("post-finish replay status = %d, want 200", resp2.StatusCode)
	}
	_, _ = reader2.nextEvent(t) // connected
	var postEnd coordination.ChiefStreamEvent
	for {
		_, ev := reader2.nextEvent(t)
		if ev.Type == "turn_end" {
			postEnd = ev
			break
		}
	}
	if postEnd.TurnID != turnID || postEnd.Status != coordinator.TurnStatusCompleted {
		t.Fatalf("unexpected post-finish turn_end: %+v", postEnd)
	}
}

func TestCoordinatorChiefStreamAndCancelOperatorOnlyForbidden(t *testing.T) {
	f := newChiefFixture(t)
	srv, host := startChiefStreamTestServer(t, f)

	routes := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/coordinator/chief/stream"},
		{http.MethodPost, "/api/coordinator/chief/turns/1/cancel"},
	}
	for _, rt := range routes {
		agentRec := doDeskIntakeReq(t, f.handler, rt.method, rt.path, "agent", "", nil)
		if agentRec.Code != http.StatusForbidden {
			t.Errorf("agent %s %s = %d, want 403 (body=%s)", rt.method, rt.path, agentRec.Code, agentRec.Body.String())
		}
		connRec := doDeskIntakeReq(t, f.handler, rt.method, rt.path, "", f.app.ConnectorToken(), nil)
		if connRec.Code != http.StatusForbidden {
			t.Errorf("connector %s %s = %d, want 403 (body=%s)", rt.method, rt.path, connRec.Code, connRec.Body.String())
		}
	}

	// Operator browser session cookie with Sec-Fetch-Site: same-origin (no X-VRN-Desk) succeeds on SSE.
	cookie := &http.Cookie{
		Name:  auth.OperatorSessionCookieNameForHost(host),
		Value: credentials(f.app).ExpectedSessionCookie(host),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resp, reader := openChiefSSE(t, ctx, srv.URL+"/api/coordinator/chief/stream", "", []*http.Cookie{cookie}, map[string]string{
		"Sec-Fetch-Site": "same-origin",
	})
	defer func() { _ = resp.Body.Close() }()
	defer reader.closeFn()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin operator cookie SSE = %d, want 200", resp.StatusCode)
	}
	_, connEv := reader.nextEvent(t)
	if connEv.Type != "connected" {
		t.Fatalf("expected connected event, got %+v", connEv)
	}

	// Cross-site request with operator cookie must still be rejected with 403.
	crossReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/coordinator/chief/stream", nil)
	crossReq.AddCookie(cookie)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossResp, err := http.DefaultClient.Do(crossReq)
	if err != nil {
		t.Fatalf("cross-site request: %v", err)
	}
	_ = crossResp.Body.Close()
	if crossResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site SSE status = %d, want 403", crossResp.StatusCode)
	}
}

func TestCoordinatorChiefTurnCancelAbortsInFlightTurn(t *testing.T) {
	f := newChiefFixture(t)
	srv, _ := startChiefStreamTestServer(t, f)

	started := make(chan struct{})
	exec := &stubChiefExecutor{fn: func(ctx context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		close(started)
		<-ctx.Done()
		return coordinator.ChiefExecResult{}, ctx.Err()
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, reader := openChiefSSE(t, ctx, srv.URL+"/api/coordinator/chief/stream", f.app.OperatorToken(), nil, nil)
	defer func() { _ = resp.Body.Close() }()
	defer reader.closeFn()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}
	_, _ = reader.nextEvent(t) // connected

	wakeCodeCh := make(chan int, 1)
	go func() {
		rec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "long turn"})
		wakeCodeCh <- rec.Code
	}()

	<-started

	_, startEv := reader.nextEvent(t)
	if startEv.Type != "turn_start" || startEv.TurnID <= 0 {
		t.Fatalf("expected turn_start, got %+v", startEv)
	}
	turnID := startEv.TurnID

	cancelRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/chief/turns/%d/cancel", turnID), nil)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d body=%s", cancelRec.Code, cancelRec.Body.String())
	}
	var cancelBody coordination.CoordinatorChiefCancelTurnResponse
	if err := json.Unmarshal(cancelRec.Body.Bytes(), &cancelBody); err != nil {
		t.Fatalf("unmarshal cancel response: %v", err)
	}
	if !cancelBody.Cancelled || cancelBody.TurnID != turnID {
		t.Fatalf("cancel response = %+v, want cancelled=true turn_id=%d", cancelBody, turnID)
	}

	var endEv coordination.ChiefStreamEvent
	for {
		_, ev := reader.nextEvent(t)
		if ev.Type == "turn_end" {
			endEv = ev
			break
		}
	}
	if endEv.TurnID != turnID || endEv.Status != coordinator.TurnStatusCancelled {
		t.Fatalf("turn_end = %+v, want status=cancelled", endEv)
	}
	<-wakeCodeCh

	// Verify DB persisted cancelled status on the turn.
	histRec := f.doOperator(t, http.MethodGet, "/api/coordinator/chief/turns", nil)
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET turns status = %d body=%s", histRec.Code, histRec.Body.String())
	}
	var hist coordination.CoordinatorChiefTurnsResponse
	if err := json.Unmarshal(histRec.Body.Bytes(), &hist); err != nil {
		t.Fatalf("unmarshal turns: %v", err)
	}
	foundCancelled := false
	for _, tr := range hist.Turns {
		if tr.ID == turnID && tr.Status == coordinator.TurnStatusCancelled {
			foundCancelled = true
		}
	}
	if !foundCancelled {
		t.Fatalf("turn %d not recorded with status=cancelled in DB: %+v", turnID, hist.Turns)
	}

	// Cancelling again when idle returns cancelled=false.
	idleRec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/turns/0/cancel", nil)
	if idleRec.Code != http.StatusOK {
		t.Fatalf("idle cancel status = %d", idleRec.Code)
	}
	var idleBody coordination.CoordinatorChiefCancelTurnResponse
	_ = json.Unmarshal(idleRec.Body.Bytes(), &idleBody)
	if idleBody.Cancelled || idleBody.TurnID != 0 {
		t.Fatalf("idle cancel = %+v, want cancelled=false turn_id=0", idleBody)
	}

	// Verify error propagation when mock returns wrapped context.Canceled.
	if !coordination.IsChiefTurnCancelled(context.Background(), fmt.Errorf("aborted: %w", context.Canceled)) || coordination.IsChiefTurnCancelled(context.Background(), errors.New("other")) {
		t.Fatal("isChiefTurnCancelled helper mismatch")
	}
}

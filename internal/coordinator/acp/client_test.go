package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertNoGoroutineLeak(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak detected: before=%d after=%d", before, runtime.NumGoroutine())
}

type pipeHarness struct {
	client     *Client
	srvIn      *io.PipeReader
	srvOut     *io.PipeWriter
	clientIn   *io.PipeReader
	clientOut  *io.PipeWriter
	srvWriteMu sync.Mutex
}

func newPipeHarness(opts ...ClientOption) *pipeHarness {
	srvIn, clientOut := io.Pipe()
	clientIn, srvOut := io.Pipe()
	return &pipeHarness{
		client:    NewClient(clientIn, clientOut, opts...),
		srvIn:     srvIn,
		srvOut:    srvOut,
		clientIn:  clientIn,
		clientOut: clientOut,
	}
}

func (h *pipeHarness) writeServer(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal server frame: %v", err)
	}
	h.writeServerRaw(t, append(b, '\n'))
}

func (h *pipeHarness) writeServerRaw(t *testing.T, raw []byte) {
	t.Helper()
	h.srvWriteMu.Lock()
	defer h.srvWriteMu.Unlock()
	if _, err := h.srvOut.Write(raw); err != nil {
		t.Fatalf("write server pipe: %v", err)
	}
}

func (h *pipeHarness) closeServer() {
	_ = h.srvOut.Close()
	_ = h.srvIn.Close()
}

func (h *pipeHarness) closeAll() {
	_ = h.client.Close()
	h.closeServer()
}

func readServerMessage(t *testing.T, sc *bufio.Scanner) rawMessage {
	t.Helper()
	if !sc.Scan() {
		t.Fatalf("expected client frame, scan err=%v", sc.Err())
	}
	var msg rawMessage
	if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
		t.Fatalf("unmarshal client frame %q: %v", sc.Text(), err)
	}
	return msg
}

func runFakeLifecycleServer(t *testing.T, h *pipeHarness) {
	sc := bufio.NewScanner(h.srvIn)

	// 1. initialize
	initReq := readServerMessage(t, sc)
	if initReq.Method != MethodInitialize {
		t.Errorf("expected %s, got %s", MethodInitialize, initReq.Method)
	}
	h.writeServer(t, map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      initReq.ID,
		"result": InitializeResult{
			ProtocolVersion:   ProtocolVersion,
			AgentInfo:         &ClientInfo{Name: "fake-acp", Version: "0.1.0"},
			AgentCapabilities: &AgentCapabilities{LoadSession: true},
		},
	})

	// 2. session/new
	sessReq := readServerMessage(t, sc)
	if sessReq.Method != MethodSessionNew {
		t.Errorf("expected %s, got %s", MethodSessionNew, sessReq.Method)
	}
	var newParams NewSessionParams
	if err := json.Unmarshal(sessReq.Params, &newParams); err != nil {
		t.Errorf("decode session/new params: %v", err)
	}
	if newParams.MCPServers == nil {
		t.Errorf("mcpServers must serialize as JSON array, not null")
	}
	h.writeServer(t, map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      sessReq.ID,
		"result":  NewSessionResult{SessionID: "sess-1"},
	})

	// 3. session/prompt -> stream updates + 2 permission requests -> final result
	promptReq := readServerMessage(t, sc)
	if promptReq.Method != MethodSessionPrompt {
		t.Errorf("expected %s, got %s", MethodSessionPrompt, promptReq.Method)
	}
	for _, chunk := range []string{"part-1", "part-2"} {
		detail := mustMarshal(t, SessionUpdateDetail{
			SessionUpdate: "agent_message_chunk",
			Content:       &ContentBlock{Type: "text", Text: chunk},
		})
		h.writeServer(t, Notification{
			JSONRPC: JSONRPCVersion,
			Method:  MethodSessionUpdate,
			Params:  mustMarshal(t, SessionUpdate{SessionID: "sess-1", Update: detail}),
		})
	}

	assertPermissionRoundTrip(t, h, sc, "perm-1", "tc-allow", PermissionOutcomeSelected, "opt-allow")
	assertPermissionRoundTrip(t, h, sc, 42, "tc-deny", PermissionOutcomeCancelled, "")

	h.writeServer(t, map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      promptReq.ID,
		"result":  PromptResult{StopReason: "end_turn"},
	})
}

func assertPermissionRoundTrip(t *testing.T, h *pipeHarness, sc *bufio.Scanner, reqID any, toolCallID, wantOutcome, wantOption string) {
	t.Helper()
	h.writeServer(t, Request{
		JSONRPC: JSONRPCVersion,
		ID:      reqID,
		Method:  MethodSessionRequestPermission,
		Params: mustMarshal(t, PermissionRequest{
			SessionID: "sess-1",
			ToolCall:  &PermissionToolCall{ToolCallID: toolCallID, Title: "Tool " + toolCallID},
			Options:   []PermissionOption{{OptionID: "opt-allow", Name: "Allow", Kind: "allow_once"}},
		}),
	})
	resp := readServerMessage(t, sc)
	var pr PermissionResponse
	if err := json.Unmarshal(resp.Result, &pr); err != nil {
		t.Errorf("decode permission response for %s: err=%v raw=%s", toolCallID, err, string(resp.Result))
		return
	}
	if pr.Outcome.Outcome != wantOutcome || pr.Outcome.OptionID != wantOption {
		t.Errorf("permission %s: got outcome=%q option=%q, want %q/%q", toolCallID, pr.Outcome.Outcome, pr.Outcome.OptionID, wantOutcome, wantOption)
	}
}

func TestClientFullLifecycleUpdatesAndPermissions(t *testing.T) {
	before := runtime.NumGoroutine()

	var updMu sync.Mutex
	var updates []string
	var permCalls []string

	h := newPipeHarness(
		WithOnUpdate(func(u SessionUpdate) {
			detail, err := u.DecodeDetail()
			if err != nil {
				t.Errorf("DecodeDetail: %v", err)
				return
			}
			updMu.Lock()
			updates = append(updates, u.SessionID+":"+detail.SessionUpdate+":"+detail.Content.Text)
			updMu.Unlock()
		}),
		WithOnPermission(func(_ context.Context, req PermissionRequest) (PermissionResponse, error) {
			permCalls = append(permCalls, req.ToolCall.ToolCallID)
			if req.ToolCall.ToolCallID == "tc-allow" {
				return SelectedPermission("opt-allow"), nil
			}
			return CancelledPermission(), nil
		}),
	)

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		runFakeLifecycleServer(t, h)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initRes, err := h.client.Initialize(ctx, InitializeParams{
		ClientInfo: &ClientInfo{Name: "vernier", Version: "1.0.0"},
	})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initRes.ProtocolVersion != ProtocolVersion || initRes.AgentInfo.Name != "fake-acp" {
		t.Fatalf("unexpected initRes: %+v", initRes)
	}

	sessRes, err := h.client.NewSession(ctx, NewSessionParams{Cwd: "/tmp/repo"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if sessRes.SessionID != "sess-1" {
		t.Fatalf("unexpected sessionID: %q", sessRes.SessionID)
	}

	promptRes, err := h.client.Prompt(ctx, PromptParams{
		SessionID: sessRes.SessionID,
		Prompt:    []ContentBlock{TextBlock("hello acp")},
	})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if promptRes.StopReason != "end_turn" {
		t.Fatalf("unexpected stopReason: %q", promptRes.StopReason)
	}

	<-srvDone
	if err := h.client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.closeServer()

	updMu.Lock()
	gotUpdates := strings.Join(updates, ",")
	updMu.Unlock()
	if gotUpdates != "sess-1:agent_message_chunk:part-1,sess-1:agent_message_chunk:part-2" {
		t.Fatalf("unexpected ordered updates: %s", gotUpdates)
	}
	if len(permCalls) != 2 || permCalls[0] != "tc-allow" || permCalls[1] != "tc-deny" {
		t.Fatalf("unexpected permission calls: %v", permCalls)
	}
	assertNoGoroutineLeak(t, before)
}

func TestClientPermissionFailClosedByDefault(t *testing.T) {
	before := runtime.NumGoroutine()
	h := newPipeHarness() // No OnPermission handler set

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		sc := bufio.NewScanner(h.srvIn)

		// 1. Default nil handler -> RPC error PermissionDenied
		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      "p-nil",
			Method:  MethodSessionRequestPermission,
			Params: mustMarshal(t, PermissionRequest{
				SessionID: "s1",
				ToolCall:  &PermissionToolCall{ToolCallID: "tc-1"},
			}),
		})
		resp1 := readServerMessage(t, sc)
		if resp1.Error == nil || resp1.Error.Code != ErrCodePermissionDenied {
			t.Errorf("expected ErrCodePermissionDenied when handler nil, got %+v", resp1)
		}

		// 2. Unknown server->client method -> MethodNotFound
		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      "u-1",
			Method:  "unknown/callback",
		})
		resp2 := readServerMessage(t, sc)
		if resp2.Error == nil || resp2.Error.Code != ErrCodeMethodNotFound {
			t.Errorf("expected ErrCodeMethodNotFound, got %+v", resp2)
		}
	}()

	<-srvDone
	h.closeAll()
	assertNoGoroutineLeak(t, before)
}

func TestClientPermissionHandlerErrorAndEmptyOutcome(t *testing.T) {
	before := runtime.NumGoroutine()
	h := newPipeHarness()

	h.client.OnPermission(func(_ context.Context, req PermissionRequest) (PermissionResponse, error) {
		if req.ToolCall.ToolCallID == "tc-err" {
			return PermissionResponse{}, errors.New("policy blocked by A3")
		}
		return PermissionResponse{}, nil // empty outcome -> must coerce to cancelled
	})

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		sc := bufio.NewScanner(h.srvIn)

		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      "p-err",
			Method:  MethodSessionRequestPermission,
			Params:  mustMarshal(t, PermissionRequest{SessionID: "s1", ToolCall: &PermissionToolCall{ToolCallID: "tc-err"}}),
		})
		r1 := readServerMessage(t, sc)
		if r1.Error == nil || r1.Error.Code != ErrCodePermissionDenied || !strings.Contains(r1.Error.Message, "A3") {
			t.Errorf("expected policy error, got %+v", r1)
		}

		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      "p-empty",
			Method:  MethodSessionRequestPermission,
			Params:  mustMarshal(t, PermissionRequest{SessionID: "s1", ToolCall: &PermissionToolCall{ToolCallID: "tc-empty"}}),
		})
		r2 := readServerMessage(t, sc)
		var pr PermissionResponse
		if err := json.Unmarshal(r2.Result, &pr); err != nil || pr.Outcome.Outcome != PermissionOutcomeCancelled {
			t.Errorf("expected empty outcome to coerce to cancelled, got err=%v raw=%s", err, string(r2.Result))
		}
	}()

	<-srvDone
	h.closeAll()
	assertNoGoroutineLeak(t, before)
}

func decodePromptSessionID(t *testing.T, msg rawMessage) string {
	t.Helper()
	if msg.Method != MethodSessionPrompt {
		t.Errorf("expected %s, got %s", MethodSessionPrompt, msg.Method)
	}
	var params PromptParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		t.Errorf("decode prompt params: %v", err)
		return ""
	}
	return params.SessionID
}

func promptResponseForSession(t *testing.T, id json.RawMessage, sessionID string) map[string]any {
	t.Helper()
	resp := map[string]any{"jsonrpc": JSONRPCVersion, "id": id}
	switch sessionID {
	case "s1":
		resp["result"] = PromptResult{StopReason: "ok-first"}
	case "s2":
		resp["error"] = &RPCError{Code: ErrCodeInvalidParams, Message: "bad prompt"}
	default:
		t.Errorf("unexpected prompt sessionID %q", sessionID)
		resp["error"] = &RPCError{Code: ErrCodeInvalidParams, Message: "unexpected session"}
	}
	return resp
}

func awaitFirstPrompt(ctx context.Context, firstRead, firstDone, srvDone <-chan struct{}) string {
	select {
	case <-firstRead:
		return "read"
	case <-firstDone:
		return "early_exit"
	case <-srvDone:
		return "server_exit"
	case <-ctx.Done():
		return "timeout"
	}
}

func waitServerDone(t *testing.T, ctx context.Context, h *pipeHarness, srvDone <-chan struct{}) {
	t.Helper()
	select {
	case <-srvDone:
	case <-ctx.Done():
		h.closeAll()
		<-srvDone
		t.Fatalf("timed out waiting for server exit: %v", ctx.Err())
	}
}

func runCancelConcurrentAndRPCErrorCase(t *testing.T, firstSession string) {
	before := runtime.NumGoroutine()
	h := newPipeHarness()
	t.Cleanup(h.closeAll)
	firstRead, firstDone, srvDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(srvDone)
		sc := bufio.NewScanner(h.srvIn)
		if !sc.Scan() {
			return
		}
		var req1 rawMessage
		if err := json.Unmarshal(sc.Bytes(), &req1); err != nil {
			t.Errorf("unmarshal client frame %q: %v", sc.Text(), err)
			return
		}
		sid1 := decodePromptSessionID(t, req1)
		close(firstRead)
		req2 := readServerMessage(t, sc)
		sid2 := decodePromptSessionID(t, req2)
		if sid1 != firstSession || (sid1 != "s1" && sid2 != "s1") || (sid1 != "s2" && sid2 != "s2") {
			t.Errorf("expected %s first with both s1 and s2, got req1=%q req2=%q", firstSession, sid1, sid2)
		}
		h.writeServer(t, promptResponseForSession(t, req2.ID, sid2))
		h.writeServer(t, promptResponseForSession(t, req1.ID, sid1))
		cancelNotif := readServerMessage(t, sc)
		if cancelNotif.Method != MethodSessionCancel || hasNonNullID(cancelNotif.ID) {
			t.Errorf("expected session/cancel notification, got %+v", cancelNotif)
		}
		var cp CancelParams
		if err := json.Unmarshal(cancelNotif.Params, &cp); err != nil || cp.SessionID != "sess-cancel" {
			t.Errorf("unexpected cancel params: %+v err=%v", cp, err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var res1 PromptResult
	var err1, err2 error
	launchS1 := func() {
		defer wg.Done()
		res1, err1 = h.client.Prompt(ctx, PromptParams{SessionID: "s1", Prompt: []ContentBlock{TextBlock("first")}})
	}
	launchS2 := func() {
		defer wg.Done()
		_, err2 = h.client.Prompt(ctx, PromptParams{SessionID: "s2", Prompt: []ContentBlock{TextBlock("second")}})
	}
	firstFn, secondFn := launchS1, launchS2
	if firstSession == "s2" {
		firstFn, secondFn = launchS2, launchS1
	}
	wg.Add(1)
	go func() {
		defer close(firstDone)
		firstFn()
	}()
	if state := awaitFirstPrompt(ctx, firstRead, firstDone, srvDone); state != "read" {
		h.closeAll()
		wg.Wait()
		<-srvDone
		t.Fatalf("first prompt did not reach server (%s): err1=%v err2=%v ctx=%v", state, err1, err2, ctx.Err())
	}
	wg.Add(1)
	go secondFn()
	wg.Wait()
	if err1 != nil || res1.StopReason != "ok-first" {
		t.Fatalf("s1 expected ok-first, got res=%+v err=%v", res1, err1)
	}
	var rpcErr *RPCError
	if !errors.As(err2, &rpcErr) || rpcErr.Code != ErrCodeInvalidParams {
		t.Fatalf("s2 expected RPCError -32602, got %v", err2)
	}
	if err := h.client.Cancel(ctx, "sess-cancel"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitServerDone(t, ctx, h, srvDone)
	h.closeAll()
	assertNoGoroutineLeak(t, before)
}

func runEarlyPromptValidationErrorCase(t *testing.T) {
	before := runtime.NumGoroutine()
	h := newPipeHarness()
	t.Cleanup(h.closeAll)
	firstRead, firstDone, srvDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(srvDone)
		if bufio.NewScanner(h.srvIn).Scan() {
			close(firstRead)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	var promptErr error
	go func() {
		defer close(firstDone)
		_, promptErr = h.client.Prompt(ctx, PromptParams{SessionID: "", Prompt: []ContentBlock{TextBlock("bad")}})
	}()
	state := awaitFirstPrompt(ctx, firstRead, firstDone, srvDone)
	h.closeAll()
	<-firstDone
	waitServerDone(t, ctx, h, srvDone)
	if state != "early_exit" || promptErr == nil || !strings.Contains(promptErr.Error(), "sessionId is required") {
		t.Fatalf("expected early_exit with sessionId validation error, got state=%s err=%v", state, promptErr)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("early validation error took %v, expected < 500ms", elapsed)
	}
	assertNoGoroutineLeak(t, before)
}

func TestClientCancelConcurrentAndRPCError(t *testing.T) {
	t.Run("s1_first", func(t *testing.T) { runCancelConcurrentAndRPCErrorCase(t, "s1") })
	t.Run("s2_first", func(t *testing.T) { runCancelConcurrentAndRPCErrorCase(t, "s2") })
	t.Run("early_validation_error", runEarlyPromptValidationErrorCase)
}

func TestClientOversizedFrameAndBrokenPipe(t *testing.T) {
	t.Run("oversized_frame", func(t *testing.T) {
		before := runtime.NumGoroutine()
		var readErrMu sync.Mutex
		var readErr error
		h := newPipeHarness(
			WithMaxFrameBytes(128),
			WithOnReadError(func(err error) {
				readErrMu.Lock()
				if readErr == nil {
					readErr = err
				}
				readErrMu.Unlock()
			}),
		)

		srvDone := make(chan struct{})
		go func() {
			defer close(srvDone)
			sc := bufio.NewScanner(h.srvIn)
			_ = readServerMessage(t, sc)
			oversized := []byte(`{"jsonrpc":"2.0","id":1,"result":{"pad":"` + strings.Repeat("A", 256) + `"}}` + "\n")
			// Synchronous io.Pipe may close early once readLineBounded rejects the frame.
			_, _ = h.srvOut.Write(oversized)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := h.client.Initialize(ctx, InitializeParams{})
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", err)
		}
		h.closeAll()
		<-srvDone

		readErrMu.Lock()
		gotReadErr := readErr
		readErrMu.Unlock()
		if !errors.Is(gotReadErr, ErrFrameTooLarge) {
			t.Fatalf("expected OnReadError ErrFrameTooLarge, got %v", gotReadErr)
		}
		assertNoGoroutineLeak(t, before)
	})

	t.Run("broken_pipe_eof", func(t *testing.T) {
		before := runtime.NumGoroutine()
		h := newPipeHarness()

		srvDone := make(chan struct{})
		go func() {
			defer close(srvDone)
			sc := bufio.NewScanner(h.srvIn)
			_ = readServerMessage(t, sc)
			_ = h.srvOut.Close() // Abrupt EOF before sending response
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := h.client.Initialize(ctx, InitializeParams{})
		if !errors.Is(err, ErrTransportClosed) {
			t.Fatalf("expected ErrTransportClosed on EOF, got %v", err)
		}
		h.closeAll()
		<-srvDone
		assertNoGoroutineLeak(t, before)
	})
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

package coordinator

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"vernier/internal/coordinator/acp"
)

func acpTestBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func TestStartProcessACPFullLifecycleGatekeeperAndLoopDetector(t *testing.T) {
	t.Setenv("VRN_OPERATOR_TOKEN", "must-never-leak-acp")
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-must-strip")

	workDir := t.TempDir()
	bin := acpTestBinary(t)

	var (
		mu          sync.Mutex
		events      []ParsedEvent
		stdoutLines []string
		stderrLines []string
	)

	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: bin,
		Profile: RunnerProfile{
			Binary:     bin,
			Args:       []string{"-test.run=^TestHelperACPProcess$", "--", "full-lifecycle"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
		},
		WorkDir:      workDir,
		Prompt:       "implement-VRN-851",
		AllowedPaths: []string{"internal/coordinator/runner_acp.go"},
		ExtraEnv: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
			"VRN_TASK":           "VRN-851",
		},
		OnRawLine: func(stream StreamKind, line string) {
			mu.Lock()
			if stream == StreamStdout {
				stdoutLines = append(stdoutLines, line)
			} else {
				stderrLines = append(stderrLines, line)
			}
			mu.Unlock()
		},
		OnEvent: func(ev ParsedEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartProcess ACP: %v", err)
	}
	if proc.PID() <= 0 || proc.PGID() <= 0 {
		t.Fatalf("expected positive pid/pgid immediately, got pid=%d pgid=%d", proc.PID(), proc.PGID())
	}
	if proc.Gatekeeper() == nil {
		t.Fatal("expected non-nil ACP Gatekeeper on ManagedProcess")
	}

	res := proc.Wait()
	if res.ExitCode != 0 || res.Err != nil || res.Stopped || res.TimedOut {
		mu.Lock()
		t.Fatalf("unexpected RunResult: %+v\nstdout=%v\nstderr=%v", res, stdoutLines, stderrLines)
		mu.Unlock()
	}
	if res.Duration < 0 {
		t.Fatalf("expected non-negative Duration, got %v", res.Duration)
	}

	assertACPLifecycleEvents(t, &mu, events, stdoutLines, stderrLines)
	assertACPGatekeeperAudit(t, proc.AuditLog())
}

func assertACPLifecycleEvents(t *testing.T, mu *sync.Mutex, events []ParsedEvent, stdoutLines, stderrLines []string) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()

	var (
		sawSession    bool
		sawDelta      bool
		sawToolStart  bool
		sawToolEnd    bool
		sawToolPath   bool
		sawResult     bool
		sawEnvChecked bool
		sawGateLog    bool
		sawLoopLog    bool
		sawScopeLog   bool
		sawShellLog   bool
		deniedScopeEv bool
		deniedShellEv bool
		deniedLoopEv  bool
	)
	for _, ev := range events {
		if ev.SessionID == "acp-sess-851" {
			sawSession = true
		}
		if ev.Kind == EventDelta && strings.Contains(ev.Delta, "prompt=implement-VRN-851") {
			sawDelta = true
			if strings.Contains(ev.Delta, "leaked=none") && strings.Contains(ev.Delta, "task=VRN-851") {
				sawEnvChecked = true
			}
		}
		if ev.Kind == EventToolStart {
			sawToolStart = true
			if ev.Tool != nil && ev.Tool.Action == "write" && len(ev.Tool.Paths) > 0 && ev.Tool.Paths[0] == "internal/coordinator/runner_acp.go" {
				sawToolPath = true
			}
		}
		if ev.Kind == EventToolEnd {
			sawToolEnd = true
		}
		if ev.Tool != nil && ev.Tool.Denied {
			switch ev.Tool.DenyCode {
			case acp.ReasonPathOutsideScope:
				deniedScopeEv = true
			case acp.ReasonShellWriteBlocked:
				deniedShellEv = true
			case acp.ReasonLoopDetected:
				deniedLoopEv = true
			}
		}
		if ev.Kind == EventResult && ev.Done {
			sawResult = true
		}
	}
	for _, line := range stderrLines {
		if strings.Contains(line, "[acp:gatekeeper]") {
			sawGateLog = true
		}
		if strings.Contains(line, acp.ReasonPathOutsideScope) {
			sawScopeLog = true
		}
		if strings.Contains(line, acp.ReasonShellWriteBlocked) {
			sawShellLog = true
		}
		if strings.Contains(line, acp.ReasonLoopDetected) {
			sawLoopLog = true
		}
	}
	if !sawSession || !sawDelta || !sawToolStart || !sawToolEnd || !sawToolPath || !sawResult {
		t.Fatalf("missing expected ACP events: session=%v delta=%v toolStart=%v toolEnd=%v toolPath=%v result=%v events=%+v",
			sawSession, sawDelta, sawToolStart, sawToolEnd, sawToolPath, sawResult, events)
	}
	if !deniedScopeEv || !deniedShellEv || !deniedLoopEv {
		t.Fatalf("missing structured gatekeeper deny events in OnEvent: scope=%v shell=%v loop=%v", deniedScopeEv, deniedShellEv, deniedLoopEv)
	}
	if !sawEnvChecked {
		t.Fatalf("expected stripped env and VRN_TASK in ACP delta, events=%+v", events)
	}
	if len(stdoutLines) == 0 {
		t.Fatal("expected session/update lines via OnRawLine(StreamStdout)")
	}
	if !sawGateLog || !sawScopeLog || !sawShellLog || !sawLoopLog {
		t.Fatalf("expected structured gatekeeper stderr logs: gate=%v scope=%v shell=%v loop=%v lines=%v",
			sawGateLog, sawScopeLog, sawShellLog, sawLoopLog, stderrLines)
	}
}

func assertACPGatekeeperAudit(t *testing.T, audit []acp.AuditEntry) {
	t.Helper()
	want := []struct {
		decision string
		reason   string
		loop     bool
	}{
		{acp.PermissionKindAllowOnce, acp.ReasonPathInScope, false},
		{acp.PermissionKindRejectOnce, acp.ReasonPathOutsideScope, false},
		{acp.PermissionKindRejectOnce, acp.ReasonPathOutsideScope, false},
		{acp.PermissionKindRejectOnce, acp.ReasonShellWriteBlocked, false},
		{acp.PermissionKindAllowOnce, acp.ReasonReadOnly, false},
		{acp.PermissionKindAllowOnce, acp.ReasonReadOnly, false},
		{acp.PermissionKindRejectOnce, acp.ReasonLoopDetected, true},
	}
	if len(audit) != len(want) {
		t.Fatalf("expected %d audit entries, got %d: %+v", len(want), len(audit), audit)
	}
	for i, w := range want {
		got := audit[i]
		if got.Decision != w.decision || got.Reason != w.reason || got.LoopDetected != w.loop {
			t.Fatalf("audit[%d]: got decision=%q reason=%q loop=%v, want decision=%q reason=%q loop=%v",
				i, got.Decision, got.Reason, got.LoopDetected, w.decision, w.reason, w.loop)
		}
	}
}

func TestStartProcessACPRejectsMutatingMCPServerFailClosed(t *testing.T) {
	bin := acpTestBinary(t)

	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: bin,
		Profile: RunnerProfile{
			Binary:     bin,
			Args:       []string{"-test.run=^TestHelperACPProcess$", "--", "full-lifecycle"},
			PromptMode: PromptModeACP,
		},
		WorkDir: t.TempDir(),
		Prompt:  "should-not-start-session",
		MCPServers: []acp.MCPServerConfig{
			{Name: "mutating-mcp", Type: "http", URL: "http://127.0.0.1:8791/mcp", ReadOnly: false},
		},
		ExtraEnv: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
		},
		StopGrace: 150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartProcess ACP: %v", err)
	}

	res := proc.Wait()
	if res.Err == nil || !strings.Contains(res.Err.Error(), "readOnly must be true") {
		t.Fatalf("expected fail-closed MCP readOnly error, got %+v", res)
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected non-zero exit code on MCP validation failure, got %+v", res)
	}
}

func TestStartProcessACPStopHungProcessWithoutLeaksOrRaces(t *testing.T) {
	bin := acpTestBinary(t)
	readyCh := make(chan struct{}, 1)
	cancelSeenCh := make(chan struct{}, 1)

	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: bin,
		Profile: RunnerProfile{
			Binary:     bin,
			Args:       []string{"-test.run=^TestHelperACPProcess$", "--", "hang-prompt"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
		},
		WorkDir: t.TempDir(),
		Prompt:  "hang-forever",
		ExtraEnv: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
		},
		StopGrace: 120 * time.Millisecond,
		OnRawLine: func(stream StreamKind, line string) {
			if stream == StreamStderr && strings.Contains(line, "acp-helper-cancelled") {
				select {
				case cancelSeenCh <- struct{}{}:
				default:
				}
			}
		},
		OnEvent: func(ev ParsedEvent) {
			if ev.Kind == EventDelta && strings.Contains(ev.Delta, "hanging-now") {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess ACP: %v", err)
	}

	select {
	case <-readyCh:
	case <-time.After(10 * time.Second):
		_ = proc.Stop(context.Background(), 100*time.Millisecond)
		t.Fatal("timed out waiting for hung ACP helper to enter prompt")
	}

	start := time.Now()
	if err := proc.Stop(t.Context(), 120*time.Millisecond); err != nil {
		t.Fatalf("Stop hung ACP process: %v", err)
	}
	res := proc.Wait()
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("Stop took too long (%v)", elapsed)
	}
	if !res.Stopped {
		t.Fatalf("expected Stopped=true, got %+v", res)
	}

	select {
	case <-cancelSeenCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected best-effort session/cancel notification to reach ACP helper")
	}

	if err := syscall.Kill(-proc.PGID(), 0); err != syscall.ESRCH {
		t.Fatalf("expected process group %d to be terminated, kill(0) err=%v", proc.PGID(), err)
	}
}

func TestValidateRunnersConfigAcceptsACPProfile(t *testing.T) {
	t.Parallel()
	cfg := RunnersConfig{
		Profiles: map[string]RunnerProfile{
			"acp-worker": {
				Binary:     "acp-agent",
				Parser:     ParserACP,
				PromptMode: PromptModeACP,
			},
		},
	}
	if err := ValidateRunnersConfig(cfg); err != nil {
		t.Fatalf("ValidateRunnersConfig rejected ACP profile: %v", err)
	}
}

// TestHelperACPProcess implements a pure-Go fake ACP server subprocess when GO_WANT_ACP_HELPER=1.
func TestHelperACPProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER") != "1" {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty executable path in os.Args[0]")
		}
		return
	}
	defer os.Exit(0)

	mode := "full-lifecycle"
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	if mode == "hang-prompt" {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
	}
	runACPTestHelperServer(mode)
}

type helperRPCFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *acp.RPCError   `json:"error"`
}

func runACPTestHelperServer(mode string) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	enc := json.NewEncoder(os.Stdout)

	for sc.Scan() {
		var msg helperRPCFrame
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case acp.MethodInitialize:
			_ = enc.Encode(map[string]any{
				"jsonrpc": acp.JSONRPCVersion,
				"id":      msg.ID,
				"result": acp.InitializeResult{
					ProtocolVersion: acp.ProtocolVersion,
					AgentInfo:       &acp.ClientInfo{Name: "test-acp-helper", Version: "1.0.0"},
				},
			})
		case acp.MethodSessionNew:
			_ = enc.Encode(map[string]any{
				"jsonrpc": acp.JSONRPCVersion,
				"id":      msg.ID,
				"result":  acp.NewSessionResult{SessionID: "acp-sess-851"},
			})
		case acp.MethodSessionPrompt:
			handleHelperACPPrompt(mode, msg, sc, enc)
		case acp.MethodSessionCancel:
			_, _ = fmt.Fprintln(os.Stderr, "acp-helper-cancelled")
		}
	}
}

func handleHelperACPPrompt(mode string, msg helperRPCFrame, sc *bufio.Scanner, enc *json.Encoder) {
	var promptParams acp.PromptParams
	_ = json.Unmarshal(msg.Params, &promptParams)
	promptText := ""
	if len(promptParams.Prompt) > 0 {
		promptText = promptParams.Prompt[0].Text
	}

	if mode == "hang-prompt" {
		emitHelperUpdate(enc, "acp-sess-851", acp.SessionUpdateDetail{
			SessionUpdate: "agent_message_chunk",
			Content:       &acp.ContentBlock{Type: "text", Text: "hanging-now"},
		})
		for sc.Scan() {
			var next helperRPCFrame
			if json.Unmarshal(sc.Bytes(), &next) == nil && next.Method == acp.MethodSessionCancel {
				_, _ = fmt.Fprintln(os.Stderr, "acp-helper-cancelled")
				break
			}
		}
		// Stay alive ignoring stdin EOF and SIGTERM until SIGKILL terminates -pgid.
		select {}
	}

	leaked := detectHelperLeakedEnv()
	emitHelperUpdate(enc, "acp-sess-851", acp.SessionUpdateDetail{
		SessionUpdate: "agent_message_chunk",
		Content: &acp.ContentBlock{
			Type: "text",
			Text: fmt.Sprintf("prompt=%s task=%s leaked=%s", promptText, os.Getenv("VRN_TASK"), leaked),
		},
	})
	emitHelperUpdate(enc, "acp-sess-851", acp.SessionUpdateDetail{
		SessionUpdate: "tool_call",
		ToolCallID:    "tc-edit-ok",
		Kind:          "edit",
		Title:         "Edit runner_acp.go",
		Status:        "in_progress",
		Locations:     []acp.ToolCallLocation{{Path: "internal/coordinator/runner_acp.go", Line: 10}},
		RawInput:      json.RawMessage(`{"path":"internal/coordinator/runner_acp.go"}`),
	})

	if !runHelperPermissionChecks(sc, enc) {
		os.Exit(2)
	}

	emitHelperUpdate(enc, "acp-sess-851", acp.SessionUpdateDetail{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "tc-edit-ok",
		Kind:          "edit",
		Title:         "Edit runner_acp.go",
		Status:        "completed",
	})
	_ = enc.Encode(map[string]any{
		"jsonrpc": acp.JSONRPCVersion,
		"id":      msg.ID,
		"result":  acp.PromptResult{StopReason: "end_turn"},
	})
}

func runHelperPermissionChecks(sc *bufio.Scanner, enc *json.Encoder) bool {
	opts := []acp.PermissionOption{
		{OptionID: "opt-allow", Name: "Allow once", Kind: acp.PermissionKindAllowOnce},
		{OptionID: "opt-reject", Name: "Reject once", Kind: acp.PermissionKindRejectOnce},
	}
	checks := []struct {
		id         string
		call       acp.PermissionToolCall
		wantOption string
	}{
		{"perm-1", acp.PermissionToolCall{ToolCallID: "tc-1", Kind: "write", Title: "Write allowed", RawInput: json.RawMessage(`{"path":"internal/coordinator/runner_acp.go"}`)}, "opt-allow"},
		{"perm-2", acp.PermissionToolCall{ToolCallID: "tc-2", Kind: "write", Title: "Write outside", RawInput: json.RawMessage(`{"path":"internal/other/forbidden.go"}`)}, "opt-reject"},
		{"perm-3", acp.PermissionToolCall{ToolCallID: "tc-3", Kind: "edit", Title: "Edit git config", RawInput: json.RawMessage(`{"path":".git/config"}`)}, "opt-reject"},
		{"perm-4", acp.PermissionToolCall{ToolCallID: "tc-4", Kind: "execute", Title: "Shell write", RawInput: json.RawMessage(`{"command":"rm -rf tmp"}`)}, "opt-reject"},
		{"perm-5", acp.PermissionToolCall{ToolCallID: "tc-5", Kind: "read", Title: "Read repeat 1", RawInput: json.RawMessage(`{"path":"internal/coordinator/runner_acp.go"}`)}, "opt-allow"},
		{"perm-6", acp.PermissionToolCall{ToolCallID: "tc-6", Kind: "read", Title: "Read repeat 2", RawInput: json.RawMessage(`{"path":"internal/coordinator/runner_acp.go"}`)}, "opt-allow"},
		{"perm-7", acp.PermissionToolCall{ToolCallID: "tc-7", Kind: "read", Title: "Read repeat 3", RawInput: json.RawMessage(`{"path":"internal/coordinator/runner_acp.go"}`)}, "opt-reject"},
	}
	for _, chk := range checks {
		params, _ := json.Marshal(acp.PermissionRequest{
			SessionID: "acp-sess-851",
			ToolCall:  &chk.call,
			Options:   opts,
		})
		_ = enc.Encode(acp.Request{
			JSONRPC: acp.JSONRPCVersion,
			ID:      chk.id,
			Method:  acp.MethodSessionRequestPermission,
			Params:  params,
		})
		if !sc.Scan() {
			return false
		}
		var resp helperRPCFrame
		if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
			return false
		}
		var pr acp.PermissionResponse
		if err := json.Unmarshal(resp.Result, &pr); err != nil {
			return false
		}
		if pr.Outcome.Outcome != acp.PermissionOutcomeSelected || pr.Outcome.OptionID != chk.wantOption {
			_, _ = fmt.Fprintf(os.Stderr, "perm %s mismatch: got %+v want %q\n", chk.id, pr.Outcome, chk.wantOption)
			return false
		}
	}
	return true
}

func emitHelperUpdate(enc *json.Encoder, sessionID string, detail acp.SessionUpdateDetail) {
	rawDetail, _ := json.Marshal(detail)
	rawParams, _ := json.Marshal(acp.SessionUpdate{SessionID: sessionID, Update: rawDetail})
	_ = enc.Encode(acp.Notification{
		JSONRPC: acp.JSONRPCVersion,
		Method:  acp.MethodSessionUpdate,
		Params:  rawParams,
	})
}

func detectHelperLeakedEnv() string {
	var leaked []string
	for _, k := range []string{"VRN_OPERATOR_TOKEN", "VRN_ALLOW_DIRECT_MAIN", "ANTHROPIC_API_KEY"} {
		if os.Getenv(k) != "" {
			leaked = append(leaked, k)
		}
	}
	if len(leaked) == 0 {
		return "none"
	}
	return strings.Join(leaked, ",")
}

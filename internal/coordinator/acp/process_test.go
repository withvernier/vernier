package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestSanitizeEnvStripsSecretsAndForbiddenKeys(t *testing.T) {
	t.Parallel()

	base := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		"LANG=en_US.UTF-8",
		"ANTHROPIC_API_KEY=sk-ant-secret",
		"OPENAI_API_KEY=sk-openai-secret",
		"AWS_SECRET_ACCESS_KEY=aws-secret",
		"CUSTOM_TOKEN=tok-123",
		"DB_PASSWORD=pw-123",
		"SERVICE_SECRET=sec-123",
		"VRN_OPERATOR_TOKEN=op-secret",
		"VRN_CONNECTOR_TOKEN=conn-secret",
		"VRN_ALLOW_DIRECT_MAIN=1",
		"VRN_HOOK_UNBOUND_MAIN=1",
	}
	extra := map[string]string{
		"VRN_TASK":           "VRN-772",
		"EXPLICIT_API_KEY":   "allowed-when-explicit",
		"VRN_OPERATOR_TOKEN": "must-still-be-blocked",
		"CTX_OPERATOR_TOKEN": "must-still-be-blocked",
	}

	env := SanitizeEnv(base, extra, true)
	joined := strings.Join(env, "\n")

	for _, stripped := range []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"CUSTOM_TOKEN",
		"DB_PASSWORD",
		"SERVICE_SECRET",
		"VRN_OPERATOR_TOKEN",
		"VRN_CONNECTOR_TOKEN",
		"CTX_OPERATOR_TOKEN",
		"VRN_ALLOW_DIRECT_MAIN",
		"VRN_HOOK_UNBOUND_MAIN",
		"sk-ant-secret",
		"op-secret",
		"must-still-be-blocked",
	} {
		if strings.Contains(joined, stripped) {
			t.Fatalf("SanitizeEnv leaked %q:\n%s", stripped, joined)
		}
	}

	for _, want := range []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		"LANG=en_US.UTF-8",
		"VRN_TASK=VRN-772",
		"EXPLICIT_API_KEY=allowed-when-explicit",
	} {
		if !slices.Contains(env, want) {
			t.Fatalf("SanitizeEnv missing %q: %v", want, env)
		}
	}

	// Even with stripSecrets=false, forbidden Vernier control variables must never pass.
	unstripped := strings.Join(SanitizeEnv(base, extra, false), "\n")
	if !strings.Contains(unstripped, "ANTHROPIC_API_KEY=sk-ant-secret") {
		t.Fatalf("stripSecrets=false should preserve host non-forbidden keys")
	}
	if strings.Contains(unstripped, "VRN_OPERATOR_TOKEN") || strings.Contains(unstripped, "VRN_ALLOW_DIRECT_MAIN") {
		t.Fatalf("stripSecrets=false must still block forbidden Vernier keys:\n%s", unstripped)
	}
}

func TestSpawnSubprocessLifecycleEnvAndStderrTail(t *testing.T) {
	before := runtime.NumGoroutine()

	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-must-strip")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-must-strip")
	t.Setenv("MY_CUSTOM_TOKEN", "tok-must-strip")
	t.Setenv("VRN_OPERATOR_TOKEN", "op-must-strip")

	var updMu sync.Mutex
	var updateTexts []string

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Spawn(ctx, SpawnConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$", "--", "acp-echo"},
		Dir:     t.TempDir(),
		Env: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
			"HELPER_MARKER":      "vrn-772",
		},
		StderrLimit:   256,
		ShutdownGrace: 500 * time.Millisecond,
	},
		WithOnUpdate(func(u SessionUpdate) {
			if d, err := u.DecodeDetail(); err == nil && d.Content != nil {
				updMu.Lock()
				updateTexts = append(updateTexts, d.Content.Text)
				updMu.Unlock()
			}
		}),
		WithOnPermission(func(_ context.Context, req PermissionRequest) (PermissionResponse, error) {
			return SelectedPermission("allow-helper"), nil
		}),
	)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if client.PID() <= 0 || client.PGID() <= 0 {
		t.Fatalf("expected positive pid/pgid, got pid=%d pgid=%d", client.PID(), client.PGID())
	}

	initRes, err := client.Initialize(ctx, InitializeParams{
		ClientInfo: &ClientInfo{Name: "vernier-test", Version: "1.0.0"},
	})
	if err != nil {
		t.Fatalf("Initialize: %v (stderr=%q)", err, client.StderrTail())
	}
	if initRes.AgentInfo == nil || initRes.AgentInfo.Name != "helper-acp" {
		t.Fatalf("unexpected AgentInfo: %+v", initRes.AgentInfo)
	}

	sessRes, err := client.NewSession(ctx, NewSessionParams{Cwd: "/workspace"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if sessRes.SessionID != "helper-sess-1" {
		t.Fatalf("unexpected SessionID: %q", sessRes.SessionID)
	}

	promptRes, err := client.Prompt(ctx, PromptParams{
		SessionID: sessRes.SessionID,
		Prompt:    []ContentBlock{TextBlock("check-env")},
	})
	if err != nil {
		t.Fatalf("Prompt: %v (stderr=%q)", err, client.StderrTail())
	}
	if promptRes.StopReason != "end_turn" {
		t.Fatalf("unexpected StopReason: %q", promptRes.StopReason)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	updMu.Lock()
	gotUpdates := strings.Join(updateTexts, "|")
	updMu.Unlock()
	if !strings.Contains(gotUpdates, "marker=vrn-772") {
		t.Fatalf("expected explicit HELPER_MARKER in update, got %q", gotUpdates)
	}
	if !strings.Contains(gotUpdates, "leaked=none") {
		t.Fatalf("host secret env leaked into helper process: %q", gotUpdates)
	}
	if !strings.Contains(client.StderrTail(), "helper-stderr-ready") {
		t.Fatalf("expected diagnostic stderr tail, got %q", client.StderrTail())
	}

	assertNoGoroutineLeak(t, before)
}

func TestSpawnCloseTerminatesStubbornProcessGroup(t *testing.T) {
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Spawn(ctx, SpawnConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$", "--", "ignore-sigterm"},
		Env: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
		},
		ShutdownGrace: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	pgid := client.PGID()

	// Ensure helper is alive and initialized before stopping.
	if _, err := client.Initialize(ctx, InitializeParams{}); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	start := time.Now()
	if err := client.Close(); err != nil {
		t.Fatalf("Close stubborn process: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("Close took too long (%v); SIGKILL escalation may have stalled", elapsed)
	}

	// Verify process group no longer exists on Unix (no lingering zombie or child).
	if processGroupAlive(pgid) {
		t.Fatalf("expected process group %d to be gone after Close", pgid)
	}

	assertNoGoroutineLeak(t, before)
}

func TestSpawnContextCancelStopsSubprocessWithoutDeadlock(t *testing.T) {
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	client, err := Spawn(ctx, SpawnConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$", "--", "acp-echo"},
		Env: map[string]string{
			"GO_WANT_ACP_HELPER": "1",
		},
		ShutdownGrace: 150 * time.Millisecond,
	})
	if err != nil {
		cancel()
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := client.Initialize(ctx, InitializeParams{}); err != nil {
		cancel()
		_ = client.Close()
		t.Fatalf("Initialize: %v", err)
	}

	cancel()
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatalf("client did not shut down after parent context cancellation")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close after cancel: %v", err)
	}
	assertNoGoroutineLeak(t, before)
}

// TestHelperProcess acts as a fake ACP server subprocess when GO_WANT_ACP_HELPER=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER") != "1" {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path in os.Args[0]")
		}
		return
	}
	defer os.Exit(0)

	mode := "acp-echo"
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	if mode != "acp-echo" && mode != "ignore-sigterm" {
		t.Fatalf("unsupported helper mode %q", mode)
	}

	if mode == "ignore-sigterm" {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
	}

	_, _ = fmt.Fprintln(os.Stderr, "helper-stderr-ready")
	runHelperACPServer(mode)
}

func runHelperACPServer(mode string) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	enc := json.NewEncoder(os.Stdout)

	for sc.Scan() {
		var msg rawMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case MethodInitialize:
			_ = enc.Encode(map[string]any{
				"jsonrpc": JSONRPCVersion,
				"id":      msg.ID,
				"result": InitializeResult{
					ProtocolVersion: ProtocolVersion,
					AgentInfo:       &ClientInfo{Name: "helper-acp", Version: "1.0.0"},
				},
			})
			if mode == "ignore-sigterm" {
				// Ignore stdin EOF / SIGTERM until killed via SIGKILL.
				select {}
			}
		case MethodSessionNew:
			_ = enc.Encode(map[string]any{
				"jsonrpc": JSONRPCVersion,
				"id":      msg.ID,
				"result":  NewSessionResult{SessionID: "helper-sess-1"},
			})
		case MethodSessionPrompt:
			leaked := collectLeakedSecrets()
			detail, _ := json.Marshal(SessionUpdateDetail{
				SessionUpdate: "agent_message_chunk",
				Content: &ContentBlock{
					Type: "text",
					Text: fmt.Sprintf("marker=%s leaked=%s", os.Getenv("HELPER_MARKER"), leaked),
				},
			})
			upd, _ := json.Marshal(SessionUpdate{SessionID: "helper-sess-1", Update: detail})
			_ = enc.Encode(Notification{JSONRPC: JSONRPCVersion, Method: MethodSessionUpdate, Params: upd})

			// Request permission and read client's answer before finishing prompt.
			permParams, _ := json.Marshal(PermissionRequest{
				SessionID: "helper-sess-1",
				ToolCall:  &PermissionToolCall{ToolCallID: "helper-tc-1", Title: "Helper check"},
				Options:   []PermissionOption{{OptionID: "allow-helper", Name: "Allow", Kind: "allow_once"}},
			})
			_ = enc.Encode(Request{JSONRPC: JSONRPCVersion, ID: "helper-perm", Method: MethodSessionRequestPermission, Params: permParams})
			if sc.Scan() {
				_ = enc.Encode(map[string]any{
					"jsonrpc": JSONRPCVersion,
					"id":      msg.ID,
					"result":  PromptResult{StopReason: "end_turn"},
				})
			}
		}
	}
}

func collectLeakedSecrets() string {
	var leaked []string
	for _, k := range []string{"ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY", "MY_CUSTOM_TOKEN", "VRN_OPERATOR_TOKEN"} {
		if os.Getenv(k) != "" {
			leaked = append(leaked, k)
		}
	}
	if len(leaked) == 0 {
		return "none"
	}
	return strings.Join(leaked, ",")
}

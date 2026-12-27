package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func stdPermOptions() []PermissionOption {
	return []PermissionOption{
		{OptionID: "opt-allow", Name: "Allow once", Kind: PermissionKindAllowOnce},
		{OptionID: "opt-reject", Name: "Reject once", Kind: PermissionKindRejectOnce},
	}
}

func makePermReq(id, kind, title string, rawInput string, locs ...ToolCallLocation) PermissionRequest {
	return PermissionRequest{
		SessionID: "sess-gk",
		ToolCall: &PermissionToolCall{
			ToolCallID: id,
			Kind:       kind,
			Title:      title,
			Locations:  locs,
			RawInput:   json.RawMessage(rawInput),
		},
		Options: stdPermOptions(),
	}
}

func TestGatekeeperWritePathPolicyAndProtectedPaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	var audited []AuditEntry
	policy := DefaultGatekeeperPolicy(root, "internal/foo/a.go", "internal/pkg/", "docs/**/*.{md,txt}", "bad/[unclosed")
	policy.MaxIdenticalCalls = 10
	policy.OnDecision = func(e AuditEntry) { audited = append(audited, e) }
	gk := NewGatekeeper(policy)

	cases := []struct {
		name       string
		req        PermissionRequest
		wantAllow  bool
		wantKind   string
		wantReason string
	}{
		{
			name:       "in_scope_exact_write",
			req:        makePermReq("tc-1", "write", "Write a.go", `{"path":"internal/foo/a.go"}`),
			wantAllow:  true,
			wantKind:   PermissionKindAllowOnce,
			wantReason: ReasonPathInScope,
		},
		{
			name:       "in_scope_dir_prefix_via_locations",
			req:        makePermReq("tc-2", "edit", "Edit pkg", `{}`, ToolCallLocation{Path: "internal/pkg/sub/file.go"}),
			wantAllow:  true,
			wantKind:   PermissionKindAllowOnce,
			wantReason: ReasonPathInScope,
		},
		{
			name:       "in_scope_glob_match",
			req:        makePermReq("tc-3", "edit", "Edit doc", `{"file_path":"docs/adr/nested/note.md"}`),
			wantAllow:  true,
			wantKind:   PermissionKindAllowOnce,
			wantReason: ReasonPathInScope,
		},
		{
			name:       "in_scope_glob_zero_segments_and_braces",
			req:        makePermReq("tc-3b", "edit", "Edit root doc", `{"file_path":"docs/readme.txt"}`),
			wantAllow:  true,
			wantKind:   PermissionKindAllowOnce,
			wantReason: ReasonPathInScope,
		},
		{
			name:       "malformed_glob_fails_closed",
			req:        makePermReq("tc-3c", "edit", "Edit bad glob", `{"file_path":"bad/file.go"}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
		{
			name:       "out_of_scope_write",
			req:        makePermReq("tc-4", "write", "Write b.go", `{"path":"internal/bar/b.go"}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
		{
			name:       "path_traversal_escape",
			req:        makePermReq("tc-5", "edit", "Escape", `{"path":"../escape.go"}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
		{
			name:       "git_config_protected",
			req:        makePermReq("tc-6", "edit", "Git config", `{"path":".git/config"}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
		{
			name:       "missing_target_path_fail_closed",
			req:        makePermReq("tc-7", "delete", "Delete unknown", `{}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
		{
			name:       "move_with_out_of_scope_destination",
			req:        makePermReq("tc-8", "move", "Move file", `{"from":"internal/foo/a.go","to":"internal/bar/moved.go"}`),
			wantAllow:  false,
			wantKind:   PermissionKindRejectOnce,
			wantReason: ReasonPathOutsideScope,
		},
	}

	for _, tc := range cases {
		dec := gk.EvaluatePermission(tc.req)
		if dec.Allowed != tc.wantAllow || dec.Kind != tc.wantKind || dec.Reason != tc.wantReason {
			t.Errorf("%s: got allowed=%v kind=%q reason=%q, want allowed=%v kind=%q reason=%q",
				tc.name, dec.Allowed, dec.Kind, dec.Reason, tc.wantAllow, tc.wantKind, tc.wantReason)
		}
	}

	if got := gk.AuditLog(); len(got) != len(cases) || len(audited) != len(cases) {
		t.Fatalf("expected %d audit entries, got log=%d hook=%d", len(cases), len(got), len(audited))
	}

	// Protected paths (.git/ and openspec/specs/) remain blocked even under wildcard or parent dir rules.
	broad := NewGatekeeper(DefaultGatekeeperPolicy(root, "**", "openspec/"))
	for _, p := range []string{".git/config", ".git/HEAD", "openspec/specs/acp/spec.md"} {
		dec := broad.EvaluatePermission(makePermReq("prot-"+p, "edit", "Edit protected", fmt.Sprintf(`{"path":%q}`, p)))
		if dec.Allowed || dec.Reason != ReasonPathOutsideScope {
			t.Fatalf("protected path %q must be denied under broad patterns, got %+v", p, dec)
		}
	}
	// Explicit allowlist entry for openspec/specs/ allows writing that path.
	explicit := NewGatekeeper(DefaultGatekeeperPolicy(root, "openspec/specs/acp/spec.md"))
	if dec := explicit.EvaluatePermission(makePermReq("exp-1", "edit", "Edit spec", `{"path":"openspec/specs/acp/spec.md"}`)); !dec.Allowed {
		t.Fatalf("explicitly allowed openspec/specs path should pass, got %+v", dec)
	}
}

func TestGatekeeperReadOnlyAndUnknownTools(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gk := NewGatekeeper(DefaultGatekeeperPolicy(root, "internal/foo/a.go"))

	for i, req := range []PermissionRequest{
		makePermReq("r-1", "read", "Read file", `{"path":"internal/bar/other.go"}`),
		makePermReq("r-2", "search", "Search repo", `{"dir":"internal"}`),
		makePermReq("r-3", "think", "Reason about plan", `{}`),
		makePermReq("r-4", "fetch", "Fetch doc", `{"path":"http://127.0.0.1:8791/docs"}`),
	} {
		dec := gk.EvaluatePermission(req)
		if !dec.Allowed || dec.Kind != PermissionKindAllowOnce || dec.Reason != ReasonReadOnly {
			t.Fatalf("read-only case %d failed: %+v", i, dec)
		}
	}

	// Read-only traversal outside worktree root must be rejected.
	if dec := gk.EvaluatePermission(makePermReq("r-esc", "read", "Read parent", `{"path":"../../etc/passwd"}`)); dec.Allowed || dec.Reason != ReasonPathOutsideScope {
		t.Fatalf("read traversal should be denied, got %+v", dec)
	}
	// Missing ToolCall and unknown tool kind must fail closed.
	if dec := gk.EvaluatePermission(PermissionRequest{SessionID: "s1", Options: stdPermOptions()}); dec.Allowed || dec.Reason != ReasonMissingToolCall {
		t.Fatalf("nil toolCall must fail closed, got %+v", dec)
	}
	if dec := gk.EvaluatePermission(makePermReq("u-1", "custom_danger", "Mystery", `{}`)); dec.Allowed || dec.Reason != ReasonUnknownToolDenied {
		t.Fatalf("unknown tool must fail closed, got %+v", dec)
	}
}

func TestGatekeeperShellCommandPolicy(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gk := NewGatekeeper(DefaultGatekeeperPolicy(root, "internal/foo/a.go"))

	allowedCmds := []string{
		"go test ./...",
		"git status",
		"git diff --stat",
		"bun test",
		"git log -n 5 | head -n 5",
		`git log --format="%h %s" | head -n 5`,
		`rg "foo|bar" internal/`,
		`grep 'a > b && c' internal/foo/a.go`,
	}
	for i, cmd := range allowedCmds {
		dec := gk.EvaluatePermission(makePermReq(fmt.Sprintf("sh-ok-%d", i), "execute", "Run", fmt.Sprintf(`{"command":%q}`, cmd)))
		if !dec.Allowed || dec.Kind != PermissionKindAllowOnce || dec.Reason != ReasonShellReadOnly {
			t.Fatalf("expected read-only shell %q allowed, got %+v", cmd, dec)
		}
	}

	blockedCmds := []string{
		"rm -rf internal/foo",
		"mv a.go b.go",
		"sed -i 's/a/b/' internal/foo/a.go",
		"git push origin main",
		"git commit -m test",
		"echo hi > out.txt",
		"git diff | tee patch.diff",
		"git status && rm -rf tmp",
		"git status\nrm -rf internal/foo",
		"git status & rm -rf internal/foo",
		"echo $(rm -rf internal/foo)",
		"cat <(rm -rf internal/foo)",
		"FOO=bar git status",
		"'go' test '-o' '/tmp/bin' ./...",
		"cat $'\\x2e\\x2e/outside.txt'",
		"cat 'unterminated",
		"git status $FLAGS",
		"cat ../outside.txt",
		"cat /etc/passwd",
		"go test -o /tmp/bin ./...",
	}
	for i, cmd := range blockedCmds {
		dec := gk.EvaluatePermission(makePermReq(fmt.Sprintf("sh-bad-%d", i), "bash", "Run", fmt.Sprintf(`{"command":%q}`, cmd)))
		if dec.Allowed || dec.Kind != PermissionKindRejectOnce || dec.Reason != ReasonShellWriteBlocked {
			t.Fatalf("expected mutating/escaping shell %q blocked, got %+v", cmd, dec)
		}
	}

	// With DenyShellWrites=false, in-worktree commands are allowed while worktree escape and syntax errors stay blocked.
	relaxed := DefaultGatekeeperPolicy(root, "internal/foo/a.go")
	relaxed.DenyShellWrites = false
	gkRelaxed := NewGatekeeper(relaxed)
	for i, cmd := range []string{"touch internal/foo/a.go", "echo ok > internal/foo/a.go"} {
		if dec := gkRelaxed.EvaluatePermission(makePermReq(fmt.Sprintf("sh-rel-ok-%d", i), "shell", "Write", fmt.Sprintf(`{"command":%q}`, cmd))); !dec.Allowed {
			t.Fatalf("expected in-worktree command %q allowed when DenyShellWrites=false, got %+v", cmd, dec)
		}
	}
	for i, cmd := range []string{"cat ../secret", "cat $HOME/secret", "cd", "echo bad > ../escape.txt", "touch 'unterminated"} {
		if dec := gkRelaxed.EvaluatePermission(makePermReq(fmt.Sprintf("sh-rel-bad-%d", i), "shell", "Escape", fmt.Sprintf(`{"command":%q}`, cmd))); dec.Allowed || dec.Reason != ReasonShellWriteBlocked {
			t.Fatalf("expected escaping/malformed command %q blocked when DenyShellWrites=false, got %+v", cmd, dec)
		}
	}
}

func TestLoopDetectorConsecutiveWindowErrorsAndConcurrency(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gk := NewGatekeeper(DefaultGatekeeperPolicy(root, "internal/foo/a.go"))

	// 1st and 2nd identical calls succeed; 3rd consecutive repeat triggers loop_detected -> reject_once.
	req := makePermReq("lp-1", "read", "Read a.go", `{"path":"internal/foo/a.go"}`)
	for attempt := 1; attempt <= 2; attempt++ {
		dec := gk.EvaluatePermission(req)
		if !dec.Allowed || dec.LoopDetected {
			t.Fatalf("attempt %d should be allowed without loop, got %+v", attempt, dec)
		}
	}
	dec3 := gk.EvaluatePermission(req)
	if dec3.Allowed || dec3.Kind != PermissionKindRejectOnce || dec3.Reason != ReasonLoopDetected || !dec3.LoopDetected {
		t.Fatalf("3rd identical repeat must trigger loop_detected reject_once, got %+v", dec3)
	}

	// Repeated identical errors in window (interleaved with other calls) also trigger loop detection.
	ld := NewLoopDetector(3, 10)
	if st := ld.Record("execute", "go test ./...", "error:exit_1"); st.LoopDetected {
		t.Fatalf("1st error should not trigger loop: %+v", st)
	}
	ld.Record("read", "internal/foo/a.go", "ok")
	if st := ld.Record("execute", "go test ./...", "error:exit_1"); st.LoopDetected {
		t.Fatalf("2nd error should not trigger loop: %+v", st)
	}
	ld.Record("read", "internal/foo/b.go", "ok")
	if st := ld.Record("execute", "go test ./...", "error:exit_1"); !st.LoopDetected || st.Count != 3 {
		t.Fatalf("3rd identical error in window must trigger loop, got %+v", st)
	}

	// Reset clears sliding window; concurrent recording must be race-free.
	ld.Reset()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 10 {
				ld.Record("read", fmt.Sprintf("file-%d-%d.go", id, j), "ok")
			}
		}(g)
	}
	wg.Wait()
}

func TestValidateReadOnlyMCPServers(t *testing.T) {
	t.Parallel()

	valid := [][]MCPServerConfig{
		nil,
		{{Name: "local-http", Type: "http", URL: "http://127.0.0.1:8791/mcp", ReadOnly: true, Scopes: []string{"read", "search"}}},
		{{Name: "local-ipv6", Type: "sse", URL: "http://[::1]:8791/sse", ReadOnly: true}},
		{{Name: "local-host", URL: "https://localhost:8443/mcp", ReadOnly: true}},
		{{Name: "local-stdio", Type: "stdio", Command: "vrn-mcp", Args: []string{"--read-only"}, ReadOnly: true, Env: []EnvVar{{Name: "HOME", Value: "/tmp"}}}},
		{{Name: "stdio-allowlisted", Command: "vrn-mcp", ReadOnly: true, Env: []EnvVar{{Name: "CUSTOM_API_KEY", Value: "x"}}, AllowEnv: []string{"CUSTOM_API_KEY"}}},
	}
	for i, servers := range valid {
		if err := ValidateReadOnlyMCPServers(servers); err != nil {
			t.Fatalf("valid MCP config %d unexpectedly failed: %v", i, err)
		}
	}

	invalid := []struct {
		name    string
		servers []MCPServerConfig
		wantSub string
	}{
		{
			name:    "external_host_blocked",
			servers: []MCPServerConfig{{Name: "evil", Type: "http", URL: "https://evil.example/mcp", ReadOnly: true}},
			wantSub: "not loopback",
		},
		{
			name:    "wildcard_bind_blocked",
			servers: []MCPServerConfig{{Name: "bind-all", Type: "http", URL: "http://0.0.0.0:8791/mcp", ReadOnly: true}},
			wantSub: "not loopback",
		},
		{
			name:    "read_only_false_blocked",
			servers: []MCPServerConfig{{Name: "rw", Type: "http", URL: "http://127.0.0.1:8791/mcp", ReadOnly: false}},
			wantSub: "readOnly must be true",
		},
		{
			name:    "write_scope_blocked",
			servers: []MCPServerConfig{{Name: "scoped", Type: "http", URL: "http://127.0.0.1:8791/mcp", ReadOnly: true, Scopes: []string{"read", "repo:write"}}},
			wantSub: "disallowed write scope",
		},
		{
			name:    "stdio_secret_env_blocked",
			servers: []MCPServerConfig{{Name: "secret", Command: "mcp-bin", ReadOnly: true, Env: []EnvVar{{Name: "OPENAI_API_KEY", Value: "sk-1"}}}},
			wantSub: "secret env key",
		},
		{
			name:    "stdio_forbidden_vernier_env_even_if_allowlisted",
			servers: []MCPServerConfig{{Name: "forb", Command: "mcp-bin", ReadOnly: true, Env: []EnvVar{{Name: "VRN_OPERATOR_TOKEN", Value: "op"}}, AllowEnv: []string{"VRN_OPERATOR_TOKEN"}}},
			wantSub: "forbidden env key",
		},
	}
	for _, tc := range invalid {
		err := ValidateReadOnlyMCPServers(tc.servers)
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.wantSub, err)
		}
	}
}

func TestValidateReadOnlyMCPServersAllowlistedHTTPS(t *testing.T) {
	// Non-loopback http:// must always be rejected even when listed in allowlist.
	httpNonLoopback := []MCPServerConfig{
		{Name: "desk-http", Type: "http", URL: "http://desk.example.com/mcp", ReadOnly: true},
	}
	if err := ValidateReadOnlyMCPServersWithOptions(httpNonLoopback, MCPValidationOptions{
		TrustedOrigins: []string{"http://desk.example.com", "https://desk.example.com"},
	}); err == nil {
		t.Fatal("expected non-loopback http:// MCP URL to be rejected")
	}

	// Non-loopback https:// not in allowlist must be rejected.
	httpsServer := []MCPServerConfig{
		{Name: "desk-https", Type: "http", URL: "https://desk.example.com/mcp", ReadOnly: true, Scopes: []string{"read"}},
	}
	if err := ValidateReadOnlyMCPServersWithOptions(httpsServer, MCPValidationOptions{
		TrustedOrigins: []string{"https://other.example.com"},
	}); err == nil {
		t.Fatal("expected non-allowlisted https:// MCP URL to be rejected")
	}

	// Non-loopback https:// explicitly allowlisted via options (with :443 normalization) is allowed.
	if err := ValidateReadOnlyMCPServersWithOptions(httpsServer, MCPValidationOptions{
		TrustedOrigins: []string{"https://desk.example.com:443"},
	}); err != nil {
		t.Fatalf("expected allowlisted https:// MCP URL to succeed: %v", err)
	}

	// Non-loopback https:// allowlisted via VRN_TRUSTED_MCP_ORIGINS env var is allowed.
	t.Setenv(TrustedMCPOriginsEnvVar, "https://desk.example.com:8443")
	httpsPortServer := []MCPServerConfig{
		{Name: "desk-https-port", Type: "sse", URL: "https://desk.example.com:8443/mcp", ReadOnly: true},
	}
	if err := ValidateReadOnlyMCPServers(httpsPortServer); err != nil {
		t.Fatalf("expected env-allowlisted https:// MCP URL to succeed: %v", err)
	}
}

func TestClientIntegrationWithGatekeeperAndMCPValidation(t *testing.T) {
	before := runtime.NumGoroutine()
	root := t.TempDir()

	gk := NewGatekeeper(DefaultGatekeeperPolicy(root, "internal/foo/a.go"))
	h := newPipeHarness()
	h.client.SetPermissionHandler(gk.PermissionHandler())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Unsafe MCP server fails closed inside NewSession before touching transport.
	if _, err := h.client.NewSession(ctx, SessionNewParams{
		Cwd:        root,
		MCPServers: []MCPServerConfig{{Name: "evil", Type: "http", URL: "https://evil.example/mcp", ReadOnly: true}},
	}); err == nil {
		t.Fatalf("expected NewSession to reject non-loopback MCP server")
	}

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		runGatekeeperFakeServer(t, h)
	}()

	sessRes, err := h.client.NewSession(ctx, SessionNewParams{
		Cwd: root,
		MCPServers: []MCPServerConfig{
			{Name: "desk-ro", Type: "http", URL: "http://127.0.0.1:8791/mcp", ReadOnly: true},
		},
	})
	if err != nil || sessRes.SessionID != "sess-gk" {
		t.Fatalf("NewSession with valid loopback MCP failed: res=%+v err=%v", sessRes, err)
	}

	promptRes, err := h.client.Prompt(ctx, PromptParams{
		SessionID: sessRes.SessionID,
		Prompt:    []ContentBlock{TextBlock("implement change")},
	})
	if err != nil || promptRes.StopReason != "end_turn" {
		t.Fatalf("Prompt failed: res=%+v err=%v", promptRes, err)
	}

	<-srvDone
	if err := h.client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.closeServer()

	audit := gk.AuditLog()
	if len(audit) != 6 {
		t.Fatalf("expected 6 audited permission decisions, got %d: %+v", len(audit), audit)
	}
	if !audit[5].LoopDetected || audit[5].Reason != ReasonLoopDetected {
		t.Fatalf("expected 6th call to record loop_detected, got %+v", audit[5])
	}
	assertNoGoroutineLeak(t, before)
}

func TestWithGatekeeperOptionFailClosedWithoutRejectOption(t *testing.T) {
	before := runtime.NumGoroutine()
	gk := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "internal/foo/a.go"))
	h := newPipeHarness(WithGatekeeper(gk))

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		sc := bufio.NewScanner(h.srvIn)
		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      "p-no-reject-opt",
			Method:  MethodSessionRequestPermission,
			Params: mustMarshal(t, PermissionRequest{
				SessionID: "s-1",
				ToolCall:  &PermissionToolCall{ToolCallID: "tc-bad", Kind: "write", RawInput: json.RawMessage(`{"path":"internal/bar/b.go"}`)},
				Options:   []PermissionOption{{OptionID: "opt-allow", Name: "Allow", Kind: PermissionKindAllowOnce}},
			}),
		})
		resp := readServerMessage(t, sc)
		var pr PermissionResponse
		if err := json.Unmarshal(resp.Result, &pr); err != nil || pr.Outcome.Outcome != PermissionOutcomeCancelled {
			t.Errorf("expected cancelled fallback when reject_once option missing, got err=%v raw=%s", err, string(resp.Result))
		}
	}()

	<-srvDone
	_ = h.client.Close()
	h.closeServer()
	assertNoGoroutineLeak(t, before)
}

func runGatekeeperFakeServer(t *testing.T, h *pipeHarness) {
	t.Helper()
	sc := bufio.NewScanner(h.srvIn)

	sessReq := readServerMessage(t, sc)
	if sessReq.Method != MethodSessionNew {
		t.Errorf("expected %s, got %s", MethodSessionNew, sessReq.Method)
	}
	h.writeServer(t, map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      sessReq.ID,
		"result":  NewSessionResult{SessionID: "sess-gk"},
	})

	promptReq := readServerMessage(t, sc)
	if promptReq.Method != MethodSessionPrompt {
		t.Errorf("expected %s, got %s", MethodSessionPrompt, promptReq.Method)
	}

	checks := []struct {
		id         string
		req        PermissionRequest
		wantOption string
	}{
		{"p1", makePermReq("tc-1", "edit", "Edit in-scope", `{"path":"internal/foo/a.go"}`), "opt-allow"},
		{"p2", makePermReq("tc-2", "edit", "Edit out-of-scope", `{"path":"internal/bar/b.go"}`), "opt-reject"},
		{"p3", makePermReq("tc-3", "execute", "Write shell", `{"command":"rm -rf internal/foo"}`), "opt-reject"},
		{"p4", makePermReq("tc-4", "execute", "Test shell", `{"command":"go test ./..."}`), "opt-allow"},
		{"p5", makePermReq("tc-5", "execute", "Test shell", `{"command":"go test ./..."}`), "opt-allow"},
		{"p6", makePermReq("tc-6", "execute", "Test shell", `{"command":"go test ./..."}`), "opt-reject"},
	}

	for _, chk := range checks {
		h.writeServer(t, Request{
			JSONRPC: JSONRPCVersion,
			ID:      chk.id,
			Method:  MethodSessionRequestPermission,
			Params:  mustMarshal(t, chk.req),
		})
		resp := readServerMessage(t, sc)
		var pr PermissionResponse
		if err := json.Unmarshal(resp.Result, &pr); err != nil {
			t.Errorf("%s: decode PermissionResponse: %v raw=%s", chk.id, err, string(resp.Result))
			continue
		}
		if pr.Outcome.Outcome != PermissionOutcomeSelected || pr.Outcome.OptionID != chk.wantOption {
			t.Errorf("%s: got outcome=%q option=%q, want selected/%q", chk.id, pr.Outcome.Outcome, pr.Outcome.OptionID, chk.wantOption)
		}
	}

	h.writeServer(t, map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      promptReq.ID,
		"result":  PromptResult{StopReason: "end_turn"},
	})
}

package hook

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestParseHarnessAndEventRejectsUnsupported(t *testing.T) {
	if h, err := ParseHarness("agy"); err != nil || h != HarnessAgy {
		t.Fatalf("ParseHarness(agy) = %q, %v", h, err)
	}
	if h, err := ParseHarness("codex"); err != nil || h != HarnessCodex {
		t.Fatalf("ParseHarness(codex) = %q, %v", h, err)
	}
	if h, err := ParseHarness("claude"); err != nil || h != HarnessClaude {
		t.Fatalf("ParseHarness(claude) = %q, %v", h, err)
	}
	if h, err := ParseHarness("git"); err != nil || h != HarnessGit {
		t.Fatalf("ParseHarness(git) = %q, %v", h, err)
	}
	for _, bad := range []string{"", "unknown", "cursor", "other"} {
		if _, err := ParseHarness(bad); err == nil {
			t.Errorf("ParseHarness(%q) unexpectedly succeeded", bad)
		}
		if _, err := ParseInput(Harness(bad), EventBeforeTurn, []byte(`{}`)); err == nil {
			t.Errorf("ParseInput(%q) unexpectedly succeeded", bad)
		}
		if _, err := FormatOutput(Harness(bad), EventBeforeTurn, LifecycleResult{Allowed: true}); err == nil {
			t.Errorf("FormatOutput(%q) unexpectedly succeeded", bad)
		}
	}

	validEvents := []EventKind{EventSessionStart, EventBeforeTurn, EventPreTool, EventPostTool, EventStop, EventGitPreCommit, EventGitPrePush}
	for _, ev := range validEvents {
		got, err := ParseEventKind(string(ev))
		if err != nil || got != ev {
			t.Fatalf("ParseEventKind(%q) = %q, %v", ev, got, err)
		}
	}
	if _, err := ParseEventKind("after_stop"); err == nil {
		t.Fatal("ParseEventKind(after_stop) unexpectedly succeeded")
	}
}

func TestParseInputAgyAndCodex(t *testing.T) {
	agyPayload := `{
		"sessionId": "sess-1",
		"workDir": "/repo/wt",
		"toolName": "write_file",
		"toolInput": {
			"command": "go test ./...",
			"path": "a.go",
			"paths": ["b.go", "a.go"],
			"target_file": "c.go"
		},
		"stopHookActive": true
	}`
	ev, err := ParseInput(HarnessAgy, EventPreTool, []byte(agyPayload))
	if err != nil {
		t.Fatalf("ParseInput(agy): %v", err)
	}
	if ev.Harness != HarnessAgy || ev.Event != EventPreTool || ev.SessionID != "sess-1" || ev.WorkDir != "/repo/wt" || ev.ToolName != "write_file" || ev.Command != "go test ./..." || !ev.StopHookActive || !ev.ToolSucceeded {
		t.Fatalf("unexpected agy event: %+v", ev)
	}
	if !slices.Equal(ev.FilePaths, []string{"a.go", "c.go", "b.go"}) {
		t.Fatalf("unexpected agy file paths: %v", ev.FilePaths)
	}

	codexPayload := `{
		"session_id": "codex-9",
		"cwd": "/repo/codex",
		"tool_name": "Edit",
		"tool_input": {"file_path": "internal/app.go"},
		"stop_hook_active": false,
		"is_error": true
	}`
	ev, err = ParseInput(HarnessCodex, EventPostTool, []byte(codexPayload))
	if err != nil {
		t.Fatalf("ParseInput(codex): %v", err)
	}
	if ev.Harness != HarnessCodex || ev.Event != EventPostTool || ev.SessionID != "codex-9" || ev.WorkDir != "/repo/codex" || ev.ToolName != "Edit" || ev.ToolSucceeded {
		t.Fatalf("unexpected codex event: %+v", ev)
	}
	if !slices.Equal(ev.FilePaths, []string{"internal/app.go"}) {
		t.Fatalf("unexpected codex file paths: %v", ev.FilePaths)
	}

	// Empty stdin is valid and yields defaults.
	emptyEv, err := ParseInput(HarnessAgy, EventBeforeTurn, nil)
	if err != nil || !emptyEv.ToolSucceeded || emptyEv.Event != EventBeforeTurn {
		t.Fatalf("ParseInput(empty): %+v, %v", emptyEv, err)
	}

	// Invalid JSON must fail.
	if _, err := ParseInput(HarnessCodex, EventPreTool, []byte(`{bad`)); err == nil {
		t.Fatal("expected error on invalid JSON")
	}
}

func TestFormatOutputAgyAllFiveEvents(t *testing.T) {
	t.Run("session_start", func(t *testing.T) {
		emptyOut, err := FormatOutput(HarnessAgy, EventSessionStart, LifecycleResult{Allowed: true})
		if err != nil || emptyOut.ExitCode != 0 || string(emptyOut.Stdout) != `{}` {
			t.Fatalf("unexpected empty session_start: %+v %v", emptyOut, err)
		}

		out, err := FormatOutput(HarnessAgy, EventSessionStart, LifecycleResult{
			Allowed:       true,
			InjectContext: []string{"Активный запуск: VRN-143 R1"},
		})
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("unexpected output: %+v, %v", out, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(out.Stdout, &raw); err != nil {
			t.Fatal(err)
		}
		if _, hasDecision := raw["decision"]; hasDecision {
			t.Fatalf("session_start must NOT contain decision field: %s", out.Stdout)
		}
		want := `{"injectSteps":[{"systemMessage":{"systemMessage":"Активный запуск: VRN-143 R1"}}]}`
		if string(out.Stdout) != want {
			t.Fatalf("session_start stdout = %s, want %s", out.Stdout, want)
		}
	})

	t.Run("before_turn_injectSteps_and_invocationNum", func(t *testing.T) {
		out, err := FormatOutput(HarnessAgy, EventBeforeTurn, LifecycleResult{
			Allowed:       true,
			InvocationNum: 0,
			InjectContext: []string{"Новое решение: review #5 (VRN-143 R1) статус=approve http://127.0.0.1:8791/#review-5"},
		})
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("unexpected output: %+v, %v", out, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(out.Stdout, &raw); err != nil {
			t.Fatal(err)
		}
		if _, hasDecision := raw["decision"]; hasDecision {
			t.Fatalf("before_turn must NOT contain decision field: %s", out.Stdout)
		}
		var body struct {
			InjectSteps []struct {
				SystemMessage struct {
					SystemMessage string `json:"systemMessage"`
				} `json:"systemMessage"`
			} `json:"injectSteps"`
		}
		if err := json.Unmarshal(out.Stdout, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.InjectSteps) != 1 || !strings.Contains(body.InjectSteps[0].SystemMessage.SystemMessage, "#review-5") {
			t.Fatalf("unexpected agy before_turn output: %s", out.Stdout)
		}

		// invocationNum > 0 must emit empty {}.
		laterOut, err := FormatOutput(HarnessAgy, EventBeforeTurn, LifecycleResult{
			Allowed:       true,
			InvocationNum: 1,
			InjectContext: []string{"should be suppressed"},
		})
		if err != nil || laterOut.ExitCode != 0 || string(laterOut.Stdout) != `{}` {
			t.Fatalf("expected {} for invocationNum>0, got %s %v", laterOut.Stdout, err)
		}
	})

	t.Run("pre_tool_allow_deny_ask", func(t *testing.T) {
		allowOut, err := FormatOutput(HarnessAgy, EventPreTool, LifecycleResult{
			Allowed:       true,
			InjectContext: []string{"ignored"},
		})
		if err != nil || allowOut.ExitCode != 0 || string(allowOut.Stdout) != `{"decision":"allow"}` {
			t.Fatalf("unexpected allow output: %s %v", allowOut.Stdout, err)
		}

		denyOut, err := FormatOutput(HarnessAgy, EventPreTool, LifecycleResult{
			Allowed:       false,
			Reason:        "путь вне области плана",
			InjectContext: []string{"no injectSteps allowed"},
		})
		if err != nil || denyOut.ExitCode != 0 {
			t.Fatalf("unexpected deny output: %+v %v", denyOut, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(denyOut.Stdout, &raw); err != nil {
			t.Fatal(err)
		}
		if _, hasSteps := raw["injectSteps"]; hasSteps {
			t.Fatalf("pre_tool must NOT contain injectSteps: %s", denyOut.Stdout)
		}
		if raw["decision"] != "deny" || raw["reason"] != "путь вне области плана" {
			t.Fatalf("unexpected agy deny: %s", denyOut.Stdout)
		}

		askOut, err := FormatOutput(HarnessAgy, EventPreTool, LifecycleResult{
			Allowed: false,
			Ask:     true,
			Reason:  "подтвердите запись в main",
		})
		if err != nil || askOut.ExitCode != 0 {
			t.Fatalf("unexpected ask output: %+v %v", askOut, err)
		}
		if string(askOut.Stdout) != `{"decision":"ask","reason":"подтвердите запись в main"}` {
			t.Fatalf("unexpected agy ask stdout: %s", askOut.Stdout)
		}
	})

	assertAgyPostToolAndStopOutput(t)
}

func assertAgyPostToolAndStopOutput(t *testing.T) {
	t.Helper()
	t.Run("post_tool", func(t *testing.T) {
		out, err := FormatOutput(HarnessAgy, EventPostTool, LifecycleResult{
			Allowed:       true,
			InjectContext: []string{"ignored"},
		})
		if err != nil || out.ExitCode != 0 || string(out.Stdout) != `{}` {
			t.Fatalf("unexpected post_tool output: %s %v", out.Stdout, err)
		}
	})

	t.Run("stop_allow_and_continue", func(t *testing.T) {
		passOut, err := FormatOutput(HarnessAgy, EventStop, LifecycleResult{Allowed: true, BlockStop: false})
		if err != nil || passOut.ExitCode != 0 || string(passOut.Stdout) != `{}` {
			t.Fatalf("unexpected stop pass: %s %v", passOut.Stdout, err)
		}

		failOut, err := FormatOutput(HarnessAgy, EventStop, LifecycleResult{
			Allowed:       true,
			BlockStop:     true,
			Reason:        "не пройдены проверки: unit",
			InjectContext: []string{"- unit (exit=1): FAIL"},
		})
		if err != nil || failOut.ExitCode != 0 {
			t.Fatalf("unexpected stop fail: %+v %v", failOut, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(failOut.Stdout, &raw); err != nil {
			t.Fatal(err)
		}
		if _, hasSteps := raw["injectSteps"]; hasSteps {
			t.Fatalf("stop must NOT contain injectSteps: %s", failOut.Stdout)
		}
		if raw["decision"] != "continue" || raw["reason"] != "не пройдены проверки: unit" {
			t.Fatalf("unexpected agy stop continue: %s", failOut.Stdout)
		}
	})
}

func TestParseInputAgyNativeProtojsonAndGitHarness(t *testing.T) {
	nativeEdit := `{
		"conversationId": "conv-abc-123",
		"invocationNum": 2,
		"continuationActive": true,
		"toolCall": {
			"name": "edit_file",
			"args": {
				"Path": "/repo/internal/app.go",
				"Replacement": "return 42"
			}
		}
	}`
	ev, err := ParseInput(HarnessAgy, EventPreTool, []byte(nativeEdit))
	if err != nil {
		t.Fatalf("ParseInput(native edit): %v", err)
	}
	if ev.SessionID != "conv-abc-123" || ev.InvocationNum != 2 || !ev.StopHookActive || ev.ToolName != "edit_file" {
		t.Fatalf("unexpected native agy event: %+v", ev)
	}
	if !slices.Equal(ev.FilePaths, []string{"/repo/internal/app.go"}) {
		t.Fatalf("expected Path extracted from toolCall.args, got %v", ev.FilePaths)
	}
	if !strings.Contains(ev.ToolPayload, "return 42") {
		t.Fatalf("expected Replacement extracted into ToolPayload, got %q", ev.ToolPayload)
	}

	nativeCmd := `{
		"conversationId": "conv-cmd",
		"toolCall": {
			"name": "run_command",
			"args": {
				"CommandLine": "git commit -m test"
			}
		}
	}`
	cmdEv, err := ParseInput(HarnessAgy, EventPreTool, []byte(nativeCmd))
	if err != nil {
		t.Fatalf("ParseInput(native cmd): %v", err)
	}
	if cmdEv.ToolName != "run_command" || cmdEv.Command != "git commit -m test" {
		t.Fatalf("unexpected native cmd event: %+v", cmdEv)
	}

	// HarnessGit FormatOutput: exit 0 on allow, exit 1 + stderr on deny.
	gitOK, err := FormatOutput(HarnessGit, EventGitPreCommit, LifecycleResult{Allowed: true})
	if err != nil || gitOK.ExitCode != 0 || len(gitOK.Stdout) != 0 || gitOK.Stderr != "" {
		t.Fatalf("unexpected git allow output: %+v %v", gitOK, err)
	}
	gitDeny, err := FormatOutput(HarnessGit, EventGitPrePush, LifecycleResult{Allowed: false, Reason: "blocked main push"})
	if err != nil || gitDeny.ExitCode != 1 || len(gitDeny.Stdout) != 0 || gitDeny.Stderr != "blocked main push" {
		t.Fatalf("unexpected git deny output: %+v %v", gitDeny, err)
	}
}

func TestFormatOutputCodexAllFiveEvents(t *testing.T) {
	t.Run("session_start_and_before_turn_additionalContext", func(t *testing.T) {
		for _, ev := range []EventKind{EventSessionStart, EventBeforeTurn, EventPostTool} {
			out, err := FormatOutput(HarnessCodex, ev, LifecycleResult{
				Allowed:       true,
				InjectContext: []string{"signal-1", "signal-2"},
			})
			if err != nil || out.ExitCode != 0 || out.Stderr != "" {
				t.Fatalf("%s: unexpected output %+v, %v", ev, out, err)
			}
			var body struct {
				Continue           bool `json:"continue"`
				HookSpecificOutput *struct {
					HookEventName     string `json:"hookEventName"`
					AdditionalContext string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal(out.Stdout, &body); err != nil {
				t.Fatal(err)
			}
			if !body.Continue || body.HookSpecificOutput == nil || body.HookSpecificOutput.AdditionalContext != "signal-1\n\nsignal-2" {
				t.Fatalf("%s: unexpected codex payload %s", ev, out.Stdout)
			}
		}
	})

	t.Run("pre_tool_allow_and_block_exit_2", func(t *testing.T) {
		allowOut, err := FormatOutput(HarnessCodex, EventPreTool, LifecycleResult{Allowed: true})
		if err != nil || allowOut.ExitCode != 0 || string(allowOut.Stdout) != `{"continue":true}` {
			t.Fatalf("unexpected codex allow: %+v %v", allowOut, err)
		}

		blockOut, err := FormatOutput(HarnessCodex, EventPreTool, LifecycleResult{Allowed: false, Reason: "запрещена запись"})
		if err != nil || blockOut.ExitCode != 2 || blockOut.Stderr != "запрещена запись" {
			t.Fatalf("unexpected codex pre_tool block: %+v %v", blockOut, err)
		}
		var body struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal(blockOut.Stdout, &body); err != nil {
			t.Fatal(err)
		}
		if body.Decision != "block" || body.Reason != "запрещена запись" {
			t.Fatalf("unexpected codex block json: %+v", body)
		}
	})

	t.Run("stop_allow_and_block_exit_2", func(t *testing.T) {
		passOut, err := FormatOutput(HarnessCodex, EventStop, LifecycleResult{Allowed: true, BlockStop: false})
		if err != nil || passOut.ExitCode != 0 || string(passOut.Stdout) != `{"continue":true}` {
			t.Fatalf("unexpected codex stop pass: %+v %v", passOut, err)
		}

		failOut, err := FormatOutput(HarnessCodex, EventStop, LifecycleResult{
			Allowed:       true,
			BlockStop:     true,
			Reason:        "упала проверка unit",
			InjectContext: []string{"- unit (exit=1): test failed"},
		})
		if err != nil || failOut.ExitCode != 2 || !strings.Contains(failOut.Stderr, "unit") {
			t.Fatalf("unexpected codex stop fail: %+v %v", failOut, err)
		}
		var body struct {
			Decision           string `json:"decision"`
			Reason             string `json:"reason"`
			HookSpecificOutput *struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(failOut.Stdout, &body); err != nil {
			t.Fatal(err)
		}
		if body.Decision != "block" || body.Reason != "упала проверка unit" || body.HookSpecificOutput == nil || body.HookSpecificOutput.HookEventName != "Stop" || !strings.Contains(body.HookSpecificOutput.AdditionalContext, "unit") {
			t.Fatalf("unexpected codex stop json: %s", failOut.Stdout)
		}
	})
}

func TestParseInputExtractsToolPayload(t *testing.T) {
	agyPayload := `{
		"toolName": "write_file",
		"toolInput": {
			"path": "app.go",
			"content": "package app\nconst v = 1",
			"ReplacementChunks": [
				{"ReplacementContent": "const v = 2"}
			]
		}
	}`
	ev, err := ParseInput(HarnessAgy, EventPreTool, []byte(agyPayload))
	if err != nil {
		t.Fatalf("ParseInput(agy): %v", err)
	}
	if !strings.Contains(ev.ToolPayload, "const v = 1") || !strings.Contains(ev.ToolPayload, "const v = 2") {
		t.Fatalf("expected extracted agy ToolPayload, got %q", ev.ToolPayload)
	}

	codexPayload := `{
		"tool_name": "Edit",
		"tool_input": {
			"file_path": "internal/app.go",
			"new_string": "return true",
			"edits": [{"replacement": "return false"}]
		}
	}`
	ev, err = ParseInput(HarnessCodex, EventPreTool, []byte(codexPayload))
	if err != nil {
		t.Fatalf("ParseInput(codex): %v", err)
	}
	if !strings.Contains(ev.ToolPayload, "return true") || !strings.Contains(ev.ToolPayload, "return false") {
		t.Fatalf("expected extracted codex ToolPayload, got %q", ev.ToolPayload)
	}
}

func TestParseInputPreToolEmptyStdinFailClosed(t *testing.T) {
	for _, h := range []Harness{HarnessAgy, HarnessCodex, HarnessClaude} {
		for _, raw := range [][]byte{nil, []byte(""), []byte("   \n\t "), []byte("null")} {
			if _, err := ParseInput(h, EventPreTool, raw); err == nil {
				t.Errorf("ParseInput(%s, pre_tool, %q) unexpectedly succeeded, want fail-closed error", h, string(raw))
			}
		}
	}
	// Non-PreTool events and Git hooks continue to accept empty stdin.
	if _, err := ParseInput(HarnessGit, EventGitPreCommit, nil); err != nil {
		t.Fatalf("ParseInput(git, pre_commit, nil) unexpected error: %v", err)
	}
}

func TestLifecycleNonStandardWriteToolsAndCheckOperatorFailClosed(t *testing.T) {
	writeTools := []string{"apply_diff", "append_file", "update_file", "insert_lines", "put_file", "unknown_mutator"}
	for _, tool := range writeTools {
		if !isWriteTool(tool) {
			t.Errorf("isWriteTool(%q) = false, want true (fail-closed)", tool)
		}
		// Blocked in read-only phases.
		for _, phase := range []Phase{PhaseSpec, PhaseReview} {
			res, err := HandleEvent(t.Context(), LifecycleConfig{WorkDir: t.TempDir(), Phase: phase}, HookEvent{
				Harness:   HarnessAgy,
				Event:     EventPreTool,
				ToolName:  tool,
				FilePaths: []string{"internal/app.go"},
			})
			if err != nil || res.Allowed {
				t.Errorf("phase=%s tool=%q: expected denied, got res=%+v err=%v", phase, tool, res, err)
			}
		}
		// Blocked on harness perimeter paths in implement phase.
		res, err := HandleEvent(t.Context(), LifecycleConfig{WorkDir: t.TempDir(), Phase: PhaseImplement}, HookEvent{
			Harness:   HarnessCodex,
			Event:     EventPreTool,
			ToolName:  tool,
			FilePaths: []string{".agents/hooks.json"},
		})
		if err != nil || res.Allowed {
			t.Errorf("implement perimeter tool=%q: expected denied, got res=%+v err=%v", tool, res, err)
		}
	}

	// CheckOperatorCtxCommand must fail closed on parse/unwrap errors and perimeter bypasses.
	for _, badCmd := range []string{
		`echo "unterminated`,
		`env -Z vrn setup`,
		strings.Repeat("env ", 17) + "vrn setup",
		`dd if=evil of=.agents/hooks.json`,
		`git -c core.hooksPath=/dev/null commit -m x`,
		`python3 -c "open('.git/hooks/pre-commit','w')"`,
	} {
		if _, blocked := CheckOperatorCtxCommand(badCmd); !blocked {
			t.Errorf("CheckOperatorCtxCommand(%q) = allowed, want blocked (fail-closed)", badCmd)
		}
	}
	if reason, blocked := CheckOperatorCtxCommand(`git status`); blocked {
		t.Errorf("CheckOperatorCtxCommand(git status) unexpectedly blocked: %s", reason)
	}
}

func TestClaudeHookProtocolParseAndFormat(t *testing.T) {
	if ev, err := ParseEventKind("PreToolUse"); err != nil || ev != EventPreTool {
		t.Fatalf("ParseEventKind(PreToolUse) = %q, %v", ev, err)
	}
	if ev, err := ParseEventKind("PostToolUse"); err != nil || ev != EventPostTool {
		t.Fatalf("ParseEventKind(PostToolUse) = %q, %v", ev, err)
	}

	multiEdit := `{"session_id":"cl-1","cwd":"/repo/wt","hook_event_name":"PreToolUse","tool_name":"MultiEdit","tool_input":{"file_path":"internal/app.go","edits":[{"old_string":"a","new_string":"secret_payload"}]}}`
	ev, err := ParseInput(HarnessClaude, EventPreTool, []byte(multiEdit))
	if err != nil || ev.Harness != HarnessClaude || ev.ToolName != "MultiEdit" || !slices.Equal(ev.FilePaths, []string{"internal/app.go"}) || !strings.Contains(ev.ToolPayload, "secret_payload") {
		t.Fatalf("unexpected claude MultiEdit event: %+v err=%v", ev, err)
	}

	bashPost := `{"session_id":"cl-1","cwd":"/repo/wt","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"exitCode":1,"interrupted":false}}`
	postEv, err := ParseInput(HarnessClaude, EventPostTool, []byte(bashPost))
	if err != nil || postEv.Command != "go test ./..." || postEv.ToolSucceeded {
		t.Fatalf("unexpected claude PostToolUse event: %+v err=%v", postEv, err)
	}

	denyOut, err := FormatOutput(HarnessClaude, EventPreTool, LifecycleResult{Allowed: false, Reason: "вне области плана"})
	if err != nil || denyOut.ExitCode != 0 {
		t.Fatalf("unexpected claude deny: %+v err=%v", denyOut, err)
	}
	var denyBody struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(denyOut.Stdout, &denyBody); err != nil {
		t.Fatal(err)
	}
	if denyBody.HookSpecificOutput.HookEventName != "PreToolUse" || denyBody.HookSpecificOutput.PermissionDecision != "deny" || denyBody.HookSpecificOutput.PermissionDecisionReason != "вне области плана" {
		t.Fatalf("unexpected claude deny json: %s", denyOut.Stdout)
	}

	allowOut, err := FormatOutput(HarnessClaude, EventPreTool, LifecycleResult{Allowed: true})
	if err != nil || allowOut.ExitCode != 0 || !strings.Contains(string(allowOut.Stdout), `"permissionDecision":"allow"`) {
		t.Fatalf("unexpected claude allow: %+v err=%v", allowOut, err)
	}

	postOut, err := FormatOutput(HarnessClaude, EventPostTool, LifecycleResult{Allowed: true, InjectContext: []string{"check updated"}})
	if err != nil || postOut.ExitCode != 0 || !strings.Contains(string(postOut.Stdout), `"hookEventName":"PostToolUse"`) {
		t.Fatalf("unexpected claude post_tool: %+v err=%v", postOut, err)
	}

	stopOut, err := FormatOutput(HarnessClaude, EventStop, LifecycleResult{BlockStop: true, Reason: "tests failing"})
	if err != nil || stopOut.ExitCode != 0 || !strings.Contains(string(stopOut.Stdout), `"decision":"block"`) {
		t.Fatalf("unexpected claude stop block: %+v err=%v", stopOut, err)
	}
}

func TestFormatOutputAgyPreToolDiagnosticsAndBeforeTurnRotWarning(t *testing.T) {
	diagMsg := FormatDiagnostics([]TrajectoryDiagnostic{{Code: DiagnosticDeniedLoop, Count: 3, Advice: "остановитесь"}})
	denyOut, err := FormatOutput(HarnessAgy, EventPreTool, LifecycleResult{
		Allowed:       false,
		Reason:        "путь вне области плана",
		InjectContext: []string{"non-diagnostic ignored", diagMsg},
	})
	if err != nil || denyOut.ExitCode != 0 {
		t.Fatalf("agy pre_tool deny err=%v out=%+v", err, denyOut)
	}
	var denyBody map[string]any
	if err := json.Unmarshal(denyOut.Stdout, &denyBody); err != nil {
		t.Fatal(err)
	}
	reason, _ := denyBody["reason"].(string)
	if !strings.Contains(reason, "путь вне области плана") || !strings.Contains(reason, DiagnosticDeniedLoop) || strings.Contains(reason, "non-diagnostic ignored") {
		t.Fatalf("unexpected agy deny reason: %q", reason)
	}

	rotWarn := FormatDiagnostics([]TrajectoryDiagnostic{{Code: DiagnosticEditFailLoop, Count: 2, Advice: "цикл провалов"}})
	turnOut, err := FormatOutput(HarnessAgy, EventBeforeTurn, LifecycleResult{
		Allowed:       true,
		InvocationNum: 2,
		InjectContext: []string{"regular signal suppressed", rotWarn},
	})
	if err != nil || turnOut.ExitCode != 0 {
		t.Fatalf("agy before_turn rot err=%v out=%+v", err, turnOut)
	}
	if !strings.Contains(string(turnOut.Stdout), DiagnosticEditFailLoop) || strings.Contains(string(turnOut.Stdout), "regular signal suppressed") {
		t.Fatalf("unexpected agy before_turn invocationNum>0 rot output: %s", turnOut.Stdout)
	}
}

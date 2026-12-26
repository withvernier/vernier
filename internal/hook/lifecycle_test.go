package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLifecycleBeforeTurnMergesSignalsAndCoEdit(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	file := filepath.Join(workRoot, "app.go")
	if err := os.WriteFile(file, []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := LifecycleConfig{
		WorkDir: workRoot,
		CoEdit:  tracker,
		InboxSignalFunc: func(context.Context) ([]string, error) {
			return []string{"Новое решение: review #12 (VRN-143 R1) статус=approve http://127.0.0.1:8791/#review-12"}, nil
		},
	}

	// 1. Agent writes file -> post_tool records SHA-256.
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness:       HarnessAgy,
		Event:         EventPostTool,
		ToolName:      "write_file",
		FilePaths:     []string{"app.go"},
		ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool: %v", err)
	}

	// 2. Unchanged file -> before_turn only injects inbox signal, no co-edit warning.
	res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy,
		Event:   EventBeforeTurn,
	})
	if err != nil {
		t.Fatalf("before_turn(unchanged): %v", err)
	}
	if len(res.CoEdits) != 0 || len(res.InjectContext) != 1 || !strings.Contains(res.InjectContext[0], "#review-12") {
		t.Fatalf("unexpected unchanged before_turn result: %+v", res)
	}

	// 3. Human manually edits app.go on disk.
	if err := os.WriteFile(file, []byte("package app\n// human tweak\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. before_turn detects SHA-256 mismatch and injects both decision signal and co-edit warning.
	res, err = HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessCodex,
		Event:   EventBeforeTurn,
	})
	if err != nil {
		t.Fatalf("before_turn(edited): %v", err)
	}
	if len(res.CoEdits) != 1 || res.CoEdits[0].Path != "app.go" || len(res.InjectContext) != 2 {
		t.Fatalf("expected inbox signal + co-edit conflict, got %+v", res)
	}
	if !strings.Contains(res.InjectContext[1], "app.go") {
		t.Fatalf("missing file path in co-edit warning: %v", res.InjectContext)
	}

	// 5. pre_tool before next write to app.go blocks overwriting human edit.
	preRes, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness:   HarnessCodex,
		Event:     EventPreTool,
		ToolName:  "write_file",
		FilePaths: []string{"app.go"},
	})
	if err != nil {
		t.Fatalf("pre_tool: %v", err)
	}
	if preRes.Allowed || len(preRes.CoEdits) != 1 || !strings.Contains(preRes.Reason, "app.go") {
		t.Fatalf("expected pre_tool block on co-edit conflict, got %+v", preRes)
	}
}

func TestLifecycleBeforeTurnStillDetectsCoEditWhenDeskUnavailable(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	file := filepath.Join(workRoot, "main.go")
	if err := os.WriteFile(file, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tracker.RecordWrites(workRoot, []string{"main.go"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("v2-human"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := LifecycleConfig{
		WorkDir: workRoot,
		CoEdit:  tracker,
		InboxSignalFunc: func(context.Context) ([]string, error) {
			return nil, errors.New("desk unreachable")
		},
	}

	res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy,
		Event:   EventBeforeTurn,
	})
	if err != nil {
		t.Fatalf("before_turn: %v", err)
	}
	if len(res.CoEdits) != 1 || len(res.InjectContext) != 1 || !strings.Contains(res.InjectContext[0], "main.go") {
		t.Fatalf("expected co-edit warning despite desk outage, got %+v", res)
	}
}

func TestLifecyclePreToolDelegatesToPolicy(t *testing.T) {
	called := false
	cfg := LifecycleConfig{
		WorkDir: t.TempDir(),
		PreToolFunc: func(_ context.Context, ev HookEvent) (LifecycleResult, error) {
			called = true
			if ev.Command != "rm -rf /" {
				t.Errorf("unexpected command %q", ev.Command)
			}
			return LifecycleResult{Allowed: false, Reason: "опасная команда"}, nil
		},
	}

	res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness:  HarnessAgy,
		Event:    EventPreTool,
		ToolName: "run_command",
		Command:  "rm -rf /",
	})
	if err != nil {
		t.Fatalf("pre_tool: %v", err)
	}
	if !called || res.Allowed || res.Reason != "опасная команда" {
		t.Fatalf("unexpected pre_tool result: %+v", res)
	}
}

func TestLifecycleStopRecordsFailedOutcomeAndBlocksStop(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(`{
		"checks": [{"id": "unit", "argv": ["sh", "-c", "echo boom; exit 1"], "required": true}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var recorded StopGateReport
	reportCalls := 0
	cfg := LifecycleConfig{
		WorkDir: root,
		StopGate: StopGateConfig{
			WorkRoot: root,
			ArchCheck: func(context.Context, string) (string, error) {
				return "C4 ok", nil
			},
		},
		ReportCheckOutcomeFunc: func(_ context.Context, report StopGateReport) error {
			reportCalls++
			recorded = report
			return nil
		},
	}

	res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessCodex,
		Event:   EventStop,
	})
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if reportCalls != 1 {
		t.Fatalf("expected 1 check-outcome report call, got %d", reportCalls)
	}
	if recorded.Passed || len(recorded.Checks) != 2 || recorded.Checks[0].Passed {
		t.Fatalf("expected failed check_outcome to be recorded, got %+v", recorded)
	}
	if !res.BlockStop || !strings.Contains(res.Reason, "unit") {
		t.Fatalf("expected BlockStop=true with unit failure, got %+v", res)
	}
}

func TestLifecycleStopPassesAndBlocksIfDeskReportFails(t *testing.T) {
	root := t.TempDir()

	// All checks pass and Desk accepts -> BlockStop == false.
	var reported bool
	cfgPass := LifecycleConfig{
		WorkDir: root,
		StopGate: StopGateConfig{
			WorkRoot: root,
			ArchCheck: func(context.Context, string) (string, error) {
				return "C4 ok", nil
			},
		},
		ReportCheckOutcomeFunc: func(_ context.Context, report StopGateReport) error {
			reported = true
			if !report.Passed {
				t.Errorf("expected passed report")
			}
			return nil
		},
	}
	res, err := HandleEvent(context.Background(), cfgPass, HookEvent{
		Harness: HarnessAgy,
		Event:   EventStop,
	})
	if err != nil || !reported || res.BlockStop {
		t.Fatalf("expected stop pass, got %+v, reported=%v, err=%v", res, reported, err)
	}

	// Checks pass locally, but reporting to Desk fails -> fail-closed BlockStop == true.
	cfgErr := cfgPass
	cfgErr.ReportCheckOutcomeFunc = func(context.Context, StopGateReport) error {
		return errors.New("desk HTTP 409")
	}
	resErr, err := HandleEvent(context.Background(), cfgErr, HookEvent{
		Harness: HarnessAgy,
		Event:   EventStop,
	})
	if err != nil || !resErr.BlockStop || !strings.Contains(resErr.Reason, "desk HTTP 409") {
		t.Fatalf("expected fail-closed block on report error, got %+v, err=%v", resErr, err)
	}
}

func TestLifecyclePreToolBlocksSecretsInCommandAndWritePayload(t *testing.T) {
	ghp := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n\n-----END " + "RSA PRIVATE KEY-----"

	policyCalled := false
	cfg := LifecycleConfig{
		WorkDir: t.TempDir(),
		PreToolFunc: func(_ context.Context, _ HookEvent) (LifecycleResult, error) {
			policyCalled = true
			return LifecycleResult{Allowed: true}, nil
		},
	}

	// 1. Shell command with embedded GitHub PAT is blocked without calling PreToolFunc or leaking secret.
	res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness:  HarnessCodex,
		Event:    EventPreTool,
		ToolName: "run_command",
		Command:  "curl -H 'Authorization: token " + ghp + "' https://api.github.com/user",
	})
	if err != nil {
		t.Fatalf("HandleEvent(command secret): %v", err)
	}
	if res.Allowed || policyCalled || !strings.Contains(res.Reason, "github-pat") || strings.Contains(res.Reason, ghp) {
		t.Fatalf("unexpected secret command result: %+v policyCalled=%v", res, policyCalled)
	}

	// 2. File write payload with PEM private key is blocked without calling PreToolFunc or leaking secret.
	res, err = HandleEvent(context.Background(), cfg, HookEvent{
		Harness:     HarnessAgy,
		Event:       EventPreTool,
		ToolName:    "write_file",
		FilePaths:   []string{"internal/config/key.go"},
		ToolPayload: "const key = `" + pem + "`",
	})
	if err != nil {
		t.Fatalf("HandleEvent(payload secret): %v", err)
	}
	if res.Allowed || policyCalled || !strings.Contains(res.Reason, "private-key") || strings.Contains(res.Reason, "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn") {
		t.Fatalf("unexpected secret payload result: %+v policyCalled=%v", res, policyCalled)
	}

	// 3. Cancelled context fails closed on PreTool secret scan.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = HandleEvent(cancelCtx, cfg, HookEvent{
		Harness:     HarnessAgy,
		Event:       EventPreTool,
		ToolName:    "write_file",
		ToolPayload: "package main\n",
	})
	if err != nil || res.Allowed || policyCalled {
		t.Fatalf("expected fail-closed deny on cancelled ctx: res=%+v policyCalled=%v err=%v", res, policyCalled, err)
	}

	// 4. Benign write tool passes secret check and delegates to PreToolFunc.
	res, err = HandleEvent(context.Background(), cfg, HookEvent{
		Harness:     HarnessAgy,
		Event:       EventPreTool,
		ToolName:    "write_file",
		FilePaths:   []string{"internal/app.go"},
		ToolPayload: "package app\nfunc Hello() string { return \"world\" }\n",
	})
	if err != nil || !res.Allowed || !policyCalled {
		t.Fatalf("expected benign write to pass: res=%+v policyCalled=%v err=%v", res, policyCalled, err)
	}
}

func TestPreToolLifecycleBlocksHarnessPerimeterWritesAndCommands(t *testing.T) {
	blockedPaths := []string{
		".agents/hooks.json",
		".codex/hooks.json",
		"/Users/demo/.codex/rules/vrn.rules",
		"/Users/demo/.codex/skills/vernier/SKILL.md",
		"/Users/demo/.gemini/config/skills/vernier/SKILL.md",
	}
	for _, p := range blockedPaths {
		res, err := HandleEvent(t.Context(), LifecycleConfig{WorkDir: t.TempDir()}, HookEvent{
			Harness:   HarnessCodex,
			Event:     EventPreTool,
			ToolName:  "write_file",
			FilePaths: []string{p},
		})
		if err != nil {
			t.Fatalf("path=%q unexpected err: %v", p, err)
		}
		if res.Allowed {
			t.Fatalf("path=%q expected blocked by harness perimeter guard, got allowed", p)
		}
	}

	res, err := HandleEvent(t.Context(), LifecycleConfig{WorkDir: t.TempDir()}, HookEvent{
		Harness:  HarnessAgy,
		Event:    EventPreTool,
		ToolName: "run_command",
		Command:  "vrn setup --force",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.Allowed {
		t.Fatal("expected shell `vrn setup --force` blocked by PreToolUse perimeter guard")
	}
}

func TestLifecycleTrajectoryDiagnosticsEditThrashingAndDeniedLoop(t *testing.T) {
	workRoot := t.TempDir()
	trajectory := NewTrajectoryTracker(filepath.Join(t.TempDir(), "trajectory.json"))

	cfg := LifecycleConfig{
		WorkDir:    workRoot,
		Trajectory: trajectory,
		PreToolFunc: func(_ context.Context, ev HookEvent) (LifecycleResult, error) {
			if ev.Command == "blocked" {
				return LifecycleResult{Allowed: false, Reason: "запрещено политикой"}, nil
			}
			return LifecycleResult{Allowed: true}, nil
		},
	}

	// 1. 4 consecutive post_tool edits on the same file trigger edit-thrashing without blocking.
	paths := []string{"internal/app.go", "./internal/app.go", filepath.Join(workRoot, "internal", "app.go"), "internal/app.go"}
	for i, p := range paths {
		res, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness:       HarnessAgy,
			Event:         EventPostTool,
			ToolName:      "edit_file",
			FilePaths:     []string{p},
			ToolSucceeded: true,
		})
		if err != nil {
			t.Fatalf("post_tool #%d: %v", i+1, err)
		}
		if !res.Allowed {
			t.Fatalf("post_tool #%d must remain allowed even on diagnostics", i+1)
		}
		if i < 3 && len(res.InjectContext) != 0 {
			t.Fatalf("post_tool #%d unexpectedly injected context: %+v", i+1, res.InjectContext)
		}
		if i == 3 {
			if len(res.InjectContext) != 1 || !strings.Contains(res.InjectContext[0], DiagnosticEditThrashing) || !strings.Contains(res.InjectContext[0], "internal/app.go") {
				t.Fatalf("expected edit-thrashing diagnostic in InjectContext, got %+v", res.InjectContext)
			}
		}
	}

	// 2. 3 consecutive denied pre_tool calls trigger denied-loop diagnostic in InjectContext.
	for i := 0; i < 3; i++ {
		res, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness:  HarnessCodex,
			Event:    EventPreTool,
			ToolName: "run_command",
			Command:  "blocked",
		})
		if err != nil {
			t.Fatalf("pre_tool deny #%d: %v", i+1, err)
		}
		if res.Allowed {
			t.Fatalf("pre_tool deny #%d should be denied", i+1)
		}
		if i < 2 && len(res.InjectContext) != 0 {
			t.Fatalf("pre_tool deny #%d unexpectedly injected context: %+v", i+1, res.InjectContext)
		}
		if i == 2 {
			if len(res.InjectContext) != 1 || !strings.Contains(res.InjectContext[0], DiagnosticDeniedLoop) {
				t.Fatalf("expected denied-loop diagnostic in InjectContext, got %+v", res.InjectContext)
			}
		}
	}

	// 3. Allowed tool call stays allowed and does not fail even if trajectory state is unwritable.
	badCfg := cfg
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCfg.Trajectory = NewTrajectoryTracker(filepath.Join(blocker, "nested", "trajectory.json"))
	res, err := HandleEvent(context.Background(), badCfg, HookEvent{
		Harness:       HarnessAgy,
		Event:         EventPostTool,
		ToolName:      "write_file",
		FilePaths:     []string{"internal/app.go"},
		ToolSucceeded: true,
	})
	if err != nil || !res.Allowed {
		t.Fatalf("unwritable trajectory state must not break hook: res=%+v err=%v", res, err)
	}
}

func TestLifecycleEvalPreToolFiresEvaluatePreToolPolicy(t *testing.T) {
	workRoot := t.TempDir()

	// 1. Sensitive files and dynamic builtins are denied unconditionally without calling PreToolFunc.
	for _, cmd := range []string{
		"cat .env",
		"cat ~/.local/share/vernier/operator.token",
		"cat /tmp/connector.token",
		`eval "ls"`,
		"echo x > openspec/architecture.yaml",
	} {
		called := false
		cfg := LifecycleConfig{
			WorkDir: workRoot,
			PreToolFunc: func(_ context.Context, _ HookEvent) (LifecycleResult, error) {
				called = true
				return LifecycleResult{Allowed: true}, nil
			},
		}
		res, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness:  HarnessCodex,
			Event:    EventPreTool,
			ToolName: "run_command",
			Command:  cmd,
		})
		if err != nil {
			t.Fatalf("cmd=%q unexpected err: %v", cmd, err)
		}
		if res.Allowed || called {
			t.Fatalf("cmd=%q expected denied by EvaluatePreToolPolicy without PreToolFunc, got res=%+v called=%v", cmd, res, called)
		}
	}

	// 2. Direct file read tools targeting sensitive files (operator.token, .env) are blocked unconditionally.
	for _, path := range []string{".env", "/var/ctx/operator.token", "/var/ctx/connector.token"} {
		res, err := HandleEvent(context.Background(), LifecycleConfig{WorkDir: workRoot}, HookEvent{
			Harness:   HarnessAgy,
			Event:     EventPreTool,
			ToolName:  "read_file",
			FilePaths: []string{path},
		})
		if err != nil || res.Allowed {
			t.Fatalf("read_file %q expected blocked, got res=%+v err=%v", path, res, err)
		}
	}

	// 3. PhaseSpec blocks mutating commands and file writes, allows read-only commands.
	specCfg := LifecycleConfig{WorkDir: workRoot, Phase: PhaseSpec}
	if res, err := HandleEvent(context.Background(), specCfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "sed -i 's/a/b/' main.go"}); err != nil || res.Allowed {
		t.Fatalf("PhaseSpec sed -i expected denied, got res=%+v err=%v", res, err)
	}
	if res, err := HandleEvent(context.Background(), specCfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "write_file", FilePaths: []string{"main.go"}}); err != nil || res.Allowed {
		t.Fatalf("PhaseSpec write_file expected denied, got res=%+v err=%v", res, err)
	}
	if res, err := HandleEvent(context.Background(), specCfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "git status"}); err != nil || !res.Allowed {
		t.Fatalf("PhaseSpec git status expected allowed, got res=%+v err=%v", res, err)
	}

	// 4. PhaseImplement enforces AllowedPaths for shell writes.
	implCfg := LifecycleConfig{WorkDir: workRoot, Phase: PhaseImplement, AllowedPaths: []string{"internal/hook/"}}
	if res, err := HandleEvent(context.Background(), implCfg, HookEvent{Harness: HarnessCodex, Event: EventPreTool, ToolName: "run_command", Command: "echo x > cmd/main.go"}); err != nil || res.Allowed {
		t.Fatalf("PhaseImplement write outside AllowedPaths expected denied, got res=%+v err=%v", res, err)
	}
	if res, err := HandleEvent(context.Background(), implCfg, HookEvent{Harness: HarnessCodex, Event: EventPreTool, ToolName: "run_command", Command: "echo x > internal/hook/demo.go"}); err != nil || !res.Allowed {
		t.Fatalf("PhaseImplement write inside AllowedPaths expected allowed, got res=%+v err=%v", res, err)
	}
}

func TestLifecycleAgyBeforeTurnSkipsSecondInvocationAndPreservesAsk(t *testing.T) {
	calls := 0
	cfg := LifecycleConfig{
		WorkDir:         t.TempDir(),
		InboxSignalFunc: func(context.Context) ([]string, error) { calls++; return []string{"signal"}, nil },
		PreToolFunc:     func(context.Context, HookEvent) (LifecycleResult, error) { return LifecycleResult{Allowed: false, Ask: true, Reason: "confirm"}, nil },
	}
	res0, err := HandleEvent(context.Background(), cfg, HookEvent{Harness: HarnessAgy, Event: EventBeforeTurn, InvocationNum: 0})
	if err != nil || len(res0.InjectContext) != 1 || calls != 1 {
		t.Fatalf("expected signal on invocation 0, got res=%+v calls=%d err=%v", res0, calls, err)
	}
	res1, err := HandleEvent(context.Background(), cfg, HookEvent{Harness: HarnessAgy, Event: EventBeforeTurn, InvocationNum: 1})
	if err != nil || len(res1.InjectContext) != 0 || calls != 1 || res1.InvocationNum != 1 {
		t.Fatalf("expected skipped signal on invocation 1, got res=%+v calls=%d err=%v", res1, calls, err)
	}
	preRes, err := HandleEvent(context.Background(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"main.go"}})
	if err != nil || preRes.Allowed || !preRes.Ask || preRes.Reason != "confirm" {
		t.Fatalf("expected Ask propagated from PreToolFunc, got %+v err=%v", preRes, err)
	}
}

func TestLifecycleDeferShellPolicyOrderAndInvariants(t *testing.T) {
	workRoot := t.TempDir()
	called := false
	cfg := LifecycleConfig{
		WorkDir:          workRoot,
		DeferShellPolicy: true,
		PreToolFunc: func(_ context.Context, ev HookEvent) (LifecycleResult, error) {
			called = true
			dec := EvaluatePreToolPolicy(PolicyInput{Phase: PhaseImplement, Command: ev.Command, WorkDir: workRoot, AllowedPaths: []string{"openspec/changes/"}})
			return LifecycleResult{Allowed: dec.Allowed, Reason: dec.Reason}, nil
		},
	}
	mvCmd := "git mv openspec/changes/foo openspec/changes/archive/foo"
	res, err := HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: mvCmd})
	if err != nil || !res.Allowed || !called {
		t.Fatalf("expected deferred protected git mv allowed via PreToolFunc, got res=%+v called=%v err=%v", res, called, err)
	}
	res, err = HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "git mv openspec/specs/foo openspec/specs/bar"})
	if err != nil || res.Allowed {
		t.Fatalf("expected out-of-scope protected git mv denied, got res=%+v err=%v", res, err)
	}
	ghp := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	for _, cmd := range []string{"cat .env", "cat /var/ctx/operator.token", `eval "ls"`, "vrn setup --force", "VRN_ALLOW_DIRECT_MAIN=1 git status", "echo x > .agents/hooks.json", "echo " + ghp} {
		called = false
		res, err = HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessCodex, Event: EventPreTool, ToolName: "run_command", Command: cmd})
		if err != nil || res.Allowed || called {
			t.Fatalf("cmd=%q expected unconditional deny without PreToolFunc, got res=%+v called=%v err=%v", cmd, res, called, err)
		}
	}
	cfg.PreToolFunc = nil
	if res, err = HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: mvCmd}); err != nil || res.Allowed {
		t.Fatalf("expected fail-closed deny when PreToolFunc is nil, got res=%+v err=%v", res, err)
	}
}

func TestLifecyclePreToolBlocksChiefOnWriteTools(t *testing.T) {
	t.Setenv(EnvCoordinatorRole, CoordinatorRoleChief)
	called := false
	cfg := LifecycleConfig{
		WorkDir: t.TempDir(), Phase: PhaseImplement,
		PreToolFunc: func(context.Context, HookEvent) (LifecycleResult, error) { called = true; return LifecycleResult{Allowed: true}, nil },
	}
	for _, ev := range []HookEvent{
		{Harness: HarnessAgy, Event: EventPreTool, ToolName: "write_file", FilePaths: []string{"main.go"}},
		{Harness: HarnessCodex, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"pkg/a.go"}},
		{Harness: HarnessAgy, Event: EventPreTool, ToolName: "apply_patch"},
		{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "git status", FilePaths: []string{"main.go"}},
	} {
		called = false
		if res, err := HandleEvent(t.Context(), cfg, ev); err != nil || res.Allowed || called || !strings.Contains(res.Reason, "chief") {
			t.Fatalf("ev=%+v expected chief read-only deny without PreToolFunc, got res=%+v called=%v err=%v", ev, res, called, err)
		}
	}
	if res, err := HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "read_file", FilePaths: []string{"main.go"}}); err != nil || !res.Allowed {
		t.Fatalf("expected chief read_file allowed, got res=%+v err=%v", res, err)
	}
	if res, err := HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "git status"}); err != nil || !res.Allowed {
		t.Fatalf("expected chief read-only shell command allowed, got res=%+v err=%v", res, err)
	}
}

func TestLifecyclePreToolBlocksHoldActiveFailClosed(t *testing.T) {
	t.Parallel()
	called := false
	cfg := LifecycleConfig{
		WorkDir: t.TempDir(), Phase: PhaseImplement, HoldActive: true, DeferShellPolicy: true,
		PreToolFunc: func(context.Context, HookEvent) (LifecycleResult, error) { called = true; return LifecycleResult{Allowed: true}, nil },
	}
	for _, ev := range []HookEvent{
		{Harness: HarnessAgy, Event: EventPreTool, ToolName: "write_file", FilePaths: []string{"main.go"}},
		{Harness: HarnessCodex, Event: EventPreTool, ToolName: "apply_patch"},
		{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "touch a.go"},
	} {
		called = false
		res, err := HandleEvent(t.Context(), cfg, ev)
		if err != nil || res.Allowed || called || ClassifyDenyCode(res.Reason) != RuleRunHoldActive {
			t.Fatalf("ev=%+v expected hold_active deny without PreToolFunc, got res=%+v called=%v err=%v", ev, res, called, err)
		}
	}
	if res, err := HandleEvent(t.Context(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "read_file", FilePaths: []string{"main.go"}}); err != nil || !res.Allowed {
		t.Fatalf("expected hold_active read_file allowed, got res=%+v err=%v", res, err)
	}
}

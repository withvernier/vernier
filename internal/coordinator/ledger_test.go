package coordinator

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestRunLedgerAccumulatorFullCoverageAndBlindEdits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	existingRead := filepath.Join(dir, "read.go")
	existingUnread := filepath.Join(dir, "unread.go")
	if err := os.WriteFile(existingRead, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingUnread, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserClaudeJSONL, WorktreeDir: dir})
	// Read read.go, then edit it -> not blind.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Read", Tool: &ToolEvent{CallID: "c1", Action: "read", ToolName: "Read", Paths: []string{existingRead}}})
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "c2", Action: "write", ToolName: "Edit", Paths: []string{"read.go"}}})
	// Edit existing unread.go -> blind edit #1.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "c3", Action: "write", ToolName: "Edit", Paths: []string{"unread.go"}}})
	// Create brand-new file new.go and edit it again -> neither is blind.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Write", Tool: &ToolEvent{CallID: "c4", Action: "write", ToolName: "Write", Paths: []string{"new.go"}}})
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "c5", Action: "write", ToolName: "Edit", Paths: []string{"new.go"}}})

	snap := acc.Snapshot()
	if snap.SchemaVersion != RunLedgerSchemaVersion || snap.Coverage != LedgerCoverageFull {
		t.Fatalf("unexpected header: %+v", snap)
	}
	if snap.ToolCallsTotal != 5 || snap.FilesRead != 1 || snap.FilesWritten != 3 || snap.WriteOps != 4 || snap.MaxSameFileEdits != 2 {
		t.Fatalf("unexpected counters: %+v", snap)
	}
	if snap.BlindEdits == nil || *snap.BlindEdits != 1 {
		t.Fatalf("expected BlindEdits=1, got %v", snap.BlindEdits)
	}
}

func TestRunLedgerAccumulatorPartialNoReadsAndTextCoverage(t *testing.T) {
	t.Parallel()
	codexAcc := NewRunLedgerAccumulator(RunLedgerOptions{
		Parser:   ParserCodexJSONL,
		ExistsFn: func(string) bool { return true },
	})
	codexAcc.Observe(ParsedEvent{Kind: EventToolEnd, ToolName: "file_change", Tool: &ToolEvent{CallID: "fc1", Action: "write", ToolName: "file_change", Paths: []string{"a.go"}}})
	cs := codexAcc.Snapshot()
	if cs.Coverage != LedgerCoveragePartialNoReads || cs.BlindEdits != nil || cs.FilesWritten != 1 || cs.WriteOps != 1 {
		t.Fatalf("unexpected codex snapshot: %+v", cs)
	}

	textAcc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserText})
	ts := textAcc.Snapshot()
	if ts.Coverage != LedgerCoverageNone || ts.BlindEdits != nil {
		t.Fatalf("unexpected text snapshot: %+v", ts)
	}
}

func TestRunLedgerAccumulatorDeniedWriteRevertsAndTracksReasons(t *testing.T) {
	t.Parallel()
	acc := NewRunLedgerAccumulator(RunLedgerOptions{
		Parser:   ParserClaudeJSONL,
		ExistsFn: func(string) bool { return true },
	})
	// Claude emits content_block_start, then assistant tool_use, then user tool_result with deny.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "tu_1", Action: "write", ToolName: "Edit"}})
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "tu_1", Action: "write", ToolName: "Edit", Paths: []string{"secret.go"}}})
	acc.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{CallID: "tu_1", Denied: true, DenyCode: "write_scope_denied"}})

	snap := acc.Snapshot()
	if snap.ToolCallsTotal != 1 || snap.ToolErrorsTotal != 1 || snap.DeniedActions != 1 || snap.DenyReasons["write_scope_denied"] != 1 {
		t.Fatalf("unexpected deny counters: %+v", snap)
	}
	if snap.WriteOps != 0 || snap.FilesWritten != 0 || snap.BlindEdits == nil || *snap.BlindEdits != 0 {
		t.Fatalf("denied write must revert write/blind counts: %+v", snap)
	}
}

func TestRunLedgerAccumulatorFailedEditRevertsWritesByFile(t *testing.T) {
	t.Parallel()
	acc := NewRunLedgerAccumulator(RunLedgerOptions{
		Parser:   ParserClaudeJSONL,
		ExistsFn: func(string) bool { return true },
	})
	// Failed Edit (not denied, e.g. old_string not found) must roll back writesByFile, writeOps, blindEdits, and editsAfterLastTest.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "ed_fail", Action: "write", ToolName: "Edit", Paths: []string{"internal/a.go"}}})
	acc.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{CallID: "ed_fail"}})

	// Subsequent successful Edit on internal/b.go after Read should remain counted.
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Read", Tool: &ToolEvent{CallID: "rd_b", Action: "read", ToolName: "Read", Paths: []string{"internal/b.go"}}})
	acc.Observe(ParsedEvent{Kind: EventToolStart, ToolName: "Edit", Tool: &ToolEvent{CallID: "ed_ok", Action: "write", ToolName: "Edit", Paths: []string{"internal/b.go"}}})
	acc.Observe(ParsedEvent{Kind: EventToolEnd, IsError: false, Tool: &ToolEvent{CallID: "ed_ok"}})

	snap := acc.Snapshot()
	if snap.ToolErrorsTotal != 1 || snap.DeniedActions != 0 {
		t.Fatalf("expected 1 tool error and 0 denials, got %+v", snap)
	}
	if snap.FilesWritten != 1 || snap.WriteOps != 1 || snap.EditsAfterLastTest != 1 || snap.BlindEdits == nil || *snap.BlindEdits != 0 {
		t.Fatalf("failed edit must be reverted from write counters: %+v", snap)
	}
}

func TestRunLedgerAccumulatorTestRunsAndEditFailLoops(t *testing.T) {
	t.Parallel()
	acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return false }})
	failCode, okCode := 1, 0

	editAndTest := func(i int, failed bool) {
		acc.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: fmt.Sprintf("w%d", i), Action: "write", ToolName: "Edit", Paths: []string{fmt.Sprintf("f%d.go", i)}}})
		code := &okCode
		if failed {
			code = &failCode
		}
		acc.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: fmt.Sprintf("t%d", i), Action: "exec", ToolName: "Bash", Command: "go test ./internal/coordinator/..."}})
		acc.Observe(ParsedEvent{Kind: EventToolEnd, IsError: failed, Tool: &ToolEvent{CallID: fmt.Sprintf("t%d", i), ExitCode: code}})
	}

	editAndTest(1, true)
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelNone {
		t.Fatalf("1 edit-fail cycle should not warn, got %+v", dec)
	}
	editAndTest(2, true)
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != RotCodeEditFailLoop {
		t.Fatalf("2 edit-fail cycles want warn/edit_fail_loop, got %+v", dec)
	}
	editAndTest(3, true)
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != RotCodeEditFailLoop {
		t.Fatalf("3 edit-fail cycles want compact/edit_fail_loop, got %+v", dec)
	}
	// Passing test resets consecutive edit-fail streak.
	editAndTest(4, false)
	snap := acc.Snapshot()
	if snap.TestRuns != 4 || snap.TestRunsFailed != 3 || snap.TestRunsPassed != 1 || snap.EditFailLoops != 3 || snap.EditsAfterLastTest != 0 {
		t.Fatalf("unexpected test counters: %+v", snap)
	}
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelNone {
		t.Fatalf("passing test should clear edit_fail_loop streak, got %+v", dec)
	}
}

func TestRotDetectorAllRulesAndThresholds(t *testing.T) {
	t.Parallel()
	cfg := DefaultRotConfig()
	cfg.ContextWindowTokens = 100000
	det := RotDetector{Config: cfg}
	intPtr := func(v int) *int { return &v }

	cases := []struct {
		name      string
		snap      RunLedgerSnapshot
		wantLevel string
		wantCode  string
	}{
		{"clean", RunLedgerSnapshot{BlindEdits: intPtr(0)}, RotLevelNone, ""},
		{"edit_thrash_warn", RunLedgerSnapshot{MaxSameFileEdits: 4}, RotLevelWarn, RotCodeEditThrashing},
		{"edit_thrash_compact", RunLedgerSnapshot{MaxSameFileEdits: 6}, RotLevelCompact, RotCodeEditThrashing},
		{"edit_fail_warn", RunLedgerSnapshot{EditFailLoops: 2}, RotLevelWarn, RotCodeEditFailLoop},
		{"edit_fail_compact", RunLedgerSnapshot{EditFailLoops: 3}, RotLevelCompact, RotCodeEditFailLoop},
		{"denied_warn", RunLedgerSnapshot{DeniedActions: 3}, RotLevelWarn, RotCodeDeniedLoop},
		{"denied_compact", RunLedgerSnapshot{DeniedActions: 5}, RotLevelCompact, RotCodeDeniedLoop},
		{"denied_abort", RunLedgerSnapshot{DeniedActions: 7}, RotLevelAbort, RotCodeDeniedLoop},
		{"identical_warn", RunLedgerSnapshot{Rot: RotState{IdenticalLoops: 3}}, RotLevelWarn, RotCodeIdenticalLoop},
		{"identical_compact", RunLedgerSnapshot{Rot: RotState{IdenticalLoops: 5}}, RotLevelCompact, RotCodeIdenticalLoop},
		{"blind_edit_warn", RunLedgerSnapshot{BlindEdits: intPtr(2)}, RotLevelWarn, RotCodeBlindEditBurst},
		{"blind_edit_nil_ignored", RunLedgerSnapshot{BlindEdits: nil}, RotLevelNone, ""},
		{"context_warn_65", RunLedgerSnapshot{Rot: RotState{StepInputTokens: 65000}}, RotLevelWarn, RotCodeContextPressure},
		{"context_compact_80", RunLedgerSnapshot{Rot: RotState{StepInputTokens: 80000}}, RotLevelCompact, RotCodeContextPressure},
		{"context_abort_95_no_progress", RunLedgerSnapshot{Rot: RotState{StepInputTokens: 95000}}, RotLevelAbort, RotCodeContextPressure},
		{"context_compact_95_with_progress", RunLedgerSnapshot{WriteOps: 1, Rot: RotState{StepInputTokens: 95000}}, RotLevelCompact, RotCodeContextPressure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := det.Evaluate(tc.snap)
			if got.Level != tc.wantLevel || got.Code != tc.wantCode {
				t.Fatalf("%s: got (%s, %s), want (%s, %s)", tc.name, got.Level, got.Code, tc.wantLevel, tc.wantCode)
			}
			if tc.wantLevel != RotLevelNone && got.Advice == "" {
				t.Fatalf("%s: expected non-empty advice", tc.name)
			}
		})
	}
}

func TestIsTestCommandAndClassifyShellCommand(t *testing.T) {
	t.Parallel()
	testCmds := []string{
		"go test -race ./internal/coordinator/...",
		"cd web && bun test",
		"npm test",
		"pnpm run test:unit",
		"yarn test",
		"npx vitest run",
		"jest --watchAll=false",
		"pytest -q",
		"python3 -m pytest tests/",
		"cargo test --workspace",
		"./gradlew :service:test",
		"gradle check",
		"mvn test",
		"/Users/me/.local/bin/vrn agent eval VRN-907",
	}
	for _, cmd := range testCmds {
		if !IsTestCommand(cmd) {
			t.Errorf("IsTestCommand(%q) = false, want true", cmd)
		}
	}
	for _, cmd := range []string{"go build ./...", "git status", "echo pytest", "ls -la"} {
		if IsTestCommand(cmd) {
			t.Errorf("IsTestCommand(%q) = true, want false", cmd)
		}
	}

	reads, writes := ClassifyShellCommand("cat a.go && head -n 10 b.go && echo hi > out.txt && sed -i 's/a/b/' c.go && cp x.go dst.go && echo x > /dev/null")
	for _, wantR := range []string{"a.go", "b.go"} {
		if !slices.Contains(reads, wantR) {
			t.Errorf("expected %q in reads %v", wantR, reads)
		}
	}
	for _, wantW := range []string{"out.txt", "c.go", "dst.go"} {
		if !slices.Contains(writes, wantW) {
			t.Errorf("expected %q in writes %v", wantW, writes)
		}
	}
	if slices.Contains(writes, "/dev/null") {
		t.Errorf("/dev/null must not be recorded as a write: %v", writes)
	}
}

func TestRunLedgerCompactJSONBriefBoundsAndConcurrency(t *testing.T) {
	t.Parallel()
	reasons := make(map[string]int, 150)
	for i := 0; i < 150; i++ {
		reasons[fmt.Sprintf("policy_reason_number_%03d_with_long_suffix", i)] = i + 1
	}
	blind := 2
	snap := RunLedgerSnapshot{
		SchemaVersion:    RunLedgerSchemaVersion,
		Coverage:         LedgerCoverageFull,
		ToolCallsTotal:   42,
		ToolErrorsTotal:  5,
		FilesRead:        8,
		FilesWritten:     3,
		WriteOps:         9,
		BlindEdits:       &blind,
		DeniedActions:    12,
		DenyReasons:      reasons,
		TestRuns:         4,
		TestRunsPassed:   1,
		TestRunsFailed:   3,
		EditFailLoops:    3,
		MaxSameFileEdits: 6,
		Rot: RotState{
			Level:  RotLevelCompact,
			Code:   RotCodeEditFailLoop,
			Advice: strings.Repeat("advice ", 100),
		},
	}
	raw, err := snap.MarshalCompactJSON()
	if err != nil {
		t.Fatalf("MarshalCompactJSON: %v", err)
	}
	if len(raw) > MaxRunLedgerBytes {
		t.Fatalf("compact JSON bytes=%d > %d", len(raw), MaxRunLedgerBytes)
	}

	brief := BuildCompactionBrief("context_pressure: 85%", strings.Repeat(" internal/coordinator/ledger.go | 10 +++\n", 120), snap)
	if len(brief) > MaxCompactionBriefBytes {
		t.Fatalf("compaction brief bytes=%d > %d", len(brief), MaxCompactionBriefBytes)
	}
	if !strings.Contains(brief, "## Compaction Brief") || !strings.Contains(brief, "edit_fail_loop") || !strings.Contains(brief, "DiffStat:") {
		t.Fatalf("compaction brief missing required sections: %q", brief)
	}

	// Race test under concurrent observers and readers.
	acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserClaudeJSONL, ContextWindowTokens: 100000, ExistsFn: func(string) bool { return false }})
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				acc.Observe(ParsedEvent{
					Kind:  EventToolStart,
					Usage: &TokenUsage{MessageID: fmt.Sprintf("m-%d-%d", gid, j), InputTokens: 1000},
					Tool:  &ToolEvent{CallID: fmt.Sprintf("c-%d-%d", gid, j), Action: "read", ToolName: "Read", Paths: []string{fmt.Sprintf("f%d.go", j)}},
				})
				_ = acc.Snapshot()
				_ = acc.EvaluateRot(DefaultRotConfig())
			}
		}(g)
	}
	wg.Wait()
	if got := acc.Snapshot(); got.ToolCallsTotal != 120 || got.FilesRead != 20 {
		t.Fatalf("concurrent ledger mismatch: %+v", got)
	}
}

func TestRunLedgerIgnoresCumulativeAndTerminalResultUsageForContextPressure(t *testing.T) {
	t.Parallel()
	acc := NewRunLedgerAccumulator(RunLedgerOptions{
		Parser:              ParserCodexJSONL,
		ContextWindowTokens: 200_000,
		ExistsFn:            func(string) bool { return false },
	})
	// Codex turn.completed reports cumulative input tokens across all tool calls in the turn.
	p := NewLineParser(ParserCodexJSONL)
	ev := p.ParseLine(StreamStdout, `{"type":"turn.completed","usage":{"input_tokens":5032119,"cached_input_tokens":4941338,"output_tokens":10919}}`)
	acc.Observe(ev)

	if snap := acc.Snapshot(); snap.Rot.StepInputTokens != 0 || snap.Rot.Level != RotLevelNone {
		t.Fatalf("terminal turn.completed usage must not set StepInputTokens or trigger rot: %+v", snap.Rot)
	}

	// Cumulative session summaries must also be ignored even when stepInputTokens is still zero.
	acc.Observe(ParsedEvent{
		Kind:  EventProgress,
		Usage: &TokenUsage{InputTokens: 900_000, CachedTokens: 800_000, Cumulative: true},
	})
	if snap := acc.Snapshot(); snap.Rot.StepInputTokens != 0 || snap.Rot.Level != RotLevelNone {
		t.Fatalf("cumulative usage must not set StepInputTokens or trigger rot: %+v", snap.Rot)
	}

	// Per-step non-cumulative usage still triggers context_pressure thresholds normally.
	acc.Observe(ParsedEvent{
		Kind:  EventProgress,
		Usage: &TokenUsage{MessageID: "msg-1", InputTokens: 170_000, Cumulative: false},
	})
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != RotCodeContextPressure {
		t.Fatalf("per-step usage at 85%% must trigger compact context_pressure, got %+v", dec)
	}
}

func TestRunLedgerAgyCommandExitCodeAndEvaluateEditFailLoop(t *testing.T) {
	t.Parallel()
	p := NewLineParser("agy")
	acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: "agy", ExistsFn: func(string) bool { return false }})

	observeAgy := func(su map[string]any) {
		acc.Observe(p.ParseLine(StreamStdout, agyStepJSON(t, su)))
	}
	editAndRun := func(step int, cmd, output string) {
		observeAgy(map[string]any{
			"step_index": step, "step_type": "tool", "state": "DONE", "tool_name": "edit_file",
			"tool_info": map[string]any{"parameters": map[string]any{"Path": fmt.Sprintf("pkg/f%d.go", step)}},
		})
		observeAgy(map[string]any{
			"step_index": step + 1, "step_type": "tool", "state": "ACTIVE", "tool_name": "run_command",
			"tool_info": map[string]any{"parameters": map[string]any{"CommandLine": cmd}},
		})
		observeAgy(map[string]any{
			"step_index": step + 1, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
			"tool_info": map[string]any{"output": output},
		})
	}

	editAndRun(1, "go test ./internal/foo", "Command exited with code 1.\n\nCommand output:\n--- FAIL: TestA (0.00s)\nFAIL\tvernier/internal/foo\t0.01s")
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelNone {
		t.Fatalf("1 agy edit-fail cycle should not warn, got %+v", dec)
	}
	editAndRun(3, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'", "Command exited with code 1.\n\nCommand output:\n{\"passed\":false,\"dirty_after_eval\":false,\"tree_sha\":\"t1\",\"checks\":[{\"exit_code\":1}]}")
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != RotCodeEditFailLoop {
		t.Fatalf("2 agy edit-fail cycles want warn/edit_fail_loop, got %+v", dec)
	}
	editAndRun(5, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'", "Command exited with code 1.\n\nCommand output:\n{\"passed\":false,\"dirty_after_eval\":false,\"tree_sha\":\"t2\",\"checks\":[{\"exit_code\":1}]}")
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != RotCodeEditFailLoop {
		t.Fatalf("3 agy edit-fail cycles want compact/edit_fail_loop, got %+v", dec)
	}
	editAndRun(7, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'", "Command exited with code 0.\n\nCommand output:\n{\"passed\":true,\"dirty_after_eval\":false,\"tree_sha\":\"t3\",\"checks\":[{\"exit_code\":0}]}")
	snap := acc.Snapshot()
	if snap.ToolErrorsTotal != 3 || snap.TestRuns != 4 || snap.TestRunsFailed != 3 || snap.TestRunsPassed != 1 || snap.EditFailLoops != 3 {
		t.Fatalf("unexpected agy ledger snapshot: %+v", snap)
	}
	if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelNone {
		t.Fatalf("passing evaluate should clear edit_fail_loop, got %+v", dec)
	}
}

func TestRunLedgerLoopPatternsExecutionAndEnvBlocked(t *testing.T) {
	t.Parallel()

	t.Run("test_flake_loop_with_interleaved_reads", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: "agy", ExistsFn: func(string) bool { return false }})
		failOut := "Command exited with code 1.\n\nCommand output:\n--- FAIL: TestFlaky (0.00s)\nFAIL\tvernier/internal/foo\t0.01s"
		runTest := func(idx int, cmd string) {
			acc.Observe(p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
				"step_index": idx, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
				"tool_info": map[string]any{"parameters": map[string]any{"CommandLine": cmd}, "output": failOut},
			})))
		}
		readFile := func(idx int, path string) {
			acc.Observe(p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
				"step_index": idx, "step_type": "tool", "state": "DONE", "tool_name": "read_file",
				"tool_info": map[string]any{"parameters": map[string]any{"Path": path}},
			})))
		}

		runTest(1, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'")
		readFile(2, "internal/foo/a.go")
		runTest(3, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'")
		if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != "test_flake_loop" {
			t.Fatalf("2 identical failing evaluates want warn/test_flake_loop, got %+v", dec)
		}
		readFile(4, "internal/foo/b.go")
		runTest(5, "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./internal/foo'")
		snap := acc.Snapshot()
		if snap.Rot.Level != RotLevelCompact || snap.Rot.Code != "test_flake_loop" || snap.Rot.LoopPattern != "test_flake_loop" || snap.Rot.LoopPatternCount != 3 {
			t.Fatalf("3 identical failing evaluates want compact/test_flake_loop, got %+v", snap.Rot)
		}
	})

	t.Run("env_blocked_loop_via_agy_output", func(t *testing.T) {
		t.Parallel()
		p := NewLineParser("agy")
		acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: "agy", ExistsFn: func(string) bool { return false }})
		for i := 1; i <= 3; i++ {
			acc.Observe(p.ParseLine(StreamStdout, agyStepJSON(t, map[string]any{
				"step_index": i * 2, "step_type": "tool", "state": "DONE", "tool_name": "run_command",
				"tool_info": map[string]any{
					"parameters": map[string]any{"CommandLine": "docker build ."},
					"output":     "Command exited with code 127.\n\nCommand output:\nzsh: command not found: docker",
				},
			})))
			if i == 2 {
				if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != "env_blocked_loop" {
					t.Fatalf("2 env_blocked fails want warn/env_blocked_loop, got %+v", dec)
				}
			}
		}
		if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != "env_blocked_loop" {
			t.Fatalf("3 env_blocked fails want compact/env_blocked_loop, got %+v", dec)
		}
	})

	t.Run("window_identical_failing_command_interleaved_with_reads", func(t *testing.T) {
		t.Parallel()
		acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: "agy", ExistsFn: func(string) bool { return false }})
		code := 1
		for i := 1; i <= 3; i++ {
			acc.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, ToolName: "run_command", Tool: &ToolEvent{
				CallID: fmt.Sprintf("b%d", i), Action: "exec", ToolName: "run_command", Command: "go build ./...", ExitCode: &code,
			}})
			if i < 3 {
				acc.Observe(ParsedEvent{Kind: EventToolEnd, ToolName: "read_file", Tool: &ToolEvent{
					CallID: fmt.Sprintf("rd%d", i), Action: "read", ToolName: "read_file", Paths: []string{fmt.Sprintf("f%d.go", i)},
				}})
			}
		}
		if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != RotCodeIdenticalLoop {
			t.Fatalf("3 identical failing commands in window want warn/identical_tool_loop, got %+v", dec)
		}
	})
}

func TestRunLedgerLoopPatternsReadScopeAndNoFalsePositives(t *testing.T) {
	t.Parallel()

	t.Run("read_loop_and_scope_bounce", func(t *testing.T) {
		t.Parallel()
		acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return false }})
		for i := 0; i < 6; i++ {
			path := "a.go"
			if i%2 == 1 {
				path = "b.go"
			}
			acc.Observe(ParsedEvent{Kind: EventToolEnd, ToolName: "Read", Tool: &ToolEvent{CallID: fmt.Sprintf("r%d", i), Action: "read", ToolName: "Read", Paths: []string{path}}})
			if i == 3 {
				if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != "read_loop" {
					t.Fatalf("2 read cycles want warn/read_loop, got %+v", dec)
				}
			}
		}
		if dec := acc.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != "read_loop" {
			t.Fatalf("3 read cycles want compact/read_loop, got %+v", dec)
		}

		bounce := NewRunLedgerAccumulator(RunLedgerOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return true }})
		for i := 1; i <= 3; i++ {
			bounce.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, ToolName: "Edit", Tool: &ToolEvent{
				CallID: fmt.Sprintf("d%d", i), Action: "write", ToolName: "Edit", Paths: []string{"secret.go"},
				Denied: true, DenyCode: "write_scope_denied",
			}})
			if i == 2 {
				if dec := bounce.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelWarn || dec.Code != "scope_bounce" {
					t.Fatalf("2 scope bounces want warn/scope_bounce, got %+v", dec)
				}
			}
		}
		if dec := bounce.EvaluateRot(DefaultRotConfig()); dec.Level != RotLevelCompact || dec.Code != "scope_bounce" {
			t.Fatalf("3 scope bounces want compact/scope_bounce, got %+v", dec)
		}
	})

	t.Run("normal_multistep_progress_has_no_false_positives", func(t *testing.T) {
		t.Parallel()
		acc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: "agy", ExistsFn: func(string) bool { return true }})
		okCode, failCode := 0, 1
		steps := []ParsedEvent{
			{Kind: EventToolEnd, ToolName: "read_file", Tool: &ToolEvent{CallID: "s1", Action: "read", ToolName: "read_file", Paths: []string{"a.go"}}},
			{Kind: EventToolEnd, ToolName: "read_file", Tool: &ToolEvent{CallID: "s2", Action: "read", ToolName: "read_file", Paths: []string{"b.go"}}},
			{Kind: EventToolEnd, ToolName: "run_command", Tool: &ToolEvent{CallID: "s3", Action: "exec", ToolName: "run_command", Command: "git status", ExitCode: &okCode}},
			{Kind: EventToolEnd, ToolName: "edit_file", Tool: &ToolEvent{CallID: "s4", Action: "write", ToolName: "edit_file", Paths: []string{"a.go"}}},
			{Kind: EventToolEnd, ToolName: "read_file", Tool: &ToolEvent{CallID: "s5", Action: "read", ToolName: "read_file", Paths: []string{"a.go"}}},
			{Kind: EventToolEnd, ToolName: "read_file", Tool: &ToolEvent{CallID: "s6", Action: "read", ToolName: "read_file", Paths: []string{"b.go"}}},
			{Kind: EventToolEnd, IsError: true, ToolName: "run_command", Tool: &ToolEvent{
				CallID: "s7", Action: "exec", ToolName: "run_command", Command: "go test ./pkg", ExitCode: &failCode,
				FailureDigest: &TestFailureDigest{FailureKind: FailureKindAssertion, FailedTests: []string{"TestOne"}},
			}},
			{Kind: EventToolEnd, ToolName: "run_command", Tool: &ToolEvent{CallID: "s8", Action: "exec", ToolName: "run_command", Command: "git status", ExitCode: &okCode}},
			{Kind: EventToolEnd, IsError: true, ToolName: "run_command", Tool: &ToolEvent{
				CallID: "s9", Action: "exec", ToolName: "run_command", Command: "go test ./pkg", ExitCode: &failCode,
				FailureDigest: &TestFailureDigest{FailureKind: FailureKindAssertion, FailedTests: []string{"TestTwo"}},
			}},
			{Kind: EventToolEnd, ToolName: "edit_file", Tool: &ToolEvent{CallID: "s10", Action: "write", ToolName: "edit_file", Paths: []string{"b.go"}}},
			{Kind: EventToolEnd, ToolName: "run_command", Tool: &ToolEvent{CallID: "s11", Action: "exec", ToolName: "run_command", Command: "git status", ExitCode: &okCode}},
			{Kind: EventToolEnd, ToolName: "run_command", Tool: &ToolEvent{CallID: "s12", Action: "exec", ToolName: "run_command", Command: "./bin/vrn agent evaluate -ref HEAD -cmd 'go test ./pkg'", ExitCode: &okCode}},
		}
		for _, ev := range steps {
			acc.Observe(ev)
		}
		snap := acc.Snapshot()
		if snap.Rot.Level != RotLevelNone || snap.Rot.LoopPattern != "" {
			t.Fatalf("normal multi-step progress must not trigger rot or loop_pattern: %+v", snap.Rot)
		}
	})

	t.Run("rot_detector_evaluates_snapshot_loop_pattern", func(t *testing.T) {
		t.Parallel()
		det := RotDetector{Config: DefaultRotConfig()}
		if got := det.Evaluate(RunLedgerSnapshot{Rot: RotState{LoopPattern: "test_flake_loop", LoopPatternCount: 2}}); got.Level != RotLevelWarn || got.Code != "test_flake_loop" {
			t.Fatalf("snapshot loop_pattern=2 want warn/test_flake_loop, got %+v", got)
		}
		if got := det.Evaluate(RunLedgerSnapshot{Rot: RotState{LoopPattern: "env_blocked_loop", LoopPatternCount: 3}}); got.Level != RotLevelCompact || got.Code != "env_blocked_loop" {
			t.Fatalf("snapshot loop_pattern=3 want compact/env_blocked_loop, got %+v", got)
		}
	})
}

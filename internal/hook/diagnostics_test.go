package hook

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrajectoryTrackerEditThrashing(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "trajectory.json")
	tracker := NewTrajectoryTracker(stateFile)

	// First 3 consecutive edits to the same normalized file do not fire.
	for i, p := range []string{"internal/app.go", "./internal/app.go", "internal\\app.go"} {
		if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: p}); len(diags) != 0 {
			t.Fatalf("edit #%d unexpectedly triggered diagnostics: %+v", i+1, diags)
		}
	}

	// 4th consecutive edit triggers edit-thrashing.
	diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "internal/app.go"})
	if len(diags) != 1 {
		t.Fatalf("expected 1 edit-thrashing diagnostic, got %+v", diags)
	}
	if diags[0].Code != DiagnosticEditThrashing || diags[0].Target != "internal/app.go" || diags[0].Count != 4 {
		t.Fatalf("unexpected diagnostic: %+v", diags[0])
	}
	msg := FormatDiagnostics(diags)
	if !strings.Contains(msg, DiagnosticEditThrashing) || !strings.Contains(msg, "internal/app.go") {
		t.Fatalf("unexpected formatted message: %q", msg)
	}

	// Switching focus to another file resets the streak.
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "internal/other.go"}); len(diags) != 0 {
		t.Fatalf("expected reset on focus change, got %+v", diags)
	}
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "internal/app.go"}); len(diags) != 0 {
		t.Fatalf("expected streak reset after focus change, got %+v", diags)
	}
}

func TestTrajectoryTrackerDeniedLoop(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "trajectory.json")
	tracker := NewTrajectoryTracker(stateFile)

	// 2 consecutive denies do not trigger.
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd1"}); len(diags) != 0 {
		t.Fatalf("deny #1 unexpectedly triggered: %+v", diags)
	}
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd2"}); len(diags) != 0 {
		t.Fatalf("deny #2 unexpectedly triggered: %+v", diags)
	}

	// 3rd consecutive deny triggers denied-loop.
	diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd3"})
	if len(diags) != 1 || diags[0].Code != DiagnosticDeniedLoop || diags[0].Count != 3 {
		t.Fatalf("expected denied-loop(count=3), got %+v", diags)
	}

	// Non-deny tool breaks the denied-loop streak.
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindTool, Target: "read_file"}); len(diags) != 0 {
		t.Fatalf("tool event should not trigger diagnostics: %+v", diags)
	}
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd4"}); len(diags) != 0 {
		t.Fatalf("single deny after tool should not trigger diagnostics: %+v", diags)
	}
}

func TestTrajectoryTrackerSlidingWindowAndBestEffort(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "trajectory.json")
	tracker := NewTrajectoryTracker(stateFile)

	now := time.Now().UTC()
	for i := 0; i < 40; i++ {
		tracker.Record(TrajectoryEvent{
			Kind:   TrajectoryKindTool,
			Target: "tool",
			At:     now.Add(time.Duration(i) * time.Second),
		})
	}

	raw, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read trajectory state: %v", err)
	}
	var snap trajectorySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if len(snap.Events) != trajectoryWindowSize {
		t.Fatalf("window size = %d, want %d", len(snap.Events), trajectoryWindowSize)
	}

	// Corrupt JSON recovers gracefully without panicking or breaking.
	if err := os.WriteFile(stateFile, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "a.go"}); len(diags) != 0 {
		t.Fatalf("expected clean recovery after corrupt state, got %+v", diags)
	}

	// Empty edit target never triggers edit-thrashing.
	for i := 0; i < 5; i++ {
		if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "   "}); len(diags) != 0 {
			t.Fatalf("empty target should not trigger edit-thrashing, got %+v", diags)
		}
	}

	// Nil tracker or invalid path is best-effort no-op.
	var nilTracker *TrajectoryTracker
	if diags := nilTracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny}); len(diags) != 0 {
		t.Fatalf("nil tracker should return nil, got %+v", diags)
	}
	fileAsDir := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badTracker := NewTrajectoryTracker(filepath.Join(fileAsDir, "sub", "trajectory.json"))
	if diags := badTracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny}); len(diags) != 0 {
		t.Fatalf("unwritable tracker should fail silently, got %+v", diags)
	}
}

func TestSessionLedgerCountersCoverageAndSnapshotLimit(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "ledger.json")
	tracker := NewTrajectoryTracker(stateFile)

	// Before any read observation, coverage is partial_no_reads and BlindEdits is nil.
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "existing.go", FileExisted: true})
	partial := tracker.Snapshot()
	if partial.Coverage != LedgerCoveragePartialNoReads || partial.BlindEdits != nil || partial.WriteOps != 1 || partial.FilesWritten != 1 || partial.EditsAfterLastTest != 1 {
		t.Fatalf("unexpected partial snapshot: %+v", partial)
	}

	// Reading files switches coverage to full and exposes BlindEdits honestly.
	tracker.ObserveReadPaths([]string{"read_first.go"})
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "read_first.go", FileExisted: true})
	tracker.ObserveNewPaths([]string{"created.go"})
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "created.go", FileExisted: false})
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "unread2.go", FileExisted: true})
	// Second edit to unread2.go must not double-count BlindEdits.
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "unread2.go", FileExisted: true})

	// Failed test increments TestRunsFailed and EditFailLoops; second cycle triggers edit-fail-loop RotWarning.
	fail := false
	pass := true
	if diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindTest, Target: "go", Succeeded: &fail}); len(diags) != 0 {
		t.Fatalf("first edit-fail cycle should not yet trigger diagnostic: %+v", diags)
	}
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindEdit, Target: "unread2.go", FileExisted: true})
	diags := tracker.Record(TrajectoryEvent{Kind: TrajectoryKindTest, Target: "go", Succeeded: &fail})
	if len(diags) != 1 || diags[0].Code != DiagnosticEditFailLoop || diags[0].Count != 2 {
		t.Fatalf("expected edit-fail-loop diagnostic, got %+v", diags)
	}
	if warn := tracker.RotWarning(); !IsDiagnosticContextMessage(warn) || !strings.Contains(warn, DiagnosticEditFailLoop) {
		t.Fatalf("expected active RotWarning, got %q", warn)
	}

	// Passing test clears consecutive loop warning and resets EditsAfterLastTest.
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindTest, Target: "go", Succeeded: &pass})
	if warn := tracker.RotWarning(); warn != "" {
		t.Fatalf("expected RotWarning cleared after passing test, got %q", warn)
	}

	// Denials increment DeniedActions and DenyReasons.
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd", ReasonCode: RuleWriteScopeDenied})
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: "cmd", ReasonCode: RuleWriteScopeDenied})
	tracker.Record(TrajectoryEvent{Kind: TrajectoryKindDeny, Target: ".env", ReasonCode: RuleSecretReadDenied})

	snap := tracker.Snapshot()
	if snap.Coverage != LedgerCoverageFull || snap.BlindEdits == nil || *snap.BlindEdits != 2 {
		t.Fatalf("expected full coverage with blind_edits=2, got %+v", snap)
	}
	if snap.WriteOps != 6 || snap.FilesWritten != 4 || snap.FilesRead != 1 || snap.MaxSameFileEdits != 3 {
		t.Fatalf("unexpected write/read counts: %+v", snap)
	}
	if snap.TestRuns != 3 || snap.TestRunsPassed != 1 || snap.TestRunsFailed != 2 || snap.EditFailLoops != 2 || snap.EditsAfterLastTest != 0 {
		t.Fatalf("unexpected test counts: %+v", snap)
	}
	if snap.DeniedActions != 3 || snap.DenyReasons[RuleWriteScopeDenied] != 2 || snap.DenyReasons[RuleSecretReadDenied] != 1 {
		t.Fatalf("unexpected deny counts: %+v", snap)
	}
	raw, err := snap.MarshalCompactJSON()
	if err != nil || len(raw) > MaxSessionLedgerBytes {
		t.Fatalf("snapshot json len=%d err=%v", len(raw), err)
	}
	if strings.Contains(string(raw), "unread2.go") || strings.Contains(string(raw), "read_first.go") {
		t.Fatalf("snapshot must be PII/path-free, got %s", raw)
	}

	// ReadPaths is bounded at 256 unique entries.
	many := make([]string, 0, 300)
	for i := 0; i < 300; i++ {
		many = append(many, fmt.Sprintf("dir/file_%03d.go", i))
	}
	tracker.ObserveReadPaths(many)
	if bounded := tracker.Snapshot(); bounded.FilesRead != maxLedgerPaths {
		t.Fatalf("FilesRead = %d, want cap %d", bounded.FilesRead, maxLedgerPaths)
	}
}

func TestLifecyclePostToolFailedTestsAndShellReadsInLedger(t *testing.T) {
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "alpha.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "beta.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tracker := NewTrajectoryTracker(filepath.Join(t.TempDir(), "traj.json"))
	cfg := LifecycleConfig{WorkDir: workDir, Phase: PhaseImplement, Trajectory: tracker}

	// 1. Shell read via PreToolUse/PostToolUse records alpha.go in ReadPaths.
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "cat alpha.go",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command", Command: "cat alpha.go", ToolSucceeded: true,
	}); err != nil {
		t.Fatal(err)
	}
	// 2. Edit alpha.go (read -> not blind) and beta.go (existing unread -> blind).
	for _, f := range []string{"alpha.go", "beta.go"} {
		if _, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness: HarnessAgy, Event: EventPostTool, ToolName: "edit_file", FilePaths: []string{f}, ToolSucceeded: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 3. Failed PostToolUse test run MUST NOT be skipped by TrajectoryTracker.
	for i := 0; i < 2; i++ {
		if i > 0 {
			if _, err := HandleEvent(context.Background(), cfg, HookEvent{
				Harness: HarnessAgy, Event: EventPostTool, ToolName: "edit_file", FilePaths: []string{"beta.go"}, ToolSucceeded: true,
			}); err != nil {
				t.Fatal(err)
			}
		}
		res, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command", Command: "go test ./...", ToolSucceeded: false,
		})
		if err != nil || !res.Allowed {
			t.Fatalf("failed post_tool test #%d unexpected err=%v res=%+v", i+1, err, res)
		}
	}

	snap := tracker.Snapshot()
	if snap.Coverage != LedgerCoverageFull || snap.FilesRead != 1 || snap.BlindEdits == nil || *snap.BlindEdits != 1 {
		t.Fatalf("expected full coverage with 1 read and 1 blind edit, got %+v", snap)
	}
	if snap.TestRuns != 2 || snap.TestRunsFailed != 2 || snap.EditFailLoops != 2 {
		t.Fatalf("expected failed post_tool tests counted in ledger, got %+v", snap)
	}

	// 4. BeforeTurn with InvocationNum > 0 for agy still injects active RotWarning!
	turnRes, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventBeforeTurn, InvocationNum: 3,
	})
	if err != nil || len(turnRes.InjectContext) != 1 || !strings.Contains(turnRes.InjectContext[0], DiagnosticEditFailLoop) {
		t.Fatalf("expected RotWarning injected on agy before_turn invocationNum>0, got res=%+v err=%v", turnRes, err)
	}
}

package hook

import (
	"encoding/json"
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

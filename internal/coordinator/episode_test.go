package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestEpisodeRecorderCleanRun(t *testing.T) {
	t.Parallel()
	rec := NewEpisodeRecorder(EpisodeRecorderOptions{
		Parser:      ParserClaudeJSONL,
		WorktreeDir: "/repo",
		ExistsFn:    func(p string) bool { return p == "internal/a.go" },
	})
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "c1", Action: "read", ToolName: "Read", Paths: []string{"/repo/internal/a.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "c1"}})
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "c2", Action: "write", ToolName: "Edit", Paths: []string{"internal/a.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "c2"}})
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "c3", Action: "exec", ToolName: "Bash", Command: "go test ./internal/..."}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "c3"}})

	trace := rec.Finalize([]string{"internal/a.go"}, func(p string) bool { return p == "internal/a.go" })
	if trace.SchemaVersion != EpisodeSchemaVersion || trace.Coverage != LedgerCoverageFull {
		t.Fatalf("unexpected header: %+v", trace)
	}
	if trace.TestRuns != 1 || trace.TestRunsPassed != 1 || trace.TestRunsFailed != 0 || trace.EditsAfterLastTest != 0 {
		t.Fatalf("unexpected test counters: %+v", trace)
	}
	if len(trace.AbandonedEdits) != 0 || len(trace.TestArcs) != 0 || len(trace.BlindEditFiles) != 0 {
		t.Fatalf("clean run should have no abandoned edits, arcs, or blind edits: %+v", trace)
	}
	if !slices.Equal(trace.ReadFiles, []string{"internal/a.go"}) || !slices.Equal(trace.FinalDiffFiles, []string{"internal/a.go"}) {
		t.Fatalf("unexpected file sets: read=%v diff=%v", trace.ReadFiles, trace.FinalDiffFiles)
	}
	if len(trace.TurningPoints) != 1 || trace.TurningPoints[0].Kind != TPTestPass {
		t.Fatalf("expected single test_pass turning point, got %+v", trace.TurningPoints)
	}
}

func TestEpisodeRecorderFailedEditNotAbandonedAndRealAbandonedClassification(t *testing.T) {
	t.Parallel()
	rec := NewEpisodeRecorder(EpisodeRecorderOptions{
		Parser:      ParserClaudeJSONL,
		WorktreeDir: "/repo",
		ExistsFn:    func(p string) bool { return p == "internal/tracked.go" || p == "internal/failed_edit.go" },
	})
	// Failed Edit must NOT produce an abandoned_edit or blind_edit.
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "fe1", Action: "write", ToolName: "Edit", Paths: []string{"internal/failed_edit.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{CallID: "fe1"}})

	// External /tmp and outside-repo writes must be excluded from abandoned_edits.
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "ext1", Action: "write", ToolName: "Write", Paths: []string{"/tmp/scratch.txt", "/other/outside.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "ext1"}})

	// Real edits to tracked file (reverted later) and brand-new prototype (deleted later).
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "rd1", Action: "read", ToolName: "Read", Paths: []string{"internal/tracked.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "ed1", Action: "write", ToolName: "Edit", Paths: []string{"internal/tracked.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "ed1"}})
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "ed2", Action: "write", ToolName: "Edit", Paths: []string{"internal/tracked.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "ed2"}})

	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "nw1", Action: "write", ToolName: "Write", Paths: []string{"internal/proto.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "nw1"}})

	// Surviving edit.
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "ok1", Action: "write", ToolName: "Write", Paths: []string{"internal/final.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "ok1"}})

	trace := rec.Finalize([]string{"internal/final.go"}, func(p string) bool {
		return p == "internal/tracked.go"
	})
	if len(trace.BlindEditFiles) != 0 {
		t.Fatalf("failed edit must not remain in BlindEditFiles: %v", trace.BlindEditFiles)
	}
	if len(trace.AbandonedEdits) != 2 {
		t.Fatalf("expected 2 abandoned edits (tracked + proto), got %+v", trace.AbandonedEdits)
	}
	byPath := map[string]AbandonedEdit{}
	for _, ae := range trace.AbandonedEdits {
		byPath[ae.Path] = ae
	}
	if ae := byPath["internal/tracked.go"]; ae.Kind != AbandonedRevertedTracked || ae.WriteOps != 2 {
		t.Fatalf("unexpected reverted_tracked entry: %+v", ae)
	}
	if ae := byPath["internal/proto.go"]; ae.Kind != AbandonedDeletedNew || ae.WriteOps != 1 {
		t.Fatalf("unexpected deleted_new entry: %+v", ae)
	}
}

func TestEpisodeRecorderFocusShiftAndAbandonedBranchPivots(t *testing.T) {
	t.Parallel()
	t.Run("focus_shift", func(t *testing.T) {
		t.Parallel()
		rec := NewEpisodeRecorder(EpisodeRecorderOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return false }})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "r1", Action: "read", Paths: []string{"a.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "w1", Action: "write", Paths: []string{"a.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "t1", Action: "exec", Command: "go test ./..."}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{
			CallID:        "t1",
			FailureDigest: &TestFailureDigest{FailureKind: FailureKindAssertion, FailedTests: []string{"TestA"}},
		}})
		// Read new file b.go, edit it, and re-run tests -> pass = focus_shift.
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "r2", Action: "read", Paths: []string{"b.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "w2", Action: "write", Paths: []string{"b.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "t2", Action: "exec", Command: "go test ./..."}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "t2"}})

		trace := rec.Finalize([]string{"a.go", "b.go"}, nil)
		if len(trace.TestArcs) != 1 {
			t.Fatalf("expected 1 test arc, got %+v", trace.TestArcs)
		}
		arc := trace.TestArcs[0]
		if arc.Status != ArcStatusResolved || arc.PivotKind != PivotFocusShift || arc.FailTP == "" || arc.PassTP == "" {
			t.Fatalf("unexpected focus_shift arc: %+v", arc)
		}
		if !slices.Equal(arc.EditsBefore, []string{"a.go"}) || !slices.Equal(arc.NewReadsAfter, []string{"b.go"}) || !slices.Equal(arc.EditsAfter, []string{"b.go"}) {
			t.Fatalf("unexpected arc file lists: %+v", arc)
		}
	})

	t.Run("abandoned_branch_via_git_restore", func(t *testing.T) {
		t.Parallel()
		rec := NewEpisodeRecorder(EpisodeRecorderOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return false }})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "w1", Action: "write", Paths: []string{"exp.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "t1", Action: "exec", Command: "go test ./..."}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{CallID: "t1"}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "rev1", Action: "exec", Command: "git restore exp.go"}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "rev1"}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "t2", Action: "exec", Command: "go test ./..."}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "t2"}})

		trace := rec.Finalize(nil, func(p string) bool { return p == "exp.go" })
		if len(trace.TestArcs) != 1 || trace.TestArcs[0].PivotKind != PivotAbandonedBranch || trace.TestArcs[0].Status != ArcStatusResolved {
			t.Fatalf("expected resolved abandoned_branch arc, got %+v", trace.TestArcs)
		}
		hasRevert := false
		for _, tp := range trace.TurningPoints {
			if tp.Kind == TPExplicitRevert && slices.Contains(tp.Paths, "exp.go") {
				hasRevert = true
			}
		}
		if !hasRevert {
			t.Fatalf("expected explicit_revert turning point, got %+v", trace.TurningPoints)
		}
	})
}

func TestEpisodeRecorderHookDenyCollapseBlindEditAndRotTrigger(t *testing.T) {
	t.Parallel()
	rec := NewEpisodeRecorder(EpisodeRecorderOptions{
		Parser:   ParserClaudeJSONL,
		ExistsFn: func(p string) bool { return p == "existing.go" },
	})
	// Blind edit under full coverage.
	rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: "b1", Action: "write", Paths: []string{"existing.go"}}})
	rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: "b1"}})

	// Three consecutive identical hook denies -> collapsed to 1 turning point with Repeat=3.
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("d%d", i)
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: id, Action: "write", Paths: []string{"forbidden.go"}}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{CallID: id, Denied: true, DenyCode: "write_scope_denied"}})
	}

	// Rot transitions: duplicate decision collapses, escalation records new TP.
	rec.ObserveRot(RotDecision{Level: RotLevelWarn, Code: RotCodeDeniedLoop, Advice: "warn: 3 denied"})
	rec.ObserveRot(RotDecision{Level: RotLevelWarn, Code: RotCodeDeniedLoop, Advice: "warn: 3 denied"})
	rec.ObserveRot(RotDecision{Level: RotLevelCompact, Code: RotCodeDeniedLoop, Advice: "compact: 5 denied"})

	trace := rec.Finalize([]string{"existing.go"}, func(string) bool { return true })
	if !slices.Equal(trace.BlindEditFiles, []string{"existing.go"}) {
		t.Fatalf("expected existing.go in BlindEditFiles, got %v", trace.BlindEditFiles)
	}
	var denyTPs, rotTPs []TurningPoint
	for _, tp := range trace.TurningPoints {
		if tp.Kind == TPHookDeny {
			denyTPs = append(denyTPs, tp)
		}
		if tp.Kind == TPRotTrigger {
			rotTPs = append(rotTPs, tp)
		}
	}
	if len(denyTPs) != 1 || denyTPs[0].Repeat != 3 || denyTPs[0].Code != "write_scope_denied" {
		t.Fatalf("expected single collapsed hook_deny with Repeat=3, got %+v", denyTPs)
	}
	if len(rotTPs) != 2 || rotTPs[0].Subtype != RotLevelWarn || rotTPs[1].Subtype != RotLevelCompact {
		t.Fatalf("expected 2 distinct rot_trigger transitions, got %+v", rotTPs)
	}
}

func TestEpisodeRecorderHardCap8KiBAndConcurrency(t *testing.T) {
	t.Parallel()
	rec := NewEpisodeRecorder(EpisodeRecorderOptions{
		Parser:   ParserClaudeJSONL,
		ExistsFn: func(string) bool { return true },
	})
	var diffFiles []string
	for i := 0; i < 180; i++ {
		p := fmt.Sprintf("internal/very/long/nested/package/module_%03d/file_%03d.go", i, i)
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: fmt.Sprintf("r-%d", i), Action: "read", Paths: []string{p}}})
		rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: fmt.Sprintf("w-%d", i), Action: "write", Paths: []string{p}}})
		rec.Observe(ParsedEvent{Kind: EventToolEnd, Tool: &ToolEvent{CallID: fmt.Sprintf("w-%d", i)}})
		if i%2 == 0 {
			diffFiles = append(diffFiles, p)
		}
		if i%10 == 0 {
			tid := fmt.Sprintf("t-%d", i)
			rec.Observe(ParsedEvent{Kind: EventToolStart, Tool: &ToolEvent{CallID: tid, Action: "exec", Command: "go test ./..."}})
			rec.Observe(ParsedEvent{Kind: EventToolEnd, IsError: true, Tool: &ToolEvent{
				CallID: tid,
				FailureDigest: &TestFailureDigest{
					FailureKind: FailureKindAssertion,
					FailedTests: []string{fmt.Sprintf("TestLongNameFailureNumber_%03d", i)},
					ErrorAnchor: strings.Repeat("error detail ", 15),
				},
			}})
		}
	}

	trace := rec.Finalize(diffFiles, func(string) bool { return true })
	if !trace.Truncated {
		t.Fatalf("expected huge trace to be marked Truncated=true")
	}
	raw, err := trace.MarshalCompactJSON()
	if err != nil {
		t.Fatalf("MarshalCompactJSON: %v", err)
	}
	if len(raw) > MaxEpisodeTraceBytes {
		t.Fatalf("serialized EpisodeTrace=%d bytes exceeds %d", len(raw), MaxEpisodeTraceBytes)
	}
	var decoded EpisodeTrace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("compact JSON invalid: %v", err)
	}

	// Concurrent safety under -race.
	conc := NewEpisodeRecorder(EpisodeRecorderOptions{Parser: ParserClaudeJSONL, ExistsFn: func(string) bool { return false }})
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				conc.Observe(ParsedEvent{
					Kind: EventToolStart,
					Tool: &ToolEvent{CallID: fmt.Sprintf("c-%d-%d", gid, j), Action: "read", Paths: []string{fmt.Sprintf("f%d.go", j)}},
				})
				conc.ObserveRot(RotDecision{Level: RotLevelWarn, Code: RotCodeEditThrashing})
				_ = conc.Finalize(nil, nil)
			}
		}(g)
	}
	wg.Wait()
}

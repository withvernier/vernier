package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestShouldTriggerExitInterviewPure(t *testing.T) {
	cleanLedger := coordinator.RunLedgerSnapshot{
		SchemaVersion:  1,
		ToolCallsTotal: 12,
		TestRuns:       2,
		TestRunsPassed: 2,
	}
	cleanEpisode := coordinator.EpisodeTrace{
		SchemaVersion:  1,
		TotalSteps:     12,
		TestRuns:       2,
		TestRunsPassed: 2,
	}
	if trig, reason := coordination.ShouldTriggerExitInterview(cleanLedger, cleanEpisode, false); trig || reason != "clean_run" {
		t.Fatalf("clean run triggered=%v reason=%q, want false/clean_run", trig, reason)
	}

	cases := []struct {
		name           string
		ledger         coordinator.RunLedgerSnapshot
		episode        coordinator.EpisodeTrace
		reviewReturned bool
		wantReason     string
	}{
		{
			name: "abandoned edits triggers",
			episode: coordinator.EpisodeTrace{
				AbandonedEdits: []coordinator.AbandonedEdit{{Path: "pkg/a.go", Kind: coordinator.AbandonedRevertedTracked, WriteOps: 2}},
			},
			wantReason: "abandoned_edits",
		},
		{
			name: "focus shift arc triggers",
			episode: coordinator.EpisodeTrace{
				TestArcs: []coordinator.TestFailArc{{FailTP: "TP1", Status: coordinator.ArcStatusResolved, PivotKind: coordinator.PivotFocusShift}},
			},
			wantReason: "focus_shift",
		},
		{
			name:       "edit fail loops triggers",
			ledger:     coordinator.RunLedgerSnapshot{EditFailLoops: 2},
			wantReason: "edit_fail_loops",
		},
		{
			name:           "review returned triggers",
			reviewReturned: true,
			wantReason:     "review_returned",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trig, reason := coordination.ShouldTriggerExitInterview(tc.ledger, tc.episode, tc.reviewReturned)
			if !trig || !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("got trig=%v reason=%q, want true containing %q", trig, reason, tc.wantReason)
			}
		})
	}
}

func seedExitInterviewRun(t *testing.T, f *coordTestFixture, tainted bool, cliSessionID string) (string, string, int64) {
	t.Helper()
	taskID := f.createApprovedTask(t, "Exit interview task", []string{"pkg/a.go"})
	var num int32
	if err := f.app.db.QueryRow(t.Context(), `SELECT number FROM ctx_next.item WHERE task_id = $1`, taskID).Scan(&num); err != nil {
		t.Fatalf("read task number: %v", err)
	}
	taskKey := fmt.Sprintf("VRN-%d", num)

	var runID int64
	if tainted {
		if err := f.app.db.QueryRow(t.Context(),
			`INSERT INTO ctx_next.work_run (task_id, plan_rev, part, holder, root, branch, base_sha, tainted, taint_source, tainted_at)
			 VALUES ($1, 1, 'R1', 'worker-taint', '/tmp/wt-taint', 'feat/taint-run', 'abc1234', true, 'untrusted_external', clock_timestamp())
			 RETURNING id`, taskID).Scan(&runID); err != nil {
			t.Fatalf("insert tainted work_run: %v", err)
		}
	} else {
		if err := f.app.db.QueryRow(t.Context(),
			`INSERT INTO ctx_next.work_run (task_id, plan_rev, part, holder, root, branch, base_sha)
			 VALUES ($1, 1, 'R1', 'worker-clean', '/tmp/wt-clean', 'feat/clean-run', 'abc1234')
			 RETURNING id`, taskID).Scan(&runID); err != nil {
			t.Fatalf("insert clean work_run: %v", err)
		}
	}
	if cliSessionID != "" {
		if _, err := f.app.db.Exec(t.Context(),
			`INSERT INTO ctx_next.coordinator_dispatch (task_id, task_key, task_title, part_key, plan_version, repo, profile_id, status, work_run_id, provider_session_id)
			 VALUES ($1, $2, 'Exit interview task', 'R1', 1, $3, 'claude', 'completed', $4, $5)`,
			taskID, taskKey, f.app.coordination().Project, runID, cliSessionID); err != nil {
			t.Fatalf("insert coordinator_dispatch: %v", err)
		}
	}
	return taskID, taskKey, runID
}

func TestExitInterviewCleanVsTriggeredAndWarmExecution(t *testing.T) {
	t.Setenv("VRN_JOURNAL_DIR", t.TempDir())
	f := newChiefFixture(t)
	_, taskKey, runID := seedExitInterviewRun(t, f, false, "sess-warm-42")

	// 1. Clean run -> does NOT trigger exit interview.
	cleanRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/runs/%d/exit-interview", runID), map[string]any{
		"dry_run": true,
	})
	if cleanRec.Code != http.StatusOK {
		t.Fatalf("clean run exit-interview = %d body=%s", cleanRec.Code, cleanRec.Body.String())
	}
	var cleanResp coordination.ExitInterviewResponse
	if err := json.Unmarshal(cleanRec.Body.Bytes(), &cleanResp); err != nil {
		t.Fatalf("decode clean response: %v", err)
	}
	if cleanResp.Triggered || cleanResp.Reason != "clean_run" || cleanResp.Prompt != "" {
		t.Fatalf("expected non-triggered clean run, got %+v", cleanResp)
	}

	// 2. Run with abandoned_edits + focus_shift -> triggers and builds 3-question prompt with TP anchors.
	ep := coordinator.EpisodeTrace{
		SchemaVersion: 1,
		TurningPoints: []coordinator.TurningPoint{
			{ID: "TP1", Step: 4, Kind: coordinator.TPTestFail, Paths: []string{"pkg/a.go"}, Summary: "TestFoo failed"},
			{ID: "TP2", Step: 7, Kind: coordinator.TPPivot, Subtype: coordinator.PivotFocusShift, Paths: []string{"pkg/b.go"}},
		},
		AbandonedEdits: []coordinator.AbandonedEdit{
			{Path: "pkg/tmp_helper.go", Kind: coordinator.AbandonedDeletedNew, WriteOps: 1},
		},
		TestArcs: []coordinator.TestFailArc{
			{FailTP: "TP1", PassTP: "TP3", Status: coordinator.ArcStatusResolved, PivotKind: coordinator.PivotFocusShift},
		},
		FinalDiffFiles: []string{"pkg/a.go"},
	}
	dryRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/runs/%d/exit-interview", runID), map[string]any{
		"dry_run": true,
		"episode": ep,
	})
	if dryRec.Code != http.StatusOK {
		t.Fatalf("triggered dry_run exit-interview = %d body=%s", dryRec.Code, dryRec.Body.String())
	}
	var dryResp coordination.ExitInterviewResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("decode dry response: %v", err)
	}
	if !dryResp.Triggered || !strings.Contains(dryResp.Reason, "abandoned_edits") || !strings.Contains(dryResp.Reason, "focus_shift") {
		t.Fatalf("unexpected trigger result: %+v", dryResp)
	}
	if dryResp.CLISessionID != "sess-warm-42" || !strings.Contains(dryResp.Prompt, "TP1") || !strings.Contains(dryResp.Prompt, "pkg/tmp_helper.go") || !strings.Contains(dryResp.Prompt, "## 3 вопроса") {
		t.Fatalf("prompt missing expected anchors/questions:\n%s", dryResp.Prompt)
	}

	// 3. Warm session execution with stub executor persists chronicle_note with agent_hypothesis.
	var resumedSession string
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		resumedSession = req.ResumeSessionID
		return coordinator.ChiefExecResult{
			SessionID: req.ResumeSessionID,
			Output:    fmt.Sprintf("В %s отказались от pkg/tmp_helper.go (TP1/TP2), так как хелпер дублировал уже существующий парсер.", taskKey),
		}, nil
	}})
	execRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/runs/%d/exit-interview", runID), map[string]any{
		"episode": ep,
	})
	if execRec.Code != http.StatusOK {
		t.Fatalf("warm exit-interview = %d body=%s", execRec.Code, execRec.Body.String())
	}
	var execResp coordination.ExitInterviewResponse
	if err := json.Unmarshal(execRec.Body.Bytes(), &execResp); err != nil {
		t.Fatalf("decode exec response: %v", err)
	}
	if !execResp.Executed || execResp.Entry == nil || resumedSession != "sess-warm-42" {
		t.Fatalf("expected warm execution with persisted entry, got resp=%+v resumed=%q", execResp, resumedSession)
	}
	if execResp.Entry.Kind != coord.JournalKindChronicleNote || execResp.Entry.EpistemicClass != coord.EpistemicAgentHypothesis {
		t.Fatalf("unexpected persisted chronicle entry: %+v", execResp.Entry)
	}
}

func TestChronicleAndExitInterviewTaintFailClosedAndChiefContextIsolation(t *testing.T) {
	t.Setenv("VRN_JOURNAL_DIR", t.TempDir())
	f := newChiefFixture(t)
	_, taskKey, taintedRunID := seedExitInterviewRun(t, f, true, "sess-tainted")

	// 1. Tainted run blocks agent POST /api/agent/coordinator/journal with 403 fail-closed.
	agentRec := doAgentJournalReq(t, f, http.MethodPost, "/api/agent/coordinator/journal", map[string]any{
		"task_key":      taskKey,
		"part_key":      "R1",
		"run_id":        taintedRunID,
		"body_markdown": "Легитимное наблюдение из tainted запуска.",
	})
	if agentRec.Code != http.StatusForbidden || !strings.Contains(agentRec.Body.String(), coordination.ReasonTaintedRunChronicleBlocked) {
		t.Fatalf("tainted agent chronicle = %d body=%s, want 403 with %s", agentRec.Code, agentRec.Body.String(), coordination.ReasonTaintedRunChronicleBlocked)
	}

	// 2. Tainted run blocks operator exit-interview fail-closed with 403.
	exitRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/runs/%d/exit-interview", taintedRunID), map[string]any{
		"force": true,
	})
	if exitRec.Code != http.StatusForbidden || !strings.Contains(exitRec.Body.String(), coordination.ReasonTaintedRunChronicleBlocked) {
		t.Fatalf("tainted exit-interview = %d body=%s, want 403 with %s", exitRec.Code, exitRec.Body.String(), coordination.ReasonTaintedRunChronicleBlocked)
	}

	// 3. Clean task: imperative directive without ADR/INV returns 422, while valid chronicle does NOT crowd out Chief JournalContext.
	cleanTaskKey := seedJournalTaskKey(t, f)
	impRec := doAgentJournalReq(t, f, http.MethodPost, "/api/agent/coordinator/journal", map[string]any{
		"task_key":      cleanTaskKey,
		"body_markdown": "Must never touch migration 025 directly.",
	})
	if impRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("imperative without ADR = %d body=%s, want 422", impRec.Code, impRec.Body.String())
	}

	// End tainted run so clean task chronicle writes are not blocked by unrelated project taint, or specify clean task_key.
	eng := f.app.coordination().ChiefEngine()
	if _, err := eng.Journal().CreateOperatorNote(t.Context(), coordination.CoordinatorJournalNoteRequest{
		Title: "Стратегическая заметка Шефа", BodyMarkdown: fmt.Sprintf("Очередь %s идёт ровно.", cleanTaskKey), Pinned: false,
	}); err != nil {
		t.Fatalf("seed chief/operator note: %v", err)
	}
	for i := 0; i < 6; i++ {
		rec := doAgentJournalReq(t, f, http.MethodPost, "/api/agent/coordinator/journal", map[string]any{
			"task_key":      cleanTaskKey,
			"part_key":      "R1",
			"title":         fmt.Sprintf("Хроника воркера #%d", i),
			"body_markdown": fmt.Sprintf("Наблюдение воркера #%d по задаче %s.", i, cleanTaskKey),
			"paths":         []string{"pkg/a.go"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("seed worker chronicle #%d = %d body=%s", i, rec.Code, rec.Body.String())
		}
	}

	// Chief JournalContext must still contain the operator note and zero unpinned worker chronicle notes.
	chiefCtx := coord.JournalContext(t.Context(), dbgen.New(f.app.db))
	foundOperatorNote := false
	for _, item := range chiefCtx {
		if item.Kind == coord.JournalKindChronicleNote && !item.Pinned {
			t.Fatalf("unpinned worker chronicle_note leaked into Chief JournalContext: %+v", item)
		}
		if item.Title == "Стратегическая заметка Шефа" {
			foundOperatorNote = true
		}
	}
	if !foundOperatorNote {
		t.Fatalf("expected Chief/operator note to remain in JournalContext, got %+v", chiefCtx)
	}

	// GET /api/agent/coordinator/journal?kind=chronicle_note&task=...&paths=... returns chronicle entries with freshness metadata.
	listRec := doAgentJournalReq(t, f, http.MethodGet, "/api/agent/coordinator/journal?kind=chronicle_note&task="+cleanTaskKey+"&paths=pkg/a.go&limit=3", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET chronicle list = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listed coordination.CoordinatorJournalListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode chronicle list: %v", err)
	}
	if len(listed.Entries) != 3 {
		t.Fatalf("expected 3 chronicle entries, got %d", len(listed.Entries))
	}
	if got := listed.Entries[0].FactsJSON["epistemic_class"]; got != coord.EpistemicAgentHypothesis {
		t.Fatalf("expected epistemic_class=%q in facts_json, got %v", coord.EpistemicAgentHypothesis, got)
	}
	if got := listed.Entries[0].FactsJSON["freshness"]; got != coord.FreshnessFresh {
		t.Fatalf("expected freshness=%q in facts_json, got %v", coord.FreshnessFresh, got)
	}
}

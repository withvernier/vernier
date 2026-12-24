package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestChiefIntentDriftBeforePlanDecisionAndLinkedIntake(t *testing.T) {
	f := newChiefFixture(t)
	for range 3 {
		task, _ := createUnplannedTask(t, f, "Historical scope expansion")
		r1 := presentChiefIntentPlan(t, f, task, Criteria{Text: "Initial scope", Paths: []string{"pkg/a.go"}})
		f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
			Action: "return", ID: r1, Body: "Add the companion path", Rev: f.currentRev(t),
		}, nil)
		r2 := presentChiefIntentPlan(t, f, task, Criteria{Text: "Expanded scope", Paths: []string{"pkg/a.go", "pkg/b.go"}})
		f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "approve", ID: r2, Rev: f.currentRev(t)}, nil)
	}
	task, taskKey := createUnplannedTask(t, f, "Candidate scope")
	oldReq := presentChiefIntentPlan(t, f, task,
		Criteria{Text: "Other component", Paths: []string{"docs/readme.md"}},
		Criteria{Text: "Previous part", Paths: []string{"pkg/c.go"}},
	)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "return", ID: oldReq, Body: "Update the candidate scope", Rev: f.currentRev(t),
	}, nil)
	reqID := presentChiefIntentPlan(t, f, task,
		Criteria{Text: "Other component", Paths: []string{"docs/readme.md"}},
		Criteria{Text: "Candidate part", Paths: []string{"pkg/a.go"}},
	)
	_, unplannedKey := createUnplannedTask(t, f, "Task without structured scope")
	linked := enqueueChiefIntentIntake(t, f, "eml:linked", taskKey, "public")
	enqueueChiefIntentIntake(t, f, "eml:private", taskKey, "private")
	enqueueChiefIntentIntake(t, f, "eml:unplanned", unplannedKey, "public")
	enqueueChiefIntentIntake(t, f, "eml:unknown", "VRN-99999", "public")
	enqueueChiefIntentIntake(t, f, "eml:unlinked", "", "public")

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.ResumeSessionID != "" {
			return coordinator.ChiefExecResult{ResumeFailed: true}, errors.New("resume expired")
		}
		return coordinator.ChiefExecResult{
			SessionID: "planner-session", Output: chiefVrnActionsOutput("Reviewed scope", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	wake := func(includeIntake bool) {
		t.Helper()
		var resp coordination.CoordinatorChiefWakeResponse
		f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/chief/wake",
			map[string]any{"instruction": "Review the plan", "include_intake": includeIntake}, &resp)
		if len(resp.Cards) != 0 || (resp.EphemeralTurn != nil) != includeIntake {
			t.Fatalf("unexpected cards or Intake turn: %+v", resp)
		}
	}
	wake(false)
	wake(true)
	reqs := exec.snapshotReqs()
	if len(reqs) != 4 || reqs[1].ResumeSessionID == "" || reqs[2].ResumeSessionID != "" ||
		!reqs[3].Ephemeral || reqs[3].ResumeSessionID != "" {
		t.Fatalf("expected initial, resume, retry and ephemeral requests, got %d", len(reqs))
	}
	var mainEvidence []coordinator.ChiefIntentDriftAdvisory
	for i, req := range reqs[:3] {
		pkt := chiefIntentPromptPacket(t, req.Prompt)
		assertChiefIntentEvidence(t, pkt, taskKey, reqID, 0)
		if len(pkt.IntakeBriefs) != 0 || !slices.ContainsFunc(pkt.PendingDecisions, func(d coordinator.ChiefPendingDecision) bool {
			return d.RequestID == reqID && d.Gate == "A2" && d.Kind == "plan" && !d.Delegable
		}) {
			t.Fatalf("Planner turn %d changed confidentiality or delegation: %+v", i, pkt)
		}
		if i == 0 {
			mainEvidence = pkt.IntentDrift
		} else if !reflect.DeepEqual(pkt.IntentDrift, mainEvidence) {
			t.Fatalf("Planner turn %d received different evidence: %+v", i, pkt.IntentDrift)
		}
	}
	intake := chiefIntentPromptPacket(t, reqs[3].Prompt)
	assertChiefIntentEvidence(t, intake, taskKey, 0, linked)
	if len(intake.IntakeBriefs) != 4 || len(intake.PendingDecisions) != 0 || strings.Contains(reqs[3].Prompt, "eml:private") {
		t.Fatalf("Intake filtering changed: %+v", intake)
	}
	for i := range mainEvidence {
		mainEvidence[i].RequestID, mainEvidence[i].IntakeJobID = 0, linked
	}
	if !reflect.DeepEqual(intake.IntentDrift, mainEvidence) {
		t.Fatalf("Intake received different historical evidence: %+v", intake.IntentDrift)
	}
	q := dbgen.New(f.app.db)
	if decided, err := q.AutonomyHasDecision(t.Context(), reqID); err != nil || decided {
		t.Fatalf("pending decision changed after advisory turns: decided=%v, err=%v", decided, err)
	}
	assertChiefIntentDropsDecidedRequestOnRetry(t, f, q, taskKey, reqID)
}

func assertChiefIntentDropsDecidedRequestOnRetry(t *testing.T, f *coordTestFixture, q *dbgen.Queries, taskKey string, reqID int64) {
	t.Helper()
	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.ResumeSessionID != "" {
			if err := q.AutonomyInsertDecision(ctx, dbgen.AutonomyInsertDecisionParams{RequestID: reqID, ActorID: "local", Verdict: "approve"}); err != nil {
				return coordinator.ChiefExecResult{}, err
			}
			return coordinator.ChiefExecResult{ResumeFailed: true}, errors.New("resume expired after external decision")
		}
		return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("Reviewed current state", true, nil)}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	mustWakeChief(t, f, "Recheck the plan")
	reqs := exec.snapshotReqs()
	if len(reqs) != 2 || reqs[0].ResumeSessionID == "" || reqs[1].ResumeSessionID != "" {
		t.Fatalf("expected resumed attempt and retry, got %d calls", len(reqs))
	}
	assertChiefIntentEvidence(t, chiefIntentPromptPacket(t, reqs[0].Prompt), taskKey, reqID, 0)
	if pkt := chiefIntentPromptPacket(t, reqs[1].Prompt); len(pkt.IntentDrift) != 0 {
		t.Fatalf("retry received evidence for a decided request: %+v", pkt.IntentDrift)
	}
}

func presentChiefIntentPlan(t *testing.T, f *coordTestFixture, task string, rows ...Criteria) int64 {
	t.Helper()
	var plan transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "plan", Task: task, Rows: rows, Rev: f.currentRev(t),
	}, &plan)
	return plan.Request
}

func enqueueChiefIntentIntake(t *testing.T, f *coordTestFixture, ref, taskKey, confidentiality string) int64 {
	t.Helper()
	f.app.coordination().SetCoordinatorIntakeExecutor(stubDeskIntakeExec{fn: func(_ context.Context, _ coordinator.RunnerProfile, _ string) (string, error) {
		raw, err := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: taskKey, Intent: "clarification",
			Claims: []coordinator.IntakeClaim{{Statement: "Clarify the scope", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), err
	}})
	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: ref, Body: "Clarify the scope of the existing work", Confidentiality: confidentiality, Sync: true,
	})
	var job coordination.CoordinatorIntakeJobView
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &job) != nil || job.Status != coordinator.IntakeStatusCompleted {
		t.Fatalf("enqueue %s: %d %s", ref, rec.Code, rec.Body.String())
	}
	return job.ID
}

func chiefIntentPromptPacket(t *testing.T, prompt string) coordinator.CoordinatorTurnPacket {
	t.Helper()
	_, block, found := strings.Cut(prompt, "CoordinatorTurnPacket:\n```json\n")
	raw, _, closed := strings.Cut(block, "\n```")
	var pkt coordinator.CoordinatorTurnPacket
	if !found || !closed || len(raw) > coordinator.MaxChiefTurnPacketBytes || json.Unmarshal([]byte(raw), &pkt) != nil {
		t.Fatalf("invalid packet in prompt: %s", prompt)
	}
	return pkt
}

func assertChiefIntentEvidence(t *testing.T, pkt coordinator.CoordinatorTurnPacket, taskKey string, reqID, jobID int64) {
	t.Helper()
	found := false
	for _, a := range pkt.IntentDrift {
		if a.TaskKey != taskKey || a.RequestID != reqID || a.IntakeJobID != jobID || a.PlanVersion != 2 || a.Part != "R2" {
			t.Fatalf("incorrect advisory target: %+v", a)
		}
		found = found || (a.Code == planning.IntentDriftCompanionPathCode && a.SampleTasks == 3 && a.AffectedTasks == 3 &&
			a.TotalSamples == 6 && slices.Equal(a.Candidates, []string{"pkg/b.go"}))
	}
	if !found {
		t.Fatalf("shared companion path evidence missing: %+v", pkt.IntentDrift)
	}
}

package coordination_test

import (
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
)

func TestChiefA2SubmitBlocksProtectedPerimeterTaintAndArchFailure(t *testing.T) {
	f, _, _, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA2), AuditSamplePct: intPtr(0),
	})

	createApprovedPlan := func(title, relPath string) string {
		t.Helper()
		tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		f.read(t)
		planRes := postActionRes(t, f, Command{
			Action: "plan", Task: tid, Rows: []Criteria{{Text: title, Paths: []string{relPath}, RequiredChecks: []string{"unit"}}},
		})
		postActionRes(t, f, Command{Action: "approve", ID: planRes.Request, Body: "approved"})
		return tid
	}

	t.Run("protected_perimeter_submit_blocked_at_a2", func(t *testing.T) {
		tid := createApprovedPlan("Chief B2 perimeter", "internal/security/chief_b2.go")
		subReq, _ := submitGreenPartCoord(t, f, tid, "feat/chief-b2-perim", "main", "internal/security/chief_b2.go", "package security\n")
		f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
			t, "Try approve perimeter submit", "gate:b2:perim", taskKey, "Approve submit",
			coordinator.GateDecisionPayload{Gate: "A2", Action: coordinator.GateActionApproveSubmit, RequestID: subReq}, nil,
		))
		wake, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve perimeter submit"})
		if err != nil || len(wake.Cards) != 1 || wake.Cards[0].Status != coordinator.CardStatusPending {
			t.Fatalf("protected perimeter submit must stay pending at A2, err=%v cards=%+v", err, wake.Cards)
		}
		if !strings.Contains(wake.Cards[0].DecisionNote, "защищённый периметр") {
			t.Fatalf("expected protected perimeter blocker in note, got %q", wake.Cards[0].DecisionNote)
		}
		assertDecisionActor(t, f, subReq, "")
	})

	t.Run("tainted_ended_work_run_blocked_at_a2", func(t *testing.T) {
		tid := createApprovedPlan("Chief B2 taint", "docs/chief_b2_taint.md")
		subReq, _ := submitGreenPartCoord(t, f, tid, "feat/chief-b2-taint", "main", "docs/chief_b2_taint.md", "# taint\n")
		mustExec(t, ctx, f.app.db, `UPDATE ctx_next.work_run SET tainted = true, taint_source = 'untrusted' WHERE request_id = $1`, subReq)
		f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
			t, "Try approve tainted submit", "gate:b2:taint", taskKey, "Approve tainted submit",
			coordinator.GateDecisionPayload{Gate: "A2", Action: coordinator.GateActionApproveSubmit, RequestID: subReq}, nil,
		))
		wake, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve tainted submit"})
		if err != nil || len(wake.Cards) != 1 || wake.Cards[0].Status != coordinator.CardStatusPending {
			t.Fatalf("tainted completed run submit must stay pending at A2, err=%v cards=%+v", err, wake.Cards)
		}
		if !strings.Contains(wake.Cards[0].DecisionNote, "IFC taint") {
			t.Fatalf("expected IFC taint blocker in note, got %q", wake.Cards[0].DecisionNote)
		}
		assertDecisionActor(t, f, subReq, "")
	})

	t.Run("failed_arch_outcome_on_ended_run_blocked_at_a2", func(t *testing.T) {
		tid := createApprovedPlan("Chief B2 arch", "docs/chief_b2_arch.md")
		subReq, sha := submitGreenPartCoord(t, f, tid, "feat/chief-b2-arch", "main", "docs/chief_b2_arch.md", "# arch\n")
		treeSHA, err := repo.CommitTreeSHA(ctx, sha)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, ctx, f.app.db,
			`INSERT INTO ctx_next.run_check_outcome (run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha, passed, exit_code, duration_ms, evidence_ref, output_excerpt)
			 SELECT id, $2::uuid, 1, 'R1', 'arch-reflexion', 'agent', $3, $4, false, 1, 10, 'sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', 'reflexion fail'
			 FROM ctx_next.work_run WHERE request_id = $1`,
			subReq, tid, sha, treeSHA,
		)
		f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
			t, "Try approve arch-failed submit", "gate:b2:arch", taskKey, "Approve arch submit",
			coordinator.GateDecisionPayload{Gate: "A2", Action: coordinator.GateActionApproveSubmit, RequestID: subReq}, nil,
		))
		wake, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve arch submit"})
		if err != nil || len(wake.Cards) != 1 || wake.Cards[0].Status != coordinator.CardStatusPending {
			t.Fatalf("arch-failed submit must stay pending at A2, err=%v cards=%+v", err, wake.Cards)
		}
		if !strings.Contains(wake.Cards[0].DecisionNote, "reflexion") {
			t.Fatalf("expected reflexion blocker in note, got %q", wake.Cards[0].DecisionNote)
		}
		assertDecisionActor(t, f, subReq, "")
	})
}

func TestChiefA4MergeRejectsMismatchedRequestIDAndSHA(t *testing.T) {
	f, _, _, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})

	makeApproved := func(title, branch, rel string) (int64, string) {
		t.Helper()
		tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		f.read(t)
		planRes := postActionRes(t, f, Command{
			Action: "plan", Task: tid, Rows: []Criteria{{Text: title, Paths: []string{rel}, RequiredChecks: []string{"unit"}}},
		})
		postActionRes(t, f, Command{Action: "approve", ID: planRes.Request, Body: "ok"})
		subReq, sha := submitGreenPartCoord(t, f, tid, branch, "main", rel, "# "+title+"\n")
		postActionRes(t, f, Command{Action: "approve", ID: subReq, Body: "ok"})
		return subReq, sha
	}

	mainBefore := f.git("rev-parse", "main")
	reqA, _ := makeApproved("Chief A4 mismatch A", "feat/chief-a4-a", "docs/chief_a4_a.md")
	_, shaB := makeApproved("Chief A4 mismatch B", "feat/chief-a4-b", "docs/chief_a4_b.md")

	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
		t, "Try A4 merge with mismatched req/sha", "gate:a4:mismatch", taskKey, "Merge A4",
		coordinator.GateDecisionPayload{Gate: "A4", Action: coordinator.GateActionMergeResult, RequestID: reqA, SHA: shaB}, nil,
	))
	wake, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "merge mismatch"})
	if err != nil || len(wake.Cards) != 1 || wake.Cards[0].Status != coordinator.CardStatusPending {
		t.Fatalf("mismatched request_id/sha must stay pending, err=%v cards=%+v", err, wake.Cards)
	}
	if !strings.Contains(wake.Cards[0].DecisionNote, "Несоответствие SHA") {
		t.Fatalf("expected SHA mismatch explanation in note, got %q", wake.Cards[0].DecisionNote)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("mismatched A4 must NOT merge main: got %s want %s", head, mainBefore)
	}
}

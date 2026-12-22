package coordination_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/eval"
	"vernier/internal/openspec"
)

func TestComputeHedwigLiveSummaryEmptyNeverDegraded(t *testing.T) {
	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		coord.HedwigSignals{},
		coordination.AutonomyCalibrationStats{DelegatedCount: 5, OverrideCount: 3, OverrideRate: 0.6},
	)
	if summary.DecisionCount != 0 || summary.RecentReturns != 0 || summary.EvalFailures != 0 || summary.TestGuardFindings != 0 {
		t.Fatalf("expected zero counts for empty history, got %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("empty history must never report degraded, got %+v", summary)
	}
	if summary.AgreementRate != 0 || summary.FalsePositiveRate != 0 {
		t.Fatalf("expected zero rates for empty history, got %+v", summary)
	}
	if summary.Direction != coord.HedwigDirectionHold || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected hold at a2, got direction=%q suggested=%q", summary.Direction, summary.SuggestedLevel)
	}
}

func TestComputeHedwigLiveSummaryHealthyAndPromote(t *testing.T) {
	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA1,
		coord.HedwigSignals{RecentDecisions: 8, CleanStreak: 8},
		coordination.AutonomyCalibrationStats{},
	)
	if summary.DecisionCount != 8 || summary.RecentReturns != 0 || summary.CleanStreak != 8 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.AgreementRate != 1 || summary.FalsePositiveRate != 0 {
		t.Fatalf("unexpected rates: %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("expected healthy non-degraded summary, got %+v", summary)
	}
	if summary.Direction != coord.HedwigDirectionPromote || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected promote to a2 after 8 clean decisions, got %+v", summary)
	}
}

func TestComputeHedwigLiveSummaryDegradedAgentReliabilityAndReturns(t *testing.T) {
	// Active eval/test-guard findings trigger degraded demote.
	incidentSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA3,
		coord.HedwigSignals{
			RecentDecisions:   5,
			EvalFailures:      1,
			TestGuardFindings: 2,
			SpecTestConflicts: 1,
		},
		coordination.AutonomyCalibrationStats{},
	)
	if !incidentSummary.Degraded || incidentSummary.Direction != coord.HedwigDirectionDemote ||
		incidentSummary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected degraded demote to a2 on eval/test-guard incidents, got %+v", incidentSummary)
	}
	if !slices.Contains(incidentSummary.Reasons, "eval_failures") ||
		!slices.Contains(incidentSummary.Reasons, "test_guard_findings") ||
		!slices.Contains(incidentSummary.Reasons, "spec_test_conflicts") ||
		!slices.Contains(incidentSummary.Reasons, coord.HedwigReasonEvalOrGuard) {
		t.Fatalf("unexpected incident reasons: %+v", incidentSummary.Reasons)
	}

	// 2 returns out of 4 decisions (50% >= 35%) + high override rate trigger degraded demote.
	retSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		coord.HedwigSignals{RecentDecisions: 4, RecentReturns: 2},
		coordination.AutonomyCalibrationStats{DelegatedCount: 4, OverrideCount: 2, OverrideRate: 0.5},
	)
	if !retSummary.Degraded {
		t.Fatalf("expected degraded summary on high return/override rates, got %+v", retSummary)
	}
	if retSummary.AgreementRate != 0.5 || retSummary.FalsePositiveRate != 0.5 {
		t.Fatalf("unexpected agreement/false-positive rates: %+v", retSummary)
	}
	if retSummary.Direction != coord.HedwigDirectionDemote || retSummary.SuggestedLevel != coordination.ControlLevelA1 {
		t.Fatalf("expected demote to a1, got %+v", retSummary)
	}
	if !slices.Contains(retSummary.Reasons, coord.HedwigReasonHighReturnRate) ||
		!slices.Contains(retSummary.Reasons, coordination.HedwigReasonCodeHighOverrideRate) {
		t.Fatalf("expected high_return_rate and high_override_rate reasons, got %+v", retSummary.Reasons)
	}
}

func TestAutonomyStatusEndpointIncludesHedwigSummary(t *testing.T) {
	f := newMergeFixture(t)
	st := getAutonomyStatus(t, f)
	if st.Hedwig == nil {
		t.Fatalf("expected non-nil hedwig summary in GET /api/coordinator/autonomy response: %+v", st)
	}
	if st.Hedwig.DecisionCount != 0 || st.Hedwig.Degraded || st.Hedwig.EvalFailures != 0 || st.Hedwig.TestGuardFindings != 0 {
		t.Fatalf("expected neutral non-degraded hedwig summary on fresh fixture, got %+v", st.Hedwig)
	}
}

func seedTestGuardFailureCoord(t *testing.T, f *mergeFixture) {
	t.Helper()
	ctx := t.Context()
	taskID := uuid.NewString()
	bodyRef := fmt.Sprintf("sha256:coord-tg-%s", taskID[:8])
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', 'TestGuard incident', 'operator')`, taskID)
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.item (task_id, repo, branch) VALUES ($1::uuid, 'demo', 'main')`, taskID)
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'C')`, taskID)
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`, taskID, bodyRef)
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`, taskID)
	mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`, taskID)
	mustExec(t, ctx, f.app.db,
		`INSERT INTO ctx_next.test_guard_outcome (task_id, plan_rev, part, code_sha, passed, findings_digest, findings, evidence_ref, observed_at)
		 VALUES ($1::uuid, 1, 'R1', $2, false, $3, '[]'::jsonb, $4, now())`,
		taskID, strings.Repeat("1", 40), strings.Repeat("a", 64), "sha256:"+strings.Repeat("c", 64),
	)
}

func validEvalScenarioReportCoord(sha, tree string) string {
	r := eval.Report{
		Ref: "HEAD", CommitSHA: sha, TreeSHA: tree, Passed: true,
		Checks: []eval.CheckResult{{Command: "go test ./...", ExitCode: 0, Passed: true, Output: "ok\tvernier\t0.01s\n"}},
	}
	r.EvidenceSHA256 = eval.ComputeEvidenceSHA256(r)
	return eval.FormatEvalScenarioReport(r)
}

func submitGreenPartCoord(t *testing.T, f *mergeFixture, taskID, branch, baseRef, relFile, content string) (reqID int64, sha string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	if baseRef == "" {
		baseRef = "main"
	}
	f.git("checkout", "-B", branch, baseRef)
	baseSHA := f.git("rev-parse", "HEAD")
	startRes := postActionRes(t, f, Command{Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: branch, SHA: baseSHA, Holder: "agent"})

	full := filepath.Join(repo.Path, relFile)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("add", relFile)
	f.git("commit", "-m", "feat: "+relFile)
	sha = f.git("rev-parse", "HEAD")
	tree, err := repo.CommitTreeSHA(t.Context(), sha)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}
	mustExec(t, t.Context(), f.app.db,
		`INSERT INTO ctx_next.run_check_outcome (run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha, passed, exit_code, duration_ms, evidence_ref, output_excerpt)
		 VALUES ($1, $2::uuid, 1, 'R1', 'unit', 'agent', $3, $4, true, 0, 10, 'sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'ok')`,
		startRes.Run, taskID, sha, tree,
	)
	subRes := postActionRes(t, f, Command{
		Action: "submit", Task: taskID, Part: "R1", Run: startRes.Run,
		Root: repo.Path, Branch: branch, SHA: sha, Holder: "agent", Body: "Verified green part",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Test: "docs/note_test.go#TestOK", Status: openspec.EvidencePassed,
			SHA: sha, TreeSHA: tree, Report: validEvalScenarioReportCoord(sha, tree),
		}},
	})
	return subRes.Request, sha
}

func TestOrthogonalAutonomySettingsAPI(t *testing.T) {
	f := newMergeFixture(t)
	lease := time.Now().UTC().Add(time.Hour).Truncate(time.Second)

	st := putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutoStage:       strPtr(coord.AutoStageMerge),
		MaxAutoRisk:     strPtr(coord.AutoRiskStandard),
		MergeTargetMode: strPtr(coord.MergeTargetShiftBranch),
		HedwigPolicy:    strPtr(coord.HedwigPolicyWarn),
		LeaseUntil:      &lease,
		AuditSamplePct:  intPtr(0),
	})
	if st.AutoStage != coord.AutoStageMerge || st.MaxAutoRisk != coord.AutoRiskStandard ||
		st.MergeTargetMode != coord.MergeTargetShiftBranch || st.HedwigPolicy != coord.HedwigPolicyWarn ||
		st.ControlLevel != coordination.ControlLevelA4 || st.LeaseUntil == nil || !st.LeaseUntil.Equal(lease) {
		t.Fatalf("unexpected orthogonal settings response: %+v", st)
	}

	// Clearing lease and setting legacy control_level syncs axes cleanly.
	st2 := putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA2),
		ClearLease:   true,
	})
	if st2.ControlLevel != coordination.ControlLevelA2 || st2.AutoStage != coord.AutoStageReview ||
		st2.MaxAutoRisk != coord.AutoRiskStandard || st2.LeaseUntil != nil {
		t.Fatalf("expected legacy a2 sync + cleared lease, got %+v", st2)
	}

	// Validation rejects invalid orthogonal values with HTTP 400.
	for _, bad := range []coordination.CoordinatorAutonomyUpdateRequest{
		{AutoStage: strPtr("auto")},
		{MaxAutoRisk: strPtr("extreme")},
		{MergeTargetMode: strPtr("prod")},
		{HedwigPolicy: strPtr("panic")},
	} {
		if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %+v, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}
}

func TestChiefAndA4WireLiveHedwigPolicies(t *testing.T) {
	f, _, taskID, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]

	// Create a plan touching protected perimeter and a critical request.
	perimTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hedwig Chief perimeter"}, 200)
	f.read(t)
	perimPlan := postActionRes(t, f, Command{
		Action: "plan", Task: perimTask, Rows: []Criteria{{Text: "Security edit", Paths: []string{"internal/security/taint.go"}, RequiredChecks: []string{"unit"}}},
	})
	basePlan := postActionRes(t, f, Command{
		Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Base plan", Paths: []string{"docs/hedwig.md"}, RequiredChecks: []string{"unit"}}},
	})
	postActionRes(t, f, Command{Action: "approve", ID: basePlan.Request, Body: "approved"})
	critRes := postActionRes(t, f, Command{
		Action: "critical", Task: taskID, Plan: 1, Part: "R1", Change: "A3 Hedwig check", Body: "Critical change",
	})

	// Seed an unwaived test-guard failure to activate live objective agent reliability guard.
	seedTestGuardFailureCoord(t, f)

	// 1. Under a3 + hedwig_policy=pause, Chief gate execution MUST block perimeter plan & A3 critical!
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), HedwigPolicy: strPtr(coord.HedwigPolicyPause), AuditSamplePct: intPtr(0),
	})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Try perimeter under incident", "gate:hedwig:perim-pause", taskKey, "Approve perimeter",
		coordinator.GateDecisionPayload{Gate: "A2", Action: coordinator.GateActionApprovePlan, RequestID: perimPlan.Request}, nil))
	wakePerim, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve perimeter"})
	if err != nil || len(wakePerim.Cards) != 1 || wakePerim.Cards[0].Status != coordinator.CardStatusPending ||
		!strings.Contains(wakePerim.Cards[0].DecisionNote, coord.AgentReliabilityGuardReasonCode) {
		t.Fatalf("Chief perimeter plan must be blocked by live Hedwig pause: err=%v cards=%+v", err, wakePerim.Cards)
	}

	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Try critical under incident", "gate:hedwig:crit-pause", taskKey, "Approve critical",
		coordinator.GateDecisionPayload{Gate: "A3", Action: coordinator.GateActionApproveCritical, LetterID: critRes.Letter, TaskKey: taskKey}, nil))
	wakeCrit, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve critical"})
	if err != nil || len(wakeCrit.Cards) != 1 || wakeCrit.Cards[0].Status != coordinator.CardStatusPending ||
		!strings.Contains(wakeCrit.Cards[0].DecisionNote, coord.AgentReliabilityGuardReasonCode) {
		t.Fatalf("Chief A3 critical must be blocked by live Hedwig pause: err=%v cards=%+v", err, wakeCrit.Cards)
	}

	// 2. Under hedwig_policy=warn, Chief A3 critical auto-executes with warning in note.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), HedwigPolicy: strPtr(coord.HedwigPolicyWarn), AuditSamplePct: intPtr(0),
	})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Approve critical under warn", "gate:hedwig:crit-warn", taskKey, "Approve critical",
		coordinator.GateDecisionPayload{Gate: "A3", Action: coordinator.GateActionApproveCritical, LetterID: critRes.Letter, TaskKey: taskKey}, nil))
	wakeWarn, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve critical warn"})
	if err != nil || len(wakeWarn.Cards) != 1 || wakeWarn.Cards[0].Status != coordinator.CardStatusAutoExecuted ||
		!strings.Contains(wakeWarn.Cards[0].DecisionNote, coord.AgentReliabilityGuardReasonCode) {
		t.Fatalf("Chief A3 critical under hedwig_policy=warn must auto-execute with warning: err=%v cards=%+v", err, wakeWarn.Cards)
	}

	// 3. A4 auto-merge (autonomy.go) also enforces live Hedwig pause on critical paths.
	f.read(t)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), HedwigPolicy: strPtr(coord.HedwigPolicyPause),
		AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	q := dbgen.New(f.app.db)
	_, _ = q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
	})
	tA4 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hedwig A4 block"}, 200)
	f.read(t)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), HedwigPolicy: strPtr(coord.HedwigPolicyOff),
		AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	pA4 := postActionRes(t, f, Command{
		Action: "plan", Task: tA4, Rows: []Criteria{{Text: "Security doc", Paths: []string{"internal/security/hedwig_test.go"}, RequiredChecks: []string{"unit"}}},
	})
	assertDecisionActor(t, f, pA4.Request, coordination.AutonomyActorSystem)
	mainBefore := f.git("rev-parse", "main")
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), HedwigPolicy: strPtr(coord.HedwigPolicyPause),
		AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	subReq, sha := submitGreenPartCoord(t, f, tA4, "feat/hedwig-a4", "main", "internal/security/hedwig_test.go", "package security\n")
	postActionRes(t, f, Command{Action: "approve", ID: subReq, Body: "ok"})
	f.app.coordination().AutonomyEngine().SchedulePostCommitA4(
		makeA4SecurityCandidate(tA4, subReq, sha),
	)
	deadline := time.Now().Add(5 * time.Second)
	foundBlocked := false
	for time.Now().Before(deadline) {
		st := getAutonomyStatus(t, f)
		for _, entry := range st.AuditLog {
			if entry.Stage == "A4" && entry.RequestID == subReq && strings.Contains(entry.Reason, coord.AgentReliabilityGuardReasonCode) {
				foundBlocked = true
				break
			}
		}
		if foundBlocked {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !foundBlocked {
		t.Fatalf("expected A4 auto-merge on security path to be blocked by live Hedwig pause")
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("Hedwig-blocked A4 must NOT merge main: got %s want %s", head, mainBefore)
	}
}

func makeA4SecurityCandidate(taskID string, reqID int64, sha string) transaction.AutoCandidate {
	yes := true
	return transaction.AutoCandidate{
		TaskID: taskID, PartKey: "R1", PlanVersion: 1, RequestID: reqID, CommitSHA: sha,
		GateInput: coord.AutonomyGateInput{
			Stage: "A4", ItemKind: "merge", TaskID: taskID, PlanVersion: 1, RequestID: reqID,
			Risk: reviewpolicy.RiskHigh, Paths: []string{"internal/security/hedwig_test.go"},
			EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes,
			ReflexionPassed: &yes, ErosionPassed: &yes, MergeChecksPassed: &yes,
		},
	}
}

func setupA4DriftTask(t *testing.T, f *mergeFixture, title, branch, baseRef, rel, body string) (int64, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.read(t)
	p := postActionRes(t, f, Command{Action: "plan", Task: tid, Rows: []Criteria{{Text: title, Paths: []string{rel}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, p.Request, coordination.AutonomyActorSystem)
	subReq, sha := submitGreenPartCoord(t, f, tid, branch, baseRef, rel, body)
	assertDecisionActor(t, f, subReq, coordination.AutonomyActorSystem)
	return subReq, sha
}

func waitForPendingVetoEntry(t *testing.T, f *mergeFixture, reqID int64) coordination.AutonomyAuditEntry {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).PendingMerges {
			if m.RequestID == reqID && m.Status == "veto_pending" {
				return m
			}
		}
	}
	t.Fatalf("expected veto_pending entry for req %d", reqID)
	return coordination.AutonomyAuditEntry{}
}

func waitForPendingVetoID(t *testing.T, f *mergeFixture, reqID int64) int64 {
	t.Helper()
	return waitForPendingVetoEntry(t, f, reqID).ID
}

func waitForDriftedVeto(t *testing.T, f *mergeFixture, id int64) bool {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).RecentMerges {
			if m.ID == id && m.Status == "vetoed" && strings.Contains(m.Reason, "Состав коммитов изменился") {
				return true
			}
		}
	}
	return false
}

func waitForRescheduledPendingVeto(t *testing.T, f *mergeFixture, origID int64) coordination.AutonomyAuditEntry {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).PendingMerges {
			if m.ID != origID && m.Status == "veto_pending" {
				return m
			}
		}
	}
	st := getAutonomyStatus(t, f)
	t.Fatalf("expected rescheduled veto_pending entry (id != %d), pending=%+v recent=%+v", origID, st.PendingMerges, st.RecentMerges)
	return coordination.AutonomyAuditEntry{}
}

func setChiefEnabledForTest(t *testing.T, f *mergeFixture, enabled bool) {
	t.Helper()
	q := dbgen.New(f.app.db)
	if err := q.CoordinatorEnsureSettings(t.Context()); err != nil {
		t.Fatalf("ensure coordinator settings: %v", err)
	}
	if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: enabled, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
	}); err != nil {
		t.Fatalf("set chief_enabled=%v: %v", enabled, err)
	}
}

func decodeAutonomyGateSnapshot(t *testing.T, raw json.RawMessage) coordination.AutonomyGateSnapshot {
	t.Helper()
	var snap coordination.AutonomyGateSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode gate_snapshot: %v (raw=%s)", err, string(raw))
	}
	return snap
}

func vetoPendingMergeAPI(t *testing.T, f *mergeFixture, id int64, reason string) coordination.AutonomyAuditEntry {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/veto", coordination.CoordinatorAutonomyActionRequest{
		ID: id, Reason: reason,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/autonomy/veto #%d HTTP %d: %s", id, rec.Code, rec.Body.String())
	}
	var out coordination.AutonomyAuditEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode veto response: %v", err)
	}
	return out
}

func setupA4VetoCommitSetDrift(t *testing.T) (*mergeFixture, string, coordination.AutonomyAuditEntry, int64, string, string) {
	t.Helper()
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	mainBefore := f.git("rev-parse", "main")

	// Pre-create and approve task B's plan before opening A's veto window so adding commit B is fast.
	setChiefEnabledForTest(t, f, true)
	tidB := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Veto drift B"}, 200)
	f.read(t)
	planB := postActionRes(t, f, Command{
		Action: "plan", Task: tidB,
		Rows: []Criteria{{Text: "Veto drift B", Paths: []string{"docs/drift-b.md"}, RequiredChecks: []string{"unit"}}},
	})
	postActionRes(t, f, Command{Action: "approve", ID: planB.Request, Body: "ok"})

	// Open A's veto window with a comfortable margin so commit B lands strictly before expiration.
	setChiefEnabledForTest(t, f, false)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(4),
	})
	subReqA, shaA := setupA4DriftTask(t, f, "Veto drift A", "feat/drift", "main", "docs/drift-a.md", "# A\n")
	first := waitForPendingVetoEntry(t, f, subReqA)
	if first.VetoUntil == nil || first.CommitSha != shaA {
		t.Fatalf("unexpected initial veto_pending entry: %+v (want sha=%s)", first, shaA)
	}
	firstSnap := decodeAutonomyGateSnapshot(t, first.GateSnapshot)
	if firstSnap.PlannedHeadSHA != shaA || !slices.Equal(firstSnap.PlannedCommits, []string{shaA}) {
		t.Fatalf("unexpected initial planned scope: head=%q commits=%v want [%s]", firstSnap.PlannedHeadSHA, firstSnap.PlannedCommits, shaA)
	}

	// Keep chief_enabled=true while submitting/approving B so B's submit does not spawn a competing A4 queue;
	// the only source of a new veto_pending entry must be drift rescheduling when first expires.
	setChiefEnabledForTest(t, f, true)
	subReqB, shaB := submitGreenPartCoord(t, f, tidB, "feat/drift", shaA, "docs/drift-b.md", "# B\n")
	postActionRes(t, f, Command{Action: "approve", ID: subReqB, Body: "ok"})
	setChiefEnabledForTest(t, f, false)
	if shaB == "" || shaB == shaA {
		t.Fatalf("expected distinct commit B on feat/drift, got shaB=%q shaA=%q", shaB, shaA)
	}

	// Synchronization barrier: verify first veto window is still active after commit B is ready.
	stBeforeExpiry := getAutonomyStatus(t, f)
	if len(stBeforeExpiry.PendingMerges) != 1 || stBeforeExpiry.PendingMerges[0].ID != first.ID || stBeforeExpiry.PendingMerges[0].Status != "veto_pending" {
		t.Fatalf("expected only original veto #%d still pending after adding B, got pending=%+v recent=%+v", first.ID, stBeforeExpiry.PendingMerges, stBeforeExpiry.RecentMerges)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("main must not advance before first veto expires: got %s want %s", head, mainBefore)
	}

	// Give the rescheduled entry a wide veto window so we can inspect and explicitly cancel it without races.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(15),
	})
	return f, mainBefore, first, subReqB, shaA, shaB
}

func assertRescheduledDriftVeto(
	t *testing.T, f *mergeFixture, mainBefore string,
	first, second coordination.AutonomyAuditEntry,
	subReqB int64, shaA, shaB string,
) {
	t.Helper()
	if second.ID == first.ID || second.Status != "veto_pending" {
		t.Fatalf("expected distinct rescheduled veto_pending entry, got %+v (orig=%d)", second, first.ID)
	}
	if second.RequestID != subReqB || second.CommitSha != shaB || second.SourceBranch != "feat/drift" || second.TargetBranch != "main" {
		t.Fatalf("unexpected rescheduled entry metadata: %+v (want req=%d sha=%s feat/drift->main)", second, subReqB, shaB)
	}
	if second.VetoUntil == nil || !second.VetoUntil.After(*first.VetoUntil) {
		t.Fatalf("expected rescheduled veto_until after original %v, got %v", first.VetoUntil, second.VetoUntil)
	}
	wantCommits := []string{shaA, shaB}
	slices.Sort(wantCommits)
	secondSnap := decodeAutonomyGateSnapshot(t, second.GateSnapshot)
	if secondSnap.PlannedHeadSHA != shaB || secondSnap.PlannedTargetHead != mainBefore || !slices.Equal(secondSnap.PlannedCommits, wantCommits) {
		t.Fatalf("unexpected rescheduled planned scope: head=%q target=%q commits=%v want head=%q target=%q commits=%v",
			secondSnap.PlannedHeadSHA, secondSnap.PlannedTargetHead, secondSnap.PlannedCommits, shaB, mainBefore, wantCommits)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("main must not advance while rescheduled veto #%d is pending: got %s want %s", second.ID, head, mainBefore)
	}
}

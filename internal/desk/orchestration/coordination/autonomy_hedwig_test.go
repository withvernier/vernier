package coordination_test

import (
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

func makeDecisionRow(base time.Time, offsetSec, durSec int, verdict string) dbgen.ActivityListOperatorDecisionsRow {
	decided := base.Add(time.Duration(offsetSec) * time.Second)
	created := decided.Add(-time.Duration(durSec) * time.Second)
	return dbgen.ActivityListOperatorDecisionsRow{
		CreatedAt: created,
		DecidedAt: decided,
		Verdict:   verdict,
	}
}

func TestComputeHedwigLiveSummaryEmptyNeverDegraded(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		nil,
		coordination.AutonomyCalibrationStats{DelegatedCount: 5, OverrideCount: 3, OverrideRate: 0.6},
		now,
	)
	if summary.DecisionCount != 0 || summary.ReturnCount != 0 {
		t.Fatalf("expected zero counts for empty history, got %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("empty history must never report degraded, got %+v", summary)
	}
	if summary.AgreementRate != 0 || summary.FalsePositiveRate != 0 || summary.RubberStampRate != 0 {
		t.Fatalf("expected zero rates for empty history, got %+v", summary)
	}
	if summary.RubberStampRisk != coord.HedwigRubberStampLow {
		t.Fatalf("expected low rubber-stamp risk, got %q", summary.RubberStampRisk)
	}
	if summary.Direction != coord.HedwigDirectionHold || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected hold at a2, got direction=%q suggested=%q", summary.Direction, summary.SuggestedLevel)
	}
}

func TestComputeHedwigLiveSummaryHealthyAndPromote(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := now.Add(-2 * time.Hour)
	rows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 8)
	for i := range 8 {
		rows = append(rows, makeDecisionRow(base, i*180, 45, "approve"))
	}

	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA1,
		rows,
		coordination.AutonomyCalibrationStats{},
		now,
	)
	if summary.DecisionCount != 8 || summary.ReturnCount != 0 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.AgreementRate != 1 || summary.FalsePositiveRate != 0 || summary.RubberStampRate != 0 {
		t.Fatalf("unexpected rates: %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("expected healthy non-degraded summary, got %+v", summary)
	}
	if summary.Direction != coord.HedwigDirectionPromote || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected promote to a2 after 8 clean decisions, got %+v", summary)
	}
}

func TestComputeHedwigLiveSummaryDegradedRubberStampAndReturns(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := now.Add(-30 * time.Minute)

	// 5 rapid approvals (<15s) trigger high rubber-stamp risk + cooldown + degraded.
	fastRows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 5)
	for i := range 5 {
		fastRows = append(fastRows, makeDecisionRow(base, i*30, 5, "approve"))
	}
	fastSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA3,
		fastRows,
		coordination.AutonomyCalibrationStats{},
		now,
	)
	if !fastSummary.Degraded || !fastSummary.CooldownRecommended {
		t.Fatalf("expected degraded + cooldown on fast streak, got %+v", fastSummary)
	}
	if fastSummary.RubberStampRate != 1 || fastSummary.RubberStampRisk != coord.HedwigRubberStampHigh {
		t.Fatalf("unexpected rubber-stamp metrics: %+v", fastSummary)
	}
	if !slices.Contains(fastSummary.Reasons, coordination.HedwigReasonCodeRubberStampHigh) ||
		!slices.Contains(fastSummary.Reasons, coordination.HedwigReasonCodeCooldownRecommended) {
		t.Fatalf("expected rubber_stamp_high and cooldown_recommended reasons, got %+v", fastSummary.Reasons)
	}

	// 2 returns out of 4 deliberate decisions (50% >= 35%) + high override rate trigger degraded demote.
	returnRows := []dbgen.ActivityListOperatorDecisionsRow{
		makeDecisionRow(base, 60, 40, "approve"),
		makeDecisionRow(base, 180, 40, "return"),
		makeDecisionRow(base, 300, 40, "approve"),
		makeDecisionRow(base, 420, 40, "changes_requested"),
	}
	retSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		returnRows,
		coordination.AutonomyCalibrationStats{DelegatedCount: 4, OverrideCount: 2, OverrideRate: 0.5},
		now,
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
	if st.Hedwig.DecisionCount != 0 || st.Hedwig.Degraded {
		t.Fatalf("expected neutral non-degraded hedwig summary on fresh fixture, got %+v", st.Hedwig)
	}
	if st.Hedwig.RubberStampRisk != coord.HedwigRubberStampLow {
		t.Fatalf("expected low rubber_stamp_risk, got %+v", st.Hedwig)
	}
}

func seedFastOperatorApprovalsCoord(t *testing.T, f *mergeFixture, count int) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Add(-2 * time.Minute)
	for i := range count {
		taskID := uuid.NewString()
		bodyRef := fmt.Sprintf("sha256:coord-hedwig-%d-%s", i, taskID[:8])
		mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', $2, 'operator')`, taskID, fmt.Sprintf("Fast review %d", i))
		mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'C')`, taskID)
		mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`, taskID, bodyRef)
		mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`, taskID)
		mustExec(t, ctx, f.app.db, `INSERT INTO ctx_next.part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`, taskID)
		reqAt := now.Add(time.Duration(i*15) * time.Second)
		decAt := reqAt.Add(5 * time.Second)
		var reqID int64
		if err := f.app.db.QueryRow(ctx,
			`INSERT INTO ctx_next.review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
			 VALUES ($1::uuid, 1, 'operator', 'agent', $2, $3) RETURNING id`,
			taskID, bodyRef, reqAt,
		).Scan(&reqID); err != nil {
			t.Fatalf("insert review_request: %v", err)
		}
		mustExec(t, ctx, f.app.db,
			`INSERT INTO ctx_next.decision (request_id, actor_id, verdict, decided_at) VALUES ($1, 'operator', 'approve', $2)`,
			reqID, decAt,
		)
	}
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

	// Seed 5 rapid operator approvals to activate live Hedwig high rubber-stamp risk.
	seedFastOperatorApprovalsCoord(t, f, 5)

	// 1. Under a3 + hedwig_policy=pause, Chief gate execution MUST block perimeter plan & A3 critical!
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), HedwigPolicy: strPtr(coord.HedwigPolicyPause), AuditSamplePct: intPtr(0),
	})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Try perimeter under fatigue", "gate:hedwig:perim-pause", taskKey, "Approve perimeter",
		coordinator.GateDecisionPayload{Gate: "A2", Action: coordinator.GateActionApprovePlan, RequestID: perimPlan.Request}, nil))
	wakePerim, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve perimeter"})
	if err != nil || len(wakePerim.Cards) != 1 || wakePerim.Cards[0].Status != coordinator.CardStatusPending ||
		!strings.Contains(wakePerim.Cards[0].DecisionNote, coord.AntiRubberStampGuardReasonCode) {
		t.Fatalf("Chief perimeter plan must be blocked by live Hedwig pause: err=%v cards=%+v", err, wakePerim.Cards)
	}

	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Try critical under fatigue", "gate:hedwig:crit-pause", taskKey, "Approve critical",
		coordinator.GateDecisionPayload{Gate: "A3", Action: coordinator.GateActionApproveCritical, LetterID: critRes.Letter, TaskKey: taskKey}, nil))
	wakeCrit, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve critical"})
	if err != nil || len(wakeCrit.Cards) != 1 || wakeCrit.Cards[0].Status != coordinator.CardStatusPending ||
		!strings.Contains(wakeCrit.Cards[0].DecisionNote, coord.AntiRubberStampGuardReasonCode) {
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
		!strings.Contains(wakeWarn.Cards[0].DecisionNote, coord.AntiRubberStampGuardReasonCode) {
		t.Fatalf("Chief A3 critical under hedwig_policy=warn must auto-execute with warning: err=%v cards=%+v", err, wakeWarn.Cards)
	}

	// 3. A4 auto-merge (autonomy.go) also enforces live Hedwig pause on critical paths.
	f.read(t)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), HedwigPolicy: strPtr(coord.HedwigPolicyPause),
		AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	// Disable Chief so submit flows straight into system A2/A4 path too; approve plan with off then re-enable pause for A4.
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
	// Submit touches internal/security/ -> live Hedwig pause blocks A4 auto-merge!
	subReq, sha := submitGreenPartCoord(t, f, tA4, "feat/hedwig-a4", "main", "internal/security/hedwig_test.go", "package security\n")
	// Even if operator approves A2 submit manually, SchedulePostCommitA4 triggers A4 check which MUST be blocked by live Hedwig pause!
	postActionRes(t, f, Command{Action: "approve", ID: subReq, Body: "ok"})
	f.app.coordination().AutonomyEngine().SchedulePostCommitA4(
		// Exercise live A4 gate directly through queueA4AutoMerge path.
		makeA4SecurityCandidate(tA4, subReq, sha),
	)
	deadline := time.Now().Add(5 * time.Second)
	foundBlocked := false
	for time.Now().Before(deadline) {
		st := getAutonomyStatus(t, f)
		for _, entry := range st.AuditLog {
			if entry.Stage == "A4" && entry.RequestID == subReq && strings.Contains(entry.Reason, coord.AntiRubberStampGuardReasonCode) {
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

func waitForPendingVetoID(t *testing.T, f *mergeFixture, reqID int64) int64 {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).PendingMerges {
			if m.RequestID == reqID && m.Status == "veto_pending" {
				return m.ID
			}
		}
	}
	t.Fatalf("expected veto_pending entry for req %d", reqID)
	return 0
}

func waitForDriftedVeto(t *testing.T, f *mergeFixture, id int64) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).RecentMerges {
			if m.ID == id && m.Status == "vetoed" && strings.Contains(m.Reason, "Состав коммитов изменился") {
				return true
			}
		}
	}
	return false
}

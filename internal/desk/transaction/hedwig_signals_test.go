package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type stubBranchResolver struct{}

func (stubBranchResolver) ActiveRepo() (gitcheck.Repository, bool)                  { return gitcheck.Repository{}, false }
func (stubBranchResolver) ActiveBranch() string                                     { return "main" }
func (stubBranchResolver) RepoForBranch(string, string) (gitcheck.Repository, bool) { return gitcheck.Repository{}, false }
func (stubBranchResolver) LoadActivePolicy() reviewpolicy.RiskPolicy                { return DefaultRiskPolicy() }

type failingHedwigDBTX struct {
	err error
}

func (f failingHedwigDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.err
}

func (f failingHedwigDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, f.err
}

type failingHedwigRow struct {
	err error
}

func (r failingHedwigRow) Scan(...any) error { return r.err }

func (f failingHedwigDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return failingHedwigRow(f)
}

func (f failingHedwigDBTX) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, f.err
}

func TestHedwigSignalsFromAgentTelemetry(t *testing.T) {
	empty := buildHedwigSignalsFromAgentTelemetry(coord.ControlLevelA2, AgentTelemetrySnapshot{})
	if empty.CurrentLevel != coord.ControlLevelA2 ||
		empty.RecentDecisions != 0 ||
		empty.RecentReturns != 0 ||
		empty.EvalFailures != 0 ||
		empty.TestGuardFindings != 0 ||
		empty.SpecTestConflicts != 0 ||
		empty.CleanStreak != 0 {
		t.Fatalf("empty signals = %+v, want zeroed a2", empty)
	}

	unknown := buildHedwigSignalsFromAgentTelemetry("unknown-level", AgentTelemetrySnapshot{
		SubmittedRuns: 8,
	})
	if unknown.CurrentLevel != coord.ControlLevelA0 || unknown.CleanStreak != 8 || unknown.RecentDecisions != 8 {
		t.Fatalf("unknown level clean streak = %+v, want a0 with streak=8", unknown)
	}

	degraded := buildHedwigSignalsFromAgentTelemetry(coord.ControlLevelA3, AgentTelemetrySnapshot{
		SubmittedRuns:     4,
		ReturnedDecisions: 2,
		EvalFailures:      1,
		TestGuardFindings: 1,
		SpecTestConflicts: 2,
	})
	if degraded.RecentDecisions != 6 || degraded.RecentReturns != 2 || degraded.CleanStreak != 0 ||
		degraded.EvalFailures != 1 || degraded.TestGuardFindings != 1 || degraded.SpecTestConflicts != 2 {
		t.Fatalf("degraded signals = %+v", degraded)
	}
}

func TestHedwigLoadLiveSignalsBestEffortFallback(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)

	nilSig := loadLiveHedwigSignals(t.Context(), nil, coord.ControlLevelA3, now)
	if nilSig.CurrentLevel != coord.ControlLevelA3 || nilSig.EvalFailures != 0 || nilSig.TestGuardFindings != 0 {
		t.Fatalf("nil queries signal = %+v, want neutral a3", nilSig)
	}

	errQ := dbgen.New(failingHedwigDBTX{err: errors.New("simulated db error")})
	errSig := loadLiveHedwigSignals(t.Context(), errQ, coord.ControlLevelA2, now)
	if errSig.CurrentLevel != coord.ControlLevelA2 || errSig.EvalFailures != 0 || errSig.TestGuardFindings != 0 {
		t.Fatalf("error queries signal = %+v, want neutral a2", errSig)
	}
}

func seedTestGuardFailure(t *testing.T, pool *pgxpool.Pool, waived bool) string {
	t.Helper()
	ctx := t.Context()
	taskID := uuid.NewString()
	bodyRef := fmt.Sprintf("sha256:tg-%s", taskID[:8])
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', 'TestGuard failure seed', 'operator')`, []any{taskID}},
		{`INSERT INTO item (task_id, repo, branch) VALUES ($1::uuid, 'demo', 'main')`, []any{taskID}},
		{`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'Seed criterion')`, []any{taskID}},
		{`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`, []any{taskID, bodyRef}},
		{`INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`, []any{taskID}},
		{`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`, []any{taskID}},
	} {
		if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed task for test_guard (%s): %v", stmt.sql, err)
		}
	}
	var waivedLetter *int64
	if waived {
		var letterID int64
		waiverKey := "waiver-" + taskID
		if err := pool.QueryRow(ctx,
			`INSERT INTO message (account, thread_key, external_id) VALUES ('local', $1, $2) RETURNING id`,
			waiverKey, waiverKey,
		).Scan(&letterID); err != nil {
			t.Fatalf("insert waiver message: %v", err)
		}
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO letter (id, sender, title, body, private, status) VALUES ($1, 'operator', 'waiver', 'approved', false, 'linked')`, []any{letterID}},
			{`INSERT INTO message_task (message_id, task_id) VALUES ($1, $2::uuid)`, []any{letterID, taskID}},
			{`INSERT INTO critical_request (letter_id, task_id, plan_rev, part, baseline, change_text, page_sha256) VALUES ($1, $2::uuid, 1, 'R1', 'baseline', 'waiver', $3)`, []any{letterID, taskID, strings.Repeat("b", 64)}},
		} {
			if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
				t.Fatalf("seed waiver critical_request (%s): %v", stmt.sql, err)
			}
		}
		waivedLetter = &letterID
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO test_guard_outcome (task_id, plan_rev, part, code_sha, passed, findings_digest, findings, waived_by_letter, evidence_ref, observed_at)
		 VALUES ($1::uuid, 1, 'R1', $2, false, $3, '[]'::jsonb, $4, $5, now())`,
		taskID, strings.Repeat("1", 40), strings.Repeat("a", 64), waivedLetter, "sha256:"+strings.Repeat("c", 64),
	); err != nil {
		t.Fatalf("insert test_guard_outcome: %v", err)
	}
	return taskID
}

func TestHedwigEvaluateAutonomyGateWithLiveSignalsPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	q := dbgen.New(pool)

	yes := true
	a2Cfg := coord.AutonomySettings{ControlLevel: coord.ControlLevelA2, AutonomyMode: coord.AutonomyModeSemiAuto}
	a3Cfg := coord.AutonomySettings{ControlLevel: coord.ControlLevelA3, AutonomyMode: coord.AutonomyModeSemiAuto}

	highRiskSubmit := coord.AutonomyGateInput{
		Stage: "A3", ItemKind: "submit", TaskID: "vrn-832-a3-submit", PlanVersion: 1,
		Risk: deskkit.RiskHigh, Paths: []string{"internal/security/taint.go"},
		EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes,
		ReflexionPassed: &yes, ErosionPassed: &yes,
	}
	testguardPlan := coord.AutonomyGateInput{
		Stage: "A2", ItemKind: "plan", TaskID: "vrn-832-a2-plan", PlanVersion: 1,
		Risk: coord.RiskMedium, Paths: []string{"internal/gitcheck/testguard/rules.go"},
	}
	safeDocsPlan := coord.AutonomyGateInput{
		Stage: "A2", ItemKind: "plan", TaskID: "vrn-832-a2-docs", PlanVersion: 1,
		Risk: coord.RiskLow, Paths: []string{"docs/guide.md"},
	}

	t.Run("clean_empty_history_allows_normal_a2_and_a3_gates", func(t *testing.T) {
		decA3, chkA3 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a3Cfg, highRiskSubmit, highRiskSubmit.Paths)
		if !decA3.Allowed || chkA3.BlockAutoDelegation {
			t.Fatalf("empty history must allow A3 high-risk submit: dec=%+v chk=%+v", decA3, chkA3)
		}
		decA2, chkA2 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, testguardPlan, testguardPlan.Paths)
		if !decA2.Allowed || chkA2.BlockAutoDelegation {
			t.Fatalf("empty history must allow A2 testguard plan: dec=%+v chk=%+v", decA2, chkA2)
		}
	})

	t.Run("waived_test_guard_does_not_block_auto_delegation", func(t *testing.T) {
		seedTestGuardFailure(t, pool, true)
		sig := loadLiveHedwigSignals(t.Context(), q, coord.ControlLevelA3, time.Now().UTC())
		if sig.TestGuardFindings != 0 {
			t.Fatalf("waived test-guard finding must not trigger active guard: %+v", sig)
		}
	})

	t.Run("unwaived_test_guard_failure_blocks_a2_and_a3_critical_and_persists_blockers", func(t *testing.T) {
		seededTaskID := seedTestGuardFailure(t, pool, false)

		sig := loadLiveHedwigSignals(t.Context(), q, coord.ControlLevelA3, time.Now().UTC())
		if sig.TestGuardFindings != 1 {
			t.Fatalf("expected live TestGuardFindings=1, got %+v", sig)
		}

		decA3, chkA3 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a3Cfg, highRiskSubmit, highRiskSubmit.Paths)
		if decA3.Allowed || !chkA3.BlockAutoDelegation {
			t.Fatalf("active test-guard failure must block A3 security submit: dec=%+v chk=%+v", decA3, chkA3)
		}
		if !strings.Contains(decA3.Reason, coord.AgentReliabilityGuardReasonCode) || len(decA3.Blockers) == 0 {
			t.Fatalf("expected agent_reliability_guard blocker in A3 decision: %+v", decA3)
		}

		decA2, chkA2 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, testguardPlan, testguardPlan.Paths)
		if decA2.Allowed || !chkA2.BlockAutoDelegation {
			t.Fatalf("active test-guard failure must block A2 testguard plan: dec=%+v chk=%+v", decA2, chkA2)
		}
		if !strings.Contains(decA2.Reason, coord.AgentReliabilityGuardReasonCode) || len(decA2.GateSnapshot.Blockers) == 0 {
			t.Fatalf("expected agent_reliability_guard blocker in A2 snapshot: %+v", decA2)
		}

		decSafe, chkSafe := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, safeDocsPlan, safeDocsPlan.Paths)
		if !decSafe.Allowed || chkSafe.BlockAutoDelegation {
			t.Fatalf("low-risk non-critical docs plan must stay allowed: dec=%+v chk=%+v", decSafe, chkSafe)
		}

		RecordAutonomyDecisionLog(
			t.Context(), q, seededTaskID, "VRN-832", "R1", 1, 0,
			"A3", "", "", "main", a3Cfg.AutonomyMode, reviewpolicy.RiskHigh, decA3,
		)
		var action, reason string
		var snapRaw []byte
		if err := pool.QueryRow(t.Context(),
			`SELECT action, reason, gate_snapshot FROM autonomy_audit_log WHERE task_key = 'VRN-832' ORDER BY id DESC LIMIT 1`,
		).Scan(&action, &reason, &snapRaw); err != nil {
			t.Fatalf("query autonomy_audit_log: %v", err)
		}
		if action != "escalated" || !strings.Contains(reason, coord.AgentReliabilityGuardReasonCode) {
			t.Fatalf("audit log = (action=%q, reason=%q), want escalated + %s", action, reason, coord.AgentReliabilityGuardReasonCode)
		}
		var snap coord.AutonomyGateSnapshot
		if err := json.Unmarshal(snapRaw, &snap); err != nil || len(snap.Blockers) == 0 || !strings.Contains(snap.Blockers[0], coord.AgentReliabilityGuardReasonCode) {
			t.Fatalf("audit log snapshot blockers = %+v (err=%v)", snap.Blockers, err)
		}
	})
}

func seedLocalApprovedTaskForCritical(t *testing.T, pool *pgxpool.Pool, label string) string {
	t.Helper()
	ctx := t.Context()
	taskID := uuid.NewString()
	bodyRef := fmt.Sprintf("sha256:crit-local-%s-%s", label, taskID[:8])
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', $2, 'local')`, []any{taskID, "Critical Hedwig " + label}},
		{`INSERT INTO item (task_id, repo, branch) VALUES ($1::uuid, 'demo', 'main')`, []any{taskID}},
		{`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'Security criterion')`, []any{taskID}},
		{`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`, []any{taskID, bodyRef}},
		{`INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`, []any{taskID}},
		{`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`, []any{taskID}},
	} {
		if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed critical task (%s): %v", stmt.sql, err)
		}
	}
	var planReqID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		 VALUES ($1::uuid, 1, 'local', 'agent', $2) RETURNING id`,
		taskID, bodyRef,
	).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan review_request: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO decision (request_id, actor_id, verdict, decided_at) VALUES ($1, 'local', 'approve', now() - interval '10 minutes')`,
		planReqID,
	); err != nil {
		t.Fatalf("insert plan approval: %v", err)
	}
	return taskID
}

func TestMaybeAutoApproveCriticalWiresLiveHedwigAndOrthogonalPolicyPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	q := dbgen.New(pool)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify orthogonal columns round-trip via LoadAutonomySettingsWithChief.
	lease := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	if _, err := q.AutonomyUpdateSettings(ctx, dbgen.AutonomyUpdateSettingsParams{
		ControlLevel: coord.ControlLevelA4, AutonomyMode: coord.AutonomyModeGreenAutopilot,
		AuditSamplePct: 0, MergeVetoSeconds: 15,
		AutoStage: coord.AutoStageMerge, MaxAutoRisk: coord.AutoRiskStandard,
		MergeTargetMode: coord.MergeTargetShiftBranch, HedwigPolicy: coord.HedwigPolicyWarn,
		LeaseUntil: &lease,
	}); err != nil {
		t.Fatalf("AutonomyUpdateSettings: %v", err)
	}
	loaded, _, ok := LoadAutonomySettingsWithChief(ctx, q)
	if !ok || loaded.AutoStage != coord.AutoStageMerge || loaded.MaxAutoRisk != coord.AutoRiskStandard ||
		loaded.MergeTargetMode != coord.MergeTargetShiftBranch || loaded.HedwigPolicy != coord.HedwigPolicyWarn ||
		loaded.LeaseUntil == nil || !loaded.LeaseUntil.Equal(lease) {
		t.Fatalf("loaded orthogonal settings = %+v", loaded)
	}

	// Seed an unwaived test-guard failure to trigger live objective agent reliability guard.
	seedTestGuardFailure(t, pool, false)

	runCritical := func(t *testing.T, label, autoStage, maxRisk, hedwigPolicy string) (letterID int64, verdict string) {
		t.Helper()
		taskID := seedLocalApprovedTaskForCritical(t, pool, label)
		ctrl := coord.AxesToControlLevel(autoStage, maxRisk)
		if _, err := q.AutonomyUpdateSettings(ctx, dbgen.AutonomyUpdateSettingsParams{
			ControlLevel: ctrl, AutonomyMode: coord.ControlLevelToLegacyMode(ctrl),
			AuditSamplePct: 0, MergeVetoSeconds: 0,
			AutoStage: autoStage, MaxAutoRisk: maxRisk,
			MergeTargetMode: coord.MergeTargetMain, HedwigPolicy: hedwigPolicy,
		}); err != nil {
			t.Fatalf("update settings: %v", err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		w := Work{
			Context:  ctx,
			Tx:       tx,
			Services: &Services{BranchResolver: stubBranchResolver{}},
		}
		out := &Result{}
		cmd := Command{Action: "critical", Task: taskID, Plan: 1, Part: "R1", Change: "Update security boundary", Body: "Critical impact"}
		if _, err := w.requestCritical(cmd, out); err != nil {
			t.Fatalf("requestCritical: %v", err)
		}
		w.maybeAutoApproveCritical(taskID, cmd, out)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		_ = pool.QueryRow(ctx, `SELECT verdict FROM critical_decision WHERE letter_id = $1`, out.Letter).Scan(&verdict)
		return out.Letter, verdict
	}

	// 1. review+all with hedwig_policy=pause MUST block critical auto-approve under active test-guard incident.
	if _, verdict := runCritical(t, "pause", coord.AutoStageReview, coord.AutoRiskAll, coord.HedwigPolicyPause); verdict != "" {
		t.Fatalf("hedwig_policy=pause must block maybeAutoApproveCritical under test-guard failure, got verdict=%q", verdict)
	}
	var lastReason string
	if err := pool.QueryRow(ctx, `SELECT reason FROM autonomy_audit_log WHERE stage = 'A3' ORDER BY id DESC LIMIT 1`).Scan(&lastReason); err != nil || !strings.Contains(lastReason, coord.AgentReliabilityGuardReasonCode) {
		t.Fatalf("expected agent_reliability_guard in A3 audit log, got reason=%q err=%v", lastReason, err)
	}

	// 2. merge+standard MUST NOT auto-approve A3 critical even with hedwig_policy=off.
	if _, verdict := runCritical(t, "merge-std", coord.AutoStageMerge, coord.AutoRiskStandard, coord.HedwigPolicyOff); verdict != "" {
		t.Fatalf("merge+standard must not auto-approve A3 critical, got verdict=%q", verdict)
	}

	// 3. review+all with hedwig_policy=warn allows critical auto-approve and records Hedwig warning in audit log.
	if _, verdict := runCritical(t, "warn", coord.AutoStageReview, coord.AutoRiskAll, coord.HedwigPolicyWarn); verdict != "approve" {
		t.Fatalf("hedwig_policy=warn must allow maybeAutoApproveCritical with warning, got verdict=%q", verdict)
	}
	if err := pool.QueryRow(ctx, `SELECT reason FROM autonomy_audit_log WHERE stage = 'A3' ORDER BY id DESC LIMIT 1`).Scan(&lastReason); err != nil || !strings.Contains(lastReason, coord.AgentReliabilityGuardReasonCode) {
		t.Fatalf("expected Hedwig warning in A3 audit log under warn policy, got reason=%q err=%v", lastReason, err)
	}
}

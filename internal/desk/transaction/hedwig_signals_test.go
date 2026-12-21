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

func (stubBranchResolver) ActiveRepo() (gitcheck.Repository, bool)            { return gitcheck.Repository{}, false }
func (stubBranchResolver) ActiveBranch() string                               { return "main" }
func (stubBranchResolver) RepoForBranch(string, string) (gitcheck.Repository, bool) { return gitcheck.Repository{}, false }
func (stubBranchResolver) LoadActivePolicy() reviewpolicy.RiskPolicy          { return DefaultRiskPolicy() }

type failingHedwigDBTX struct {
	err error
}

func (f failingHedwigDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.err
}

func (f failingHedwigDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, f.err
}

func (f failingHedwigDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return nil
}

func (f failingHedwigDBTX) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, f.err
}

func TestHedwigSignalsFromDecisionsEmptyAndInvalid(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)

	empty := buildHedwigSignalsFromDecisions(coord.ControlLevelA2, nil, now)
	if empty.CurrentLevel != coord.ControlLevelA2 ||
		empty.RecentDecisions != 0 ||
		empty.RecentReturns != 0 ||
		empty.CleanStreak != 0 ||
		empty.MedianReviewSec != 0 ||
		empty.RubberStampRisk != coord.HedwigRubberStampLow ||
		empty.CooldownRecommended {
		t.Fatalf("empty signals = %+v, want neutral low-risk", empty)
	}

	invalidRows := []dbgen.ActivityListOperatorDecisionsRow{
		{CreatedAt: now.Add(-10 * time.Second), Verdict: "approve"},
		{CreatedAt: now.Add(-10 * time.Second), DecidedAt: now, Verdict: "   "},
	}
	got := buildHedwigSignalsFromDecisions("unknown-level", invalidRows, now)
	if got.CurrentLevel != coord.ControlLevelA0 ||
		got.RecentDecisions != 0 ||
		got.RubberStampRisk != coord.HedwigRubberStampLow ||
		got.CooldownRecommended {
		t.Fatalf("invalid rows signals = %+v, want neutral a0/low", got)
	}
}

func TestHedwigSignalsFromDecisionsFastApproveSeries(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)

	t.Run("three_fast_approvals_trigger_elevated", func(t *testing.T) {
		rows := []dbgen.ActivityListOperatorDecisionsRow{
			{CreatedAt: base, DecidedAt: base.Add(8 * time.Second), Verdict: "approve"},
			{CreatedAt: base.Add(20 * time.Second), DecidedAt: base.Add(29 * time.Second), Verdict: "approved"},
			{CreatedAt: base.Add(40 * time.Second), DecidedAt: base.Add(50 * time.Second), Verdict: "accepted"},
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA2, rows, base.Add(2*time.Minute))
		if got.RecentDecisions != 3 || got.RecentReturns != 0 || got.CleanStreak != 3 {
			t.Fatalf("counts = %+v, want 3/0/streak=3", got)
		}
		if got.MedianReviewSec != 9 {
			t.Fatalf("median_review_sec = %v, want 9", got.MedianReviewSec)
		}
		if got.RubberStampRisk != coord.HedwigRubberStampElevated || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("five_fast_approvals_trigger_high_and_cooldown", func(t *testing.T) {
		rows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 5)
		for i := range 5 {
			created := base.Add(time.Duration(i*15) * time.Second)
			rows = append(rows, dbgen.ActivityListOperatorDecisionsRow{
				CreatedAt: created,
				DecidedAt: created.Add(6 * time.Second),
				Verdict:   "approve",
			})
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA3, rows, base.Add(2*time.Minute))
		if got.RecentDecisions != 5 || got.RecentReturns != 0 || got.CleanStreak != 5 {
			t.Fatalf("counts = %+v, want 5/0/streak=5", got)
		}
		if got.MedianReviewSec != 6 {
			t.Fatalf("median_review_sec = %v, want 6", got.MedianReviewSec)
		}
		if got.RubberStampRisk != coord.HedwigRubberStampHigh || !got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (high, true)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("high_volume_zero_returns_below_median_threshold_triggers_high", func(t *testing.T) {
		rows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 8)
		for i := range 8 {
			created := base.Add(time.Duration(i*60) * time.Second)
			rows = append(rows, dbgen.ActivityListOperatorDecisionsRow{
				CreatedAt: created,
				DecidedAt: created.Add(18 * time.Second),
				Verdict:   "merge",
			})
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA4, rows, base.Add(10*time.Minute))
		if got.RubberStampRisk != coord.HedwigRubberStampHigh || !got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (high, true)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})
}

func TestHedwigSignalsFromDecisionsMixedHistoryAndCooldown(t *testing.T) {
	base := time.Date(2026, 4, 20, 10, 0, 0, 0, time.UTC)
	mk := func(offsetSec, durSec int, verdict string) dbgen.ActivityListOperatorDecisionsRow {
		created := base.Add(time.Duration(offsetSec) * time.Second)
		return dbgen.ActivityListOperatorDecisionsRow{
			CreatedAt: created,
			DecidedAt: created.Add(time.Duration(durSec) * time.Second),
			Verdict:   verdict,
		}
	}

	t.Run("calm_mixed_approvals_and_returns_stay_low", func(t *testing.T) {
		rows := []dbgen.ActivityListOperatorDecisionsRow{
			mk(0, 60, "approve"),
			mk(100, 90, "return"),
			mk(300, 45, "accepted"),
			mk(500, 75, "rejected"),
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA2, rows, base.Add(15*time.Minute))
		if got.RecentDecisions != 4 || got.RecentReturns != 2 || got.CleanStreak != 0 {
			t.Fatalf("counts = %+v, want 4/2/streak=0", got)
		}
		if got.MedianReviewSec != 67.5 {
			t.Fatalf("median_review_sec = %v, want 67.5", got.MedianReviewSec)
		}
		if got.RubberStampRisk != coord.HedwigRubberStampLow || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (low, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("return_resets_fast_streak_below_high", func(t *testing.T) {
		rows := []dbgen.ActivityListOperatorDecisionsRow{
			mk(0, 7, "approve"),
			mk(20, 8, "approve"),
			mk(40, 9, "approve"),
			mk(70, 45, "return"),
			mk(150, 10, "approve"),
			mk(180, 11, "approve"),
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA3, rows, base.Add(5*time.Minute))
		if got.RecentDecisions != 6 || got.RecentReturns != 1 || got.CleanStreak != 2 {
			t.Fatalf("counts = %+v, want 6/1/streak=2", got)
		}
		if got.RubberStampRisk != coord.HedwigRubberStampElevated || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("continuous_session_without_break_triggers_cooldown", func(t *testing.T) {
		rows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 12)
		cursor := base
		for i := range 12 {
			verdict := "approve"
			if i%4 == 0 {
				verdict = "return"
			}
			rows = append(rows, dbgen.ActivityListOperatorDecisionsRow{
				CreatedAt: cursor,
				DecidedAt: cursor.Add(45 * time.Second),
				Verdict:   verdict,
			})
			cursor = cursor.Add(3 * time.Minute)
		}
		got := buildHedwigSignalsFromDecisions(coord.ControlLevelA3, rows, cursor)
		if got.RubberStampRisk != coord.HedwigRubberStampLow || !got.CooldownRecommended {
			t.Fatalf("continuous session = (%q, %v), want (low, true)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})
}

func TestHedwigLoadLiveSignalsBestEffortFallback(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)

	nilSig := loadLiveHedwigSignals(t.Context(), nil, coord.ControlLevelA3, now)
	if nilSig.CurrentLevel != coord.ControlLevelA3 || nilSig.RubberStampRisk != coord.HedwigRubberStampLow || nilSig.CooldownRecommended {
		t.Fatalf("nil queries signal = %+v, want neutral a3/low", nilSig)
	}

	errQ := dbgen.New(failingHedwigDBTX{err: errors.New("simulated db error")})
	errSig := loadLiveHedwigSignals(t.Context(), errQ, coord.ControlLevelA2, now)
	if errSig.CurrentLevel != coord.ControlLevelA2 || errSig.RubberStampRisk != coord.HedwigRubberStampLow || errSig.CooldownRecommended {
		t.Fatalf("error queries signal = %+v, want neutral a2/low", errSig)
	}
}

func seedOperatorDecisionHistory(t *testing.T, pool *pgxpool.Pool, count int, actorID string, latency time.Duration) string {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Add(-2 * time.Minute)
	var lastTaskID string
	for i := range count {
		taskID := uuid.NewString()
		lastTaskID = taskID
		bodyRef := fmt.Sprintf("sha256:seed-%s-%d", actorID, i+1)
		if _, err := pool.Exec(ctx,
			`INSERT INTO task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', $2, 'operator')`,
			taskID, fmt.Sprintf("Hedwig seed %d", i+1),
		); err != nil {
			t.Fatalf("insert task %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'Seed criterion')`,
			taskID,
		); err != nil {
			t.Fatalf("insert criterion %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`,
			taskID, bodyRef,
		); err != nil {
			t.Fatalf("insert plan %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`,
			taskID,
		); err != nil {
			t.Fatalf("insert plan_part %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`,
			taskID,
		); err != nil {
			t.Fatalf("insert part_criterion %d: %v", i, err)
		}
		reqAt := now.Add(time.Duration(i*15) * time.Second)
		decAt := reqAt.Add(latency)
		var reqID int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
			 VALUES ($1::uuid, 1, $2, 'agent', $3, $4) RETURNING id`,
			taskID, actorID, bodyRef, reqAt,
		).Scan(&reqID); err != nil {
			t.Fatalf("insert review_request %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO decision (request_id, actor_id, verdict, decided_at)
			 VALUES ($1, $2, 'approve', $3)`,
			reqID, actorID, decAt,
		); err != nil {
			t.Fatalf("insert decision %d: %v", i, err)
		}
	}
	return lastTaskID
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

	t.Run("calm_empty_history_allows_normal_a2_and_a3_gates", func(t *testing.T) {
		decA3, chkA3 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a3Cfg, highRiskSubmit, highRiskSubmit.Paths)
		if !decA3.Allowed || chkA3.BlockAutoDelegation || chkA3.RequireDeliberateConfirm {
			t.Fatalf("empty history must allow A3 high-risk submit: dec=%+v chk=%+v", decA3, chkA3)
		}
		decA2, chkA2 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, testguardPlan, testguardPlan.Paths)
		if !decA2.Allowed || chkA2.BlockAutoDelegation || chkA2.RequireDeliberateConfirm {
			t.Fatalf("empty history must allow A2 testguard plan: dec=%+v chk=%+v", decA2, chkA2)
		}
	})

	t.Run("system_auto_approvals_do_not_trigger_operator_fatigue", func(t *testing.T) {
		seedOperatorDecisionHistory(t, pool, 5, AutonomyActorSystem, 4*time.Second)
		sig := loadLiveHedwigSignals(t.Context(), q, coord.ControlLevelA3, time.Now().UTC())
		if sig.RecentDecisions != 0 || sig.RubberStampRisk != coord.HedwigRubberStampLow || sig.CooldownRecommended {
			t.Fatalf("system auto-approvals must be excluded from operator fatigue: %+v", sig)
		}
	})

	t.Run("fast_operator_approvals_block_a2_and_a3_critical_and_persist_blockers", func(t *testing.T) {
		seededTaskID := seedOperatorDecisionHistory(t, pool, 5, "operator", 6*time.Second)

		sig := loadLiveHedwigSignals(t.Context(), q, coord.ControlLevelA3, time.Now().UTC())
		if sig.RecentDecisions != 5 || sig.RubberStampRisk != coord.HedwigRubberStampHigh || !sig.CooldownRecommended {
			t.Fatalf("expected live high rubber-stamp + cooldown signals, got %+v", sig)
		}

		decA3, chkA3 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a3Cfg, highRiskSubmit, highRiskSubmit.Paths)
		if decA3.Allowed || !chkA3.BlockAutoDelegation || !chkA3.RequireDeliberateConfirm {
			t.Fatalf("fatigued operator must block A3 security submit: dec=%+v chk=%+v", decA3, chkA3)
		}
		if !strings.Contains(decA3.Reason, coord.AntiRubberStampGuardReasonCode) || len(decA3.Blockers) == 0 {
			t.Fatalf("expected anti_rubber_stamp_guard blocker in A3 decision: %+v", decA3)
		}

		decA2, chkA2 := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, testguardPlan, testguardPlan.Paths)
		if decA2.Allowed || !chkA2.BlockAutoDelegation || !chkA2.RequireDeliberateConfirm {
			t.Fatalf("fatigued operator must block A2 testguard plan: dec=%+v chk=%+v", decA2, chkA2)
		}
		if !strings.Contains(decA2.Reason, coord.AntiRubberStampGuardReasonCode) || len(decA2.GateSnapshot.Blockers) == 0 {
			t.Fatalf("expected anti_rubber_stamp_guard blocker in A2 snapshot: %+v", decA2)
		}

		decSafe, chkSafe := evaluateAutonomyGateWithLiveHedwig(t.Context(), q, a2Cfg, safeDocsPlan, safeDocsPlan.Paths)
		if !decSafe.Allowed || chkSafe.BlockAutoDelegation || chkSafe.RequireDeliberateConfirm {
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
		if action != "escalated" || !strings.Contains(reason, coord.AntiRubberStampGuardReasonCode) {
			t.Fatalf("audit log = (action=%q, reason=%q), want escalated + %s", action, reason, coord.AntiRubberStampGuardReasonCode)
		}
		var snap coord.AutonomyGateSnapshot
		if err := json.Unmarshal(snapRaw, &snap); err != nil || len(snap.Blockers) == 0 || !strings.Contains(snap.Blockers[0], coord.AntiRubberStampGuardReasonCode) {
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

	// Seed 5 rapid operator approvals to trigger live Hedwig high rubber-stamp risk.
	seedOperatorDecisionHistory(t, pool, 5, "operator", 5*time.Second)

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

	// 1. review+all with hedwig_policy=pause MUST block critical auto-approve under live rubber-stamp fatigue.
	if _, verdict := runCritical(t, "pause", coord.AutoStageReview, coord.AutoRiskAll, coord.HedwigPolicyPause); verdict != "" {
		t.Fatalf("hedwig_policy=pause must block maybeAutoApproveCritical under fatigue, got verdict=%q", verdict)
	}
	var lastReason string
	if err := pool.QueryRow(ctx, `SELECT reason FROM autonomy_audit_log WHERE stage = 'A3' ORDER BY id DESC LIMIT 1`).Scan(&lastReason); err != nil || !strings.Contains(lastReason, coord.AntiRubberStampGuardReasonCode) {
		t.Fatalf("expected anti_rubber_stamp_guard in A3 audit log, got reason=%q err=%v", lastReason, err)
	}

	// 2. merge+standard MUST NOT auto-approve A3 critical even with hedwig_policy=off.
	if _, verdict := runCritical(t, "merge-std", coord.AutoStageMerge, coord.AutoRiskStandard, coord.HedwigPolicyOff); verdict != "" {
		t.Fatalf("merge+standard must not auto-approve A3 critical, got verdict=%q", verdict)
	}

	// 3. review+all with hedwig_policy=warn allows critical auto-approve and records Hedwig warning in audit log.
	if _, verdict := runCritical(t, "warn", coord.AutoStageReview, coord.AutoRiskAll, coord.HedwigPolicyWarn); verdict != "approve" {
		t.Fatalf("hedwig_policy=warn must allow maybeAutoApproveCritical with warning, got verdict=%q", verdict)
	}
	if err := pool.QueryRow(ctx, `SELECT reason FROM autonomy_audit_log WHERE stage = 'A3' ORDER BY id DESC LIMIT 1`).Scan(&lastReason); err != nil || !strings.Contains(lastReason, coord.AntiRubberStampGuardReasonCode) {
		t.Fatalf("expected Hedwig warning in A3 audit log under warn policy, got reason=%q err=%v", lastReason, err)
	}
}

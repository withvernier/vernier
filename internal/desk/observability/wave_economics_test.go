package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
)

func waveSecond(second int) time.Time {
	return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Add(time.Duration(second) * time.Second)
}

func requireWaveNumber(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %g", name, got, want)
	}
}

func TestWaveEconomicsADRExamples(t *testing.T) {
	wave := waveScope{"demo", "wave-1"}
	for _, tc := range []struct {
		name, outcome         string
		accepted, gain, waste float64
	}{
		{"both accepted", "accepted", 120, 120.0 / 90, 0},
		{"discarded", "discarded", 60, 60.0 / 90, 0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := waveAttempt{waveScope: wave, ID: "first", Start: waveSecond(0), End: waveSecond(60), Outcome: "accepted"}
			second := waveAttempt{waveScope: wave, ID: "second", Start: waveSecond(30), End: waveSecond(90), Outcome: tc.outcome}
			report := computeWaveEconomics(waveFacts{Attempts: []waveAttempt{second, first, second}}, waveInterval{waveSecond(0), waveSecond(90)})
			if report.AgentComputeTime != 120 || report.ActiveWallTime != 90 || report.AcceptedAgentTime != tc.accepted {
				t.Fatalf("execution totals = %+v", report.WaveEconomicsMetrics)
			}
			requireWaveNumber(t, "gain", report.UsefulParallelismGain, tc.gain)
			requireWaveNumber(t, "waste", report.WasteRatio, tc.waste)
			if len(report.ByWave) != 1 || report.ByWave[0].Coverage.Attempts != 2 || report.ByWave[0].AgentComputeTime != 120 {
				t.Fatalf("by wave = %+v", report.ByWave)
			}
		})
	}
}

func TestWaveEconomicsClipsIntervalsAndKeepsUnknownOutcomes(t *testing.T) {
	window := waveInterval{waveSecond(10), waveSecond(60)}
	facts := waveFacts{Attempts: []waveAttempt{
		{ID: "corrective", Created: waveSecond(-5), Start: waveSecond(0), End: waveSecond(20), Outcome: "accepted", Rework: true},
		{ID: "pending", Start: waveSecond(20), End: waveSecond(30), Outcome: "pending"},
		{ID: "unknown", Start: waveSecond(50), End: waveSecond(70), Outcome: "unknown"},
		{ID: "missing", Start: waveSecond(40)},
		{ID: "reversed", Start: waveSecond(40), End: waveSecond(35)},
		{ID: "touches-cutoff", Start: waveSecond(60), End: waveSecond(70)},
	}}
	m := computeWaveEconomics(facts, window)
	if m.AgentComputeTime != 30 || m.ActiveWallTime != 30 || m.PendingAgentTime != 10 ||
		m.UnknownOutcomeAgentTime != 10 || m.ReworkTime != 10 || m.AcceptedAgentTime != 10 ||
		m.Coverage.AttemptsWithRunnerBounds != 4 || m.Coverage.AttemptsWithOutcome != 1 {
		t.Fatalf("unexpected report: %+v", m)
	}
}

func TestWaveEconomicsUndefinedAndPrivateJSON(t *testing.T) {
	window := waveInterval{waveSecond(0), waveSecond(60)}
	report := computeWaveEconomics(waveFacts{Attempts: []waveAttempt{
		{ID: "missing", Start: waveSecond(3)},
		{ID: "empty", Start: waveSecond(10), End: waveSecond(10), Outcome: "accepted"},
	}}, window)
	if report.UsefulParallelismGain != nil || report.WasteRatio != nil || report.Cutoff != window.end {
		t.Fatalf("zero denominator or cutoff: %+v", report)
	}
	raw, err := json.Marshal(OptimizationMetricsResponse{WaveEconomics: report})
	if err != nil {
		t.Fatal(err)
	}
	for _, disallowed := range []string{"operator_id", "actor_id", "reviewer", "decision_speed"} {
		if bytes.Contains(raw, []byte(disallowed)) {
			t.Errorf("private field %q appeared in %s", disallowed, raw)
		}
	}
	for _, required := range []string{`"wave_economics"`, `"useful_parallelism_gain":null`, `"waste_ratio":null`} {
		if !bytes.Contains(raw, []byte(required)) {
			t.Errorf("missing %s in %s", required, raw)
		}
	}
	if computeWaveEconomics(waveFacts{}, window) != nil {
		t.Fatal("empty facts should omit the report")
	}
}

func TestWaveEconomicsGatesChecksAndWaiting(t *testing.T) {
	window := waveInterval{waveSecond(0), waveSecond(90)}
	gate := waveGate{Task: "task", Part: "P", Revision: "rev-1", Kind: "A2", Policy: "policy-a", Risk: "low",
		Action: "audit_sample", Outcome: "approve", Opened: waveSecond(10), Resolved: waveSecond(40)}
	reopened := gate
	reopened.Revision, reopened.Action, reopened.Outcome = "rev-2", "escalated", "unresolved"
	reopened.Opened, reopened.Resolved = waveSecond(60), time.Time{}
	automatic := gate
	automatic.Part, automatic.Action = "Q", "auto_accept"
	otherPolicy := automatic
	otherPolicy.Part, otherPolicy.Policy = "R", "policy-b"
	check := waveCheck{ID: 1, Tree: "tree", Passed: true, Observed: waveSecond(50), DurationMS: 30000,
		interval: waveInterval{waveSecond(20), waveSecond(50)}}
	m := computeWaveEconomics(waveFacts{
		Attempts: []waveAttempt{{ID: "retry", QueuedOnCreate: true, Created: waveSecond(30), Start: waveSecond(50), End: waveSecond(60)}},
		Checks: []waveCheck{check, check,
			{ID: 2, Tree: "tree", Observed: waveSecond(60), DurationMS: 20000, interval: waveInterval{waveSecond(40), waveSecond(60)}},
			{ID: 3, Observed: waveSecond(70), DurationMS: 10000}},
		Gates: []waveGate{gate, gate, automatic, otherPolicy, reopened},
	}, window)
	if m.HumanTouchpoints["A2"]["approve"] != 1 || m.HumanTouchpoints["A2"]["unresolved"] != 1 {
		t.Fatalf("touchpoints = %+v", m.HumanTouchpoints)
	}
	if len(m.AutonomyLeverage) != 2 {
		t.Fatalf("cohorts = %+v", m.AutonomyLeverage)
	}
	cohort := m.AutonomyLeverage[0]
	if cohort.EligibleResolved != 2 || cohort.Automated != 1 || cohort.MandatoryHuman != 1 || cohort.Unresolved != 1 {
		t.Fatalf("cohort = %+v", cohort)
	}
	requireWaveNumber(t, "cohort share", cohort.Share, 0.5)
	requireWaveNumber(t, "other policy share", m.AutonomyLeverage[1].Share, 1)
	requireWaveNumber(t, "verification consumption", m.VerificationTime.RecordedSeconds, 50)
	requireWaveNumber(t, "verification union", m.VerificationTime.ElapsedSeconds, 40)
	requireWaveNumber(t, "wait union", m.PipelineWaitingTime.UnionSeconds, 70)
	if m.PipelineWaitingTime.ByReason["dispatch"] != 20 || m.PipelineWaitingTime.ByReason["decision_gate"] != 60 ||
		m.VerificationTime.Passed != 1 || m.VerificationTime.Failed != 1 || m.Coverage.ChecksWithoutArtifact != 1 {
		t.Fatalf("waiting and verification = %+v", m)
	}
}

func TestWaveEconomicsOptimizationProjection(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	requestID := seedWaveReview(t, pool)
	const waveID = "7f15d25c-8e2c-4c94-8d0b-a7671e121cb9"
	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, ended_at, outcome, request_id, wave_id)
		VALUES ($1, 1, 'R1', 'root', 'branch', 'base', $2, $3, 'submitted', $4, $5) RETURNING id`,
		waveTestTask, waveSecond(0), waveSecond(10), requestID, waveID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	var dispatchID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO coordinator_dispatch (repo, created_at, started_at, ended_at, task_id, task_key, part_key, status)
		VALUES ($1, $2, $2, $3, $4, 'VRN-wave', 'R1', 'completed') RETURNING id`, waveTestRepo, waveSecond(0), waveSecond(12), waveTestTask).Scan(&dispatchID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_telemetry (dispatch_id, run_id, created_at) VALUES ($1, $2, $3)`, dispatchID, runID, waveSecond(12))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO autonomy_audit_log (task_id, request_id, stage, action, risk_tier, gate_snapshot, created_at, updated_at)
		VALUES ($1, $2, 'A2', 'audit_sample', 'low', '{"control_level":"a2"}', $3, $3)`, waveTestTask, requestID, waveSecond(10))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO decision (request_id, actor_id, verdict, decided_at) VALUES ($1, 'local', 'approve', $2)`, requestID, waveSecond(15))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_check_outcome (run_id, task_id, plan_rev, part, check_key, code_sha, tree_sha, passed, duration_ms, evidence_ref, observed_at)
		VALUES ($1, $2, 1, 'R1', 'check', repeat('a', 40), repeat('b', 40), true, 250, 'evidence', $3)`, runID, waveTestTask, waveSecond(13))

	reports := NewReports(pool, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"tasks":[]}`), nil
	}, L4Codes{})
	for _, tc := range []struct {
		cutoff            int
		accepted, pending bool
		waste             float64
	}{
		{14, false, true, 0},
		{20, true, false, 0},
		{40, false, false, 1},
	} {
		if tc.cutoff == 40 {
			desktest.MustExec(t, ctx, pool, `
				INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at)
				VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:revised', $2)`, waveTestTask, waveSecond(30))
		}
		resp, err := reports.Optimization(ctx, "1h", waveSecond(0), waveSecond(tc.cutoff), "")
		if err != nil {
			t.Fatal(err)
		}
		w := resp.WaveEconomics
		if w == nil || w.AgentComputeTime != 12 || len(w.ByWave) != 1 || w.ByWave[0].WaveID != waveID ||
			(w.AcceptedAgentTime == 12) != tc.accepted || (w.PendingAgentTime == 12) != tc.pending {
			t.Fatalf("cutoff %d: report = %+v", tc.cutoff, w)
		}
		requireWaveNumber(t, "waste", w.WasteRatio, tc.waste)
		requireWaveNumber(t, "verifier consumption", w.VerificationTime.RecordedSeconds, 0.25)
		if w.VerificationTime.ElapsedSeconds != nil || w.Coverage.ChecksWithoutBounds != 1 {
			t.Fatalf("missing check boundaries: %+v", w)
		}
	}
}

const (
	waveTestTask = "042c226f-036c-45fe-9d4b-b73662028d2a"
	waveTestRepo = "wave-project"
)

func seedWaveReview(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	ctx := t.Context()
	for _, query := range []string{
		`INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Wave fixture', 'local')`,
		`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')`,
		`INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1')`,
		`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'Wave fixture')`,
		`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)`,
	} {
		desktest.MustExec(t, ctx, pool, query, waveTestTask)
	}
	var planReqID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'local', 'agent', 'plan', $2) RETURNING id`,
		waveTestTask, waveSecond(-1)).Scan(&planReqID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO decision (request_id, actor_id, verdict, decided_at)
		VALUES ($1, 'local', 'approve', $2)`, planReqID, waveSecond(-1))
	var id int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:result', $2) RETURNING id`,
		waveTestTask, waveSecond(10)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

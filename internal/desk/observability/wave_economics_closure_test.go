package observability

import (
	"testing"

	"vernier/internal/desk/desktest"
)

func TestWaveEconomicsClosure(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	windows := []struct {
		name       string
		since, end int
	}{
		{"0-14", 0, 14},
		{"0-20", 0, 20},
		{"0-70", 0, 70},
		{"30-70", 30, 70},
	}
	for _, state := range []struct {
		name                string
		closedAt, decidedAt int
		waitSeconds         [4]float64
	}{
		{"open", 0, 0, [4]float64{2, 8, 58, 40}},
		{"cancelled", 18, 0, [4]float64{2, 6, 6, 0}},
		{"superseded", 24, 0, [4]float64{2, 8, 12, 0}},
		{"approved", 0, 17, [4]float64{2, 5, 5, 0}},
	} {
		t.Run(state.name, func(t *testing.T) {
			_, pool := suite.Database(t, desktest.Project)
			ctx := t.Context()
			requestID := seedWaveReview(t, pool)
			const waveID = "7f15d25c-8e2c-4c94-8d0b-a7671e121cb9"
			desktest.MustExec(t, ctx, pool, `
				INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, ended_at, outcome, request_id, wave_id)
				VALUES ($1, 1, 'R1', 'root', 'branch', 'base', $2, $3, 'submitted', $4, $5)
			`, waveTestTask, waveSecond(0), waveSecond(10), requestID, waveID)
			desktest.MustExec(t, ctx, pool, `
				INSERT INTO autonomy_audit_log (task_id, request_id, stage, action, risk_tier, gate_snapshot, created_at, updated_at)
				VALUES ($1, $2, 'A2', 'audit_sample', 'low', '{"control_level":"a2"}', $3, $3)
			`, waveTestTask, requestID, waveSecond(12))
			if state.closedAt != 0 {
				desktest.MustExec(t, ctx, pool, `
					UPDATE task SET closed_status = $2, closed_at = $3 WHERE id = $1
				`, waveTestTask, state.name, waveSecond(state.closedAt))
			}
			if state.decidedAt != 0 {
				desktest.MustExec(t, ctx, pool, `
					INSERT INTO decision (request_id, actor_id, verdict, decided_at) VALUES ($1, 'local', 'approve', $2)
				`, requestID, waveSecond(state.decidedAt))
			}
			for index, window := range windows {
				t.Run(window.name, func(t *testing.T) {
					report, err := loadWaveEconomics(t.Context(), pool, waveSecond(window.since), waveSecond(window.end))
					if err != nil {
						t.Fatal(err)
					}
					if report == nil && state.decidedAt != 0 && state.decidedAt < window.since {
						return
					}
					if report == nil || len(report.ByWave) != 1 || report.ByWave[0].WaveID != waveID {
						t.Fatalf("expected one wave, got %+v", report)
					}
					for _, metrics := range []WaveEconomicsMetrics{report.WaveEconomicsMetrics, report.ByWave[0].WaveEconomicsMetrics} {
						requireWaveClosureWait(t, metrics.PipelineWaitingTime, state.waitSeconds[index])
						if window.since == 0 {
							if metrics.AgentComputeTime != 10 {
								t.Errorf("agent compute time = %g, want 10", metrics.AgentComputeTime)
							}
							requireWaveNumber(t, "waste ratio", metrics.WasteRatio, 0)
						}
					}
				})
			}
		})
	}
}

func TestWaveEconomicsClosureOverlappingWaits(t *testing.T) {
	facts := waveFacts{Gates: []waveGate{
		{Task: "cancelled", Kind: "A2", Action: "escalated", Opened: waveSecond(10), ClosedAt: waveSecond(18)},
		{Task: "superseded", Kind: "A2", Action: "audit_sample", Opened: waveSecond(14),
			Superseded: waveSecond(23), Resolved: waveSecond(26), ClosedAt: waveSecond(28)},
		{Task: "cancelled", Kind: "A2", Action: "escalated", Opened: waveSecond(10),
			Actionable: waveSecond(25), ClosedAt: waveSecond(18)},
	}}
	report := computeWaveEconomics(facts, waveInterval{waveSecond(0), waveSecond(70)})
	requireWaveClosureWait(t, report.PipelineWaitingTime, 13)
}

func requireWaveClosureWait(t *testing.T, waiting WavePipelineWaitingTime, want float64) {
	t.Helper()
	got, present := waiting.ByReason["decision_gate"]
	if got != want || present != (want > 0) {
		t.Errorf("decision_gate wait = %g (present: %t), want %g", got, present, want)
	}
	if want == 0 {
		if waiting.UnionSeconds != nil {
			t.Errorf("wait union = %g, want absent", *waiting.UnionSeconds)
		}
		return
	}
	requireWaveNumber(t, "wait union", waiting.UnionSeconds, want)
}

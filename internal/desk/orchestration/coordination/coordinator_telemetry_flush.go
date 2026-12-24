package coordination

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
)

const dispatchTelemetryFlushInterval = time.Second

type dispatchTelemetryFlush struct {
	mu       sync.Mutex
	timer    *time.Timer
	inFlight chan struct{}
	dirty    bool
	stopped  bool
	saved    coordinator.UsageSnapshot
}

func newDispatchUsageAccumulator(profile coordinator.RunnerProfile, model string) *coordinator.UsageAccumulator {
	for i, arg := range profile.Args {
		if name, ok := strings.CutPrefix(arg, "--model="); ok {
			model = firstNonEmptyString(name, model)
		} else if (arg == "--model" || arg == "-m") && i+1 < len(profile.Args) {
			model = firstNonEmptyString(profile.Args[i+1], model)
		}
	}
	acc := coordinator.NewUsageAccumulator(profile.Parser)
	acc.Observe(coordinator.ParsedEvent{Model: model})
	return acc
}

func (r *supervisorTelemetryRegistry) pop(dispatchID int64) *dispatchTelemetry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	dt := r.entries[dispatchID]
	delete(r.entries, dispatchID)
	r.mu.Unlock()
	if dt != nil {
		dt.flush.stop()
	}
	return dt
}

func (s *DeskCoordinatorSupervisor) observeDispatchUsage(ad *ActiveDispatch, ev coordinator.ParsedEvent) {
	dt := ad.telemetry
	dt.acc.Observe(ev)
	if s == nil || s.app == nil || s.app.DB == nil || ad.id <= 0 || (ev.Usage == nil && ev.Model == "") {
		return
	}
	flush := &dt.flush
	flush.mu.Lock()
	defer flush.mu.Unlock()
	if flush.stopped {
		return
	}
	flush.dirty = true
	if flush.timer == nil && flush.inFlight == nil {
		flush.timer = time.AfterFunc(dispatchTelemetryFlushInterval, func() { s.flushDispatchUsage(ad) })
	}
}

func (s *DeskCoordinatorSupervisor) flushDispatchUsage(ad *ActiveDispatch) {
	dt := ad.telemetry
	flush := &dt.flush
	flush.mu.Lock()
	flush.timer = nil
	if flush.stopped {
		flush.mu.Unlock()
		return
	}
	done := make(chan struct{})
	flush.inFlight = done
	flush.dirty = false
	last := flush.saved
	flush.mu.Unlock()

	snap := dt.acc.Snapshot()
	var err error
	if snap.EventsCount > 0 && snap != last {
		err = s.persistDispatchUsage(ad, snap)
	}

	flush.mu.Lock()
	defer flush.mu.Unlock()
	if err == nil {
		flush.saved = snap
	}
	flush.inFlight = nil
	close(done)
	if !flush.stopped && (flush.dirty || err != nil) {
		flush.timer = time.AfterFunc(dispatchTelemetryFlushInterval, func() { s.flushDispatchUsage(ad) })
	}
}

func (flush *dispatchTelemetryFlush) stop() {
	flush.mu.Lock()
	flush.stopped = true
	if flush.timer != nil {
		flush.timer.Stop()
		flush.timer = nil
	}
	done := flush.inFlight
	flush.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *DeskCoordinatorSupervisor) persistDispatchUsage(ad *ActiveDispatch, snap coordinator.UsageSnapshot) error {
	dt := ad.telemetry
	ctx, cancel := boundedTelemetryContext(nil)
	defer cancel()
	_, err := s.upsertDispatchUsage(ctx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID:               max(ad.workRunID, 0),
		TaskID:              firstNonEmptyString(ad.taskKey, ad.taskID),
		Part:                strings.TrimSpace(ad.partKey),
		Model:               firstNonEmptyString(snap.Model, dt.defaultModel, dt.profileID),
		TokensIn:            snap.InputTokens,
		TokensOut:           snap.OutputTokens,
		CachedTokens:        snap.CachedTokens,
		CacheCreationTokens: snap.CacheCreationTokens,
		ThinkingTokens:      snap.ThinkingTokens,
		DurationMs:          max(time.Since(dt.startedAt).Milliseconds(), 0),
		CostUsd:             snap.CostUSD,
		DispatchID:          ad.id,
		RunnerProfile:       dt.profileID,
		SkillSha:            dt.skillSHA,
		Status:              coordinator.DispatchRunning,
		ActorKind:           "worker",
		TelemetryStatus:     "partial",
		Ledger:              json.RawMessage(`{}`),
	})
	return err
}

func (s *DeskCoordinatorSupervisor) writeFinalDispatchUsage(ctx context.Context, row metricsdb.MetricsInsertRunTelemetryParams) {
	if row.DispatchID > 0 && (row.TelemetryStatus == "partial" || row.TelemetryStatus == "complete") {
		written, err := s.upsertDispatchUsage(ctx, row)
		if written || err != nil {
			return
		}
	}
	_, _ = metricsdb.New(s.app.DB).MetricsInsertRunTelemetry(ctx, row)
}

func (s *DeskCoordinatorSupervisor) writeInterruptedDispatchUsage(ctx context.Context, row metricsdb.MetricsInsertRunTelemetryParams) {
	tag, err := s.app.DB.Exec(ctx, `
		UPDATE run_telemetry
		SET status = $2, duration_ms = GREATEST(duration_ms, $3),
			run_id = COALESCE(NULLIF($4, 0), run_id)
		WHERE dispatch_id = $1 AND status IN ('running', 'stopped') AND telemetry_status = 'partial'
	`, row.DispatchID, row.Status, row.DurationMs, row.RunID)
	if err == nil && tag.RowsAffected() == 0 {
		_, _ = metricsdb.New(s.app.DB).MetricsInsertRunTelemetry(ctx, row)
	}
}

// A live snapshot can be corrected by a cumulative result or a provider bill.
// Only replace usage in an open checkpoint. The regular metrics upsert retains
// the high-water marks of older rows during recovery and repeat finalization.
func (s *DeskCoordinatorSupervisor) upsertDispatchUsage(ctx context.Context, row metricsdb.MetricsInsertRunTelemetryParams) (bool, error) {
	tag, err := s.app.DB.Exec(ctx, `
		INSERT INTO run_telemetry (
			run_id, task_id, part, model, tokens_in, tokens_out, cached_tokens,
			cache_creation_tokens, thinking_tokens, duration_ms, cost_usd, dispatch_id,
			runner_profile, skill_sha, status, actor_kind, telemetry_status, ledger
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		ON CONFLICT (dispatch_id) WHERE dispatch_id > 0 DO UPDATE SET
			run_id = COALESCE(NULLIF(EXCLUDED.run_id, 0), run_telemetry.run_id),
			task_id = COALESCE(NULLIF(EXCLUDED.task_id, ''), run_telemetry.task_id),
			part = COALESCE(NULLIF(EXCLUDED.part, ''), run_telemetry.part),
			model = COALESCE(NULLIF(EXCLUDED.model, ''), run_telemetry.model),
			tokens_in = EXCLUDED.tokens_in,
			tokens_out = EXCLUDED.tokens_out,
			cached_tokens = EXCLUDED.cached_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			thinking_tokens = EXCLUDED.thinking_tokens,
			duration_ms = GREATEST(run_telemetry.duration_ms, EXCLUDED.duration_ms),
			cost_usd = EXCLUDED.cost_usd,
			runner_profile = COALESCE(NULLIF(EXCLUDED.runner_profile, ''), run_telemetry.runner_profile),
			skill_sha = COALESCE(NULLIF(EXCLUDED.skill_sha, ''), run_telemetry.skill_sha),
			status = EXCLUDED.status,
			telemetry_status = EXCLUDED.telemetry_status,
			ledger = CASE WHEN EXCLUDED.ledger <> '{}'::jsonb THEN EXCLUDED.ledger ELSE run_telemetry.ledger END
		WHERE run_telemetry.status = 'running' AND run_telemetry.telemetry_status = 'partial'
	`, row.RunID, row.TaskID, row.Part, row.Model, row.TokensIn, row.TokensOut, row.CachedTokens,
		row.CacheCreationTokens, row.ThinkingTokens, row.DurationMs, row.CostUsd, row.DispatchID,
		row.RunnerProfile, row.SkillSha, row.Status, row.ActorKind, row.TelemetryStatus, row.Ledger)
	return tag.RowsAffected() > 0, err
}

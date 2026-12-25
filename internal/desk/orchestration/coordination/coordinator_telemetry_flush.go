package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/pgops"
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
	ctx, cancel := boundedTelemetryContext(context.Background())
	defer cancel()
	_, err := metricsdb.New(s.app.DB).MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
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
		ReplaceCheckpoint:   true,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // The checkpoint has already closed.
	}
	return err
}

func (s *DeskCoordinatorSupervisor) writeFinalDispatchUsage(ctx context.Context, row metricsdb.MetricsInsertRunTelemetryParams) {
	if row.DispatchID > 0 && (row.TelemetryStatus == "partial" || row.TelemetryStatus == "complete") {
		err := pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
			mq := metricsdb.New(tx)
			// A provider bill may be lower than the streamed estimate.
			row.ReplaceCheckpoint = true
			_, err := mq.MetricsInsertRunTelemetry(ctx, row)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			row.ReplaceCheckpoint = false
			_, err = mq.MetricsInsertRunTelemetry(ctx, row)
			return err
		})
		pgops.LogNonFatalErrf(err, "telemetry.write_final_dispatch_usage(dispatch=%d)", row.DispatchID)
		return
	}
	_, err := metricsdb.New(s.app.DB).MetricsInsertRunTelemetry(ctx, row)
	pgops.LogNonFatalErrf(err, "telemetry.insert_final_dispatch_usage(dispatch=%d)", row.DispatchID)
}

func (s *DeskCoordinatorSupervisor) writeInterruptedDispatchUsage(ctx context.Context, row metricsdb.MetricsInsertRunTelemetryParams) {
	err := pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
		mq := metricsdb.New(tx)
		updated, err := mq.MetricsMarkTelemetryInterrupted(ctx, metricsdb.MetricsMarkTelemetryInterruptedParams{
			DispatchID: row.DispatchID,
			Status:     row.Status,
			DurationMs: row.DurationMs,
			RunID:      row.RunID,
		})
		if err != nil || updated > 0 {
			return err
		}
		_, err = mq.MetricsInsertRunTelemetry(ctx, row)
		return err
	})
	pgops.LogNonFatalErrf(err, "telemetry.write_interrupted_dispatch_usage(dispatch=%d)", row.DispatchID)
}

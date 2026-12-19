package coordination

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/skills"
)

type dispatchTelemetry struct {
	dispatchID   int64
	workRunID    int64
	taskKey      string
	partKey      string
	profileID    string
	defaultModel string
	skillSHA     string
	startedAt    time.Time
	acc          *coordinator.UsageAccumulator
}

type supervisorTelemetryRegistry struct {
	mu      sync.Mutex
	entries map[int64]*dispatchTelemetry
}

func newSupervisorTelemetryRegistry() *supervisorTelemetryRegistry {
	return &supervisorTelemetryRegistry{entries: make(map[int64]*dispatchTelemetry)}
}

func CurrentSkillSHA() string {
	sha, err := skills.SkillSHA256()
	if err != nil {
		return ""
	}
	return sha
}

func (s *DeskCoordinatorSupervisor) telemetryReg() *supervisorTelemetryRegistry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.telemetry == nil {
		s.telemetry = newSupervisorTelemetryRegistry()
	}
	return s.telemetry
}

func (s *DeskCoordinatorSupervisor) attachDispatchTelemetry(d CoordinatorDispatch, profile coordinator.RunnerProfile, workRunID int64) *dispatchTelemetry {
	reg := s.telemetryReg()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if existing, ok := reg.entries[d.ID]; ok {
		existing.acc.CommitSegment()
		if workRunID > 0 {
			existing.workRunID = workRunID
		}
		return existing
	}
	profileID := firstNonEmptyString(d.ProfileID, profile.Label, profile.Binary)
	dt := &dispatchTelemetry{
		dispatchID:   d.ID,
		workRunID:    workRunID,
		taskKey:      strings.TrimSpace(d.TaskKey),
		partKey:      strings.TrimSpace(d.PartKey),
		profileID:    strings.TrimSpace(profileID),
		defaultModel: firstNonEmptyString(d.ProfileID, profile.Binary),
		skillSHA:     CurrentSkillSHA(),
		startedAt:    time.Now().UTC(),
		acc:          coordinator.NewUsageAccumulator(profile.Parser),
	}
	reg.entries[d.ID] = dt
	return dt
}

func (r *supervisorTelemetryRegistry) pop(dispatchID int64) *dispatchTelemetry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dt := r.entries[dispatchID]
	delete(r.entries, dispatchID)
	return dt
}

func (s *DeskCoordinatorSupervisor) HandleDispatchEvent(
	ad *ActiveDispatch,
	dispatchID int64,
	initialSessionID string,
	sessionRecorded *atomic.Bool,
	ev coordinator.ParsedEvent,
) {
	if ad != nil && ad.telemetry != nil {
		ad.telemetry.acc.Observe(ev)
	}
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" || sid == initialSessionID {
		return
	}
	if sessionRecorded.CompareAndSwap(false, true) {
		s.recordDispatchSessionID(dispatchID, sid)
	}
}

func (s *DeskCoordinatorSupervisor) recordDispatchSkillSHA(ctx context.Context, dispatchID int64, dt *dispatchTelemetry) {
	if s == nil || s.app == nil || s.app.DB == nil || dt == nil || dt.skillSHA == "" || dispatchID <= 0 {
		return
	}
	_ = metricsdb.New(s.app.DB).MetricsSetDispatchSkillSHA(ctx, metricsdb.MetricsSetDispatchSkillSHAParams{
		ID:       dispatchID,
		SkillSha: dt.skillSHA,
	})
}

func (s *DeskCoordinatorSupervisor) FinalizeDispatchTelemetry(ad *ActiveDispatch, res coordinator.RunResult, status, errMsg string) {
	if s == nil || s.app == nil || s.app.DB == nil || ad == nil {
		return
	}
	dt := s.telemetryReg().pop(ad.id)
	if dt == nil {
		dt = ad.telemetry
	}
	if dt == nil {
		return
	}
	snap := dt.acc.Snapshot()
	dur := res.EndedAt.Sub(res.StartedAt)
	if res.StartedAt.IsZero() || res.EndedAt.IsZero() || dur < 0 {
		dur = time.Since(dt.startedAt)
	}
	durationMS := max(dur.Milliseconds(), 0)
	taskRef := firstNonEmptyString(ad.taskKey, ad.taskID)
	model := firstNonEmptyString(snap.Model, dt.defaultModel, dt.profileID)
	skillSHA := firstNonEmptyString(dt.skillSHA, CurrentSkillSHA())

	ctx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	mq := metricsdb.New(s.app.DB)
	if skillSHA != "" && ad.id > 0 {
		_ = mq.MetricsSetDispatchSkillSHA(ctx, metricsdb.MetricsSetDispatchSkillSHAParams{
			ID:       ad.id,
			SkillSha: skillSHA,
		})
	}
	_, _ = mq.MetricsInsertRunTelemetry(ctx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID:               max(ad.workRunID, 0),
		TaskID:              taskRef,
		Part:                strings.TrimSpace(ad.partKey),
		Model:               model,
		TokensIn:            max(snap.InputTokens, 0),
		TokensOut:           max(snap.OutputTokens, 0),
		CachedTokens:        max(snap.CachedTokens, 0),
		CacheCreationTokens: max(snap.CacheCreationTokens, 0),
		DurationMs:          durationMS,
		CostUsd:             max(snap.CostUSD, 0),
		DispatchID:          max(ad.id, 0),
		RunnerProfile:       dt.profileID,
		SkillSha:            skillSHA,
		Status:              strings.TrimSpace(status),
	})
	if status == coordinator.DispatchFailed {
		metaBytes, _ := json.Marshal(map[string]any{
			"exit_code": res.ExitCode,
			"model":     model,
		})
		_, _ = mq.MetricsInsertHarnessEvent(ctx, metricsdb.MetricsInsertHarnessEventParams{
			OccurredAt:    time.Now().UTC(),
			ProjectKey:    strings.TrimSpace(s.app.Project),
			TaskKey:       strings.TrimSpace(ad.taskKey),
			PartKey:       strings.TrimSpace(ad.partKey),
			RunID:         max(ad.workRunID, 0),
			DispatchID:    max(ad.id, 0),
			RunnerProfile: dt.profileID,
			SkillSha:      skillSHA,
			Kind:          "dispatch_failed",
			Code:          classifyDispatchFailureCode(errMsg, res.ExitCode),
			Target:        firstNonEmptyString(dt.profileID, "runner"),
			DurationMs:    durationMS,
			Bytes:         0,
			IsFirstError:  true,
			Column15:      metaBytes,
		})
	}
}

func classifyDispatchFailureCode(errMsg string, exitCode int) string {
	lower := strings.ToLower(strings.TrimSpace(errMsg))
	switch {
	case strings.Contains(lower, "exited_without_submit"):
		return "exited_without_submit"
	case strings.Contains(lower, "max_runtime") || strings.Contains(lower, "максимальное время"):
		return "max_runtime_exceeded"
	case strings.Contains(lower, "rate limit"):
		return "rate_limit"
	case strings.Contains(lower, "auth"):
		return "auth_failed"
	case exitCode != 0:
		return fmt.Sprintf("exit_%d", exitCode)
	default:
		return "dispatch_error"
	}
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// TrackDispatch initializes the dispatch identity and its telemetry before launch.
func (s *DeskCoordinatorSupervisor) TrackDispatch(d CoordinatorDispatch, profile coordinator.RunnerProfile, runID int64) *ActiveDispatch {
	return &ActiveDispatch{id: d.ID, taskKey: d.TaskKey, partKey: d.PartKey, workRunID: runID, telemetry: s.attachDispatchTelemetry(d, profile, runID)}
}

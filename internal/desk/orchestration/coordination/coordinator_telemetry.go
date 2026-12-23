package coordination

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/skills"
)

type dispatchTelemetry struct {
	dispatchID      int64
	workRunID       int64
	taskKey         string
	partKey         string
	profileID       string
	defaultModel    string
	worktreePath    string
	skillSHA        string
	startedAt       time.Time
	acc             *coordinator.UsageAccumulator
	episode         *coordinator.EpisodeRecorder
	finalEpisode    *coordinator.EpisodeTrace
	retrospective   dispatchEpisodeRetrospective
	mu              sync.Mutex
	priorSnapshots  []coordinator.RunLedgerSnapshot
	autoCompactions atomic.Int32
	rotAborted      atomic.Bool
	rotAbortCode    atomic.Value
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
		worktreePath: strings.TrimSpace(d.WorktreePath),
		skillSHA:     CurrentSkillSHA(),
		startedAt:    time.Now().UTC(),
		acc:          coordinator.NewUsageAccumulator(profile.Parser),
		episode:      newDispatchEpisodeRecorder(profile, d.WorktreePath),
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

func (dt *dispatchTelemetry) recordCompactedSnapshot(snap coordinator.RunLedgerSnapshot) {
	if dt == nil {
		return
	}
	dt.mu.Lock()
	dt.priorSnapshots = append(dt.priorSnapshots, snap)
	dt.mu.Unlock()
	dt.autoCompactions.Add(1)
}

func (dt *dispatchTelemetry) snapshotPriorLedgers() []coordinator.RunLedgerSnapshot {
	if dt == nil {
		return nil
	}
	dt.mu.Lock()
	defer dt.mu.Unlock()
	if len(dt.priorSnapshots) == 0 {
		return nil
	}
	out := make([]coordinator.RunLedgerSnapshot, len(dt.priorSnapshots))
	copy(out, dt.priorSnapshots)
	return out
}

func (s *DeskCoordinatorSupervisor) newDispatchLedger(profile coordinator.RunnerProfile, profileID, worktreeDir string) *coordinator.RunLedgerAccumulator {
	rotCfg := s.rotConfigForProfile(profileID, profile.Binary)
	return coordinator.NewRunLedgerAccumulator(coordinator.RunLedgerOptions{
		Parser:              profile.Parser,
		WorktreeDir:         worktreeDir,
		ContextWindowTokens: rotCfg.ContextWindowTokens,
		RotConfig:           rotCfg,
	})
}

func (s *DeskCoordinatorSupervisor) rotConfigForProfile(profileID, model string) coordinator.RotConfig {
	var cfg coordinator.RotConfig
	if s != nil {
		cfg = s.rotConfig
	}
	if cfg.ContextWindowTokens <= 0 {
		cfg.ContextWindowTokens = defaultContextWindowTokens(profileID, model)
	}
	return cfg
}

func defaultContextWindowTokens(profileID, model string) int64 {
	combined := strings.ToLower(strings.TrimSpace(profileID + " " + model))
	if strings.Contains(combined, "gemini") || strings.Contains(combined, "agy") {
		return 1_000_000
	}
	return 200_000
}

func (s *DeskCoordinatorSupervisor) HandleDispatchEvent(
	ad *ActiveDispatch,
	dispatchID int64,
	initialSessionID string,
	sessionRecorded *atomic.Bool,
	ev coordinator.ParsedEvent,
) {
	if ad != nil {
		if ad.telemetry != nil {
			ad.telemetry.acc.Observe(ev)
			ad.observeEpisodeEvent(ev)
		}
		if ledger := ad.currentLedger(); ledger != nil {
			ledger.Observe(ev)
			var profileID, model string
			if ad.telemetry != nil {
				profileID, model = ad.telemetry.profileID, ad.telemetry.defaultModel
			}
			dec := ledger.EvaluateRot(s.rotConfigForProfile(profileID, model))
			ad.observeEpisodeRot(dec)
			if !ev.Done && (dec.Level == coordinator.RotLevelCompact || dec.Level == coordinator.RotLevelAbort) {
				s.handleDispatchRotDecision(ad, ledger, dec)
			}
		}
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
	if ad != nil {
		ad.finalizeEpisodeBestEffort(context.Background())
	}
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

	var curLedger coordinator.RunLedgerSnapshot
	if l := ad.currentLedger(); l != nil {
		curLedger = l.Snapshot()
	}
	mergedLedger := mergeRunLedgerSnapshots(dt.snapshotPriorLedgers(), curLedger)
	autoCompactions := int(dt.autoCompactions.Load())
	rotAborted := dt.rotAborted.Load()
	ledgerJSON := ad.withEpisodeRetrospective(marshalRunLedgerJSON(mergedLedger, autoCompactions, rotAborted))
	telStatus := classifyDispatchTelemetryStatus(snap, status, ad.stopRequested.Load())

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
		ActorKind:           "worker",
		ThinkingTokens:      max(snap.ThinkingTokens, 0),
		TelemetryStatus:     telStatus,
		Ledger:              ledgerJSON,
	})
	if status == coordinator.DispatchFailed {
		kind := "dispatch_failed"
		code := classifyDispatchFailureCode(errMsg, res.ExitCode)
		meta := map[string]any{
			"exit_code": res.ExitCode,
			"model":     model,
		}
		if rotAborted {
			kind = "thrashing_abort"
			if c, ok := dt.rotAbortCode.Load().(string); ok && strings.TrimSpace(c) != "" {
				code = strings.TrimSpace(c)
			}
			meta["auto_compactions"] = autoCompactions
			meta["rot_level"] = mergedLedger.Rot.Level
			meta["rot_code"] = code
		}
		metaBytes, _ := json.Marshal(meta)
		_, _ = mq.MetricsInsertHarnessEvent(ctx, metricsdb.MetricsInsertHarnessEventParams{
			OccurredAt:    time.Now().UTC(),
			ProjectKey:    strings.TrimSpace(s.app.Project),
			TaskKey:       strings.TrimSpace(ad.taskKey),
			PartKey:       strings.TrimSpace(ad.partKey),
			RunID:         max(ad.workRunID, 0),
			DispatchID:    max(ad.id, 0),
			RunnerProfile: dt.profileID,
			SkillSha:      skillSHA,
			Kind:          kind,
			Code:          code,
			Target:        firstNonEmptyString(dt.profileID, "runner"),
			DurationMs:    durationMS,
			Bytes:         0,
			IsFirstError:  true,
			Column15:      metaBytes,
		})
	}
}

// RecordPreLaunchFailure persists pre_launch_failed telemetry when a dispatch fails before process launch.
func (s *DeskCoordinatorSupervisor) RecordPreLaunchFailure(
	ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile, errMsg string,
) {
	if s == nil || s.app == nil || s.app.DB == nil || d.ID <= 0 {
		return
	}
	s.telemetryReg().pop(d.ID)
	dbCtx, cancel := boundedTelemetryContext(ctx)
	defer cancel()
	skillSHA := CurrentSkillSHA()
	profileID := firstNonEmptyString(d.ProfileID, profile.Label, profile.Binary)
	model := firstNonEmptyString(d.ProfileID, profile.Binary)
	mq := metricsdb.New(s.app.DB)
	_, _ = mq.MetricsInsertRunTelemetry(dbCtx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID:           max(d.WorkRunID, 0),
		TaskID:          firstNonEmptyString(d.TaskKey, d.TaskID),
		Part:            strings.TrimSpace(d.PartKey),
		Model:           model,
		DispatchID:      d.ID,
		RunnerProfile:   profileID,
		SkillSha:        skillSHA,
		Status:          coordinator.DispatchFailed,
		ActorKind:       "worker",
		TelemetryStatus: "pre_launch_failed",
		Ledger:          json.RawMessage(`{}`),
	})
	metaBytes, _ := json.Marshal(map[string]any{"stage": "pre_launch", "model": model})
	_, _ = mq.MetricsInsertHarnessEvent(dbCtx, metricsdb.MetricsInsertHarnessEventParams{
		OccurredAt:    time.Now().UTC(),
		ProjectKey:    strings.TrimSpace(s.app.Project),
		TaskKey:       strings.TrimSpace(d.TaskKey),
		PartKey:       strings.TrimSpace(d.PartKey),
		RunID:         max(d.WorkRunID, 0),
		DispatchID:    d.ID,
		RunnerProfile: profileID,
		SkillSha:      skillSHA,
		Kind:          "dispatch_failed",
		Code:          classifyDispatchFailureCode(errMsg, 0),
		Target:        firstNonEmptyString(profileID, "runner"),
		IsFirstError:  true,
		Column15:      metaBytes,
	})
}

// RecordOrphanInterrupted persists interrupted telemetry when ReconcileOrphans cleans up an abandoned dispatch.
func (s *DeskCoordinatorSupervisor) RecordOrphanInterrupted(ctx context.Context, d CoordinatorDispatch, _ string) {
	if s == nil || s.app == nil || s.app.DB == nil || d.ID <= 0 {
		return
	}
	s.telemetryReg().pop(d.ID)
	dbCtx, cancel := boundedTelemetryContext(ctx)
	defer cancel()
	var durMS int64
	if d.StartedAt != nil && !d.StartedAt.IsZero() {
		durMS = max(time.Since(*d.StartedAt).Milliseconds(), 0)
	}
	profileID := strings.TrimSpace(d.ProfileID)
	_, _ = metricsdb.New(s.app.DB).MetricsInsertRunTelemetry(dbCtx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID:           max(d.WorkRunID, 0),
		TaskID:          firstNonEmptyString(d.TaskKey, d.TaskID),
		Part:            strings.TrimSpace(d.PartKey),
		Model:           profileID,
		DurationMs:      durMS,
		DispatchID:      d.ID,
		RunnerProfile:   profileID,
		SkillSha:        CurrentSkillSHA(),
		Status:          coordinator.DispatchStopped,
		ActorKind:       "worker",
		TelemetryStatus: "interrupted",
		Ledger:          json.RawMessage(`{}`),
	})
}

func (s *DeskCoordinatorSupervisor) recordContextCompactionEvent(
	ad *ActiveDispatch, dec coordinator.RotDecision, snap coordinator.RunLedgerSnapshot, compactionIndex int,
) {
	if s == nil || s.app == nil || s.app.DB == nil || ad == nil {
		return
	}
	var profileID, skillSHA string
	if ad.telemetry != nil {
		profileID, skillSHA = ad.telemetry.profileID, ad.telemetry.skillSHA
	}
	skillSHA = firstNonEmptyString(skillSHA, CurrentSkillSHA())
	metaBytes, _ := json.Marshal(map[string]any{
		"compaction_index":   compactionIndex,
		"max_compactions":    s.maxAutoCompactionLimit(),
		"rot_level":          dec.Level,
		"rot_code":           dec.Code,
		"tool_calls_total":   snap.ToolCallsTotal,
		"denied_actions":     snap.DeniedActions,
		"edit_fail_loops":    snap.EditFailLoops,
		"max_same_file_edit": snap.MaxSameFileEdits,
		"context_window_pct": snap.Rot.ContextWindowPct,
	})
	ctx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	_, _ = metricsdb.New(s.app.DB).MetricsInsertHarnessEvent(ctx, metricsdb.MetricsInsertHarnessEventParams{
		OccurredAt:    time.Now().UTC(),
		ProjectKey:    strings.TrimSpace(s.app.Project),
		TaskKey:       strings.TrimSpace(ad.taskKey),
		PartKey:       strings.TrimSpace(ad.partKey),
		RunID:         max(ad.workRunID, 0),
		DispatchID:    max(ad.id, 0),
		RunnerProfile: profileID,
		SkillSha:      skillSHA,
		Kind:          "context_compaction",
		Code:          firstNonEmptyString(dec.Code, "context_rot"),
		Target:        firstNonEmptyString(profileID, "runner"),
		IsFirstError:  false,
		Column15:      metaBytes,
	})
}

func boundedTelemetryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil || ctx.Err() != nil {
		return context.WithTimeout(context.Background(), coordDBOpTimeout)
	}
	return context.WithTimeout(ctx, coordDBOpTimeout)
}

func classifyDispatchTelemetryStatus(snap coordinator.UsageSnapshot, status string, wasStopped bool) string {
	hasUsage := snap.InputTokens > 0 || snap.OutputTokens > 0 || snap.CachedTokens > 0 || snap.ThinkingTokens > 0 || snap.CostUSD > 0
	if wasStopped || status == coordinator.DispatchStopped {
		if hasUsage {
			return "partial"
		}
		return "interrupted"
	}
	if !hasUsage {
		return "unreported"
	}
	if snap.AuthoritativeResult {
		return "complete"
	}
	return "partial"
}

func mergeRunLedgerSnapshots(priors []coordinator.RunLedgerSnapshot, cur coordinator.RunLedgerSnapshot) coordinator.RunLedgerSnapshot {
	if len(priors) == 0 {
		return cur
	}
	all := make([]coordinator.RunLedgerSnapshot, 0, len(priors)+1)
	all = append(all, priors...)
	if cur.SchemaVersion > 0 || cur.ToolCallsTotal > 0 || cur.Coverage != "" {
		all = append(all, cur)
	}
	if len(all) == 0 {
		return cur
	}
	out := coordinator.RunLedgerSnapshot{
		SchemaVersion: coordinator.RunLedgerSchemaVersion,
		Coverage:      coordinator.LedgerCoverageNone,
	}
	var blindSum int
	hasBlind := false
	reasons := make(map[string]int)
	sev := map[string]int{coordinator.RotLevelNone: 0, coordinator.RotLevelWarn: 1, coordinator.RotLevelCompact: 2, coordinator.RotLevelAbort: 3}
	for _, s := range all {
		if s.Coverage == coordinator.LedgerCoverageFull || (out.Coverage == coordinator.LedgerCoverageNone && s.Coverage != "") {
			out.Coverage = s.Coverage
		}
		out.ToolCallsTotal += s.ToolCallsTotal
		out.ToolErrorsTotal += s.ToolErrorsTotal
		out.FilesRead = max(out.FilesRead, s.FilesRead)
		out.FilesWritten = max(out.FilesWritten, s.FilesWritten)
		out.WriteOps += s.WriteOps
		if s.BlindEdits != nil {
			hasBlind = true
			blindSum += *s.BlindEdits
		}
		out.DeniedActions += s.DeniedActions
		for k, v := range s.DenyReasons {
			reasons[k] += v
		}
		out.TestRuns += s.TestRuns
		out.TestRunsPassed += s.TestRunsPassed
		out.TestRunsFailed += s.TestRunsFailed
		out.EditFailLoops += s.EditFailLoops
		out.EditsAfterLastTest = s.EditsAfterLastTest
		out.MaxSameFileEdits = max(out.MaxSameFileEdits, s.MaxSameFileEdits)
		if sev[s.Rot.Level] >= sev[out.Rot.Level] && s.Rot.Level != "" {
			out.Rot = s.Rot
		}
		if s.Rot.IdenticalLoops > out.Rot.IdenticalLoops {
			out.Rot.IdenticalLoops = s.Rot.IdenticalLoops
		}
		if s.Rot.StepInputTokens > out.Rot.StepInputTokens {
			out.Rot.StepInputTokens = s.Rot.StepInputTokens
		}
		if s.Rot.ContextWindowPct > out.Rot.ContextWindowPct {
			out.Rot.ContextWindowPct = s.Rot.ContextWindowPct
		}
	}
	if hasBlind {
		out.BlindEdits = &blindSum
	}
	if len(reasons) > 0 {
		out.DenyReasons = maps.Clone(reasons)
	}
	return out
}

func marshalRunLedgerJSON(snap coordinator.RunLedgerSnapshot, autoCompactions int, rotAborted bool) json.RawMessage {
	if snap.SchemaVersion == 0 && snap.Coverage == "" && snap.ToolCallsTotal == 0 && autoCompactions == 0 && !rotAborted && snap.Rot.Level == "" {
		return json.RawMessage(`{}`)
	}
	raw, err := snap.MarshalCompactJSON()
	if err != nil || len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	if autoCompactions <= 0 && !rotAborted {
		return json.RawMessage(raw)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return json.RawMessage(raw)
	}
	if autoCompactions > 0 {
		obj["auto_compactions"] = autoCompactions
	}
	if rotAborted {
		obj["rot_aborted"] = true
		obj["rot_aborts"] = 1
	}
	enriched, err := json.Marshal(obj)
	if err != nil {
		return json.RawMessage(raw)
	}
	if len(enriched) > coordinator.MaxRunLedgerBytes {
		delete(obj, "deny_reasons")
		if rotObj, ok := obj["rot"].(map[string]any); ok {
			delete(rotObj, "advice")
		}
		if trimmed, tErr := json.Marshal(obj); tErr == nil && len(trimmed) <= coordinator.MaxRunLedgerBytes {
			return json.RawMessage(trimmed)
		}
	}
	return json.RawMessage(enriched)
}

func classifyDispatchFailureCode(errMsg string, exitCode int) string {
	lower := strings.ToLower(strings.TrimSpace(errMsg))
	switch {
	case strings.Contains(lower, "thrashing_abort"):
		return "thrashing_abort"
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

// TrackDispatch initializes the dispatch identity, usage telemetry, and run ledger before launch.
func (s *DeskCoordinatorSupervisor) TrackDispatch(d CoordinatorDispatch, profile coordinator.RunnerProfile, runID int64) *ActiveDispatch {
	dt := s.attachDispatchTelemetry(d, profile, runID)
	return &ActiveDispatch{
		id:        d.ID,
		taskKey:   d.TaskKey,
		partKey:   d.PartKey,
		workRunID: runID,
		telemetry: dt,
		ledger:    s.newDispatchLedger(profile, dt.profileID, d.WorktreePath),
	}
}

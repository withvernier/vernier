package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

const (
	fastChatActorKind        = "chief"
	fastChatBatchPrefix      = "fast-chat-"
	fastChatRecentQueryLimit = 12
	fastChatMaxRecentTurns   = 4
)

var fastChatExactTerms = []string{
	// RU greetings / help / standalone status queries.
	"привет",
	"здравствуй",
	"здравствуйте",
	"добрый день",
	"добрый вечер",
	"доброе утро",
	"хай",
	"спасибо",
	"помощь",
	"справка",
	"статус",
	// EN greetings / help / standalone status queries.
	"hi",
	"hello",
	"hey",
	"thanks",
	"thank you",
	"help",
	"status",
}

var fastChatConversationPrefixes = []string{
	// RU conversational / Q&A openings.
	"что",
	"как",
	"почему",
	"зачем",
	"где",
	"когда",
	"кто",
	"сколько",
	"какой",
	"какая",
	"какие",
	"какое",
	"есть ли",
	"можно ли",
	"расскажи",
	"объясни",
	"подскажи",
	"привет",
	"здравствуй",
	"здравствуйте",
	"помощь",
	// EN conversational / Q&A openings.
	"what",
	"how",
	"why",
	"where",
	"when",
	"who",
	"which",
	"is",
	"are",
	"can",
	"could",
	"do",
	"does",
	"tell me",
	"explain",
	"hi",
	"hello",
	"hey",
	"help",
}

func (e *ChiefEngine) shouldUseFastChat(req CoordinatorChiefWakeRequest, instr string) bool {
	if strings.TrimSpace(req.ProfileID) != "" || req.IncludeIntake {
		return false
	}
	if !coordinator.IsFastChatInstruction(instr) {
		return false
	}
	return isFastChatConversation(instr)
}

func isFastChatConversation(instr string) bool {
	trimmed := strings.TrimSpace(instr)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "?") {
		return true
	}
	normalized := strings.Join(strings.Fields(strings.ToLower(trimmed)), " ")
	bare := strings.TrimRight(normalized, "!.,:; ")
	if slices.Contains(fastChatExactTerms, bare) {
		return true
	}
	for _, prefix := range fastChatConversationPrefixes {
		if hasWordPrefix(normalized, prefix) {
			return true
		}
	}
	return false
}

func hasWordPrefix(text, prefix string) bool {
	if !strings.HasPrefix(text, prefix) {
		return false
	}
	if len(text) == len(prefix) {
		return true
	}
	switch text[len(prefix)] {
	case ' ', ',', '!', '.', ':', ';':
		return true
	default:
		return false
	}
}

func shouldSkipWakeIntake(req CoordinatorChiefWakeRequest) bool {
	return req.skipIntake || (req.Force && !req.IncludeIntake && strings.TrimSpace(req.Instruction) != "")
}

func auditFastChatInstruction(ctx context.Context, instr string) error {
	report, err := security.AuditText(ctx, "fast_chat_instruction", instr)
	if err != nil {
		return deskkit.Problem("Не удалось проверить инструкцию Fast Chat на безопасность (fail-closed).")
	}
	if !report.OK || len(report.Findings) > 0 {
		return deskkit.Problem(formatAuditRejectMessage(report.Findings))
	}
	return nil
}

func (e *ChiefEngine) tryExecuteLockFreeFastChat(
	ctx context.Context, req CoordinatorChiefWakeRequest, instr string,
) (CoordinatorChiefWakeResponse, bool, error) {
	if !e.shouldUseFastChat(req, instr) {
		return CoordinatorChiefWakeResponse{}, false, nil
	}
	if err := auditFastChatInstruction(ctx, instr); err != nil {
		return CoordinatorChiefWakeResponse{}, true, err
	}
	q := dbgen.New(e.app.DB)
	snap, err := e.buildFastStateSnapshot(ctx, q)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, true, err
	}
	sess, err := e.ensureFastChatSession(ctx, q, snap)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, true, err
	}
	now := time.Now().UTC()
	batch := coordinator.CoalescedBatch{
		BatchID: fmt.Sprintf("%s%d", fastChatBatchPrefix, now.UnixMilli()), Priority: coordinator.PriorityP0,
		TriggerKinds: []string{"operator_message"}, TriggerRev: snap.Rev, StateDigest: snap.StateDigest,
		HasOperatorMsg: true, RawEventCount: 1, FirstEventAt: now, FlushedAt: now,
		Events: []coordinator.CoalescedEvent{{Kind: "operator_message", EntityKey: "operator", Priority: coordinator.PriorityP0, Rev: snap.Rev, Instruction: instr, CollapsedCount: 1, FirstSeenAt: now, LastSeenAt: now}},
	}
	fastTurn, fallback, fErr := e.executeFastChatTurn(ctx, q, snap, sess, batch, instr)
	if fErr != nil {
		return CoordinatorChiefWakeResponse{}, true, fErr
	}
	if fallback {
		return CoordinatorChiefWakeResponse{}, false, nil
	}
	e.coalescer.Budget().RecordProcessedEvents(1)
	return CoordinatorChiefWakeResponse{
		Session: coord.MapCoordinatorSessionRow(sess), Turn: coord.TurnViewFromRow(fastTurn),
		Cards: []CoordinatorActionCardView{}, Silent: true, StateDigest: snap.StateDigest,
	}, true, nil
}

func (e *ChiefEngine) ensureFastChatSession(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot,
) (dbgen.CoordinatorSession, error) {
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.ProjectKey())
	if err == nil {
		return sess, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return dbgen.CoordinatorSession{}, err
	}
	return e.ensureActiveSession(ctx, q, snap, "")
}

// buildFastStateSnapshot gathers Chief context strictly from DB and in-memory state
// with zero Git subprocesses, zero LoadRepoDerivedPaths, and zero Integrations calls.
func (e *ChiefEngine) buildFastStateSnapshot(ctx context.Context, q *dbgen.Queries) (ChiefStateSnapshot, error) {
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return ChiefStateSnapshot{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	chiefSettings, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("chief.fast_snapshot.get_desk_rev", revErr)
	dispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	coord.ReconcilePendingCardsLightweight(ctx, q)
	pendingCards, pendingErr := q.CoordinatorCardListPendingPublic(ctx, 32)
	pgops.LogNonFatalErr("chief.fast_snapshot.list_pending_cards", pendingErr)
	activeTaints := coord.ActiveTaintsFailClosed(ctx, q)
	autonomyCfg, _ := loadAutonomySettings(ctx, q)
	level := autonomyCfg.ControlLevel

	var pendingDecisions []coordinator.ChiefPendingDecision
	var report schedule.Report
	if rawState, stateErr := e.app.ReadOpenState(ctx); stateErr == nil && len(rawState) > 0 {
		pendingDecisions = coord.PendingDecisions(ctx, rawState, level, nil)
		report.Active = fastActiveRunsFromState(rawState, effectiveTaskPrefix(e.app))
	} else if stateErr != nil {
		pgops.LogNonFatalErr("chief.fast_snapshot.read_open_state", stateErr, context.Canceled)
	}
	if cached, _, ok := e.cachedScheduleReport(); ok {
		report.Compatible = slices.Clone(cached.Compatible)
		report.Waiting = slices.Clone(cached.Waiting)
	}

	dispatchIDByKey, activeRuns := coord.BuildChiefActiveRuns(dispatches, report.Active)
	compatible := make([]coordinator.ChiefSchedulePart, 0, len(report.Compatible))
	for _, p := range report.Compatible {
		compatible = append(compatible, coordinator.ChiefSchedulePart{
			TaskKey: p.Task, PartKey: p.Part, Title: p.Title, Repo: p.Repo,
			PlanVersion: p.Plan, Priority: p.PriorityTier(),
			DispatchID: dispatchIDByKey[p.Task+":"+p.Part], Paths: slices.Clone(p.Paths),
		})
	}
	waiting := make([]coordinator.ChiefWaitingPart, 0, len(report.Waiting))
	for _, w := range report.Waiting {
		waiting = append(waiting, coordinator.ChiefWaitingPart{TaskKey: w.Task, PartKey: w.Part, Reason: w.Reason})
	}
	openCards := make([]coordinator.ChiefOpenCard, 0, len(pendingCards))
	for _, c := range pendingCards {
		openCards = append(openCards, coordinator.ChiefOpenCard{
			ID: c.ID, Kind: c.Kind, Priority: int(c.Priority), RiskLevel: c.RiskLevel,
			DedupeKey: c.DedupeKey, StateDigest: c.StateDigest, TaskKey: c.TaskKey,
			PartKey: c.PartKey, Title: c.Title, Confidentiality: c.Confidentiality,
		})
	}
	return ChiefStateSnapshot{
		Rev:              rev,
		StateDigest:      coord.CanonicalStateDigest(settings, dispatches, report, activeTaints),
		Settings:         settings,
		ChiefSettings:    chiefSettings,
		Dispatches:       dispatches,
		Report:           report,
		Schedule:         coordinator.ChiefScheduleProjection{Compatible: compatible, Waiting: waiting, Active: activeRuns},
		OpenCards:        openCards,
		PendingDecisions: pendingDecisions,
		Safety: coordinator.ChiefSafetyState{
			Mode: settings.Mode, ControlLevel: level, PausedByBreaker: settings.PausedByBreaker, PauseReason: settings.PauseReason,
			ActiveTaints: activeTaints, WaveUsed: int(settings.WaveUsed),
			WaveBudget: int(settings.WaveBudget), MaxParallel: int(settings.MaxParallel),
		},
	}, nil
}

func fastActiveRunsFromState(rawState json.RawMessage, prefix string) []schedule.Active {
	snap, err := schedule.DecodeSnapshotWithPrefix(rawState, nil, prefix)
	if err != nil {
		return nil
	}
	var active []schedule.Active
	for _, t := range snap.Tasks {
		key := t.Key()
		for _, r := range t.Runs {
			active = append(active, schedule.Active{
				Task: key, Part: r.Part, Run: r.ID, Holder: r.Holder, Branch: r.Branch,
			})
		}
	}
	return active
}

func (e *ChiefEngine) resolveFastChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow) (string, coordinator.RunnerProfile, error) {
	coordEngine := e.app.CoordinatorEngine()
	coordEngine.mu.RLock()
	cfg, look := coordEngine.runnersCfg, coordEngine.lookPath
	coordEngine.mu.RUnlock()
	id, prof, ok := coordinator.ResolveFastChatProfile(cfg, cs.ChiefProfile, look)
	if !ok || strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(cs.ChiefProfile)) {
		if bid, bprof, bok := lookupFastBuiltinForChief(cfg, cs.ChiefProfile, look); bok {
			id, prof, ok = bid, bprof, true
		}
	}
	if !ok {
		id, prof = e.resolveChiefProfile(cs, "")
	}
	hardened, err := coordinator.BuildFastChatZeroToolProfile(id, prof)
	if err != nil {
		return "", coordinator.RunnerProfile{}, err
	}
	return id, hardened, nil
}

func profileBinaryName(binary string) string {
	trimmed := strings.TrimSpace(binary)
	if trimmed == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(trimmed))
}

func lookupCurrentProfileMeta(cfg coordinator.RunnersConfig, profileID string) (coordinator.RunnerProfile, bool) {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return coordinator.RunnerProfile{}, false
	}
	merged := coordinator.MergeProfiles(cfg)
	if prof, ok := merged[id]; ok {
		return prof, true
	}
	for k, prof := range merged {
		if strings.EqualFold(k, id) {
			return prof, true
		}
	}
	return coordinator.RunnerProfile{}, false
}

func fastPresetMatchesProfile(
	currentProfileID string, currentProf coordinator.RunnerProfile, hasCurrent bool, preset coordinator.RunnerProfile,
) bool {
	presetBin := profileBinaryName(preset.Binary)
	if presetBin == "" {
		return false
	}
	if hasCurrent {
		if curBin := profileBinaryName(currentProf.Binary); curBin != "" {
			return curBin == presetBin || strings.HasPrefix(curBin, presetBin+"-")
		}
	}
	curID := strings.ToLower(strings.TrimSpace(currentProfileID))
	return curID == presetBin || strings.HasPrefix(curID, presetBin+"-")
}

func lookupFastBuiltinForChief(
	cfg coordinator.RunnersConfig, currentProfileID string, lookPath func(string) (string, error),
) (string, coordinator.RunnerProfile, bool) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	order := coordinator.FastBuiltinPresetOrder()
	currentProf, hasCurrent := lookupCurrentProfileMeta(cfg, currentProfileID)
	var matched []string
	for _, id := range order {
		preset, ok := coordinator.LookupFastBuiltinPreset(id)
		if ok && fastPresetMatchesProfile(currentProfileID, currentProf, hasCurrent, preset) {
			matched = append(matched, id)
		}
	}
	candidates := matched
	if len(candidates) == 0 {
		candidates = order
	}
	for _, id := range candidates {
		if custom, exists := cfg.Profiles[id]; exists && !custom.IsEnabled() {
			continue
		}
		prof, ok := coordinator.LookupFastBuiltinPreset(id)
		if !ok || !prof.IsEnabled() {
			continue
		}
		if _, err := lookPath(prof.Binary); err == nil {
			return id, prof, true
		}
	}
	return "", coordinator.RunnerProfile{}, false
}

func (e *ChiefEngine) loadRecentFastChatTurns(
	ctx context.Context, q *dbgen.Queries, sessionID int64,
) []coordinator.ChiefFastChatTurn {
	return e.loadRecentSessionTurns(ctx, q, sessionID, false)
}

func (e *ChiefEngine) loadRecentFastChatOnlyTurns(
	ctx context.Context, q *dbgen.Queries, sessionID int64,
) []coordinator.ChiefFastChatTurn {
	return e.loadRecentSessionTurns(ctx, q, sessionID, true)
}

func (e *ChiefEngine) loadRecentSessionTurns(
	ctx context.Context, q *dbgen.Queries, sessionID int64, fastChatOnly bool,
) []coordinator.ChiefFastChatTurn {
	if q == nil || sessionID <= 0 {
		return nil
	}
	rows, err := q.CoordinatorChiefListTurnsBySession(ctx, dbgen.CoordinatorChiefListTurnsBySessionParams{
		SessionID: sessionID,
		Limit:     fastChatRecentQueryLimit,
	})
	if err != nil {
		pgops.LogNonFatalErrf(err, "chief.fast_chat_list_turns(session=%d)", sessionID)
		return nil
	}
	turns := make([]coordinator.ChiefFastChatTurn, 0, min(len(rows), fastChatMaxRecentTurns))
	for _, row := range rows {
		if row.Status != coordinator.TurnStatusCompleted {
			continue
		}
		if fastChatOnly && !strings.HasPrefix(row.TriggerBatchID, fastChatBatchPrefix) {
			continue
		}
		ins := strings.TrimSpace(row.OperatorInstruction)
		sum := strings.TrimSpace(row.TurnSummary)
		if ins == "" && sum == "" {
			continue
		}
		turns = append(turns, coordinator.ChiefFastChatTurn{Instruction: ins, Summary: sum})
		if len(turns) >= fastChatMaxRecentTurns {
			break
		}
	}
	slices.Reverse(turns)
	return turns
}

func extractFastChatReply(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var env struct {
		Type    string `json:"type"`
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	if json.Unmarshal([]byte(trimmed), &env) == nil && strings.TrimSpace(env.Result) != "" {
		if env.IsError || (env.Type != "" && env.Type != "result") {
			return ""
		}
		trimmed = strings.TrimSpace(env.Result)
	}
	if parsed, err := coordinator.ParseChiefTurnOutput(trimmed); err == nil {
		if summary := strings.TrimSpace(parsed.TurnSummary); summary != "" {
			return summary
		}
	}
	return trimmed
}

func (e *ChiefEngine) executeFastChatTurn(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	batch coordinator.CoalescedBatch, instr string,
) (dbgen.CoordinatorTurn, bool, error) {
	pktRaw, prompt, err := coordinator.BuildChiefFastChatPrompt(coordinator.ChiefFastChatInput{
		Safety:           e.enrichChiefSafetyState(snap.Safety),
		Schedule:         snap.Schedule,
		OpenCards:        snap.OpenCards,
		PendingDecisions: snap.PendingDecisions,
		RecentTurns:      e.loadRecentFastChatTurns(ctx, q, sess.ID),
		Instruction:      instr,
	}, locale.FromContext(ctx))
	if err != nil {
		pgops.LogNonFatalErr("chief.fast_chat_build_prompt", err)
		return dbgen.CoordinatorTurn{}, true, nil
	}
	freshnessNote, scheduleDegraded := e.scheduleTimeoutFreshness(time.Now().UTC())
	if scheduleDegraded {
		prompt += "\nSchedule freshness notice: " + freshnessNote + "\n"
	}
	if directTurn, handled, directErr := e.tryExecuteDirectFastChat(ctx, q, snap, sess, batch, instr, pktRaw, prompt); handled {
		if directErr == nil && scheduleDegraded && directTurn.Status == coordinator.TurnStatusCompleted {
			directTurn = e.applyWakeFreshnessFooter(ctx, q, directTurn, freshnessNote)
		}
		return directTurn, false, directErr
	}
	fastProfileID, fastProfile, profErr := e.resolveFastChiefProfile(snap.ChiefSettings)
	if profErr != nil {
		return dbgen.CoordinatorTurn{}, false, fmt.Errorf("fast chat zero-tool profile: %w", profErr)
	}
	if err := coordinator.ValidateZeroToolProfile(fastProfile); err != nil {
		return dbgen.CoordinatorTurn{}, false, fmt.Errorf("fast chat zero-tool profile invalid: %w", err)
	}
	sandboxDir, sbErr := os.MkdirTemp("", "vrn-fast-chat-0tool-")
	if sbErr != nil {
		return dbgen.CoordinatorTurn{}, false, fmt.Errorf("create fast chat sandbox dir: %w", sbErr)
	}
	defer func() { _ = os.RemoveAll(sandboxDir) }()

	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	pgops.LogNonFatalErr("chief.fast_chat_marshal_trigger_kinds", kErr)

	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()

	startedAt := time.Now()
	execRes, execErr := e.resolveExecutor().ExecuteTurn(turnCtx, coordinator.ChiefExecRequest{
		ProfileID:       fastProfileID,
		Profile:         fastProfile,
		WorkDir:         sandboxDir,
		Prompt:          prompt,
		ResumeSessionID: "",
		Port:            "",
		Ephemeral:       true,
		Timeout:         coordinator.DefaultChiefFastChatTimeout,
	})
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, execRes.RawOutput)
	cancelled := IsChiefTurnCancelled(turnCtx, execErr)
	if cancelled {
		st, errMsg := chiefTurnFailureStatusAndMessage(execErr, true, execRes.TimedOut)
		e.recordChiefTurnTelemetry(ctx, fastChatActorKind, fastProfileID, st, execRes, execErr, time.Since(startedAt))
		return dbgen.CoordinatorTurn{}, false, deskkit.Problem(errMsg)
	}

	replyText := extractFastChatReply(execRes.Output)
	if execErr != nil || replyText == "" {
		st, errMsg := chiefTurnFailureStatusAndMessage(execErr, false, execRes.TimedOut)
		telErr := execErr
		if strings.TrimSpace(errMsg) == "" {
			errMsg = "пустой ответ в режиме Fast Chat"
		}
		if telErr == nil {
			telErr = errors.New(errMsg)
		}
		e.recordChiefTurnTelemetry(ctx, fastChatActorKind, fastProfileID, st, execRes, telErr, time.Since(startedAt))
		return dbgen.CoordinatorTurn{}, true, nil
	}
	if scheduleDegraded {
		replyText = appendScheduleFreshnessFooter(replyText, freshnessNote)
	}

	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID:           sess.ID,
		TriggerBatchID:      batch.BatchID,
		TriggerKinds:        kindsJSON,
		TriggerRev:          batch.TriggerRev,
		InputDigest:         snap.StateDigest,
		PacketBytes:         int32(len(pktRaw)),
		OperatorInstruction: coord.TruncateOperatorInstruction(instr),
	})
	if err != nil {
		return dbgen.CoordinatorTurn{}, false, err
	}

	e.recordChiefTurnTelemetry(ctx, fastChatActorKind, fastProfileID, coordinator.TurnStatusCompleted, execRes, nil, time.Since(startedAt))
	finished, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID:                  turn.ID,
		Status:              coordinator.TurnStatusCompleted,
		TurnSummary:         replyText,
		RawOutputBlobSha256: rawBlobSHA,
	})
	if err != nil {
		return turn, false, err
	}
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: finished.ID, Private: true})
	return finished, false, nil
}

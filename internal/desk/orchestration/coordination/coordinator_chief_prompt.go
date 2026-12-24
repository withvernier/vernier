package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/pgops"
)

func (e *ChiefEngine) executeMainTurn(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	batch coordinator.CoalescedBatch, instruction, requestedProfile string,
) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, error) {
	profileID, profile := e.resolveChiefProfile(snap.ChiefSettings, requestedProfile)
	journalCtx := e.loadJournalContextForPacket(ctx, q)
	_, pktRaw, err := coordinator.BuildChiefTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, PendingDecisions: snap.PendingDecisions, Journal: journalCtx, Friction: coord.FrictionContext(ctx, q, observability.ShortSkillSHA),
		IntentDrift: e.chiefPlanIntentDrift(ctx, snap.PendingDecisions),
		Safety:      snap.Safety, SessionHandoff: sess.CompactionSummary, Instruction: instruction, EphemeralIntake: false,
	})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, nil, 0, nil, err
	}
	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	pgops.LogNonFatalErr("chief.marshal_trigger_kinds", kErr)
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sess.ID, TriggerBatchID: batch.BatchID, TriggerKinds: kindsJSON,
		TriggerRev: batch.TriggerRev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)), OperatorInstruction: coord.TruncateOperatorInstruction(instruction),
	})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, nil, 0, nil, err
	}
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: turn.ID, Private: true})

	exec, workDir, turnTimeout := e.resolveExecutor(), e.ProjectWorkDir(), e.app.CoordinatorEngine().ExecutionConfig().ChiefTurnTimeout(batch, instruction)
	hub := e.streamHub()
	turnCtx, cancelTurn := context.WithCancel(ctx)
	hub.BeginTurn(turn.ID, sess.ID, profileID, cancelTurn)
	activeTurnID := turn.ID
	defer func() {
		cancelTurn()
		hub.FinishTurn(activeTurnID, coordinator.TurnStatusFailed, "", "turn interrupted")
	}()
	attempt, rejectedFormat := executeChiefWithFormatRetry(turnCtx, exec, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: workDir, Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, false, locale.FromContext(ctx)),
		ResumeSessionID: sess.CliSessionID, Port: e.ChiefListenPort(), Ephemeral: false, Timeout: turnTimeout,
		OnEvent: func(ev coordinator.ParsedEvent) { hub.ObserveEvent(turn.ID, ev) },
	})
	turnStartedAt, execRes, execErr := attempt.started, attempt.result, attempt.execErr
	parsed, parseErr := attempt.output, attempt.parseErr
	if rejectedFormat != nil {
		e.recordChiefTurnTelemetry(ctx, "chief", profileID, coordinator.TurnStatusFailed, rejectedFormat.result, rejectedFormat.parseErr, turnStartedAt.Sub(rejectedFormat.started))
	}
	cancelled := IsChiefTurnCancelled(turnCtx, execErr)
	if rejectedFormat == nil && execErr != nil && !cancelled && execRes.ResumeFailed && strings.TrimSpace(sess.CliSessionID) != "" {
		e.recordChiefTurnTelemetry(ctx, "chief", profileID, coordinator.TurnStatusFailed, execRes, execErr, time.Since(turnStartedAt))
		turnStartedAt = time.Now()
		sess, turn, execRes, execErr, cancelled = e.retryAfterResumeFailure(ctx, q, snap, sess, turn.ID, execRes, execErr, batch, kindsJSON, instruction, profileID, profile, workDir, turnTimeout)
		activeTurnID = turn.ID
		if execErr == nil && !cancelled {
			parsed, parseErr = coordinator.ParseChiefTurnOutput(execRes.Output)
		}
	}
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, execRes.RawOutput)
	if execErr != nil || cancelled {
		st, errMsg := coordinator.TurnStatusFailed, ""
		if execErr != nil {
			errMsg = execErr.Error()
		}
		if cancelled {
			st = coordinator.TurnStatusCancelled
			if strings.TrimSpace(errMsg) == "" {
				errMsg = context.Canceled.Error()
			}
		} else if execRes.TimedOut {
			st = coordinator.TurnStatusTimedOut
		}
		e.recordChiefTurnTelemetry(ctx, "chief", profileID, st, execRes, execErr, time.Since(turnStartedAt))
		return e.failChiefTurn(ctx, q, sess, turn.ID, st, rawBlobSHA, errMsg, snap.Rev)
	}
	if parseErr != nil {
		e.recordChiefTurnTelemetry(ctx, "chief", profileID, coordinator.TurnStatusFailed, execRes, parseErr, time.Since(turnStartedAt))
		sess, fin, cards, deferred, rejected, failErr := e.failChiefTurn(ctx, q, sess, turn.ID, coordinator.TurnStatusFailed, rawBlobSHA, parseErr.Error(), snap.Rev)
		e.maybeCompactChiefSessionAfterParseError(ctx, q, snap, sess, profileID, execRes)
		return sess, fin, cards, deferred, rejected, failErr
	}
	usage := execRes.Usage
	if rejectedFormat != nil && execRes.SessionID != "" && execRes.SessionID == rejectedFormat.result.SessionID {
		usage.InputTokens += rejectedFormat.result.Usage.InputTokens
		usage.OutputTokens += rejectedFormat.result.Usage.OutputTokens
	}
	if updated, rErr := q.CoordinatorChiefRecordSessionTurn(ctx, dbgen.CoordinatorChiefRecordSessionTurnParams{
		CliSessionID: execRes.SessionID, TokensInDelta: usage.InputTokens, TokensOutDelta: usage.OutputTokens, ID: sess.ID,
	}); rErr == nil {
		sess = updated
	} else {
		pgops.LogNonFatalErrf(rErr, "chief.record_session_turn(session=%d)", sess.ID)
	}
	cards, deferred, rejected, dedupeKeys := e.PersistActionCards(ctx, q, turn.ID, snap, parsed.ActionCards, coordinator.IntakeConfidentialityPublic)
	rejectedCards := len(rejected)
	finished, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID: turn.ID, Status: coordinator.TurnStatusCompleted, TurnSummary: parsed.TurnSummary, RawOutputBlobSha256: rawBlobSHA,
	})
	if err != nil {
		hub.FinishTurn(turn.ID, coordinator.TurnStatusFailed, "", err.Error())
		return sess, turn, cards, deferred, rejected, err
	}
	if parsed.JournalNote != nil {
		if jErr := e.recordChiefTurnJournalNote(ctx, q, finished.ID, parsed.JournalNote); jErr != nil {
			rejected = append(rejected, fmt.Sprintf("journal_note: %v", jErr))
		}
	}
	e.coalescer.RecordTurnCompleted(snap.StateDigest, dedupeKeys)
	e.recordChiefTurnTelemetry(ctx, "chief", profileID, coordinator.TurnStatusCompleted, execRes, nil, time.Since(turnStartedAt))
	sess = e.maybeCompactChiefSessionAfterTurn(ctx, q, snap, sess, profileID, execRes, parsed, rejectedCards)
	hub.FinishTurn(finished.ID, coordinator.TurnStatusCompleted, parsed.TurnSummary, "")
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: finished.ID, Private: true})
	return sess, finished, cards, deferred, rejected, nil
}

func (e *ChiefEngine) retryAfterResumeFailure(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	prevTurnID int64, prevRes coordinator.ChiefExecResult, prevErr error,
	batch coordinator.CoalescedBatch, kindsJSON []byte, instruction, profileID string, profile coordinator.RunnerProfile, workDir string, turnTimeout time.Duration,
) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, coordinator.ChiefExecResult, error, bool) {
	hub := e.streamHub()
	if prevTurnID > 0 {
		errMsg := "сбой --resume; выполняется повтор в чистой сессии"
		if prevErr != nil && strings.TrimSpace(prevErr.Error()) != "" {
			errMsg = prevErr.Error()
		}
		_, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
			ID: prevTurnID, Status: coordinator.TurnStatusFailed,
			RawOutputBlobSha256: e.storeRawOutputBestEffort(ctx, q, prevRes.RawOutput), ErrorMessage: errMsg,
		})
		pgops.LogNonFatalErrf(fErr, "chief.retry_finish_prev_turn(id=%d)", prevTurnID)
		hub.FinishTurn(prevTurnID, coordinator.TurnStatusFailed, "", errMsg)
		e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: prevTurnID, Private: true})
	}
	summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, "откат после сбоя --resume")
	_, closeErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{ID: sess.ID, Status: coordinator.SessionStatusFailed, CompactionSummary: summary})
	pgops.LogNonFatalErrf(closeErr, "chief.retry_close_session(id=%d)", sess.ID)
	freshSess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.ProjectKey(), ProfileID: profileID, CompactionSummary: summary})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, coordinator.ChiefExecResult{}, err, false
	}
	_, pktRaw, pktErr := coordinator.BuildChiefTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, PendingDecisions: snap.PendingDecisions, Journal: e.loadJournalContextForPacket(ctx, q), Friction: coord.FrictionContext(ctx, q, observability.ShortSkillSHA),
		IntentDrift: e.chiefPlanIntentDrift(ctx, snap.PendingDecisions),
		Safety:      snap.Safety, SessionHandoff: summary, Instruction: instruction, EphemeralIntake: false,
	})
	pgops.LogNonFatalErr("chief.retry_build_packet", pktErr)
	turn, insErr := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: freshSess.ID, TriggerBatchID: batch.BatchID + "-fallback", TriggerKinds: kindsJSON,
		TriggerRev: batch.TriggerRev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)), OperatorInstruction: coord.TruncateOperatorInstruction(instruction),
	})
	pgops.LogNonFatalErrf(insErr, "chief.retry_insert_turn(session=%d)", freshSess.ID)
	retryCtx, cancelRetry := context.WithCancel(ctx)
	defer cancelRetry()
	hub.BeginTurn(turn.ID, freshSess.ID, profileID, cancelRetry)
	res, runErr := e.resolveExecutor().ExecuteTurn(retryCtx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: workDir, Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, false, locale.FromContext(ctx)),
		ResumeSessionID: "", Port: e.ChiefListenPort(), Ephemeral: false, Timeout: turnTimeout,
		OnEvent: func(ev coordinator.ParsedEvent) { hub.ObserveEvent(turn.ID, ev) },
	})
	return freshSess, turn, res, runErr, IsChiefTurnCancelled(retryCtx, runErr)
}

func IsChiefTurnCancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

const ephemeralIntakeBatchLimit = 8

// runEphemeralIntakeTurn runs an isolated one-shot synthesis turn for new public IntakeBriefs
// without passing or updating coordinator_session.cli_session_id so the main session stays untainted.
func (e *ChiefEngine) runEphemeralIntakeTurn(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sessionID int64, requestedProfile string,
) (dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, bool) {
	sinceID, above := e.loadIntakeWatermarkState(ctx)
	items, hasMoreInDB, err := selectPendingIntakeBriefs(ctx, q, sinceID, above)
	if err != nil {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	if len(items) == 0 {
		if len(above) > 0 && e.commitIntakeWatermark(ctx, q, sinceID, nil, above) {
			e.scheduleRemainingIntakeTail(snap.Rev)
		}
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	now := time.Now().UTC()
	batch := coordinator.CoalescedBatch{
		BatchID: fmt.Sprintf("intake-eph-%d", now.UnixMilli()), Priority: coordinator.PriorityP2,
		TriggerKinds: []string{"intake_ready"}, TriggerRev: snap.Rev, StateDigest: snap.StateDigest,
		RawEventCount: len(items), FirstEventAt: now, FlushedAt: now,
	}
	pktRes, err := coordinator.BuildChiefIntakeTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, Safety: snap.Safety, EphemeralIntake: true,
		IntentDrift: e.chiefIntakeIntentDrift(ctx, items),
	}, items)
	if err != nil || pktRes.IncludedIntakeCount == 0 {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	pktRaw := pktRes.Raw
	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	pgops.LogNonFatalErr("chief.ephemeral_marshal_trigger_kinds", kErr)
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sessionID, TriggerBatchID: batch.BatchID, TriggerKinds: kindsJSON,
		TriggerRev: snap.Rev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)),
	})
	if err != nil {
		pgops.LogNonFatalErrf(err, "chief.ephemeral_insert_turn(session=%d)", sessionID)
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	profileID, profile := e.resolveChiefProfile(snap.ChiefSettings, requestedProfile)
	intakeStart := time.Now()
	execRes, execErr := e.resolveExecutor().ExecuteTurn(ctx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: e.ProjectWorkDir(),
		Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, true, locale.FromContext(ctx)), ResumeSessionID: "", Port: e.ChiefListenPort(), Ephemeral: true, Timeout: e.app.CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout(),
	})
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, execRes.RawOutput)
	if execErr != nil {
		e.recordChiefTurnTelemetry(ctx, "intake", profileID, coordinator.TurnStatusFailed, execRes, execErr, time.Since(intakeStart))
		fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{ID: turn.ID, Status: coordinator.TurnStatusFailed, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: execErr.Error()})
		pgops.LogNonFatalErrf(fErr, "chief.ephemeral_finish_failed_turn(id=%d)", turn.ID)
		return fin, nil, 0, nil, true
	}
	parsed, parseErr := coordinator.ParseIntakeTurnOutput(execRes.Output)
	if parseErr != nil {
		e.recordChiefTurnTelemetry(ctx, "intake", profileID, coordinator.TurnStatusFailed, execRes, parseErr, time.Since(intakeStart))
		fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{ID: turn.ID, Status: coordinator.TurnStatusFailed, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: parseErr.Error()})
		pgops.LogNonFatalErrf(fErr, "chief.ephemeral_finish_parse_err_turn(id=%d)", turn.ID)
		return fin, nil, 0, nil, true
	}
	e.recordChiefTurnTelemetry(ctx, "intake", profileID, coordinator.TurnStatusCompleted, execRes, nil, time.Since(intakeStart))
	cards, deferred, rejected, _ := e.PersistActionCards(ctx, q, turn.ID, snap, parsed.ActionCards, coordinator.IntakeConfidentialityPublic)
	fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID: turn.ID, Status: coordinator.TurnStatusCompleted, TurnSummary: parsed.TurnSummary, RawOutputBlobSha256: rawBlobSHA,
	})
	if fErr != nil {
		pgops.LogNonFatalErrf(fErr, "chief.ephemeral_finish_completed_turn(id=%d)", turn.ID)
		return fin, cards, deferred, rejected, true
	}
	handledIDs := slices.Clone(pktRes.IncludedIntakeJobIDs)
	for _, item := range items {
		if item.JobID <= pktRes.CursorJobID && !slices.Contains(handledIDs, item.JobID) {
			handledIDs = append(handledIDs, item.JobID)
		}
	}
	hasUnsynthesizedCompleted := e.commitIntakeWatermark(ctx, q, sinceID, handledIDs, above)
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: fin.ID, Private: true})
	if pktRes.HasMore || hasMoreInDB || hasUnsynthesizedCompleted {
		e.scheduleRemainingIntakeTail(snap.Rev)
	}
	return fin, cards, deferred, rejected, true
}

func parsePublicIntakeBrief(j dbgen.CoordinatorIntakeJob) (coordinator.ChiefIntakeBrief, bool) {
	if j.Confidentiality != coordinator.IntakeConfidentialityPublic || j.Integrity != coordinator.IntakeIntegrityUntrusted {
		return coordinator.ChiefIntakeBrief{}, false
	}
	var b coordinator.IntakeBrief
	if json.Unmarshal(j.IntakeBrief, &b) != nil || b.SourceBlobSHA256 == "" {
		return coordinator.ChiefIntakeBrief{}, false
	}
	return coordinator.ChiefIntakeBrief{JobID: j.ID, Brief: b}, true
}

func selectPendingIntakeBriefs(
	ctx context.Context, q *dbgen.Queries, sinceID int64, synthesizedAbove map[int64]struct{},
) ([]coordinator.ChiefIntakeBrief, bool, error) {
	fetchLimit := int32(ephemeralIntakeBatchLimit + len(synthesizedAbove) + 1)
	jobs, err := q.CoordinatorIntakeListPublicCompletedSince(ctx, dbgen.CoordinatorIntakeListPublicCompletedSinceParams{
		ID: sinceID, Limit: fetchLimit,
	})
	if err != nil || len(jobs) == 0 {
		return nil, false, err
	}
	items := make([]coordinator.ChiefIntakeBrief, 0, min(len(jobs), ephemeralIntakeBatchLimit))
	for _, j := range jobs {
		if _, done := synthesizedAbove[j.ID]; done {
			continue
		}
		item, ok := parsePublicIntakeBrief(j)
		if !ok {
			continue
		}
		if len(items) >= ephemeralIntakeBatchLimit {
			return items, true, nil
		}
		items = append(items, item)
	}
	return items, false, nil
}

func minInFlightPublicIntakeID(ctx context.Context, q *dbgen.Queries, sinceID int64) (int64, error) {
	var minID int64
	for _, st := range publicInFlightIntakeStatuses {
		rows, err := q.CoordinatorIntakeListJobs(ctx, dbgen.CoordinatorIntakeListJobsParams{
			StatusFilter: st, IncludePrivate: false, RowLimit: intakeInFlightScanLimit,
		})
		if err != nil {
			return 0, err
		}
		for _, r := range rows {
			if r.ID > sinceID && (minID == 0 || r.ID < minID) {
				minID = r.ID
			}
		}
		if int32(len(rows)) >= intakeInFlightScanLimit && rows[len(rows)-1].ID > sinceID {
			return sinceID + 1, nil
		}
	}
	return minID, nil
}

func minUnsynthesizedPublicCompletedID(
	ctx context.Context, q *dbgen.Queries, sinceID int64, covered map[int64]struct{},
) (int64, error) {
	rows, err := q.CoordinatorIntakeListPublicCompletedSince(ctx, dbgen.CoordinatorIntakeListPublicCompletedSinceParams{
		ID: sinceID, Limit: int32(len(covered) + ephemeralIntakeBatchLimit + 1),
	})
	if err != nil {
		return 0, err
	}
	for _, j := range rows {
		if _, done := covered[j.ID]; done {
			continue
		}
		if _, ok := parsePublicIntakeBrief(j); ok {
			return j.ID, nil
		}
	}
	return 0, nil
}

func (e *ChiefEngine) commitIntakeWatermark(
	ctx context.Context, q *dbgen.Queries, sinceID int64, handledIDs []int64, above map[int64]struct{},
) bool {
	covered := make(map[int64]struct{}, len(above)+len(handledIDs))
	for id := range above {
		if id > sinceID {
			covered[id] = struct{}{}
		}
	}
	for _, id := range handledIDs {
		if id > sinceID {
			covered[id] = struct{}{}
		}
	}
	minInFlight, inFlightErr := minInFlightPublicIntakeID(ctx, q, sinceID)
	minCompletedGap, gapErr := minUnsynthesizedPublicCompletedID(ctx, q, sinceID, covered)
	if inFlightErr != nil || gapErr != nil {
		e.storeIntakeWatermarkState(sinceID, covered)
		return minCompletedGap > 0
	}
	blockingID := minInFlight
	if minCompletedGap > 0 && (blockingID == 0 || minCompletedGap < blockingID) {
		blockingID = minCompletedGap
	}
	newWatermark, remaining := ComputeSafeIntakeWatermark(sinceID, handledIDs, above, blockingID)
	if newWatermark > sinceID {
		persisted := e.app.IntakeEngine().advanceLastSynthesizedIntakeID(ctx, newWatermark)
		if persisted > newWatermark {
			newWatermark = persisted
		}
	}
	e.storeIntakeWatermarkState(newWatermark, remaining)
	return minCompletedGap > 0
}

func (e *ChiefEngine) scheduleRemainingIntakeTail(rev int64) {
	if e.coalescer != nil {
		e.coalescer.SetLastProcessedDigest("")
		e.coalescer.Push(coordinator.CoalescerEvent{Kind: "intake_ready", Rev: rev})
	}
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "intake_ready", Private: false})
}

func (e *ChiefEngine) failChiefTurn(ctx context.Context, q *dbgen.Queries, sess dbgen.CoordinatorSession, turnID int64, status, rawBlobSHA, msg string, rev int64) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, error) {
	dbCtx := ctx
	var cancel context.CancelFunc
	if dbCtx == nil {
		dbCtx = context.Background()
	} else if dbCtx.Err() != nil {
		dbCtx, cancel = context.WithTimeout(context.WithoutCancel(dbCtx), 3*time.Second)
		defer cancel()
	}
	fin, fErr := q.CoordinatorChiefFinishTurn(dbCtx, dbgen.CoordinatorChiefFinishTurnParams{ID: turnID, Status: status, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: msg})
	pgops.LogNonFatalErrf(fErr, "chief.fail_turn(id=%d)", turnID)
	e.streamHub().FinishTurn(turnID, status, "", msg)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_turn", Request: turnID, Private: true})
	return sess, fin, nil, 0, nil, deskkit.Problem(msg)
}

func (e *ChiefEngine) resolveExecutor() coordinator.ChiefExecutor {
	e.mu.RLock()
	exec := e.executor
	e.mu.RUnlock()
	if exec == nil {
		return coordinator.ChiefCLIExecutor{}
	}
	return exec
}

func (e *ChiefEngine) resolveChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile) {
	coord := e.app.CoordinatorEngine()
	coord.mu.RLock()
	cfg, look := coord.runnersCfg, coord.lookPath
	coord.mu.RUnlock()
	if strings.TrimSpace(requested) == "" {
		requested = cs.ChiefProfile
	}
	if id, prof, ok := coordinator.ResolveProfile(cfg, requested, look); ok {
		return id, prof
	}
	return "claude", coordinator.BuiltinPresets()["claude"]
}

func ExtractListenPort(src any) string {
	if src == nil {
		return ""
	}
	if lp, ok := src.(interface{ ListenPort() string }); ok {
		if p := strings.TrimSpace(lp.ListenPort()); p != "" {
			return p
		}
	}
	return ""
}

func (e *ChiefEngine) ChiefListenPort() string {
	if e == nil || e.app == nil {
		return ""
	}
	return ExtractListenPort(e.app)
}

func (e *ChiefEngine) ProjectWorkDir() string {
	if e.app == nil {
		return ""
	}
	if r, ok := e.app.Repos[e.app.Project]; ok && strings.TrimSpace(r.Path) != "" {
		return r.Path
	}
	return e.app.AuthRoot
}

func (e *ChiefEngine) storeRawOutputBestEffort(ctx context.Context, q *dbgen.Queries, raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	sha, err := sanitizeAndStoreIntakeBlob(ctx, q, raw)
	pgops.LogNonFatalErr("chief.store_raw_output_blob", err)
	return sha
}

func (e *ChiefEngine) maybeRunEphemeralIntake(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sessionID int64, req CoordinatorChiefWakeRequest,
) (dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, bool) {
	if req.skipIntake {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	return e.runEphemeralIntakeTurn(ctx, q, snap, sessionID, req.ProfileID)
}

func (e *ChiefEngine) recordChiefTurnTelemetry(
	ctx context.Context, actorKind, profileID, status string,
	res coordinator.ChiefExecResult, turnErr error, dur time.Duration,
) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return
	}
	dbCtx, cancel := boundedTelemetryContext(ctx)
	defer cancel()
	u := res.Usage
	hasUsage := u.InputTokens > 0 || u.OutputTokens > 0 || u.CachedTokens > 0 || u.ThinkingTokens > 0 || u.CostUSD > 0
	telStatus := "unreported"
	switch {
	case hasUsage && turnErr == nil:
		telStatus = "complete"
	case hasUsage:
		telStatus = "partial"
	case status == coordinator.TurnStatusCancelled:
		telStatus = "interrupted"
	}
	_, _ = metricsdb.New(e.app.DB).MetricsInsertRunTelemetry(dbCtx, metricsdb.MetricsInsertRunTelemetryParams{
		RunID:               0,
		TaskID:              "",
		Part:                "",
		Model:               firstNonEmptyString(u.Model, profileID),
		TokensIn:            max(u.InputTokens, 0),
		TokensOut:           max(u.OutputTokens, 0),
		CachedTokens:        max(u.CachedTokens, 0),
		CacheCreationTokens: max(u.CacheCreationTokens, 0),
		DurationMs:          max(dur.Milliseconds(), 0),
		CostUsd:             max(u.CostUSD, 0),
		DispatchID:          0,
		RunnerProfile:       strings.TrimSpace(profileID),
		SkillSha:            CurrentSkillSHA(),
		Status:              strings.TrimSpace(status),
		ActorKind:           actorKind,
		ThinkingTokens:      max(u.ThinkingTokens, 0),
		TelemetryStatus:     telStatus,
		Ledger:              marshalRunLedgerJSON(res.Ledger, 0, false),
	})
}

func (e *ChiefEngine) maybeCompactChiefSessionAfterTurn(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	profileID string, execRes coordinator.ChiefExecResult, parsed coordinator.ChiefTurnOutput, rejectedCards int,
) dbgen.CoordinatorSession {
	rotState := coordinator.ChiefRotState{
		RejectedCards:       rejectedCards,
		TotalCards:          len(parsed.ActionCards),
		DeniedActions:       execRes.Ledger.DeniedActions,
		IdenticalToolLoops:  execRes.Ledger.Rot.IdenticalLoops,
		StepInputTokens:     max(execRes.Ledger.Rot.StepInputTokens, execRes.Usage.StepInputTokens),
		ContextWindowTokens: defaultContextWindowTokens(profileID, execRes.Usage.Model),
	}
	ok, reason := coordinator.ShouldCompactSessionWithRot(
		int(sess.TurnCount),
		int(snap.ChiefSettings.MaxTurnsPerSession),
		int(sess.TokensIn+sess.TokensOut),
		int(coordinator.DefaultChiefMaxTokens),
		rotState,
	)
	if !ok {
		return sess
	}
	note := parsed.TurnSummary
	if r := strings.TrimSpace(reason); r != "" {
		if strings.TrimSpace(note) != "" {
			note += " (" + r + ")"
		} else {
			note = r
		}
	}
	summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, note)
	compacted, cErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{
		ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary,
	})
	if cErr != nil {
		pgops.LogNonFatalErrf(cErr, "chief.compact_session(id=%d)", sess.ID)
		return sess
	}
	return compacted
}

func (e *ChiefEngine) maybeCompactChiefSessionAfterParseError(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	profileID string, res coordinator.ChiefExecResult,
) {
	if q == nil || sess.ID <= 0 {
		return
	}
	turns, err := q.CoordinatorChiefListTurnsBySession(ctx, dbgen.CoordinatorChiefListTurnsBySessionParams{
		SessionID: sess.ID, Limit: 6,
	})
	if err != nil {
		return
	}
	var consecutive int
	for _, t := range turns {
		if t.Status != coordinator.TurnStatusFailed {
			break
		}
		consecutive++
	}
	rotState := coordinator.ChiefRotState{
		ConsecutiveParseErrors: consecutive,
		DeniedActions:          res.Ledger.DeniedActions,
		IdenticalToolLoops:     res.Ledger.Rot.IdenticalLoops,
		StepInputTokens:        max(res.Ledger.Rot.StepInputTokens, res.Usage.StepInputTokens),
		ContextWindowTokens:    defaultContextWindowTokens(profileID, res.Usage.Model),
	}
	if ok, reason := coordinator.ShouldCompactSessionWithRot(
		int(sess.TurnCount),
		int(snap.ChiefSettings.MaxTurnsPerSession),
		int(sess.TokensIn+sess.TokensOut),
		int(coordinator.DefaultChiefMaxTokens),
		rotState,
	); ok {
		summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, reason)
		_, cErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{
			ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary,
		})
		pgops.LogNonFatalErrf(cErr, "chief.compact_session_parse_err(id=%d)", sess.ID)
	}
}

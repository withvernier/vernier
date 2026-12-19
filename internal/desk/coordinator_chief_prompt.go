package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/observability"
)

func (e *deskChiefEngine) executeMainTurn(
	ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, sess dbgen.CoordinatorSession,
	batch coordinator.CoalescedBatch, instruction, requestedProfile string,
) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, error) {
	profileID, profile := e.resolveChiefProfile(snap.ChiefSettings, requestedProfile)
	journalCtx := e.loadJournalContextForPacket(ctx, q)
	_, pktRaw, err := coordinator.BuildChiefTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, PendingDecisions: snap.PendingDecisions, Journal: journalCtx, Friction: coord.FrictionContext(ctx, q, observability.ShortSkillSHA),
		Safety: snap.Safety, SessionHandoff: sess.CompactionSummary, Instruction: instruction, EphemeralIntake: false,
	})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, nil, 0, nil, err
	}
	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	logNonFatalErr("chief.marshal_trigger_kinds", kErr)
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sess.ID, TriggerBatchID: batch.BatchID, TriggerKinds: kindsJSON,
		TriggerRev: batch.TriggerRev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)), OperatorInstruction: coord.TruncateOperatorInstruction(instruction),
	})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, nil, 0, nil, err
	}
	e.app.publishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: turn.ID, Private: true})

	exec, workDir, turnTimeout := e.resolveExecutor(), e.projectWorkDir(), e.app.coordinatorEngine().executionConfig().ChiefTurnTimeout(batch, instruction)
	hub := e.streamHub()
	turnCtx, cancelTurn := context.WithCancel(ctx)
	hub.BeginTurn(turn.ID, sess.ID, profileID, cancelTurn)
	activeTurnID := turn.ID
	defer func() {
		cancelTurn()
		hub.FinishTurn(activeTurnID, coordinator.TurnStatusFailed, "", "turn interrupted")
	}()
	execRes, execErr := exec.ExecuteTurn(turnCtx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: workDir, Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, false, locale.FromContext(ctx)),
		ResumeSessionID: sess.CliSessionID, Port: e.chiefListenPort(), Ephemeral: false, Timeout: turnTimeout,
		OnEvent: func(ev coordinator.ParsedEvent) { hub.ObserveEvent(turn.ID, ev) },
	})
	cancelled := isChiefTurnCancelled(turnCtx, execErr)
	if execErr != nil && !cancelled && execRes.ResumeFailed && strings.TrimSpace(sess.CliSessionID) != "" {
		sess, turn, execRes, execErr, cancelled = e.retryAfterResumeFailure(ctx, q, snap, sess, turn.ID, execRes, execErr, batch, kindsJSON, instruction, profileID, profile, workDir, turnTimeout)
		activeTurnID = turn.ID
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
		return e.failChiefTurn(ctx, q, sess, turn.ID, st, rawBlobSHA, errMsg, snap.Rev)
	}
	parsed, parseErr := coordinator.ParseChiefTurnOutput(execRes.Output)
	if parseErr != nil {
		return e.failChiefTurn(ctx, q, sess, turn.ID, coordinator.TurnStatusFailed, rawBlobSHA, parseErr.Error(), snap.Rev)
	}
	if updated, rErr := q.CoordinatorChiefRecordSessionTurn(ctx, dbgen.CoordinatorChiefRecordSessionTurnParams{
		CliSessionID: execRes.SessionID, TokensInDelta: execRes.Usage.InputTokens, TokensOutDelta: execRes.Usage.OutputTokens, ID: sess.ID,
	}); rErr == nil {
		sess = updated
	} else {
		logNonFatalErrf(rErr, "chief.record_session_turn(session=%d)", sess.ID)
	}
	cards, deferred, rejected, dedupeKeys := e.persistActionCards(ctx, q, turn.ID, snap, parsed.ActionCards, coordinator.IntakeConfidentialityPublic)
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
	if ok, _ := coordinator.ShouldCompactSession(int(sess.TurnCount), int(snap.ChiefSettings.MaxTurnsPerSession), sess.TokensIn, sess.TokensOut, coordinator.DefaultChiefMaxTokens); ok {
		summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, parsed.TurnSummary)
		if compacted, cErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary}); cErr == nil {
			sess = compacted
		} else {
			logNonFatalErrf(cErr, "chief.compact_session(id=%d)", sess.ID)
		}
	}
	hub.FinishTurn(finished.ID, coordinator.TurnStatusCompleted, parsed.TurnSummary, "")
	e.app.publishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: finished.ID, Private: true})
	return sess, finished, cards, deferred, rejected, nil
}

func (e *deskChiefEngine) retryAfterResumeFailure(
	ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, sess dbgen.CoordinatorSession,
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
		logNonFatalErrf(fErr, "chief.retry_finish_prev_turn(id=%d)", prevTurnID)
		hub.FinishTurn(prevTurnID, coordinator.TurnStatusFailed, "", errMsg)
		e.app.publishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: prevTurnID, Private: true})
	}
	summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, "откат после сбоя --resume")
	_, closeErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{ID: sess.ID, Status: coordinator.SessionStatusFailed, CompactionSummary: summary})
	logNonFatalErrf(closeErr, "chief.retry_close_session(id=%d)", sess.ID)
	freshSess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.projectKey(), ProfileID: profileID, CompactionSummary: summary})
	if err != nil {
		return sess, dbgen.CoordinatorTurn{}, coordinator.ChiefExecResult{}, err, false
	}
	_, pktRaw, pktErr := coordinator.BuildChiefTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, PendingDecisions: snap.PendingDecisions, Journal: e.loadJournalContextForPacket(ctx, q), Friction: coord.FrictionContext(ctx, q, observability.ShortSkillSHA),
		Safety: snap.Safety, SessionHandoff: summary, Instruction: instruction, EphemeralIntake: false,
	})
	logNonFatalErr("chief.retry_build_packet", pktErr)
	turn, insErr := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: freshSess.ID, TriggerBatchID: batch.BatchID + "-fallback", TriggerKinds: kindsJSON,
		TriggerRev: batch.TriggerRev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)), OperatorInstruction: coord.TruncateOperatorInstruction(instruction),
	})
	logNonFatalErrf(insErr, "chief.retry_insert_turn(session=%d)", freshSess.ID)
	retryCtx, cancelRetry := context.WithCancel(ctx)
	defer cancelRetry()
	hub.BeginTurn(turn.ID, freshSess.ID, profileID, cancelRetry)
	res, runErr := e.resolveExecutor().ExecuteTurn(retryCtx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: workDir, Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, false, locale.FromContext(ctx)),
		ResumeSessionID: "", Port: e.chiefListenPort(), Ephemeral: false, Timeout: turnTimeout,
		OnEvent: func(ev coordinator.ParsedEvent) { hub.ObserveEvent(turn.ID, ev) },
	})
	return freshSess, turn, res, runErr, isChiefTurnCancelled(retryCtx, runErr)
}

func isChiefTurnCancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

// runEphemeralIntakeTurn runs an isolated one-shot synthesis turn for new public IntakeBriefs
// without passing or updating coordinator_session.cli_session_id so the main session stays untainted.
func (e *deskChiefEngine) runEphemeralIntakeTurn(
	ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, sessionID int64, requestedProfile string,
) (dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, bool) {
	e.mu.RLock()
	sinceID := e.lastIntakeID
	e.mu.RUnlock()
	if persisted := e.app.intakeEngine().lastSynthesizedIntakeID(ctx); persisted > sinceID {
		sinceID = persisted
	}
	jobs, err := q.CoordinatorIntakeListPublicCompletedSince(ctx, dbgen.CoordinatorIntakeListPublicCompletedSinceParams{ID: sinceID, Limit: 8})
	if err != nil || len(jobs) == 0 {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	briefs, maxJobID := make([]coordinator.IntakeBrief, 0, len(jobs)), sinceID
	for _, j := range jobs {
		maxJobID = max(maxJobID, j.ID)
		if j.Confidentiality == coordinator.IntakeConfidentialityPublic && j.Integrity == coordinator.IntakeIntegrityUntrusted {
			var b coordinator.IntakeBrief
			if json.Unmarshal(j.IntakeBrief, &b) == nil && b.SourceBlobSHA256 != "" {
				briefs = append(briefs, b)
			}
		}
	}
	if len(briefs) == 0 {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	now := time.Now().UTC()
	batch := coordinator.CoalescedBatch{
		BatchID: fmt.Sprintf("intake-eph-%d", now.UnixMilli()), Priority: coordinator.PriorityP2,
		TriggerKinds: []string{"intake_ready"}, TriggerRev: snap.Rev, StateDigest: snap.StateDigest,
		RawEventCount: len(briefs), FirstEventAt: now, FlushedAt: now,
	}
	_, pktRaw, err := coordinator.BuildChiefTurnPacket(coordinator.ChiefPacketInput{
		Batch: batch, Schedule: snap.Schedule, OpenCards: snap.OpenCards, IntakeBriefs: briefs, Safety: snap.Safety, EphemeralIntake: true,
	})
	if err != nil {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	logNonFatalErr("chief.ephemeral_marshal_trigger_kinds", kErr)
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sessionID, TriggerBatchID: batch.BatchID, TriggerKinds: kindsJSON,
		TriggerRev: snap.Rev, InputDigest: snap.StateDigest, PacketBytes: int32(len(pktRaw)),
	})
	if err != nil {
		logNonFatalErrf(err, "chief.ephemeral_insert_turn(session=%d)", sessionID)
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	profileID, profile := e.resolveChiefProfile(snap.ChiefSettings, requestedProfile)
	execRes, execErr := e.resolveExecutor().ExecuteTurn(ctx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: e.projectWorkDir(),
		Prompt: coordinator.BuildChiefPromptForLocale(pktRaw, true, locale.FromContext(ctx)), ResumeSessionID: "", Port: e.chiefListenPort(), Ephemeral: true, Timeout: e.app.coordinatorEngine().executionConfig().ChiefExecutionTimeout(),
	})
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, execRes.RawOutput)
	if execErr != nil {
		fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{ID: turn.ID, Status: coordinator.TurnStatusFailed, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: execErr.Error()})
		logNonFatalErrf(fErr, "chief.ephemeral_finish_failed_turn(id=%d)", turn.ID)
		return fin, nil, 0, nil, true
	}
	parsed, parseErr := coordinator.ParseIntakeTurnOutput(execRes.Output)
	if parseErr != nil {
		fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{ID: turn.ID, Status: coordinator.TurnStatusFailed, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: parseErr.Error()})
		logNonFatalErrf(fErr, "chief.ephemeral_finish_parse_err_turn(id=%d)", turn.ID)
		return fin, nil, 0, nil, true
	}
	cards, deferred, rejected, _ := e.persistActionCards(ctx, q, turn.ID, snap, parsed.ActionCards, coordinator.IntakeConfidentialityPublic)
	fin, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID: turn.ID, Status: coordinator.TurnStatusCompleted, TurnSummary: parsed.TurnSummary, RawOutputBlobSha256: rawBlobSHA,
	})
	logNonFatalErrf(fErr, "chief.ephemeral_finish_completed_turn(id=%d)", turn.ID)
	persisted := e.app.intakeEngine().advanceLastSynthesizedIntakeID(ctx, maxJobID)
	e.mu.Lock()
	e.lastIntakeID = max(e.lastIntakeID, max(maxJobID, persisted))
	e.mu.Unlock()
	e.app.publishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: fin.ID, Private: true})
	return fin, cards, deferred, rejected, true
}

func (e *deskChiefEngine) failChiefTurn(ctx context.Context, q *dbgen.Queries, sess dbgen.CoordinatorSession, turnID int64, status, rawBlobSHA, msg string, rev int64) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, error) {
	dbCtx := ctx
	var cancel context.CancelFunc
	if dbCtx == nil {
		dbCtx = context.Background()
	} else if dbCtx.Err() != nil {
		dbCtx, cancel = context.WithTimeout(context.WithoutCancel(dbCtx), 3*time.Second)
		defer cancel()
	}
	fin, fErr := q.CoordinatorChiefFinishTurn(dbCtx, dbgen.CoordinatorChiefFinishTurnParams{ID: turnID, Status: status, RawOutputBlobSha256: rawBlobSHA, ErrorMessage: msg})
	logNonFatalErrf(fErr, "chief.fail_turn(id=%d)", turnID)
	e.streamHub().FinishTurn(turnID, status, "", msg)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_turn", Request: turnID, Private: true})
	return sess, fin, nil, 0, nil, problem(msg)
}

func (e *deskChiefEngine) resolveExecutor() coordinator.ChiefExecutor {
	e.mu.RLock()
	exec := e.executor
	e.mu.RUnlock()
	if exec == nil {
		return coordinator.ChiefCLIExecutor{}
	}
	return exec
}

func (e *deskChiefEngine) resolveChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile) {
	coord := e.app.coordinatorEngine()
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

func extractListenPort(src any) string {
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

func (e *deskChiefEngine) chiefListenPort() string {
	if e == nil || e.app == nil {
		return ""
	}
	return extractListenPort(e.app)
}

func (e *deskChiefEngine) projectWorkDir() string {
	if e.app == nil {
		return ""
	}
	if r, ok := e.app.repos[e.app.project]; ok && strings.TrimSpace(r.Path) != "" {
		return r.Path
	}
	return e.app.authRoot
}

func (e *deskChiefEngine) storeRawOutputBestEffort(ctx context.Context, q *dbgen.Queries, raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	sha, err := sanitizeAndStoreIntakeBlob(ctx, q, raw)
	logNonFatalErr("chief.store_raw_output_blob", err)
	return sha
}

func (e *deskChiefEngine) maybeRunEphemeralIntake(
	ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, sessionID int64, req CoordinatorChiefWakeRequest,
) (dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, bool) {
	if req.skipIntake {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	return e.runEphemeralIntakeTurn(ctx, q, snap, sessionID, req.ProfileID)
}

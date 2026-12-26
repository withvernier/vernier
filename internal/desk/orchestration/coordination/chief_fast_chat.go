package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/pgops"
)

const (
	fastChatActorKind        = "chief"
	fastChatRecentQueryLimit = 6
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

func (e *ChiefEngine) resolveFastChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow) (string, coordinator.RunnerProfile) {
	coordEngine := e.app.CoordinatorEngine()
	coordEngine.mu.RLock()
	cfg, look := coordEngine.runnersCfg, coordEngine.lookPath
	coordEngine.mu.RUnlock()
	if id, prof, ok := coordinator.ResolveFastChatProfile(cfg, cs.ChiefProfile, look); ok {
		return id, prof
	}
	return e.resolveChiefProfile(cs, "")
}

func (e *ChiefEngine) loadRecentFastChatTurns(
	ctx context.Context, q *dbgen.Queries, sessionID int64,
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
		Safety:           snap.Safety,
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
	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	pgops.LogNonFatalErr("chief.fast_chat_marshal_trigger_kinds", kErr)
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
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: turn.ID, Private: true})

	fastProfileID, fastProfile := e.resolveFastChiefProfile(snap.ChiefSettings)
	hub := e.streamHub()
	turnCtx, cancelTurn := context.WithCancel(ctx)
	hub.BeginTurn(turn.ID, sess.ID, fastProfileID, cancelTurn)
	defer func() {
		cancelTurn()
		hub.FinishTurn(turn.ID, coordinator.TurnStatusFailed, "", "turn interrupted")
	}()

	startedAt := time.Now()
	execRes, execErr := e.resolveExecutor().ExecuteTurn(turnCtx, coordinator.ChiefExecRequest{
		ProfileID:       fastProfileID,
		Profile:         fastProfile,
		WorkDir:         e.ProjectWorkDir(),
		Prompt:          prompt,
		ResumeSessionID: "",
		Port:            e.ChiefListenPort(),
		Ephemeral:       true,
		Timeout:         coordinator.DefaultChiefFastChatTimeout,
		OnEvent:         func(ev coordinator.ParsedEvent) { hub.ObserveEvent(turn.ID, ev) },
	})
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, execRes.RawOutput)
	cancelled := IsChiefTurnCancelled(turnCtx, execErr)
	if cancelled {
		st, errMsg := chiefTurnFailureStatusAndMessage(execErr, true, execRes.TimedOut)
		e.recordChiefTurnTelemetry(ctx, fastChatActorKind, fastProfileID, st, execRes, execErr, time.Since(startedAt))
		_, fin, _, _, _, failErr := e.failChiefTurn(ctx, q, sess, turn.ID, st, rawBlobSHA, errMsg, snap.Rev)
		return fin, false, failErr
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
		e.finishFastChatTurnFallback(ctx, q, turn.ID, st, rawBlobSHA, errMsg, snap.Rev)
		return dbgen.CoordinatorTurn{}, true, nil
	}

	e.recordChiefTurnTelemetry(ctx, fastChatActorKind, fastProfileID, coordinator.TurnStatusCompleted, execRes, nil, time.Since(startedAt))
	finished, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID:                  turn.ID,
		Status:              coordinator.TurnStatusCompleted,
		TurnSummary:         replyText,
		RawOutputBlobSha256: rawBlobSHA,
	})
	if err != nil {
		hub.FinishTurn(turn.ID, coordinator.TurnStatusFailed, "", err.Error())
		return turn, false, err
	}
	hub.FinishTurn(finished.ID, coordinator.TurnStatusCompleted, replyText, "")
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: finished.ID, Private: true})
	return finished, false, nil
}

func (e *ChiefEngine) finishFastChatTurnFallback(
	ctx context.Context, q *dbgen.Queries, turnID int64, status, rawBlobSHA, msg string, rev int64,
) {
	dbCtx := ctx
	var cancel context.CancelFunc
	if dbCtx == nil {
		dbCtx = context.Background()
	} else if dbCtx.Err() != nil {
		dbCtx, cancel = context.WithTimeout(context.WithoutCancel(dbCtx), 3*time.Second)
		defer cancel()
	}
	_, fErr := q.CoordinatorChiefFinishTurn(dbCtx, dbgen.CoordinatorChiefFinishTurnParams{
		ID:                  turnID,
		Status:              status,
		RawOutputBlobSha256: rawBlobSHA,
		ErrorMessage:        msg,
	})
	pgops.LogNonFatalErrf(fErr, "chief.fast_chat_finish_failed(id=%d)", turnID)
	e.streamHub().FinishTurn(turnID, status, "", msg)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_turn", Request: turnID, Private: true})
}

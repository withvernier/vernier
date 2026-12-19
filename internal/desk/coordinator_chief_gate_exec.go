package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
)

func (e *deskChiefEngine) maybeAutoExecuteGateDecisionCard(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard,
) dbgen.CoordinatorActionCard {
	if card.Kind != coordinator.CardKindGateDecision || card.Status != coordinator.CardStatusPending {
		return card
	}
	cfg, _, ok := loadAutonomySettingsWithChief(ctx, q)
	if !ok {
		return card
	}
	var p coordinator.GateDecisionPayload
	if err := json.Unmarshal(card.ProposedAction, &p); err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Некорректный proposed_action в gate_decision")
	}
	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case coordinator.GateActionAnswerQ:
		return e.autoExecuteGateA1Answer(ctx, q, cfg, card, p)
	case coordinator.GateActionAcceptProp:
		return e.autoExecuteGateA1Proposal(ctx, q, cfg, card, p)
	case coordinator.GateActionApprovePlan:
		return e.autoExecuteGateA2Plan(ctx, q, cfg, card, p)
	case coordinator.GateActionApproveSubmit:
		return e.autoExecuteGateA2Submit(ctx, q, cfg, card, p)
	case coordinator.GateActionMergeResult:
		return e.autoExecuteGateA4Merge(ctx, q, cfg, card, p)
	default:
		return e.leaveGateCardPending(ctx, q, card, "Неизвестное действие в gate_decision")
	}
}

func (e *deskChiefEngine) leaveGateCardPending(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, note string,
) dbgen.CoordinatorActionCard {
	if updated, err := q.CoordinatorCardSetDecisionNote(ctx, dbgen.CoordinatorCardSetDecisionNoteParams{
		ID:           card.ID,
		DecisionNote: note,
	}); err == nil {
		return updated
	}
	return card
}

func (e *deskChiefEngine) markGateCardAutoExecuted(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, note string,
) dbgen.CoordinatorActionCard {
	if updated, err := q.CoordinatorCardMarkAutoExecuted(ctx, dbgen.CoordinatorCardMarkAutoExecutedParams{
		ID:           card.ID,
		DecidedBy:    AutonomyActorCoordinator,
		DecisionNote: note,
	}); err == nil {
		return updated
	}
	return card
}

func (e *deskChiefEngine) recordChiefGateAudit(
	ctx context.Context, q *dbgen.Queries,
	cardID int64, taskID, taskKey, partKey string, planRev int, reqID int64,
	stage, action, sha, srcBranch, tgtBranch, mode string, risk reviewpolicy.RiskTier,
	dec AutonomyDecision, followedRec *bool,
) {
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	row, err := q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
		TaskID: taskID, TaskKey: taskKey, PartKey: partKey, PlanVersion: int32(planRev), RequestID: reqID,
		Stage: stage, Action: action, ActorID: AutonomyActorCoordinator, AutonomyMode: mode, RiskTier: string(risk),
		AuditSampled: dec.AuditSampled, CommitSha: sha, SourceBranch: srcBranch, TargetBranch: tgtBranch,
		Status: "recorded", Reason: dec.Reason, GateSnapshot: snapJSON, CardID: cardID, FollowedRecommendation: followedRec,
	})
	if err == nil {
		e.app.autonomyEngine().publishEvent(ctx, q, taskID, row.ID)
	}
}

func (e *deskChiefEngine) autoExecuteGateA1Answer(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	qCtx, err := q.AutonomyGetQuestionContext(ctx, p.LetterID)
	if err != nil || qCtx.Private || qCtx.Answer != "" || qCtx.PlanRev != qCtx.CurrentPlanRev {
		return e.leaveGateCardPending(ctx, q, card, "Вопрос недоступен или уже закрыт")
	}
	ans := strings.TrimSpace(p.Answer)
	ansValid := slices.Contains(qCtx.Options, ans)
	var followedRec *bool
	if strings.TrimSpace(qCtx.RecommendedOption) != "" {
		f := ans == qCtx.RecommendedOption
		followedRec = &f
	}
	paths := loadTaskPlanPathsFlat(ctx, q, qCtx.TaskID)
	risk := reviewpolicy.RiskLow
	if len(paths) > 0 {
		risk = reviewpolicy.AssessRiskWithPolicy(paths, 0, e.app.loadActivePolicy()).Tier
	}
	tainted, _ := q.AutonomyHasTaskTaint(ctx, dbgen.AutonomyHasTaskTaintParams{TaskID: qCtx.TaskID, RunID: 0})
	untrusted := qCtx.Imported || !strings.EqualFold(qCtx.Integrity, "trusted")
	taskKey := fmt.Sprintf("VRN-%d", qCtx.TaskNumber)
	in := AutonomyGateInput{
		Stage: "A1", ItemKind: "ask", TaskID: qCtx.TaskID, TaskKey: taskKey, PlanVersion: int(qCtx.PlanRev),
		LetterID: qCtx.LetterID, Risk: risk, Paths: paths, Tainted: tainted, SourceUntrusted: untrusted,
		CoordinatorActor: true, Answer: ans, AnswerValid: &ansValid,
	}
	dec := EvaluateAutonomyGate(cfg, in)
	if !dec.Allowed {
		action := "escalated"
		if dec.AuditSampled {
			action = "audit_sample"
		}
		e.recordChiefGateAudit(ctx, q, card.ID, qCtx.TaskID, taskKey, "", int(qCtx.PlanRev), 0, "A1", action, "", "", "", cfg.AutonomyMode, risk, dec, followedRec)
		return e.leaveGateCardPending(ctx, q, card, dec.Reason)
	}
	if _, err := e.applyDeskCmd(ctx, q, Command{Action: "answer", ID: qCtx.LetterID, Answer: ans, Sender: AutonomyActorCoordinator}); err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось применить ответ A1: "+err.Error())
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, dec.Reason)
	e.recordChiefGateAudit(ctx, q, card.ID, qCtx.TaskID, taskKey, "", int(qCtx.PlanRev), 0, "A1", "auto_answer", "", "", "", cfg.AutonomyMode, risk, dec, followedRec)
	return updated
}

func (e *deskChiefEngine) autoExecuteGateA1Proposal(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	prop, err := q.AutonomyGetProposalContext(ctx, p.LetterID)
	if err != nil || prop.Private || prop.Status != "pending" || prop.IsQuestion || prop.IsCritical {
		return e.leaveGateCardPending(ctx, q, card, "Предложение недоступно или уже обработано")
	}
	untrusted := prop.Imported || !strings.EqualFold(prop.Integrity, "trusted")
	tainted := coord.HasActiveTaintFailClosed(ctx, q)
	in := AutonomyGateInput{
		Stage: "A1", ItemKind: "proposal", TaskID: fmt.Sprintf("letter:%d", prop.ID), PlanVersion: 1,
		LetterID: prop.ID, Risk: reviewpolicy.RiskLow, Tainted: tainted, SourceUntrusted: untrusted, CoordinatorActor: true,
	}
	dec := EvaluateAutonomyGate(cfg, in)
	if !dec.Allowed {
		action := "escalated"
		if dec.AuditSampled {
			action = "audit_sample"
		}
		e.recordChiefGateAudit(ctx, q, card.ID, "", "", "", 1, 0, "A1", action, "", "", "", cfg.AutonomyMode, reviewpolicy.RiskLow, dec, nil)
		return e.leaveGateCardPending(ctx, q, card, dec.Reason)
	}
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "take", ID: prop.ID, Repo: e.app.project})
	if err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось принять предложение A1: "+err.Error())
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, dec.Reason)
	e.recordChiefGateAudit(ctx, q, card.ID, res.Task, card.TaskKey, "", 1, 0, "A1", "auto_accept", "", "", "", cfg.AutonomyMode, reviewpolicy.RiskLow, dec, nil)
	return updated
}

func (e *deskChiefEngine) autoExecuteGateA2Plan(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	planCtx, err := q.AutonomyGetPlanContext(ctx, p.RequestID)
	if err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Запрос утверждения плана не найден")
	}
	allPaths := loadPlanRequestPathsFlat(ctx, q, p.RequestID)
	risk := reviewpolicy.AssessRiskWithPolicy(allPaths, 0, e.app.loadActivePolicy())
	hasA1, _ := q.AutonomyHasOpenA1Blocker(ctx, planCtx.TaskID)
	tainted, _ := q.AutonomyHasTaskTaint(ctx, dbgen.AutonomyHasTaskTaintParams{TaskID: planCtx.TaskID, RunID: 0})
	taskKey := fmt.Sprintf("VRN-%d", planCtx.Number)
	in := AutonomyGateInput{
		Stage: "A2", ItemKind: "plan", TaskID: planCtx.TaskID, TaskKey: taskKey,
		PlanVersion: int(planCtx.PlanRev), RequestID: p.RequestID, Risk: risk.Tier, Paths: allPaths,
		Tainted: tainted, HasOpenA1: hasA1, HasOpenL1: hasA1, CoordinatorActor: true,
	}
	dec := EvaluateAutonomyGate(cfg, in)
	if !dec.Allowed {
		action := "escalated"
		if dec.AuditSampled {
			action = "audit_sample"
		}
		e.recordChiefGateAudit(ctx, q, card.ID, planCtx.TaskID, taskKey, "", int(planCtx.PlanRev), p.RequestID, "A2", action, "", "", planCtx.Branch, cfg.AutonomyMode, risk.Tier, dec, nil)
		return e.leaveGateCardPending(ctx, q, card, dec.Reason)
	}
	if err := e.approveRequestAsCoordinator(ctx, p.RequestID, dec.Reason); err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось утвердить план A2: "+err.Error())
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, dec.Reason)
	e.recordChiefGateAudit(ctx, q, card.ID, planCtx.TaskID, taskKey, "", int(planCtx.PlanRev), p.RequestID, "A2", "auto_accept", "", "", planCtx.Branch, cfg.AutonomyMode, risk.Tier, dec, nil)
	return updated
}

func (e *deskChiefEngine) autoExecuteGateA2Submit(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	sub, err := q.AutonomyGetSubmitContext(ctx, p.RequestID)
	if err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Запрос приёмки результата не найден")
	}
	in, sha, err := e.buildSubmitInputInTx(ctx, sub)
	if err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось проверить A0/A2 гейты: "+err.Error())
	}
	in.CoordinatorActor = true
	dec := EvaluateAutonomyGate(cfg, in)
	if !dec.Allowed {
		action := "escalated"
		if dec.AuditSampled {
			action = "audit_sample"
		}
		e.recordChiefGateAudit(ctx, q, card.ID, sub.TaskID, in.TaskKey, sub.Part, int(sub.PlanRev), sub.ID, "A2", action, sha, "", sub.Branch, cfg.AutonomyMode, in.Risk, dec, nil)
		return e.leaveGateCardPending(ctx, q, card, dec.Reason)
	}
	if err := e.approveRequestAsCoordinator(ctx, sub.ID, dec.Reason); err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось принять результат A2: "+err.Error())
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, dec.Reason)
	e.recordChiefGateAudit(ctx, q, card.ID, sub.TaskID, in.TaskKey, sub.Part, int(sub.PlanRev), sub.ID, "A2", "auto_accept", sha, "", sub.Branch, cfg.AutonomyMode, in.Risk, dec, nil)
	if cfg.ControlLevel == ControlLevelA4 && sub.Repo != "" && sha != "" {
		e.app.autonomyEngine().schedulePostCommitA4(a4AutoCandidate{
			TaskID: sub.TaskID, TaskKey: in.TaskKey, PartKey: sub.Part, PlanVersion: int(sub.PlanRev),
			RequestID: sub.ID, CardID: card.ID, CommitSHA: sha, ActorID: AutonomyActorCoordinator, GateInput: in, Settings: cfg,
		})
	}
	return updated
}

func (e *deskChiefEngine) autoExecuteGateA4Merge(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	sha := strings.TrimSpace(p.SHA)
	var gateIn AutonomyGateInput
	var taskID, taskKey, partKey string
	var planRev int
	if p.RequestID > 0 {
		if sub, err := q.AutonomyGetSubmitContext(ctx, p.RequestID); err == nil {
			if built, subSHA, bErr := e.buildSubmitInputInTx(ctx, sub); bErr == nil {
				gateIn, taskID, taskKey, partKey, planRev = built, sub.TaskID, built.TaskKey, sub.Part, int(sub.PlanRev)
				if sha == "" {
					sha = subSHA
				}
			}
		}
	}
	if sha == "" {
		return e.leaveGateCardPending(ctx, q, card, "Для A4 авто-слияния требуется sha или request_id")
	}
	gateIn.CoordinatorActor = true
	cand := a4AutoCandidate{
		TaskID: taskID, TaskKey: firstNonEmptyTrimmed(taskKey, card.TaskKey), PartKey: firstNonEmptyTrimmed(partKey, card.PartKey),
		PlanVersion: planRev, RequestID: p.RequestID, CardID: card.ID, CommitSHA: sha, ActorID: AutonomyActorCoordinator,
		GateInput: gateIn, Settings: cfg,
	}
	entry, queued := e.app.autonomyEngine().queueA4AutoMerge(ctx, cand)
	if !queued {
		return e.leaveGateCardPending(ctx, q, card, "Гейт A4 не пройден или уровень контроля ниже A4")
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, entry.Reason)
	e.app.autonomyEngine().scheduleQueuedA4Execution(entry)
	return updated
}

func (e *deskAutonomy) scheduleQueuedA4Execution(entry AutonomyAuditEntry) {
	a := e.app
	if a == nil || a.db == nil || a.warmupCtx == nil {
		return
	}
	a.warmupMu.Lock()
	if a.warmupCtx.Err() != nil {
		a.warmupMu.Unlock()
		return
	}
	a.warmupWG.Add(1)
	a.warmupMu.Unlock()
	go func() {
		defer a.warmupWG.Done()
		ctx := a.warmupCtx
		if entry.VetoUntil == nil || sleepCtx(ctx, time.Until(*entry.VetoUntil)) {
			_, _ = e.executePendingAutoMerge(ctx, entry.ID)
		}
	}()
}

func (e *deskChiefEngine) approveRequestAsCoordinator(ctx context.Context, reqID int64, reason string) error {
	tx, err := e.app.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qTx := dbgen.New(tx)
	if err := qTx.AutonomyInsertDecision(ctx, dbgen.AutonomyInsertDecisionParams{
		RequestID: reqID, ActorID: AutonomyActorCoordinator, Verdict: "approve", Reason: &reason,
	}); err != nil {
		return err
	}
	w := work{Context: ctx, Tx: tx, app: e.app}
	if err := w.afterApprove(reqID); err != nil {
		return err
	}
	rev, err := qTx.BumpDeskRev(ctx)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "approve", Request: reqID})
	return nil
}

func (e *deskChiefEngine) buildSubmitInputInTx(ctx context.Context, sub dbgen.AutonomyGetSubmitContextRow) (AutonomyGateInput, string, error) {
	tx, err := e.app.db.Begin(ctx)
	if err != nil {
		return AutonomyGateInput{}, "", err
	}
	defer tx.Rollback(ctx)
	w := work{Context: ctx, Tx: tx, app: e.app}
	in, sha := w.buildSubmitAutonomyInput(sub.TaskID, Command{}, sub)
	return in, sha, nil
}

func loadTaskPlanPathsFlat(ctx context.Context, q *dbgen.Queries, taskID string) []string {
	rows, err := q.AutonomyListTaskPlanPaths(ctx, taskID)
	if err != nil {
		return nil
	}
	var all []string
	for _, raw := range rows {
		all = append(all, reviewpolicy.JSONPathsToStrings(raw)...)
	}
	return riskpath.Normalize(all)
}

func loadPlanRequestPathsFlat(ctx context.Context, q *dbgen.Queries, reqID int64) []string {
	rows, err := q.AutonomyListPlanPathsByRequest(ctx, reqID)
	if err != nil {
		return nil
	}
	var all []string
	for _, raw := range rows {
		all = append(all, reviewpolicy.JSONPathsToStrings(raw)...)
	}
	return riskpath.Normalize(all)
}

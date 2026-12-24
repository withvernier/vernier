package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/desk/transaction"
)

const chiefGateTaskTaintNote = "Активен IFC taint или не удалось проверить его отсутствие"

func (e *ChiefEngine) blockGateCard(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, err error, note string,
) dbgen.CoordinatorActionCard {
	if errors.Is(err, transaction.ErrTaskClosed) {
		if updated, expireErr := q.CoordinatorCardMarkExpired(ctx, card.ID); expireErr == nil {
			return updated
		}
		return card
	}
	return e.leaveGateCardPending(ctx, q, card, note+err.Error())
}

func chiefGateTaskTaintBlocks(ctx context.Context, q *dbgen.Queries, taskID string) bool {
	tainted, err := q.AutonomyHasTaskTaint(ctx, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: 0})
	return err != nil || tainted
}

func (e *ChiefEngine) maybeAutoExecuteGateDecisionCard(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard,
) dbgen.CoordinatorActionCard {
	if card.Kind != coordinator.CardKindGateDecision || card.Status != coordinator.CardStatusPending {
		return card
	}
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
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
		return e.autoExecuteGateReview(ctx, q, card, p, transaction.ActionPlanReview)
	case coordinator.GateActionApproveSubmit:
		return e.autoExecuteGateReview(ctx, q, card, p, transaction.ActionResultReview)
	case coordinator.GateActionApproveCritical:
		return e.autoExecuteGateReview(ctx, q, card, p, transaction.ActionCriticalReview)
	case coordinator.GateActionMergeResult:
		return e.autoExecuteGateA4Merge(ctx, q, cfg, card, p)
	default:
		return e.leaveGateCardPending(ctx, q, card, "Неизвестное действие в gate_decision")
	}
}

func (e *ChiefEngine) leaveGateCardPending(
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

func (e *ChiefEngine) markGateCardAutoExecuted(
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

func (e *ChiefEngine) recordChiefGateAudit(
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
		e.app.AutonomyEngine().publishEvent(ctx, q, taskID, row.ID)
	}
}

func (e *ChiefEngine) autoExecuteGateA1Answer(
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
		risk = reviewpolicy.AssessRiskWithPolicy(paths, 0, e.app.LoadActivePolicy()).Tier
	}
	if chiefGateTaskTaintBlocks(ctx, q, qCtx.TaskID) {
		return e.leaveGateCardPending(ctx, q, card, chiefGateTaskTaintNote)
	}
	untrusted := qCtx.Imported || !strings.EqualFold(qCtx.Integrity, "trusted")
	taskKey := fmt.Sprintf("VRN-%d", qCtx.TaskNumber)
	in := AutonomyGateInput{
		Stage: "A1", ItemKind: "ask", TaskID: qCtx.TaskID, TaskKey: taskKey, PlanVersion: int(qCtx.PlanRev),
		LetterID: qCtx.LetterID, Risk: risk, Paths: paths, SourceUntrusted: untrusted,
		CoordinatorActor: true, Answer: ans, AnswerValid: &ansValid,
	}
	dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, in, paths)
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

func (e *ChiefEngine) autoExecuteGateA1Proposal(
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
	dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, in, in.Paths)
	if !dec.Allowed {
		action := "escalated"
		if dec.AuditSampled {
			action = "audit_sample"
		}
		e.recordChiefGateAudit(ctx, q, card.ID, "", "", "", 1, 0, "A1", action, "", "", "", cfg.AutonomyMode, reviewpolicy.RiskLow, dec, nil)
		return e.leaveGateCardPending(ctx, q, card, dec.Reason)
	}
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "take", ID: prop.ID, Repo: e.app.Project})
	if err != nil {
		return e.leaveGateCardPending(ctx, q, card, "Не удалось принять предложение A1: "+err.Error())
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, dec.Reason)
	e.recordChiefGateAudit(ctx, q, card.ID, res.Task, card.TaskKey, "", 1, 0, "A1", "auto_accept", "", "", "", cfg.AutonomyMode, reviewpolicy.RiskLow, dec, nil)
	return updated
}

func (e *ChiefEngine) autoExecuteGateReview(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard,
	p coordinator.GateDecisionPayload, kind transaction.ActionKind,
) dbgen.CoordinatorActionCard {
	var updated dbgen.CoordinatorActionCard
	var cfg AutonomySettings
	var evidence chiefReviewEvidence
	var bound transaction.ExecutionContext
	var event StreamEvent
	var audit dbgen.AutonomyInsertAuditLogParams
	var auditID int64
	err := pgx.BeginTxFunc(ctx, e.app.DB, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		qTx := dbgen.New(tx)
		req, err := chiefReviewRequest(ctx, qTx, p, kind)
		if err != nil {
			return err
		}
		principal := transaction.ActionPrincipal{
			Principal: deskkit.Principal{Role: deskkit.RoleAgent, ActorID: AutonomyActorCoordinator},
			ProjectID: e.ProjectKey(),
		}
		project, err := qTx.GetProjectIdentity(ctx, e.app.Project)
		if err == nil {
			principal.ProjectID = project.ProjectID
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		principal.AuthorizeDelegation = func(ctx context.Context, tx pgx.Tx, locked transaction.ActionRequest) (bool, error) {
			// Keep delegation settings stable until the bound verdict is committed.
			var id int
			if err := tx.QueryRow(ctx, "SELECT id FROM coordinator_settings WHERE id = 1 FOR SHARE").Scan(&id); err != nil {
				return false, err
			}
			q := dbgen.New(tx)
			live, enabled, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
			if !ok || !enabled {
				return false, transaction.ErrActionForbidden
			}
			current, err := e.chiefReviewInput(ctx, tx, locked)
			if err != nil {
				return false, err
			}
			if kind == transaction.ActionCriticalReview {
				current.input.TaskKey = FirstNonEmptyTrimmed(p.TaskKey, card.TaskKey)
			}
			current.input.CoordinatorActor = true
			dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, live, current.input, current.input.Paths)
			cfg, evidence = live, current
			audit = chiefReviewAudit(card, locked, current, cfg, dec)
			return dec.Allowed, nil
		}
		bound, err = transaction.AuthorizeAndLockAction(ctx, tx, req, principal)
		if err != nil {
			return err
		}

		reason := audit.Reason
		if kind == transaction.ActionCriticalReview {
			reason = FirstNonEmptyTrimmed(p.Reason, reason)
		}
		event, err = e.recordChiefReview(ctx, tx, bound, reason)
		if err != nil {
			return err
		}
		updated, err = qTx.CoordinatorCardMarkAutoExecuted(ctx, dbgen.CoordinatorCardMarkAutoExecutedParams{
			ID: card.ID, DecidedBy: bound.ActorID, DecisionNote: audit.Reason,
		})
		if err != nil {
			return err
		}
		audit.ActorID = bound.ActorID
		row, err := qTx.AutonomyInsertAuditLog(ctx, audit)
		auditID = row.ID
		return err
	})
	if err != nil {
		if errors.Is(err, transaction.ErrActionForbidden) && audit.Action != "" {
			if row, logErr := q.AutonomyInsertAuditLog(ctx, audit); logErr == nil {
				e.app.AutonomyEngine().publishEvent(ctx, q, audit.TaskID, row.ID)
			}
			return e.leaveGateCardPending(ctx, q, card, audit.Reason)
		}
		return e.blockGateCard(ctx, q, card, err, "Не удалось автоматически утвердить: ")
	}

	e.app.PublishEvent(event)
	e.app.AutonomyEngine().publishEvent(ctx, q, bound.TaskID, auditID)
	stage, _, _, _, _, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if kind == transaction.ActionResultReview && axesOK && stage == coord.AutoStageMerge && evidence.repo != "" && evidence.sha != "" {
		e.app.AutonomyEngine().SchedulePostCommitA4(transaction.AutoCandidate{
			TaskID: bound.TaskID, TaskKey: evidence.input.TaskKey, PartKey: bound.Part, PlanVersion: int(bound.Plan),
			RequestID: bound.RequestID, CardID: card.ID, CommitSHA: evidence.sha, ActorID: bound.ActorID, GateInput: evidence.input, Settings: cfg,
		})
	}
	return updated
}

type chiefCriticalDetail struct {
	Task     string `json:"task"`
	Private  bool   `json:"private"`
	Imported bool   `json:"imported"`
	Obsolete bool   `json:"obsolete"`
	Critical *struct {
		Part       string `json:"part"`
		Plan       int32  `json:"plan"`
		Allowed    bool   `json:"allowed"`
		Verdict    string `json:"verdict"`
		PageSHA256 string `json:"page_sha256"`
	} `json:"critical"`
	Provenance *struct {
		Integrity string `json:"integrity"`
	} `json:"provenance"`
}

func loadChiefCriticalDetail(ctx context.Context, q *dbgen.Queries, id int64) (chiefCriticalDetail, error) {
	var detail chiefCriticalDetail
	row, err := q.MailGetLetterDetailJSON(ctx, id)
	if err != nil {
		return detail, err
	}
	err = json.Unmarshal(row.Letter, &detail)
	return detail, err
}

func chiefReviewRequest(
	ctx context.Context, q *dbgen.Queries, p coordinator.GateDecisionPayload, kind transaction.ActionKind,
) (transaction.ActionRequest, error) {
	rev, err := q.GetDeskRev(ctx)
	req := transaction.ActionRequest{Kind: kind, Rev: rev, RequestID: p.RequestID, Verdict: "approve"}
	if err != nil || kind != transaction.ActionCriticalReview {
		return req, err
	}
	detail, err := loadChiefCriticalDetail(ctx, q, p.LetterID)
	if err != nil {
		return req, err
	}
	if detail.Private || detail.Critical == nil {
		return req, transaction.ErrActionForbidden
	}
	req.RequestID, req.TaskID = p.LetterID, detail.Task
	req.Part, req.Plan, req.PageSHA256 = detail.Critical.Part, detail.Critical.Plan, detail.Critical.PageSHA256
	return req, nil
}

type chiefReviewEvidence struct {
	input             AutonomyGateInput
	sha, repo, branch string
}

func (e *ChiefEngine) chiefReviewInput(
	ctx context.Context, tx pgx.Tx, req transaction.ActionRequest,
) (chiefReviewEvidence, error) {
	q := dbgen.New(tx)
	if req.Kind == transaction.ActionResultReview {
		sub, err := q.AutonomyGetSubmitContext(ctx, req.RequestID)
		if err != nil {
			return chiefReviewEvidence{}, err
		}
		in, sha := e.buildSubmitInput(ctx, tx, sub)
		return chiefReviewEvidence{input: in, sha: sha, repo: sub.Repo, branch: sub.Branch}, nil
	}
	if chiefGateTaskTaintBlocks(ctx, q, req.TaskID) {
		return chiefReviewEvidence{}, errors.New(chiefGateTaskTaintNote)
	}
	in := AutonomyGateInput{TaskID: req.TaskID, PartKey: req.Part, PlanVersion: int(req.Plan)}
	if req.Kind == transaction.ActionPlanReview {
		plan, err := q.AutonomyGetPlanContext(ctx, req.RequestID)
		if err != nil {
			return chiefReviewEvidence{}, err
		}
		raw, err := q.AutonomyListPlanPathsByRequest(ctx, req.RequestID)
		if err != nil {
			return chiefReviewEvidence{}, err
		}
		hasA1, err := q.AutonomyHasOpenA1Blocker(ctx, req.TaskID)
		if err != nil {
			return chiefReviewEvidence{}, err
		}
		in.Stage, in.ItemKind, in.RequestID = "A2", "plan", req.RequestID
		in.TaskKey = fmt.Sprintf("VRN-%d", plan.Number)
		in.Paths = flattenChiefPlanPaths(raw)
		in.Risk = reviewpolicy.AssessRiskWithPolicy(in.Paths, 0, e.app.LoadActivePolicy()).Tier
		in.HasOpenA1, in.HasOpenL1 = hasA1, hasA1
		return chiefReviewEvidence{input: in, branch: plan.Branch}, nil
	}

	detail, err := loadChiefCriticalDetail(ctx, q, req.RequestID)
	if err != nil {
		return chiefReviewEvidence{}, err
	}
	if detail.Private || detail.Obsolete || detail.Critical == nil || !detail.Critical.Allowed || detail.Critical.Verdict != "" {
		return chiefReviewEvidence{}, transaction.ErrActionStale
	}
	raw, err := q.AutonomyListTaskPlanPaths(ctx, req.TaskID)
	if err != nil {
		return chiefReviewEvidence{}, err
	}
	in.Stage, in.ItemKind, in.LetterID = "A3", "critical", req.RequestID
	in.Paths, in.Risk = flattenChiefPlanPaths(raw), reviewpolicy.RiskHigh
	if len(in.Paths) > 0 {
		in.Risk = reviewpolicy.AssessRiskWithPolicy(in.Paths, 0, e.app.LoadActivePolicy()).Tier
	}
	in.SourceUntrusted = detail.Imported || (detail.Provenance != nil && !strings.EqualFold(detail.Provenance.Integrity, "trusted"))
	return chiefReviewEvidence{input: in}, nil
}

func chiefReviewAudit(
	card dbgen.CoordinatorActionCard, req transaction.ActionRequest, evidence chiefReviewEvidence,
	cfg AutonomySettings, dec AutonomyDecision,
) dbgen.AutonomyInsertAuditLogParams {
	action := "escalated"
	if dec.Allowed {
		action = "auto_accept"
	} else if dec.AuditSampled {
		action = "audit_sample"
	}
	snap, _ := json.Marshal(dec.GateSnapshot)
	in := evidence.input
	return dbgen.AutonomyInsertAuditLogParams{
		TaskID: req.TaskID, TaskKey: FirstNonEmptyTrimmed(in.TaskKey, card.TaskKey), PartKey: req.Part,
		PlanVersion: req.Plan, RequestID: in.RequestID, Stage: in.Stage, Action: action,
		ActorID: AutonomyActorCoordinator, AutonomyMode: cfg.AutonomyMode, RiskTier: string(in.Risk),
		AuditSampled: dec.AuditSampled, CommitSha: evidence.sha, TargetBranch: evidence.branch, Status: "recorded",
		Reason: dec.Reason, GateSnapshot: snap, CardID: card.ID,
	}
}

func (e *ChiefEngine) recordChiefReview(
	ctx context.Context, tx pgx.Tx, bound transaction.ExecutionContext, reason string,
) (StreamEvent, error) {
	q := dbgen.New(tx)
	event := StreamEvent{Kind: "approve", Task: bound.TaskID, Request: bound.RequestID}
	if bound.Kind == transaction.ActionCriticalReview {
		letterID, err := q.CriticalInsertDecisionFromGate(ctx, dbgen.CriticalInsertDecisionFromGateParams{
			ActorID: bound.ActorID, Verdict: bound.Verdict, Reason: reason, LetterID: bound.RequestID,
			TaskID: bound.TaskID, PlanRev: bound.Plan, Part: bound.Part, PageSha256: bound.PageSHA256,
		})
		if err != nil {
			return event, err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO critical_decision_origin (letter_id, origin) VALUES ($1, $2)", letterID, bound.DecisionOrigin); err != nil {
			return event, err
		}
		event.Kind, event.Letter, event.Request = "decision", letterID, 0
	} else {
		if err := q.AutonomyInsertDecision(ctx, dbgen.AutonomyInsertDecisionParams{
			RequestID: bound.RequestID, ActorID: bound.ActorID, Verdict: bound.Verdict, Reason: &reason,
		}); err != nil {
			return event, err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO decision_origin (request_id, origin) VALUES ($1, $2)", bound.RequestID, bound.DecisionOrigin); err != nil {
			return event, err
		}
		if err := e.app.NewWork(ctx, tx).AfterApprove(bound.RequestID); err != nil {
			return event, err
		}
	}
	rev, err := q.BumpDeskRev(ctx)
	if err != nil {
		return event, err
	}
	event.Rev = rev
	_, err = q.BumpItemRev(ctx, dbgen.BumpItemRevParams{TaskID: bound.TaskID, GlobalRev: rev})
	return event, err
}

func (e *ChiefEngine) autoExecuteGateA4Merge(
	ctx context.Context, q *dbgen.Queries, cfg AutonomySettings,
	card dbgen.CoordinatorActionCard, p coordinator.GateDecisionPayload,
) dbgen.CoordinatorActionCard {
	sha := strings.TrimSpace(p.SHA)
	var gateIn AutonomyGateInput
	var taskID, taskKey, partKey string
	var planRev int
	if p.RequestID > 0 {
		sub, err := q.AutonomyGetSubmitContext(ctx, p.RequestID)
		if err != nil {
			return e.leaveGateCardPending(ctx, q, card, "Запрос приёмки для A4 автослияния не найден")
		}
		built, subSHA, bErr := e.buildSubmitInputInTx(ctx, sub)
		if bErr != nil {
			return e.leaveGateCardPending(ctx, q, card, "Не удалось проверить A0/A2 гейты для A4: "+bErr.Error())
		}
		subSHA = strings.TrimSpace(subSHA)
		if subSHA == "" {
			return e.leaveGateCardPending(ctx, q, card, "В запросе приёмки отсутствует SHA коммита для A4 автослияния")
		}
		if sha != "" && sha != subSHA {
			return e.leaveGateCardPending(ctx, q, card, fmt.Sprintf("Несоответствие SHA в A4 gate_decision: sha=%s не совпадает с request_id=%d (%s)", shortSHA(sha), p.RequestID, shortSHA(subSHA)))
		}
		sha = subSHA
		gateIn, taskID, taskKey, partKey, planRev = built, sub.TaskID, built.TaskKey, sub.Part, int(sub.PlanRev)
	}
	if sha == "" {
		return e.leaveGateCardPending(ctx, q, card, "Для A4 автослияния требуется sha или request_id")
	}
	gateIn.CoordinatorActor = true
	cand := transaction.AutoCandidate{
		TaskID: taskID, TaskKey: FirstNonEmptyTrimmed(taskKey, card.TaskKey), PartKey: FirstNonEmptyTrimmed(partKey, card.PartKey),
		PlanVersion: planRev, RequestID: p.RequestID, CardID: card.ID, CommitSHA: sha, ActorID: AutonomyActorCoordinator,
		GateInput: gateIn, Settings: cfg,
	}
	entry, queued := e.app.AutonomyEngine().queueA4AutoMerge(ctx, cand)
	if !queued {
		return e.leaveGateCardPending(ctx, q, card, "Гейт A4 не пройден или уровень контроля ниже A4")
	}
	updated := e.markGateCardAutoExecuted(ctx, q, card, entry.Reason)
	e.app.AutonomyEngine().scheduleQueuedA4Execution(entry)
	return updated
}

func (e *Autonomy) scheduleQueuedA4Execution(entry AutonomyAuditEntry) {
	a := e.app
	if a == nil || a.DB == nil || a.WarmupCtx == nil {
		return
	}
	a.RunBackground(func(ctx context.Context) {
		defer e.untrackPendingVeto(entry.ID)
		if entry.VetoUntil == nil || sleepCtx(ctx, time.Until(*entry.VetoUntil)) {
			_, _ = e.executePendingAutoMerge(ctx, entry.ID)
		}
	})
}

func (e *ChiefEngine) buildSubmitInputInTx(ctx context.Context, sub dbgen.AutonomyGetSubmitContextRow) (AutonomyGateInput, string, error) {
	tx, err := e.app.DB.Begin(ctx)
	if err != nil {
		return AutonomyGateInput{}, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	in, sha := e.buildSubmitInput(ctx, tx, sub)
	return in, sha, nil
}

func (e *ChiefEngine) buildSubmitInput(ctx context.Context, tx pgx.Tx, sub dbgen.AutonomyGetSubmitContextRow) (AutonomyGateInput, string) {
	var runID int64
	if sub.ID > 0 {
		if row, err := dbgen.New(tx).AutonomyGetRunByRequest(ctx, sub.ID); err == nil {
			runID = row.ID
		}
	}
	return e.app.NewWork(ctx, tx).BuildSubmitAutonomyInput(sub.TaskID, Command{Run: runID}, sub)
}

func loadTaskPlanPathsFlat(ctx context.Context, q *dbgen.Queries, taskID string) []string {
	rows, err := q.AutonomyListTaskPlanPaths(ctx, taskID)
	if err != nil {
		return nil
	}
	return flattenChiefPlanPaths(rows)
}

func flattenChiefPlanPaths(rows []any) []string {
	var all []string
	for _, raw := range rows {
		all = append(all, reviewpolicy.JSONPathsToStrings(raw)...)
	}
	return riskpath.Normalize(all)
}

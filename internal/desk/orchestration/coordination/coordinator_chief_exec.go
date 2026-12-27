package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/riskpath"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func hasValidCriteriaRows(rows []Criteria) bool {
	return slices.ContainsFunc(rows, func(r Criteria) bool { return strings.TrimSpace(r.Text) != "" })
}

func (e *ChiefEngine) taskPrefix() string {
	if e == nil {
		return riskpath.DefaultTaskPrefix
	}
	return effectiveTaskPrefix(e.app)
}

func (e *ChiefEngine) resolveTaskID(ctx context.Context, q *dbgen.Queries, ref string) (string, error) {
	return ResolveChiefTaskIDWithPrefix(ctx, q, ref, e.taskPrefix())
}

func (e *ChiefEngine) applyDeskCmd(ctx context.Context, q *dbgen.Queries, cmd Command) (ActionResult, error) {
	return invokeChiefAction(ctx, q, e.app.Change, cmd)
}

func invokeChiefAction(ctx context.Context, state deskkit.StateReader, invoke deskkit.ActionInvoker[Command, ActionResult], cmd Command) (ActionResult, error) {
	rev, err := state.GetDeskRev(ctx)
	if err != nil {
		return ActionResult{}, err
	}
	cmd.Rev = rev
	return invoke(ctx, cmd)
}

func (e *ChiefEngine) ExecuteCardContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	if strings.EqualFold(strings.TrimSpace(card.Kind), coordinator.CardKindHarnessImprovement) {
		return coord.ReceiveHarnessImprovement(ctx, q, card, payload, func(title, body string, rows []Criteria) (int64, error) {
			res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Title: clampRuneLen(title, 160), Body: ensureStandaloneProposalBody(title, body, "coordinator-friction"), Rows: rows, Sender: "Вы"})
			return res.Letter, err
		}, pgops.LogNonFatalErrf)
	}
	switch card.Kind {
	case coordinator.CardKindDispatchBatch:
		return e.routeDispatchBatchContour3(ctx, q, e.app.CoordinatorEngine(), payload)
	case coordinator.CardKindRecoveryAction:
		if err := coord.ValidateRecoveryActionPayload(payload); err != nil {
			return nil, "", err
		}
		actions := coord.RecoveryActions{Controller: engineRecoveryController{engine: e.app.CoordinatorEngine()}}
		return actions.Execute(ctx, q, payload)
	case coordinator.CardKindUnblockConflict:
		return e.routeUnblockConflictContour3(ctx, q, card, payload)
	case coordinator.CardKindTriageIntake:
		return e.routeTriageIntakeContour3(ctx, q, card, payload)
	case coordinator.CardKindPlanProposal:
		return e.routePlanProposalContour3(ctx, q, card, payload)
	case coordinator.CardKindGateDecision:
		actions := coord.GateActions{Executor: chiefGateExecutor{e: e, ctx: ctx, q: q, card: card}}
		return actions.Execute(payload)
	case coordinator.CardKindEscalationA3, coordinator.CardKindEscalationL3:
		return e.routeEscalationContour3(ctx, q, card, payload)
	default:
		return nil, fmt.Sprintf("консультативная карточка %s зафиксирована оператором (автоматических действий не выполнялось; гейты A1–A4 сохранены)", card.Kind), nil
	}
}

func (e *ChiefEngine) routeEscalationContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	req, isReply, err := parseAttentionThreadReplyPayload(card, payload)
	if err != nil {
		return nil, "", err
	}
	if !isReply {
		return nil, fmt.Sprintf("консультативная карточка %s зафиксирована оператором (автоматических действий не выполнялось; гейты A1–A4 сохранены)", card.Kind), nil
	}
	taskID, err := e.resolveTaskID(ctx, q, card.TaskKey)
	if err != nil {
		return nil, "", err
	}
	if taskID == "" {
		return nil, "", deskkit.Problem("Для thread_reply укажите task_key")
	}
	parentID := resolveThreadReplyParentLetter(req.Sources)
	if parentID == 0 {
		parentID = e.findFallbackAttentionParentLetter(ctx, q, taskID, card.ID)
	}
	title := clampRuneLen(FirstNonEmptyTrimmed(req.Title, "Ответ по треду"), 160)
	res, err := e.applyDeskCmd(transaction.WithDelegatedTaskMessage(ctx), q, Command{
		Action: "receive", Task: taskID, ID: parentID, Title: title, Body: req.Body, Sender: "Вы",
	})
	if err != nil {
		return nil, "", err
	}
	closed, err := e.closeAttentionRowsForThreadReply(ctx, taskID, card.TaskKey, card.ID, res.Letter)
	if err != nil {
		return nil, "", err
	}
	if closed > 0 {
		return nil, fmt.Sprintf("ответ в тред отправлен (письмо #%d), закрыто task_attention: %d", res.Letter, closed), nil
	}
	return nil, fmt.Sprintf("ответ в тред отправлен (письмо #%d)", res.Letter), nil
}

func (e *ChiefEngine) routeDispatchBatchContour3(ctx context.Context, q *dbgen.Queries, engine *Engine, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	if settings.PausedByBreaker {
		return nil, "", coord.ChiefConflictError{Message: "Контур 3 заблокирован: сработал FailFastBreaker"}
	}
	if sup, ok := engine.ResolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil && sup.breaker != nil && sup.breaker.IsOpen() {
		return nil, "", coord.ChiefConflictError{Message: "Контур 3 заблокирован: circuit breaker в состоянии Open"}
	}
	if coord.HasActiveTaintFailClosed(ctx, q) {
		return nil, "", deskkit.ErrTaintBlocked
	}
	if _, err := engine.Refresh(ctx, "card_accept", 0); err != nil {
		return nil, "", err
	}
	engine.mu.RLock()
	compat := slices.Clone(engine.lastReport.Compatible)
	engine.mu.RUnlock()
	compatSet := make(map[string]bool, len(compat))
	for _, p := range compat {
		compatSet[p.Task+":"+p.Part] = true
	}
	var req coordinator.DispatchBatchPayload
	_ = json.Unmarshal(payload, &req)
	ids := append(req.DispatchIDs, req.IDs...)
	activeRows, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return nil, "", err
	}
	byID, byKey := make(map[int64]dbgen.CoordinatorDispatch, len(activeRows)), make(map[string]dbgen.CoordinatorDispatch, len(activeRows))
	for _, r := range activeRows {
		byID[r.ID], byKey[r.TaskKey+":"+r.PartKey] = r, r
	}
	for _, p := range req.Parts {
		key := strings.TrimSpace(p.TaskKey) + ":" + strings.TrimSpace(p.PartKey)
		if !compatSet[key] {
			return nil, "", coord.ChiefConflictError{Message: fmt.Sprintf("часть %s несовместима по актуальному MWIS (schedule.Build)", key)}
		}
		if row, ok := byKey[key]; ok && !slices.Contains(ids, row.ID) {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, "", deskkit.Problem("В proposed_action dispatch_batch не указаны валидные dispatch_ids или parts")
	}
	verified := make([]int64, 0, len(ids))
	for _, id := range ids {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm || !compatSet[row.TaskKey+":"+row.PartKey] {
			return nil, "", coord.ChiefConflictError{Message: fmt.Sprintf("запуск #%d больше не совместим по MWIS или уже не в pending_confirm", id)}
		}
		verified = append(verified, id)
	}
	dispatches, err := engine.ApproveDispatches(ctx, verified, req.ProfileID)
	if err != nil {
		return nil, "", err
	}
	return dispatches, coord.DispatchBatchNote(dispatches), nil
}

func (e *ChiefEngine) routeUnblockConflictContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req coordinator.UnblockConflictPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", deskkit.Problem("Некорректный JSON в proposed_action для unblock_conflict")
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "merge_result":
		return e.routeUnblockMergeResultContour3(ctx, card, req)
	case "create_replan_proposal", "replan":
		return e.routeUnblockReplanContour3(ctx, q, card, req)
	default:
		return nil, "консультативная карточка unblock_conflict зафиксирована оператором (Git-операций не выполнялось)", nil
	}
}

func (e *ChiefEngine) routeUnblockMergeResultContour3(ctx context.Context, card dbgen.CoordinatorActionCard, req coordinator.UnblockConflictPayload) ([]CoordinatorDispatch, string, error) {
	repoKey := strings.TrimSpace(e.app.Project)
	repo, ok := e.app.Repos[repoKey]
	if !ok || repoKey == "" {
		return nil, "", deskkit.Problem("Проект не подключён к Git-репозиторию для A4-слияния")
	}
	rawState, err := e.app.ReadOpenState(ctx)
	if err != nil {
		return nil, "", err
	}
	rev, sha, err := resolveUnblockMergeTarget(rawState, repoKey, e.taskPrefix(), card, req)
	if err != nil {
		return nil, "", err
	}
	source := strings.TrimSpace(req.Source)
	if sha == "" && source == "" {
		return nil, "", deskkit.Problem("Для unblock_conflict=merge_result укажите task_key/part, sha или review_request_id с принятым результатом")
	}
	matched, err := selectIntegrationPlan(e.app.Integrations(ctx, rawState), sha, source)
	if err != nil {
		return nil, "", err
	}
	target := FirstNonEmptyTrimmed(matched.Target, repo.Branch)
	resp, err := e.app.MergeFromMail(ctx, MergeRequest{
		Rev: rev, Repo: repoKey, Source: matched.Source, Target: target,
		SHA: matched.SHA, TargetHead: matched.TargetHead, SyncHead: matched.SyncHead,
		UpdateCheckout: matched.UpdateCheckout, Confirm: true, CleanupWorktree: req.CleanupWorktree,
	})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("результат влит через штатный A4-гейт (%s -> %s, режим %s, verified=%v)", matched.Source, target, resp.Mode, resp.Verified), nil
}

func resolveUnblockMergeTarget(rawState json.RawMessage, repoKey, taskPrefix string, card dbgen.CoordinatorActionCard, req coordinator.UnblockConflictPayload) (int64, string, error) {
	var snap struct {
		Rev        int64  `json:"rev"`
		TaskPrefix string `json:"task_prefix"`
		Tasks      []struct {
			ID     string `json:"id"`
			Number int64  `json:"number"`
			Parts  []struct {
				Key, State string
				Request    int64
				Commits    map[string]string
			} `json:"parts"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return 0, "", err
	}
	if sha := strings.TrimSpace(req.SHA); sha != "" {
		return snap.Rev, sha, nil
	}
	prefix := riskpath.NormalizeTaskPrefix(FirstNonEmptyTrimmed(taskPrefix, snap.TaskPrefix))
	reqID := max(req.ReviewRequestID, req.RequestID)
	taskRef := FirstNonEmptyTrimmed(req.TaskKey, card.TaskKey)
	partRef := FirstNonEmptyTrimmed(req.Part, req.PartKey, card.PartKey)
	var matches []string
	for _, t := range snap.Tasks {
		if !matchesTaskRef(t.ID, t.Number, prefix, taskRef) {
			continue
		}
		for _, p := range t.Parts {
			if (reqID > 0 && p.Request != reqID) || (partRef != "" && !strings.EqualFold(p.Key, partRef)) {
				continue
			}
			if c := strings.TrimSpace(p.Commits[repoKey]); c != "" && (p.State == "accepted" || reqID > 0) && !slices.Contains(matches, c) {
				matches = append(matches, c)
			}
		}
	}
	if len(matches) == 1 {
		return snap.Rev, matches[0], nil
	}
	if len(matches) > 1 {
		return snap.Rev, "", deskkit.Problem("Найдено несколько принятых коммитов для задачи; укажите part, sha или review_request_id")
	}
	return snap.Rev, "", nil
}

func matchesTaskRef(taskID string, taskNumber int64, prefix, taskRef string) bool {
	ref := strings.TrimSpace(taskRef)
	if ref == "" {
		return true
	}
	if taskID != "" && ref == taskID {
		return true
	}
	if taskNumber <= 0 {
		return false
	}
	n, ok := parseTaskNumberRef(prefix, ref)
	return ok && n == taskNumber
}

func parseTaskNumberRef(prefix, raw string) (int64, bool) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return 0, false
	}
	if n, ok := riskpath.ParseTaskKey(prefix, ref); ok {
		return n, true
	}
	if n, err := strconv.ParseInt(ref, 10, 64); err == nil && n > 0 && strconv.FormatInt(n, 10) == ref {
		return n, true
	}
	return 0, false
}

func selectIntegrationPlan(plans []gitcheck.Integration, sha, source string) (gitcheck.Integration, error) {
	for _, plan := range plans {
		if source != "" && plan.Source != source {
			continue
		}
		if sha != "" && !strings.EqualFold(plan.SHA, sha) && !slices.ContainsFunc(plan.Commits, func(c string) bool { return strings.EqualFold(c, sha) }) {
			continue
		}
		if len(plan.Warnings) > 0 {
			return gitcheck.Integration{}, deskkit.Problem(plan.Warnings[0])
		}
		if plan.MergeBlocked != "" {
			return gitcheck.Integration{}, deskkit.Problem(plan.MergeBlocked)
		}
		if !plan.CanMerge {
			return gitcheck.Integration{}, coord.ChiefConflictError{Message: "слияние недоступно по A4-проверкам Git (dirty tree, конфликт или устаревшая ветка)"}
		}
		return plan, nil
	}
	return gitcheck.Integration{}, coord.ChiefConflictError{Message: "не найден готовый к A4-слиянию результат в очереди Git"}
}

func (e *ChiefEngine) routeUnblockReplanContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req coordinator.UnblockConflictPayload) ([]CoordinatorDispatch, string, error) {
	taskID, err := e.resolveTaskID(ctx, q, FirstNonEmptyTrimmed(req.TaskKey, card.TaskKey))
	if err != nil {
		return nil, "", err
	}
	title := FirstNonEmptyTrimmed(req.Title, card.Title, "Предложение перепланирования")
	body := FirstNonEmptyTrimmed(req.Body, req.Reason, card.Summary, "Предложение перепланирования по карточке unblock_conflict.")
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Task: taskID, Title: clampRuneLen(title, 160), Body: body, Sender: "Вы"})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("создано письмо предложения перепланирования #%d через A1/A2-гейт", res.Letter), nil
}

func (e *ChiefEngine) routeTriageIntakeContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req coordinator.TriageIntakePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", deskkit.Problem("Некорректный JSON в proposed_action для triage_intake")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		return nil, "консультативная карточка triage_intake зафиксирована оператором (действий с входящими не выполнялось)", nil
	}
	letterID, job, err := e.resolveIntakeTriageTarget(ctx, req)
	if err != nil {
		return nil, "", err
	}
	switch action {
	case "link_task", "link":
		return e.routeTriageLinkTask(ctx, q, card, req, letterID, job)
	case "dismiss":
		return e.routeTriageDismiss(ctx, q, letterID, job)
	case "create_proposal", "promote":
		return e.routeTriagePromote(ctx, q, card, req, action, letterID, job)
	default:
		return nil, "консультативная карточка triage_intake зафиксирована оператором (действий с входящими не выполнялось)", nil
	}
}

func (e *ChiefEngine) resolveIntakeTriageTarget(ctx context.Context, req coordinator.TriageIntakePayload) (int64, *CoordinatorIntakeJobView, error) {
	intake, letterID, jobID := e.app.IntakeEngine(), req.LetterID, max(req.IntakeJobID, req.IntakeID)
	if jobID > 0 {
		j, err := intake.getJob(ctx, jobID, true)
		if err != nil {
			return 0, nil, err
		}
		if letterID <= 0 {
			letterID = parseLetterRefID(j.SourceRef)
		}
		return letterID, &j, nil
	}
	if ref := strings.TrimSpace(req.SourceRef); ref != "" {
		if letterID <= 0 {
			letterID = parseLetterRefID(ref)
		}
		if jobs, err := intake.ListJobs(ctx, "", maxIntakeListLimit, true); err == nil {
			for i := range jobs {
				if jobs[i].SourceRef == ref {
					j := jobs[i]
					return letterID, &j, nil
				}
			}
		}
	}
	return letterID, nil, nil
}

func (e *ChiefEngine) routeTriageLinkTask(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req coordinator.TriageIntakePayload, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	taskRef := FirstNonEmptyTrimmed(req.TaskKey, card.TaskKey)
	if taskRef == "" {
		return nil, "", deskkit.Problem("Для triage_intake=link_task укажите task_key")
	}
	taskID, err := e.resolveTaskID(ctx, q, taskRef)
	if err != nil {
		return nil, "", err
	}
	if letterID > 0 {
		if _, err := e.applyDeskCmd(ctx, q, Command{Action: "link", ID: letterID, Task: taskID}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("письмо #%d привязано к задаче %s через A1-гейт", letterID, taskRef), nil
	}
	title, body := intakeProposalText(card, req, job)
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Task: taskID, Title: clampRuneLen(title, 160), Body: body, Sender: "Вы"})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("материал intake привязан к задаче %s (письмо #%d)", taskRef, res.Letter), nil
}

func (e *ChiefEngine) routeTriageDismiss(ctx context.Context, q *dbgen.Queries, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	if letterID > 0 {
		if _, err := e.applyDeskCmd(ctx, q, Command{Action: "dismiss", ID: letterID}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("входящее письмо #%d отклонено (dismiss) через A1-гейт", letterID), nil
	}
	if job != nil {
		return nil, fmt.Sprintf("материал intake #%d (%s) отклонён оператором (без создания письма)", job.ID, job.SourceRef), nil
	}
	return nil, "", deskkit.Problem("Для triage_intake=dismiss укажите letter_id, intake_job_id или source_ref")
}

func (e *ChiefEngine) routeTriagePromote(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req coordinator.TriageIntakePayload, action string, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	if action == "promote" && letterID > 0 {
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "take", ID: letterID, Title: clampRuneLen(req.Title, 160), Repo: e.app.Project})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("входящее письмо #%d переведено в задачу %s через A1-гейт", letterID, res.Task), nil
	}
	title, body := intakeProposalText(card, req, job)
	body = ensureStandaloneProposalBody(title, body, "coordinator-intake")
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Title: clampRuneLen(title, 160), Body: body, Sender: "Вы"})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("создано A1-предложение #%d из intake (требуется утверждение оператора)", res.Letter), nil
}

func (e *ChiefEngine) routePlanProposalContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req coordinator.PlanProposalPayload[Criteria]
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", deskkit.Problem("Некорректный JSON в proposed_action для plan_proposal")
	}
	action, hasRows := strings.ToLower(strings.TrimSpace(req.Action)), hasValidCriteriaRows(req.Rows)
	hasText, taskRef := strings.TrimSpace(req.Title) != "" && strings.TrimSpace(req.Body) != "", strings.TrimSpace(req.TaskKey)
	if action == "plan" || (action == "" && hasRows && (taskRef != "" || (strings.TrimSpace(card.TaskKey) != "" && !hasText))) {
		if !hasRows {
			return nil, "", deskkit.Problem("Для plan_proposal=plan укажите непустые rows")
		}
		taskRef = FirstNonEmptyTrimmed(taskRef, card.TaskKey)
		taskID, err := e.resolveTaskID(ctx, q, taskRef)
		if err != nil {
			return nil, "", err
		}
		if taskID == "" {
			return nil, "", deskkit.Problem("Для plan_proposal=plan укажите task_key")
		}
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "plan", Task: taskID, Rows: req.Rows, Replace: req.Replace, Spec: strings.TrimSpace(req.Spec)})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("создан запрос на утверждение плана A2 #%d для задачи %s", res.Request, taskRef), nil
	}
	if action == "receive" || action == "create_proposal" || (action == "" && hasText) {
		title := FirstNonEmptyTrimmed(req.Title, card.Title)
		body := FirstNonEmptyTrimmed(req.Body, card.Summary, joinCardRationale(card.Rationale))
		if title == "" || body == "" {
			return nil, "", deskkit.Problem("Для plan_proposal (A1) укажите title и body")
		}
		var taskID string
		if action != "create_proposal" && taskRef != "" {
			var err error
			if taskID, err = e.resolveTaskID(ctx, q, taskRef); err != nil {
				return nil, "", err
			}
		}
		if taskID == "" {
			body = ensureStandaloneProposalBody(title, body, "coordinator-chief")
		}
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Task: taskID, Title: clampRuneLen(title, 160), Body: body, Rows: req.Rows, Sender: "Вы"})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("создано A1-предложение #%d на доске (требуется утверждение оператора)", res.Letter), nil
	}
	return nil, "консультативная карточка plan_proposal зафиксирована оператором (действий на доске не выполнялось)", nil
}

func ResolveChiefTaskID(ctx context.Context, q *dbgen.Queries, ref string) (string, error) {
	return ResolveChiefTaskIDWithPrefix(ctx, q, ref, riskpath.DefaultTaskPrefix)
}

func ResolveChiefTaskIDWithPrefix(ctx context.Context, q *dbgen.Queries, ref, taskPrefix string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || deskkit.IsUUID(ref) {
		return ref, nil
	}
	prefix := riskpath.NormalizeTaskPrefix(taskPrefix)
	if n, ok := parseTaskNumberRef(prefix, ref); ok {
		if n > math.MaxInt32 {
			return "", deskkit.Problem(fmt.Sprintf("Некорректный ключ задачи %q", ref))
		}
		num := int32(n)
		id, err := q.SubmitGetTaskIDByNumber(ctx, &num)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", deskkit.Problem(fmt.Sprintf("Задача %s не найдена", riskpath.FormatTaskKey(prefix, n)))
		}
		return id, err
	}
	if strings.HasPrefix(strings.ToUpper(ref), prefix+"-") {
		return "", deskkit.Problem(fmt.Sprintf("Некорректный ключ задачи %q", ref))
	}
	return "", deskkit.Problem(fmt.Sprintf("Некорректный идентификатор задачи %q", ref))
}

func parseLetterRefID(ref string) int64 {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(strings.ToLower(ref), "letter:") {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimSpace(ref[len("letter:"):]), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func intakeProposalText(card dbgen.CoordinatorActionCard, req coordinator.TriageIntakePayload, job *CoordinatorIntakeJobView) (string, string) {
	briefSummary := ""
	if job != nil && job.IntakeBrief != nil {
		briefSummary = strings.TrimSpace(job.IntakeBrief.Summary)
	}
	title := FirstNonEmptyTrimmed(req.Title, card.Title, "Разбор входящего intake")
	body := FirstNonEmptyTrimmed(req.Body, req.Reason, briefSummary, card.Summary, "Материал intake передан оператором из карточки triage_intake.")
	if job != nil && !strings.Contains(body, job.SourceRef) {
		body = fmt.Sprintf("%s\n\nИсточник intake: %s (job #%d, integrity=%s).", body, job.SourceRef, job.ID, job.Integrity)
	}
	return title, body
}

func ensureStandaloneProposalBody(title, body, origin string) string {
	if transaction.Ticket.MatchString(title+" "+body) && !transaction.DiscoveredFromLine.MatchString(body) {
		return fmt.Sprintf("Discovered-From: %s\n\n%s", origin, body)
	}
	return body
}

func joinCardRationale(raw []byte) string {
	var lines []string
	if len(raw) == 0 || json.Unmarshal(raw, &lines) != nil {
		return ""
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func FirstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func clampRuneLen(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return s
}

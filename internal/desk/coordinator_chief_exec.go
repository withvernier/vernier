package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type dispatchBatchPart struct {
	TaskKey string `json:"task_key"`
	PartKey string `json:"part_key"`
}

type dispatchBatchPayload struct {
	DispatchIDs []int64             `json:"dispatch_ids"`
	IDs         []int64             `json:"ids"`
	ProfileID   string              `json:"profile_id"`
	Parts       []dispatchBatchPart `json:"parts"`
}

type unblockConflictPayload struct {
	Action          string `json:"action"`
	TaskKey         string `json:"task_key"`
	Part            string `json:"part"`
	PartKey         string `json:"part_key"`
	SHA             string `json:"sha"`
	Source          string `json:"source"`
	ReviewRequestID int64  `json:"review_request_id"`
	RequestID       int64  `json:"request_id"`
	Title           string `json:"title"`
	Body            string `json:"body"`
	Reason          string `json:"reason"`
	CleanupWorktree bool   `json:"cleanup_worktree"`
}

type triageIntakePayload struct {
	Action      string `json:"action"`
	LetterID    int64  `json:"letter_id"`
	IntakeJobID int64  `json:"intake_job_id"`
	IntakeID    int64  `json:"intake_id"`
	SourceRef   string `json:"source_ref"`
	TaskKey     string `json:"task_key"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Reason      string `json:"reason"`
}

type planProposalPayload struct {
	Action  string     `json:"action"`
	TaskKey string     `json:"task_key"`
	Title   string     `json:"title"`
	Body    string     `json:"body"`
	Replace bool       `json:"replace"`
	Spec    string     `json:"spec"`
	Rows    []Criteria `json:"rows"`
}

// isCardActionExecutable reports whether accepting a card triggers a concrete A1-A4 desk or Contour 3 action.
func isCardActionExecutable(kind string, proposedAction json.RawMessage) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == coordinator.CardKindHarnessImprovement {
		return isHarnessImprovementExecutable(k, proposedAction)
	}
	if len(strings.TrimSpace(string(proposedAction))) == 0 {
		return false
	}
	switch k {
	case coordinator.CardKindDispatchBatch:
		var req dispatchBatchPayload
		return json.Unmarshal(proposedAction, &req) == nil &&
			(len(req.DispatchIDs) > 0 || len(req.IDs) > 0 || slices.ContainsFunc(req.Parts, func(p dispatchBatchPart) bool {
				return strings.TrimSpace(p.TaskKey) != "" && strings.TrimSpace(p.PartKey) != ""
			}))
	case coordinator.CardKindRecoveryAction:
		var req struct {
			Action     string `json:"action"`
			DispatchID int64  `json:"dispatch_id"`
		}
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return act == "reset_breaker" || ((act == "retry" || act == "resume") && req.DispatchID > 0)
	case coordinator.CardKindUnblockConflict:
		var req unblockConflictPayload
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return (act == "merge_result" && hasUnblockMergeTarget(req)) || act == "create_replan_proposal" || act == "replan"
	case coordinator.CardKindTriageIntake:
		var req triageIntakePayload
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return ((act == "link_task" || act == "link") && (strings.TrimSpace(req.TaskKey) != "" || hasIntakeRef(req))) ||
			(act == "dismiss" && hasIntakeRef(req)) || act == "create_proposal" || act == "promote"
	case coordinator.CardKindPlanProposal:
		var req planProposalPayload
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		hasRows := hasValidCriteriaRows(req.Rows)
		hasText := strings.TrimSpace(req.Title) != "" && strings.TrimSpace(req.Body) != ""
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return (act == "plan" && hasRows) ||
			((act == "receive" || act == "create_proposal") && (hasText || strings.TrimSpace(req.Title) != "" || hasRows)) ||
			(act == "" && ((hasRows && strings.TrimSpace(req.TaskKey) != "") || hasText))
	case coordinator.CardKindGateDecision:
		return isGateDecisionExecutable(proposedAction)
	default:
		return false
	}
}

func hasUnblockMergeTarget(req unblockConflictPayload) bool {
	return req.ReviewRequestID > 0 || req.RequestID > 0 ||
		firstNonEmptyTrimmed(req.SHA, req.TaskKey, req.Part, req.PartKey, req.Source) != ""
}

func hasIntakeRef(req triageIntakePayload) bool {
	return req.LetterID > 0 || req.IntakeJobID > 0 || req.IntakeID > 0 || strings.TrimSpace(req.SourceRef) != ""
}

func hasValidCriteriaRows(rows []Criteria) bool {
	return slices.ContainsFunc(rows, func(r Criteria) bool { return strings.TrimSpace(r.Text) != "" })
}

func (e *deskChiefEngine) applyDeskCmd(ctx context.Context, q *dbgen.Queries, cmd Command) (actionResult, error) {
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return actionResult{}, err
	}
	cmd.Rev = rev
	return e.app.change(ctx, cmd)
}

func (e *deskChiefEngine) executeCardContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	switch card.Kind {
	case coordinator.CardKindDispatchBatch:
		return e.routeDispatchBatchContour3(ctx, q, e.app.coordinatorEngine(), payload)
	case coordinator.CardKindRecoveryAction:
		if err := validateRecoveryActionPayload(payload); err != nil {
			return nil, "", err
		}
		return e.routeRecoveryActionContour3(ctx, q, e.app.coordinatorEngine(), payload)
	case coordinator.CardKindUnblockConflict:
		return e.routeUnblockConflictContour3(ctx, q, card, payload)
	case coordinator.CardKindTriageIntake:
		return e.routeTriageIntakeContour3(ctx, q, card, payload)
	case coordinator.CardKindPlanProposal:
		return e.routePlanProposalContour3(ctx, q, card, payload)
	case coordinator.CardKindHarnessImprovement:
		return e.routeHarnessImprovementContour3(ctx, q, card, payload)
	case coordinator.CardKindGateDecision:
		return e.routeGateDecisionContour3(ctx, q, card, payload)
	default:
		return nil, fmt.Sprintf("консультативная карточка %s зафиксирована оператором (автоматических действий не выполнялось; гейты A1–A4 сохранены)", card.Kind), nil
	}
}

func (e *deskChiefEngine) routeDispatchBatchContour3(ctx context.Context, q *dbgen.Queries, coord *deskCoordinator, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	if settings.PausedByBreaker {
		return nil, "", chiefConflictError{msg: "Контур 3 заблокирован: сработал FailFastBreaker"}
	}
	if sup, ok := coord.resolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil && sup.breaker != nil && sup.breaker.IsOpen() {
		return nil, "", chiefConflictError{msg: "Контур 3 заблокирован: circuit breaker в состоянии Open"}
	}
	if hasActiveTaintFailClosed(ctx, q) {
		return nil, "", ErrTaintBlocked
	}
	if _, err := coord.Refresh(ctx, "card_accept", 0); err != nil {
		return nil, "", err
	}
	coord.mu.RLock()
	compat := slices.Clone(coord.lastReport.Compatible)
	coord.mu.RUnlock()
	compatSet := make(map[string]bool, len(compat))
	for _, p := range compat {
		compatSet[p.Task+":"+p.Part] = true
	}
	var req dispatchBatchPayload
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
			return nil, "", chiefConflictError{msg: fmt.Sprintf("часть %s несовместима по актуальному MWIS (schedule.Build)", key)}
		}
		if row, ok := byKey[key]; ok && !slices.Contains(ids, row.ID) {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, "", problem("В proposed_action dispatch_batch не указаны валидные dispatch_ids или parts")
	}
	verified := make([]int64, 0, len(ids))
	for _, id := range ids {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm || !compatSet[row.TaskKey+":"+row.PartKey] {
			return nil, "", chiefConflictError{msg: fmt.Sprintf("запуск #%d больше не совместим по MWIS или уже не в pending_confirm", id)}
		}
		verified = append(verified, id)
	}
	dispatches, err := coord.approveDispatches(ctx, verified, req.ProfileID)
	if err != nil {
		return nil, "", err
	}
	return dispatches, fmt.Sprintf("запущено через Контур 3 (MWIS): %d", len(dispatches)), nil
}

func (e *deskChiefEngine) routeUnblockConflictContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req unblockConflictPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", problem("Некорректный JSON в proposed_action для unblock_conflict")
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

func (e *deskChiefEngine) routeUnblockMergeResultContour3(ctx context.Context, card dbgen.CoordinatorActionCard, req unblockConflictPayload) ([]CoordinatorDispatch, string, error) {
	repoKey := strings.TrimSpace(e.app.project)
	repo, ok := e.app.repos[repoKey]
	if !ok || repoKey == "" {
		return nil, "", problem("Проект не подключён к Git-репозиторию для A4-слияния")
	}
	var rawState json.RawMessage
	if err := e.app.db.QueryRow(ctx, stateQuery).Scan(&rawState); err != nil {
		return nil, "", err
	}
	rev, sha, err := resolveUnblockMergeTarget(rawState, repoKey, card, req)
	if err != nil {
		return nil, "", err
	}
	source := strings.TrimSpace(req.Source)
	if sha == "" && source == "" {
		return nil, "", problem("Для unblock_conflict=merge_result укажите task_key/part, sha или review_request_id с принятым результатом")
	}
	matched, err := selectIntegrationPlan(e.app.integrations(ctx, rawState), sha, source)
	if err != nil {
		return nil, "", err
	}
	target := firstNonEmptyTrimmed(matched.Target, repo.Branch)
	resp, err := e.app.mergeFromMail(ctx, mergeRequest{
		Rev: rev, Repo: repoKey, Source: matched.Source, Target: target,
		SHA: matched.SHA, TargetHead: matched.TargetHead, SyncHead: matched.SyncHead,
		UpdateCheckout: matched.UpdateCheckout, Confirm: true, CleanupWorktree: req.CleanupWorktree,
	})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("результат влит через штатный A4-гейт (%s -> %s, режим %s, verified=%v)", matched.Source, target, resp.Mode, resp.Verified), nil
}

func resolveUnblockMergeTarget(rawState json.RawMessage, repoKey string, card dbgen.CoordinatorActionCard, req unblockConflictPayload) (int64, string, error) {
	var snap struct {
		Rev   int64 `json:"rev"`
		Tasks []struct {
			ID     string `json:"id"`
			Number int    `json:"number"`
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
	reqID := max(req.ReviewRequestID, req.RequestID)
	taskRef := firstNonEmptyTrimmed(req.TaskKey, card.TaskKey)
	partRef := firstNonEmptyTrimmed(req.Part, req.PartKey, card.PartKey)
	var matches []string
	for _, t := range snap.Tasks {
		if taskRef != "" && t.ID != taskRef && !strings.EqualFold(fmt.Sprintf("VRN-%d", t.Number), taskRef) {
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
		return snap.Rev, "", problem("Найдено несколько принятых коммитов для задачи; укажите part, sha или review_request_id")
	}
	return snap.Rev, "", nil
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
			return gitcheck.Integration{}, problem(plan.Warnings[0])
		}
		if plan.MergeBlocked != "" {
			return gitcheck.Integration{}, problem(plan.MergeBlocked)
		}
		if !plan.CanMerge {
			return gitcheck.Integration{}, chiefConflictError{msg: "слияние недоступно по A4-проверкам Git (dirty tree, конфликт или устаревшая ветка)"}
		}
		return plan, nil
	}
	return gitcheck.Integration{}, chiefConflictError{msg: "не найден готовый к A4-слиянию результат в очереди Git"}
}

func (e *deskChiefEngine) routeUnblockReplanContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req unblockConflictPayload) ([]CoordinatorDispatch, string, error) {
	taskID, err := resolveChiefTaskID(ctx, q, firstNonEmptyTrimmed(req.TaskKey, card.TaskKey))
	if err != nil {
		return nil, "", err
	}
	title := firstNonEmptyTrimmed(req.Title, card.Title, "Предложение перепланирования")
	body := firstNonEmptyTrimmed(req.Body, req.Reason, card.Summary, "Предложение перепланирования по карточке unblock_conflict.")
	res, err := e.applyDeskCmd(ctx, q, Command{Action: "receive", Task: taskID, Title: clampRuneLen(title, 160), Body: body, Sender: "Вы"})
	if err != nil {
		return nil, "", err
	}
	return nil, fmt.Sprintf("создано письмо предложения перепланирования #%d через A1/A2-гейт", res.Letter), nil
}

func (e *deskChiefEngine) routeTriageIntakeContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req triageIntakePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", problem("Некорректный JSON в proposed_action для triage_intake")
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

func (e *deskChiefEngine) resolveIntakeTriageTarget(ctx context.Context, req triageIntakePayload) (int64, *CoordinatorIntakeJobView, error) {
	intake, letterID, jobID := e.app.intakeEngine(), req.LetterID, max(req.IntakeJobID, req.IntakeID)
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
		if jobs, err := intake.listJobs(ctx, "", maxIntakeListLimit, true); err == nil {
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

func (e *deskChiefEngine) routeTriageLinkTask(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req triageIntakePayload, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	taskRef := firstNonEmptyTrimmed(req.TaskKey, card.TaskKey)
	if taskRef == "" {
		return nil, "", problem("Для triage_intake=link_task укажите task_key")
	}
	taskID, err := resolveChiefTaskID(ctx, q, taskRef)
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

func (e *deskChiefEngine) routeTriageDismiss(ctx context.Context, q *dbgen.Queries, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	if letterID > 0 {
		if _, err := e.applyDeskCmd(ctx, q, Command{Action: "dismiss", ID: letterID}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("входящее письмо #%d отклонено (dismiss) через A1-гейт", letterID), nil
	}
	if job != nil {
		return nil, fmt.Sprintf("материал intake #%d (%s) отклонён оператором (без создания письма)", job.ID, job.SourceRef), nil
	}
	return nil, "", problem("Для triage_intake=dismiss укажите letter_id, intake_job_id или source_ref")
}

func (e *deskChiefEngine) routeTriagePromote(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, req triageIntakePayload, action string, letterID int64, job *CoordinatorIntakeJobView) ([]CoordinatorDispatch, string, error) {
	if action == "promote" && letterID > 0 {
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "take", ID: letterID, Title: clampRuneLen(req.Title, 160), Repo: e.app.project})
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

func (e *deskChiefEngine) routePlanProposalContour3(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req planProposalPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", problem("Некорректный JSON в proposed_action для plan_proposal")
	}
	action, hasRows := strings.ToLower(strings.TrimSpace(req.Action)), hasValidCriteriaRows(req.Rows)
	hasText, taskRef := strings.TrimSpace(req.Title) != "" && strings.TrimSpace(req.Body) != "", strings.TrimSpace(req.TaskKey)
	if action == "plan" || (action == "" && hasRows && (taskRef != "" || (strings.TrimSpace(card.TaskKey) != "" && !hasText))) {
		if !hasRows {
			return nil, "", problem("Для plan_proposal=plan укажите непустые rows")
		}
		taskRef = firstNonEmptyTrimmed(taskRef, card.TaskKey)
		taskID, err := resolveChiefTaskID(ctx, q, taskRef)
		if err != nil {
			return nil, "", err
		}
		if taskID == "" {
			return nil, "", problem("Для plan_proposal=plan укажите task_key")
		}
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "plan", Task: taskID, Rows: req.Rows, Replace: req.Replace, Spec: strings.TrimSpace(req.Spec)})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("создан запрос на утверждение плана A2 #%d для задачи %s", res.Request, taskRef), nil
	}
	if action == "receive" || action == "create_proposal" || (action == "" && hasText) {
		title := firstNonEmptyTrimmed(req.Title, card.Title)
		body := firstNonEmptyTrimmed(req.Body, card.Summary, joinCardRationale(card.Rationale))
		if title == "" || body == "" {
			return nil, "", problem("Для plan_proposal (A1) укажите title и body")
		}
		var taskID string
		if action != "create_proposal" && taskRef != "" {
			var err error
			if taskID, err = resolveChiefTaskID(ctx, q, taskRef); err != nil {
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

func resolveChiefTaskID(ctx context.Context, q *dbgen.Queries, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || uuidPattern.MatchString(ref) {
		return ref, nil
	}
	upper := strings.ToUpper(ref)
	if strings.HasPrefix(upper, "VRN-") {
		n, err := strconv.ParseInt(strings.TrimPrefix(upper, "VRN-"), 10, 32)
		if err != nil || n <= 0 {
			return "", problem(fmt.Sprintf("Некорректный ключ задачи %q", ref))
		}
		num := int32(n)
		id, err := q.SubmitGetTaskIDByNumber(ctx, &num)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", problem(fmt.Sprintf("Задача %s не найдена", upper))
		}
		return id, err
	}
	return "", problem(fmt.Sprintf("Некорректный идентификатор задачи %q", ref))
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

func intakeProposalText(card dbgen.CoordinatorActionCard, req triageIntakePayload, job *CoordinatorIntakeJobView) (string, string) {
	briefSummary := ""
	if job != nil && job.IntakeBrief != nil {
		briefSummary = strings.TrimSpace(job.IntakeBrief.Summary)
	}
	title := firstNonEmptyTrimmed(req.Title, card.Title, "Разбор входящего intake")
	body := firstNonEmptyTrimmed(req.Body, req.Reason, briefSummary, card.Summary, "Материал intake передан оператором из карточки triage_intake.")
	if job != nil && !strings.Contains(body, job.SourceRef) {
		body = fmt.Sprintf("%s\n\nИсточник intake: %s (job #%d, integrity=%s).", body, job.SourceRef, job.ID, job.Integrity)
	}
	return title, body
}

func ensureStandaloneProposalBody(title, body, origin string) string {
	if ticket.MatchString(title+" "+body) && !discoveredFromLine.MatchString(body) {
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

func firstNonEmptyTrimmed(vals ...string) string {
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

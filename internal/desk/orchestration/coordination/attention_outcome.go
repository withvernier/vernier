package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
	"vernier/internal/security"
)

const (
	AttentionOutcomeAnswered           = "answered"
	AttentionOutcomeIncorporated       = "incorporated"
	AttentionOutcomeNeedsClarification = "needs_clarification"
	AttentionOutcomeRequiresReplan     = "requires_replan"
	AttentionOutcomeBlocked            = "blocked"

	attentionOutcomeMaxTextRunes = 4096
)

type attentionOutcomeEffect struct {
	status        string
	outcomeRef    string
	actionCardID  *int64
	replyLetterID *int64
	event         StreamEvent
}

func (a *Services) resolveTaskAttentionOutcome(ctx context.Context, taskRef string, attentionID int64, req resolveTaskAttentionRequest) (resolveTaskAttentionResponse, error) {
	if a.DB == nil {
		return resolveTaskAttentionResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage)
	}
	if err := authorizeAttentionResolve(ctx); err != nil {
		return resolveTaskAttentionResponse{}, err
	}
	sanitized, err := validateAttentionResolveRequest(ctx, attentionID, req)
	if err != nil {
		return resolveTaskAttentionResponse{}, err
	}

	var (
		resp  resolveTaskAttentionResponse
		event StreamEvent
	)
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var txErr error
		resp, event, txErr = a.resolveTaskAttentionOutcomeTx(ctx, tx, taskRef, attentionID, sanitized)
		return txErr
	})
	if err != nil {
		return resolveTaskAttentionResponse{}, err
	}
	if event.Kind != "" {
		a.PublishEvent(event)
	}
	return resp, nil
}

func (a *Services) resolveTaskAttentionOutcomeTx(
	ctx context.Context, tx pgx.Tx, taskRef string, attentionID int64, req resolveTaskAttentionRequest,
) (resolveTaskAttentionResponse, StreamEvent, error) {
	q := dbgen.New(tx)
	project, err := q.GetProjectIdentity(ctx, a.Project)
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, mapAttentionResolveLookupErr(err, "Проект не найден.")
	}
	taskID, err := ResolveChiefTaskIDWithPrefix(ctx, q, taskRef, effectiveTaskPrefix(a))
	if err != nil || taskID == "" {
		return resolveTaskAttentionResponse{}, StreamEvent{}, deskkit.NotFound("Задача не найдена.")
	}
	number, taskRev, err := lockAttentionRetryTask(ctx, tx, taskID)
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, mapAttentionResolveLookupErr(err, "Задача не найдена.")
	}
	taskKey := riskpath.FormatTaskKey(effectiveTaskPrefix(a), number)

	row, err := q.LockAttentionForWorkerOutcome(ctx, dbgen.LockAttentionForWorkerOutcomeParams{
		ProjectID: project.ProjectID, TaskID: taskID, ID: attentionID,
	})
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, mapAttentionResolveLookupErr(err, "Запись task_attention не найдена.")
	}
	if existing, done, err := checkIdempotentAttentionOutcome(ctx, q, taskID, row, req); err != nil || done {
		return existing, StreamEvent{}, err
	}
	run, err := verifyAttentionAddresseeRun(ctx, q, taskID, row, req.RunID)
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, err
	}

	effect, err := a.applyWorkerAttentionOutcome(ctx, tx, project.ProjectID, taskID, taskKey, taskRev, row, run, req)
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, err
	}
	completedAt, err := q.SetTaskAttentionWorkerOutcome(ctx, dbgen.SetTaskAttentionWorkerOutcomeParams{
		Status: effect.status, OutcomeKind: req.Outcome, OutcomeRef: effect.outcomeRef,
		ActionCardID: effect.actionCardID, ProjectID: project.ProjectID,
		TaskID: taskID, ID: attentionID, AssignedRunID: req.RunID,
	})
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, deskkit.Conflict("Не удалось зафиксировать исход task_attention: состояние изменилось.")
	}
	rev, err := q.BumpDeskRev(ctx)
	if err != nil {
		return resolveTaskAttentionResponse{}, StreamEvent{}, err
	}
	effect.event.Rev = rev
	return resolveTaskAttentionResponse{
		TaskID: taskID, AttentionID: row.ID, SourceLetterID: row.SourceLetterID,
		SourceURI: attentionLetterURI(row.SourceLetterID), RunID: req.RunID,
		Status: effect.status, Outcome: req.Outcome, OutcomeRef: effect.outcomeRef,
		ActionCardID: effect.actionCardID, ReplyLetterID: effect.replyLetterID,
		Rev: rev, CompletedAt: completedAt,
	}, effect.event, nil
}

func validateAttentionResolveRequest(ctx context.Context, attentionID int64, req resolveTaskAttentionRequest) (resolveTaskAttentionRequest, error) {
	if attentionID <= 0 || req.RunID <= 0 {
		return req, deskkit.BadRequest("Укажите положительные attention_id и run_id.")
	}
	req.Outcome = strings.TrimSpace(req.Outcome)
	if !isValidWorkerAttentionOutcome(req.Outcome) {
		return req, deskkit.BadRequest("Неизвестный исход task_attention.")
	}
	req.OutcomeRef = strings.TrimSpace(req.OutcomeRef)
	var err error
	if req.Body, err = sanitizeOutcomeText(ctx, req.Body); err != nil {
		return req, err
	}
	if req.Reason, err = sanitizeOutcomeText(ctx, req.Reason); err != nil {
		return req, err
	}
	return req, nil
}

func verifyAttentionAddresseeRun(
	ctx context.Context, q *dbgen.Queries, taskID string, row dbgen.LockAttentionForWorkerOutcomeRow, runID int64,
) (dbgen.GetAttentionWorkerRunRow, error) {
	if row.Status != "waiting_worker" {
		return dbgen.GetAttentionWorkerRunRow{}, deskkit.Conflict("Обязательство task_attention не находится в статусе waiting_worker.")
	}
	if row.AssignedRunID == nil || *row.AssignedRunID != runID {
		return dbgen.GetAttentionWorkerRunRow{}, deskkit.Forbidden("Исход task_attention может зафиксировать только назначенный запуск (assigned_run_id).")
	}
	run, err := q.GetAttentionWorkerRun(ctx, dbgen.GetAttentionWorkerRunParams{RunID: runID, TaskID: taskID})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.GetAttentionWorkerRunRow{}, deskkit.Forbidden("Указанный запуск не принадлежит этой задаче.")
	}
	if err != nil {
		return dbgen.GetAttentionWorkerRunRow{}, err
	}
	if !run.Active || run.Superseded {
		return dbgen.GetAttentionWorkerRunRow{}, deskkit.Conflict("Запуск уже завершён или сменён; старый адресат не может зафиксировать исход.")
	}
	return run, nil
}

func authorizeAttentionResolve(ctx context.Context) error {
	p := deskkit.PrincipalFromContext(ctx)
	if !p.IsAgent() && !p.IsOperator() {
		return deskkit.Forbidden("Фиксация исхода task_attention доступна только агенту или оператору.")
	}
	if p.IsOperator() && p.IsViewer() {
		return deskkit.Forbidden("Роль viewer не допускает изменение состояния task_attention.")
	}
	return nil
}

func isValidWorkerAttentionOutcome(outcome string) bool {
	switch outcome {
	case AttentionOutcomeAnswered, AttentionOutcomeIncorporated,
		AttentionOutcomeNeedsClarification, AttentionOutcomeRequiresReplan, AttentionOutcomeBlocked:
		return true
	default:
		return false
	}
}

func sanitizeOutcomeText(ctx context.Context, raw string) (string, error) {
	cleaned, _ := security.StripIngressUnicode(raw)
	redacted, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(redacted)
	if utf8.RuneCountInString(trimmed) > attentionOutcomeMaxTextRunes {
		return "", deskkit.BadRequest("Текст исхода task_attention превышает допустимый предел 4096 символов.")
	}
	return trimmed, nil
}

func mapAttentionResolveLookupErr(err error, notFoundMsg string) error {
	var prob deskkit.Problem
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &prob) {
		return deskkit.NotFound(notFoundMsg)
	}
	return err
}

func checkIdempotentAttentionOutcome(ctx context.Context, q *dbgen.Queries, taskID string, row dbgen.LockAttentionForWorkerOutcomeRow, req resolveTaskAttentionRequest) (resolveTaskAttentionResponse, bool, error) {
	switch row.Status {
	case "replied", "completed", "escalated", "superseded":
	default:
		return resolveTaskAttentionResponse{}, false, nil
	}
	if row.AssignedRunID == nil || *row.AssignedRunID != req.RunID {
		return resolveTaskAttentionResponse{}, false, deskkit.Conflict("Обязательство task_attention уже закрыто другим запуском.")
	}
	storedKind, storedRef := "", ""
	if row.OutcomeKind != nil {
		storedKind = *row.OutcomeKind
	}
	if row.OutcomeRef != nil {
		storedRef = *row.OutcomeRef
	}
	if storedKind != req.Outcome {
		return resolveTaskAttentionResponse{}, false, deskkit.Conflict("Обязательство task_attention уже закрыто с другим исходом.")
	}
	if req.OutcomeRef != "" && normalizeAttentionRefForCompare(req.OutcomeRef) != storedRef {
		return resolveTaskAttentionResponse{}, false, deskkit.Conflict("Обязательство task_attention уже закрыто с другой ссылкой на артефакт.")
	}
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return resolveTaskAttentionResponse{}, false, err
	}
	var replyID *int64
	if id, ok := parseAttentionLetterRef(storedRef); ok {
		replyID = &id
	}
	return resolveTaskAttentionResponse{
		TaskID: taskID, AttentionID: row.ID, SourceLetterID: row.SourceLetterID,
		SourceURI: attentionLetterURI(row.SourceLetterID), RunID: req.RunID,
		Status: row.Status, Outcome: storedKind, OutcomeRef: storedRef,
		ActionCardID: row.ActionCardID, ReplyLetterID: replyID,
		Idempotent: true, Rev: rev, CompletedAt: row.CompletedAt,
	}, true, nil
}

func (a *Services) applyWorkerAttentionOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string, taskRev int64,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	switch req.Outcome {
	case AttentionOutcomeAnswered:
		return a.resolveAnsweredOutcome(ctx, tx, projectID, taskID, taskKey, row, run, req)
	case AttentionOutcomeIncorporated:
		return a.resolveIncorporatedOutcome(ctx, tx, projectID, taskID, taskKey, row, run, req)
	case AttentionOutcomeNeedsClarification:
		return a.resolveNeedsClarificationOutcome(ctx, tx, projectID, taskID, taskKey, taskRev, row, run, req)
	case AttentionOutcomeRequiresReplan:
		return a.resolveRequiresReplanOutcome(ctx, tx, projectID, taskID, taskKey, taskRev, row, run, req)
	case AttentionOutcomeBlocked:
		return a.resolveBlockedOutcome(ctx, tx, projectID, taskID, taskKey, taskRev, row, run, req)
	default:
		return attentionOutcomeEffect{}, deskkit.BadRequest("Неизвестный исход task_attention.")
	}
}

func (a *Services) resolveAnsweredOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	if req.OutcomeRef != "" {
		letterID, canonical, err := verifyAttentionLetterRef(ctx, dbgen.New(tx), taskID, row.SourceLetterID, req.OutcomeRef)
		if err != nil {
			return attentionOutcomeEffect{}, err
		}
		return attentionOutcomeEffect{
			status: "replied", outcomeRef: canonical, replyLetterID: &letterID,
			event: StreamEvent{Kind: "task_attention", Task: taskKey, Letter: letterID},
		}, nil
	}
	if req.Body == "" {
		return attentionOutcomeEffect{}, deskkit.BadRequest("Для исхода answered укажите ссылку на письмо в треде (outcome_ref) или текст ответа (body).")
	}
	if run.Tainted {
		return attentionOutcomeEffect{}, deskkit.ErrTaintBlocked
	}
	letterID, err := insertWorkerAttentionLetter(ctx, dbgen.New(tx), projectID, taskID, row, run, req.Outcome, "Ответ воркера по треду", req.Body)
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	return attentionOutcomeEffect{
		status: "replied", outcomeRef: attentionLetterURI(letterID), replyLetterID: &letterID,
		event: StreamEvent{Kind: "task_attention", Task: taskKey, Letter: letterID},
	}, nil
}

func (a *Services) resolveIncorporatedOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	if req.OutcomeRef != "" {
		canonical, replyID, err := verifyIncorporatedRef(ctx, dbgen.New(tx), taskID, row.SourceLetterID, req.OutcomeRef)
		if err != nil {
			return attentionOutcomeEffect{}, err
		}
		ev := StreamEvent{Kind: "task_attention", Task: taskKey}
		if replyID != nil {
			ev.Letter = *replyID
		}
		return attentionOutcomeEffect{status: "completed", outcomeRef: canonical, replyLetterID: replyID, event: ev}, nil
	}
	if req.Body == "" {
		return attentionOutcomeEffect{}, deskkit.BadRequest("Для исхода incorporated укажите проверяемую ссылку на артефакт (outcome_ref) или описание учёта (body).")
	}
	if run.Tainted {
		return attentionOutcomeEffect{}, deskkit.ErrTaintBlocked
	}
	letterID, err := insertWorkerAttentionLetter(ctx, dbgen.New(tx), projectID, taskID, row, run, req.Outcome, "Уточнение учтено в рамках плана", req.Body)
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	return attentionOutcomeEffect{
		status: "completed", outcomeRef: attentionLetterURI(letterID), replyLetterID: &letterID,
		event: StreamEvent{Kind: "task_attention", Task: taskKey, Letter: letterID},
	}, nil
}

func (a *Services) resolveNeedsClarificationOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string, taskRev int64,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	if req.OutcomeRef != "" {
		letterID, canonical, err := verifyAttentionLetterRef(ctx, dbgen.New(tx), taskID, row.SourceLetterID, req.OutcomeRef)
		if err != nil {
			return attentionOutcomeEffect{}, err
		}
		return attentionOutcomeEffect{
			status: "replied", outcomeRef: canonical, replyLetterID: &letterID,
			event: StreamEvent{Kind: "task_attention", Task: taskKey, Letter: letterID},
		}, nil
	}
	note := firstNonEmpty(req.Reason, req.Body)
	if note == "" {
		return attentionOutcomeEffect{}, deskkit.BadRequest("Для исхода needs_clarification укажите ссылку на письмо с вопросом (outcome_ref) или текст вопроса (reason/body).")
	}
	return a.createWorkerOutcomeCard(ctx, tx, projectID, taskKey, taskRev, row, run, req.Outcome,
		"Воркер запросил уточнение по треду", note, "")
}

func (a *Services) resolveRequiresReplanOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string, taskRev int64,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	var proposalRef string
	if req.OutcomeRef != "" {
		ref, _, err := verifyIncorporatedRef(ctx, dbgen.New(tx), taskID, row.SourceLetterID, req.OutcomeRef)
		if err != nil {
			return attentionOutcomeEffect{}, err
		}
		proposalRef = ref
	}
	note := firstNonEmpty(req.Reason, req.Body)
	if note == "" && proposalRef == "" {
		return attentionOutcomeEffect{}, deskkit.BadRequest("Для исхода requires_replan укажите обоснование (reason/body) или ссылку на предложение (outcome_ref).")
	}
	summary := note
	if summary == "" {
		summary = fmt.Sprintf("Воркер сообщил о необходимости перепланирования (ссылка: %s). Текущий утверждённый план сохраняет силу до решения.", proposalRef)
	}
	return a.createWorkerOutcomeCard(ctx, tx, projectID, taskKey, taskRev, row, run, req.Outcome,
		"Воркер сообщил о необходимости перепланирования", summary, proposalRef)
}

func (a *Services) resolveBlockedOutcome(
	ctx context.Context, tx pgx.Tx, projectID, taskID, taskKey string, taskRev int64,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow, req resolveTaskAttentionRequest,
) (attentionOutcomeEffect, error) {
	note := firstNonEmpty(req.Reason, req.Body)
	if note == "" {
		return attentionOutcomeEffect{}, deskkit.BadRequest("Для исхода blocked укажите видимую причину блокировки (reason/body).")
	}
	return a.createWorkerOutcomeCard(ctx, tx, projectID, taskKey, taskRev, row, run, req.Outcome,
		"Воркер заблокирован при обработке треда", note, "")
}

func (a *Services) createWorkerOutcomeCard(
	ctx context.Context, tx pgx.Tx, projectID, taskKey string, taskRev int64,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow,
	outcome, title, summary, proposalRef string,
) (attentionOutcomeEffect, error) {
	q := dbgen.New(tx)
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	sourceURI := attentionLetterURI(row.SourceLetterID)
	rationale, err := json.Marshal([]string{sourceURI})
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	proposedAction, err := json.Marshal(struct {
		Kind        string `json:"kind"`
		AttentionID int64  `json:"attention_id"`
		RunID       int64  `json:"run_id"`
		PartKey     string `json:"part_key"`
		SourceURI   string `json:"source_uri"`
		Reason      string `json:"reason"`
		ProposalRef string `json:"proposal_ref,omitempty"`
	}{"worker_" + outcome, row.ID, run.ID, run.Part, sourceURI, summary, proposalRef})
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	effectKey := fmt.Sprintf("task_attention_outcome:%s:%d:run:%d:%s", projectID, row.ID, run.ID, outcome)
	digest := fmt.Sprintf("%s:%d", effectKey, taskRev)
	turnID, err := insertAttentionServiceTurn(ctx, tx, a.Project, effectKey, digest, rev)
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	card, err := q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
		TurnID: turnID, Kind: coordinator.CardKindEscalationA3, Priority: 2, RiskLevel: coordinator.RiskLow,
		Confidentiality: coordinator.IntakeConfidentialityPrivate, DedupeKey: effectKey, StateDigest: digest,
		TaskKey: taskKey, PartKey: run.Part, Title: title, Summary: summary, Rationale: rationale, ProposedAction: proposedAction,
	})
	if err != nil {
		return attentionOutcomeEffect{}, err
	}
	cardID := card.ID
	return attentionOutcomeEffect{
		status: "escalated", outcomeRef: fmt.Sprintf("card:%d", cardID), actionCardID: &cardID,
		event: StreamEvent{Kind: "coordinator_card", Task: taskKey, Request: cardID, Private: true},
	}, nil
}

func insertWorkerAttentionLetter(
	ctx context.Context, q *dbgen.Queries, projectID, taskID string,
	row dbgen.LockAttentionForWorkerOutcomeRow, run dbgen.GetAttentionWorkerRunRow,
	outcome, title, body string,
) (int64, error) {
	sender := firstNonEmpty(run.Holder, "Агент")
	letterID, err := q.SubmitInsertMessage(ctx, dbgen.SubmitInsertMessageParams{
		Account:    "local",
		ExternalID: fmt.Sprintf("task_attention_outcome:%s:%d:run:%d:%s", projectID, row.ID, run.ID, outcome),
	})
	if err != nil {
		return 0, err
	}
	if err := q.SubmitInsertLetter(ctx, dbgen.SubmitInsertLetterParams{
		ID: letterID, Sender: sender, Title: title, Body: body, Private: false, Status: "linked",
	}); err != nil {
		return 0, err
	}
	if err := q.SubmitInsertMessageTask(ctx, dbgen.SubmitInsertMessageTaskParams{MessageID: letterID, TaskID: taskID}); err != nil {
		return 0, err
	}
	if err := q.SubmitInsertReply(ctx, dbgen.SubmitInsertReplyParams{LetterID: letterID, ParentID: row.SourceLetterID}); err != nil {
		return 0, err
	}
	ingress := firstNonEmpty(deskkit.PrincipalFromContext(ctx).ID, "agent:worker")
	if err := q.InsertAttributedMessageProvenance(ctx, dbgen.InsertAttributedMessageProvenanceParams{
		MessageID: letterID, Channel: "local", SenderKind: "agent",
		IngressPrincipalID: &ingress, AuthorPrincipalID: &ingress,
		Integrity: "trusted", Confidentiality: "public",
		AuditFindings: json.RawMessage("[]"), Authorship: "agent",
	}); err != nil {
		return 0, err
	}
	return letterID, nil
}

func verifyAttentionLetterRef(ctx context.Context, q *dbgen.Queries, taskID string, sourceLetterID int64, raw string) (int64, string, error) {
	letterID, ok := parseAttentionLetterRef(raw)
	if !ok {
		return 0, "", deskkit.BadRequest("Некорректная ссылка на письмо: ожидается vernier://self/this/-/letters/{id}.")
	}
	verified, err := q.VerifyAttentionReplyLetter(ctx, dbgen.VerifyAttentionReplyLetterParams{
		LetterID: letterID, TaskID: taskID, SourceLetterID: sourceLetterID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", deskkit.BadRequest("Ссылка на письмо не найдена в публичном треде этой задачи или указывает на исходное письмо.")
	}
	if err != nil {
		return 0, "", err
	}
	return verified, attentionLetterURI(verified), nil
}

func verifyIncorporatedRef(ctx context.Context, q *dbgen.Queries, taskID string, sourceLetterID int64, raw string) (string, *int64, error) {
	if _, ok := parseAttentionLetterRef(raw); ok {
		letterID, canonical, err := verifyAttentionLetterRef(ctx, q, taskID, sourceLetterID, raw)
		if err != nil {
			return "", nil, err
		}
		return canonical, &letterID, nil
	}
	if canonical, ok := parseAttentionCommitRef(raw); ok {
		return canonical, nil, nil
	}
	if reviewID, ok := parseAttentionReviewRef(raw); ok {
		verified, err := q.VerifyAttentionReviewRequest(ctx, dbgen.VerifyAttentionReviewRequestParams{ReviewID: reviewID, TaskID: taskID})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, deskkit.BadRequest("Ссылка на review_request не найдена в этой задаче.")
		}
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("review:%d", verified), nil, nil
	}
	return "", nil, deskkit.BadRequest("Некорректная ссылка outcome_ref: ожидается vernier://self/this/-/letters/{id}, commit:{sha} или review:{id}.")
}

func parseAttentionLetterRef(raw string) (int64, bool) {
	tail, ok := strings.CutPrefix(strings.TrimSpace(raw), "vernier://self/this/-/letters/")
	if !ok || tail == "" || strings.Contains(tail, "/") {
		return 0, false
	}
	id, err := strconv.ParseInt(tail, 10, 64)
	return id, err == nil && id > 0
}

func parseAttentionCommitRef(raw string) (string, bool) {
	tail, ok := strings.CutPrefix(strings.TrimSpace(raw), "commit:")
	if !ok || len(tail) < 7 || len(tail) > 40 {
		return "", false
	}
	for i := 0; i < len(tail); i++ {
		c := tail[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", false
		}
	}
	return "commit:" + strings.ToLower(tail), true
}

func parseAttentionReviewRef(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	for _, prefix := range []string{"review:", "vernier://self/this/-/reviews/"} {
		if tail, ok := strings.CutPrefix(trimmed, prefix); ok && tail != "" && !strings.Contains(tail, "/") {
			id, err := strconv.ParseInt(tail, 10, 64)
			return id, err == nil && id > 0
		}
	}
	return 0, false
}

func normalizeAttentionRefForCompare(raw string) string {
	if id, ok := parseAttentionLetterRef(raw); ok {
		return attentionLetterURI(id)
	}
	if canonical, ok := parseAttentionCommitRef(raw); ok {
		return canonical
	}
	if id, ok := parseAttentionReviewRef(raw); ok {
		return fmt.Sprintf("review:%d", id)
	}
	return strings.TrimSpace(raw)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	chatReviewStaleErrMsg      = "Состояние задачи обновилось — откройте /pending, чтобы увидеть актуальные решения."
	chatActionCardStaleMsg     = "Карточка #%d устарела или уже обработана — откройте /pending для актуального списка."
	chatQuestionUnavailableMsg = "Вопрос #%d не найден или уже закрыт — откройте /pending для актуального списка."
)

type chatQuestionLetterDetail struct {
	Private bool     `json:"private"`
	Options []string `json:"options"`
}

func (b *ChatDeskBridge) decideReviewWithStaleHandling(ctx context.Context, reviewID, rev int64, act, reason string) (string, error) {
	if b.deps.ApplyDecision == nil {
		return "", errors.New("chat bridge: apply decision callback unavailable")
	}
	opCtx := ChatOperatorContext(ctx)
	err := b.deps.ApplyDecision(opCtx, reviewID, rev, act, reason)
	if err == nil {
		return formatChatReviewApplied(act, reviewID), nil
	}
	if isAlreadyResolvedChatErr(err) {
		return formatChatReviewAlreadyDecided(reviewID), nil
	}
	if !isChatStaleErr(err) {
		return "", err
	}
	q, qErr := b.queries()
	if qErr != nil {
		return "", errors.New(chatReviewStaleErrMsg)
	}
	alreadyDecided, stillPending := inspectReviewPendingState(ctx, q, reviewID)
	if alreadyDecided {
		return formatChatReviewAlreadyDecided(reviewID), nil
	}
	if !stillPending {
		return "", errors.New(chatReviewStaleErrMsg)
	}
	freshRev, revErr := q.GetDeskRev(ctx)
	if revErr != nil || freshRev <= rev {
		return "", errors.New(chatReviewStaleErrMsg)
	}
	return b.retryReviewDecisionOnce(ctx, opCtx, q, reviewID, freshRev, act, reason)
}

func (b *ChatDeskBridge) retryReviewDecisionOnce(ctx, opCtx context.Context, q *dbgen.Queries, reviewID, freshRev int64, act, reason string) (string, error) {
	retryErr := b.deps.ApplyDecision(opCtx, reviewID, freshRev, act, reason)
	if retryErr == nil {
		return formatChatReviewApplied(act, reviewID), nil
	}
	if isAlreadyResolvedChatErr(retryErr) {
		return formatChatReviewAlreadyDecided(reviewID), nil
	}
	if isChatStaleErr(retryErr) {
		if decidedAfter, _ := inspectReviewPendingState(ctx, q, reviewID); decidedAfter {
			return formatChatReviewAlreadyDecided(reviewID), nil
		}
		return "", errors.New(chatReviewStaleErrMsg)
	}
	return "", retryErr
}

func (b *ChatDeskBridge) decideActionCardWithStaleHandling(ctx context.Context, cardID int64, act string) (string, error) {
	reply, err := b.deps.DecideActionCard(ChatOperatorContext(ctx), cardID, act)
	if err == nil {
		return reply, nil
	}
	if isAlreadyResolvedChatErr(err) {
		return formatChatCardAlreadyProcessed(cardID), nil
	}
	if isChatActionCardConflictErr(err) {
		if b.isActionCardAlreadyProcessed(ctx, cardID, err) {
			return formatChatCardAlreadyProcessed(cardID), nil
		}
		return "", fmt.Errorf(chatActionCardStaleMsg, cardID)
	}
	return "", err
}

func inspectReviewPendingState(ctx context.Context, q *dbgen.Queries, reviewID int64) (alreadyDecided, stillPending bool) {
	if crit, err := q.ResolveCriticalActionRequest(ctx, reviewID); err == nil {
		if st, sErr := q.CriticalGetGateStatus(ctx, dbgen.CriticalGetGateStatusParams{TaskID: crit.TaskID, Part: crit.Part}); sErr == nil && strings.EqualFold(strings.TrimSpace(st), "pending") {
			return false, true
		}
	}
	if hasDecision, err := q.AutonomyHasDecision(ctx, reviewID); err == nil && hasDecision {
		return true, false
	}
	_, inboxErr := q.SubmitGetInboxTaskID(ctx, reviewID)
	if inboxErr == nil {
		return false, true
	}
	if errors.Is(inboxErr, pgx.ErrNoRows) {
		return true, false
	}
	return false, false
}

func (b *ChatDeskBridge) isActionCardAlreadyProcessed(ctx context.Context, cardID int64, cause error) bool {
	if q, err := b.queries(); err == nil {
		if card, cardErr := q.CoordinatorCardGetByID(ctx, cardID); cardErr == nil {
			switch strings.ToLower(strings.TrimSpace(card.Status)) {
			case "accepted", "rejected", "edited", "auto_executed", "overridden":
				return true
			default:
				return false
			}
		}
	}
	return strings.Contains(strings.ToLower(cause.Error()), "уже была обработана")
}

func isChatStaleErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, deskkit.Stale) || strings.Contains(strings.ToLower(err.Error()), "обновите страницу")
}

func isAlreadyResolvedChatErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "no rows in result set") || strings.Contains(lower, "not current or not assigned")
}

func isChatActionCardConflictErr(err error) bool {
	if err == nil {
		return false
	}
	return isChatStaleErr(err) || errors.Is(err, coord.ErrChiefCardConflict)
}

func formatChatReviewApplied(act string, reviewID int64) string {
	return fmt.Sprintf("Решение %s для review #%d применено.", act, reviewID)
}

func formatChatReviewAlreadyDecided(reviewID int64) string {
	return fmt.Sprintf("✅ Решение по review #%d уже принято ранее.", reviewID)
}

func formatChatCardAlreadyProcessed(cardID int64) string {
	return fmt.Sprintf("✅ Карточка #%d уже обработана ранее.", cardID)
}

// AnswerQuestion records an operator answer to a pending Desk question and
// maps missing/already-resolved errors to a human-readable fail-closed Russian error.
func (b *ChatDeskBridge) AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error) {
	q, err := b.queries()
	letterID, pErr := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err := cmp.Or(err, pErr); err != nil || letterID <= 0 {
		return "", cmp.Or(err, errors.New("chat bridge: invalid question_id"))
	}
	if b.deps.ApplyAnswer == nil {
		return "", errors.New("chat bridge: apply answer callback unavailable")
	}
	rev, rErr := q.GetDeskRev(ctx)
	if rErr != nil {
		return "", rErr
	}
	if err := b.deps.ApplyAnswer(ChatOperatorContext(ctx), strings.TrimSpace(taskKey), letterID, strings.TrimSpace(text), rev); err != nil {
		if isAlreadyResolvedChatErr(err) {
			return "", fmt.Errorf(chatQuestionUnavailableMsg, letterID)
		}
		return "", err
	}
	return fmt.Sprintf("Ответ на вопрос #%d записан.", letterID), nil
}

// GetQuestionOptions loads public answer options for a persisted Desk question
// so interactive chat buttons keep resolving after a Desk or plugin restart.
// Private questions fail closed and return nil, nil.
func (b *ChatDeskBridge) GetQuestionOptions(ctx context.Context, questionID string) ([]string, error) {
	letterID, err := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err != nil || letterID <= 0 {
		return nil, nil
	}
	q, err := b.queries()
	if err != nil {
		return nil, err
	}
	row, err := q.MailGetLetterDetailJSON(ctx, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(row.Letter) == 0 {
		return nil, nil
	}
	var detail chatQuestionLetterDetail
	if err := json.Unmarshal(row.Letter, &detail); err != nil {
		return nil, err
	}
	if detail.Private || len(detail.Options) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(detail.Options))
	for _, opt := range detail.Options {
		if clean := strings.TrimSpace(opt); clean != "" {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// RunChiefWakeStream subscribes to ChiefTurnStreamHub before executing wakeFn,
// forwards text_delta chunks to onDelta, and cleanly tears down the subscription
// before returning so no goroutines leak.
func RunChiefWakeStream(
	ctx context.Context,
	hub *coord.ChiefTurnStreamHub,
	wakeFn func(context.Context) (string, int, error),
	onDelta func(delta string),
) (string, int, error) {
	if hub == nil || onDelta == nil {
		return wakeFn(ctx)
	}
	_, _, ch, unsub := hub.Subscribe(0)
	stopPump := make(chan struct{})
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		var targetTurnID int64
		for {
			select {
			case <-stopPump:
				return
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				if targetTurnID == 0 && ev.TurnID > 0 && (ev.Type == "turn_start" || ev.Type == "text_delta") {
					targetTurnID = ev.TurnID
				}
				if targetTurnID > 0 && ev.TurnID > 0 && ev.TurnID != targetTurnID {
					continue
				}
				if ev.Type == "text_delta" && ev.Delta != "" {
					onDelta(ev.Delta)
				}
			}
		}
	}()
	summary, cards, err := wakeFn(ctx)
	close(stopPump)
	unsub()
	<-pumpDone
	return summary, cards, err
}

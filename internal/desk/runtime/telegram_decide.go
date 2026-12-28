package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	telegramReviewStaleErrMsg  = "Состояние задачи обновилось — откройте /pending, чтобы увидеть актуальные решения."
	telegramActionCardStaleMsg = "Карточка #%d устарела или уже обработана — откройте /pending для актуального списка."
)

func (b *TelegramDeskBridge) decideReviewWithStaleHandling(ctx context.Context, reviewID, rev int64, act, reason string) (string, error) {
	if b.deps.ApplyDecision == nil {
		return "", errors.New("telegram bridge: apply decision callback unavailable")
	}
	opCtx := TelegramOperatorContext(ctx)
	err := b.deps.ApplyDecision(opCtx, reviewID, rev, act, reason)
	if err == nil {
		return formatTelegramReviewApplied(act, reviewID), nil
	}
	if isAlreadyResolvedTelegramErr(err) {
		return formatTelegramReviewAlreadyDecided(reviewID), nil
	}
	if !isTelegramStaleErr(err) {
		return "", err
	}
	q, qErr := b.queries()
	if qErr != nil {
		return "", errors.New(telegramReviewStaleErrMsg)
	}
	alreadyDecided, stillPending := inspectReviewPendingState(ctx, q, reviewID)
	if alreadyDecided {
		return formatTelegramReviewAlreadyDecided(reviewID), nil
	}
	if !stillPending {
		return "", errors.New(telegramReviewStaleErrMsg)
	}
	freshRev, revErr := q.GetDeskRev(ctx)
	if revErr != nil || freshRev <= rev {
		return "", errors.New(telegramReviewStaleErrMsg)
	}
	return b.retryReviewDecisionOnce(ctx, opCtx, q, reviewID, freshRev, act, reason)
}

func (b *TelegramDeskBridge) retryReviewDecisionOnce(ctx, opCtx context.Context, q *dbgen.Queries, reviewID, freshRev int64, act, reason string) (string, error) {
	retryErr := b.deps.ApplyDecision(opCtx, reviewID, freshRev, act, reason)
	if retryErr == nil {
		return formatTelegramReviewApplied(act, reviewID), nil
	}
	if isAlreadyResolvedTelegramErr(retryErr) {
		return formatTelegramReviewAlreadyDecided(reviewID), nil
	}
	if isTelegramStaleErr(retryErr) {
		if decidedAfter, _ := inspectReviewPendingState(ctx, q, reviewID); decidedAfter {
			return formatTelegramReviewAlreadyDecided(reviewID), nil
		}
		return "", errors.New(telegramReviewStaleErrMsg)
	}
	return "", retryErr
}

func (b *TelegramDeskBridge) decideActionCardWithStaleHandling(ctx context.Context, cardID int64, act string) (string, error) {
	reply, err := b.deps.DecideActionCard(TelegramOperatorContext(ctx), cardID, act)
	if err == nil {
		return reply, nil
	}
	if isAlreadyResolvedTelegramErr(err) {
		return formatTelegramCardAlreadyProcessed(cardID), nil
	}
	if isTelegramActionCardConflictErr(err) {
		if b.isActionCardAlreadyProcessed(ctx, cardID, err) {
			return formatTelegramCardAlreadyProcessed(cardID), nil
		}
		return "", fmt.Errorf(telegramActionCardStaleMsg, cardID)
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

func (b *TelegramDeskBridge) isActionCardAlreadyProcessed(ctx context.Context, cardID int64, cause error) bool {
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

func isTelegramStaleErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, deskkit.Stale) || strings.Contains(strings.ToLower(err.Error()), "обновите страницу")
}

func isAlreadyResolvedTelegramErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "no rows in result set") || strings.Contains(lower, "not current or not assigned")
}

func isTelegramActionCardConflictErr(err error) bool {
	if err == nil {
		return false
	}
	return isTelegramStaleErr(err) || errors.Is(err, coord.ErrChiefCardConflict)
}

func formatTelegramReviewApplied(act string, reviewID int64) string {
	return fmt.Sprintf("Решение %s для review #%d применено.", act, reviewID)
}

func formatTelegramReviewAlreadyDecided(reviewID int64) string {
	return fmt.Sprintf("✅ Решение по review #%d уже принято ранее.", reviewID)
}

func formatTelegramCardAlreadyProcessed(cardID int64) string {
	return fmt.Sprintf("✅ Карточка #%d уже обработана ранее.", cardID)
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

package coord

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

const (
	cardReconcileActor             = "system:card_reconcile"
	staleReasonTaskClosed          = "auto-expired: task closed or merged"
	staleReasonCoordinatorArmed    = "auto-expired: coordinator already armed"
	staleReasonBatchIncompatible   = "auto-expired: batch no longer compatible"
	staleReasonConflictResolved    = "auto-expired: conflict resolved"
	staleReasonGateAlreadyDecided  = "auto-expired: gate already decided"
	staleReasonDefaultTTLElapsed   = "auto-expired: default TTL elapsed"
	staleReasonExplicitTTLElapsed  = "auto-expired: TTL elapsed"
)

// DefaultActionCardTTL returns the server-side default expiry duration for a Coordinator Action Card kind.
func DefaultActionCardTTL(kind string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case coordinator.CardKindDispatchBatch:
		return 30 * time.Minute
	case coordinator.CardKindRecoveryAction, coordinator.CardKindUnblockConflict:
		return 2 * time.Hour
	case coordinator.CardKindGateDecision, coordinator.CardKindEscalationA3, coordinator.CardKindEscalationL3:
		return 24 * time.Hour
	case coordinator.CardKindPlanProposal, coordinator.CardKindTriageIntake, coordinator.CardKindHarnessImprovement:
		return 72 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// ReconcilePendingCards deterministically expires stale pending Coordinator Action Cards
// against the current ChiefStateSnapshot and database task states, returning how many cards were expired.
func ReconcilePendingCards(ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot) int {
	if q == nil {
		return 0
	}
	pgops.LogNonFatalErr("chief.reconcile.expire_stale", q.CoordinatorCardExpireStale(ctx))
	cards, err := q.CoordinatorCardList(ctx, dbgen.CoordinatorCardListParams{
		StatusFilter:   coordinator.CardStatusPending,
		IncludePrivate: true,
		RowLimit:       maxChiefCardsLimit,
	})
	if err != nil {
		pgops.LogNonFatalErr("chief.reconcile.list_pending", err)
		return 0
	}
	if len(cards) == 0 {
		return 0
	}
	closedTasks, evidenceCompleteTasks := loadTerminalTaskKeys(ctx, q, cards)
	now := time.Now()
	expired := 0
	for _, card := range cards {
		reason := staleCardReasonWithEvidenceAt(card, snap, closedTasks, evidenceCompleteTasks, now)
		if reason == "" {
			continue
		}
		if expirePendingCard(ctx, q, card.ID, reason) {
			expired++
		}
	}
	return expired
}

// ReconcilePendingCardsLightweight expires pending cards that are provably stale from DB state alone
// (explicit expires_at, default TTL elapsed with NULL expires_at, closed/merged task, or armed breaker).
func ReconcilePendingCardsLightweight(ctx context.Context, q *dbgen.Queries) int {
	if q == nil {
		return 0
	}
	pgops.LogNonFatalErr("chief.reconcile_light.expire_stale", q.CoordinatorCardExpireStale(ctx))
	cards, err := q.CoordinatorCardList(ctx, dbgen.CoordinatorCardListParams{
		StatusFilter:   coordinator.CardStatusPending,
		IncludePrivate: true,
		RowLimit:       maxChiefCardsLimit,
	})
	if err != nil {
		pgops.LogNonFatalErr("chief.reconcile_light.list_pending", err)
		return 0
	}
	if len(cards) == 0 {
		return 0
	}
	closedTasks, evidenceCompleteTasks := loadTerminalTaskKeys(ctx, q, cards)
	settings, settingsErr := q.CoordinatorGetSettings(ctx)
	snap := ChiefStateSnapshot{
		Settings: settings,
		Safety: coordinator.ChiefSafetyState{
			Mode:            settings.Mode,
			PausedByBreaker: settings.PausedByBreaker,
		},
	}
	now := time.Now()
	expired := 0
	for _, card := range cards {
		reason := lightweightStaleCardReason(card, snap, settingsErr == nil, closedTasks, evidenceCompleteTasks, now)
		if reason == "" {
			continue
		}
		if expirePendingCard(ctx, q, card.ID, reason) {
			expired++
		}
	}
	return expired
}

// StaleCardReason evaluates whether a pending action card is stale against snap and closedTasks.
// Returns an empty string if the card is still valid.
func StaleCardReason(card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot, closedTasks map[string]bool) string {
	return staleCardReasonWithEvidenceAt(card, snap, closedTasks, nil, time.Now())
}

func staleCardReasonWithEvidenceAt(
	card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot, closedTasks, evidenceCompleteTasks map[string]bool, now time.Time,
) string {
	if isCardTaskTerminal(card, closedTasks, evidenceCompleteTasks) {
		return staleReasonTaskClosed
	}
	switch strings.ToLower(strings.TrimSpace(card.Kind)) {
	case coordinator.CardKindRecoveryAction:
		if isArmedRecoveryCard(card, snap) {
			return staleReasonCoordinatorArmed
		}
	case coordinator.CardKindDispatchBatch:
		if isStaleDispatchBatchCard(card, snap) {
			return staleReasonBatchIncompatible
		}
	case coordinator.CardKindUnblockConflict:
		if isStaleUnblockConflictCard(card, snap) {
			return staleReasonConflictResolved
		}
	case coordinator.CardKindGateDecision:
		if isStaleGateDecisionCard(card, snap) {
			return staleReasonGateAlreadyDecided
		}
	}
	return ttlExpiredReason(card, now)
}

func lightweightStaleCardReason(
	card dbgen.CoordinatorActionCard,
	snap ChiefStateSnapshot,
	hasSettings bool,
	closedTasks map[string]bool,
	evidenceCompleteTasks map[string]bool,
	now time.Time,
) string {
	if isCardTaskTerminal(card, closedTasks, evidenceCompleteTasks) {
		return staleReasonTaskClosed
	}
	if hasSettings && strings.EqualFold(strings.TrimSpace(card.Kind), coordinator.CardKindRecoveryAction) {
		if isArmedRecoveryCard(card, snap) {
			return staleReasonCoordinatorArmed
		}
	}
	return ttlExpiredReason(card, now)
}

func isCardTaskTerminal(card dbgen.CoordinatorActionCard, closedTasks, evidenceCompleteTasks map[string]bool) bool {
	if isTaskClosed(card.TaskKey, closedTasks) {
		return true
	}
	if !isTaskClosed(card.TaskKey, evidenceCompleteTasks) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(card.Kind), coordinator.CardKindUnblockConflict) {
		return isMergeOrGateUnblockConflict(card)
	}
	return true
}

func isMergeOrGateUnblockConflict(card dbgen.CoordinatorActionCard) bool {
	var p coordinator.UnblockConflictPayload
	if len(strings.TrimSpace(string(card.ProposedAction))) > 0 {
		_ = json.Unmarshal(card.ProposedAction, &p)
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	reqID := cmp.Or(p.ReviewRequestID, p.RequestID)
	return action == "merge_result" || reqID > 0
}

func isTaskClosed(taskKey string, closedTasks map[string]bool) bool {
	if len(closedTasks) == 0 {
		return false
	}
	key := strings.TrimSpace(taskKey)
	if key == "" {
		return false
	}
	return closedTasks[key] || closedTasks[strings.ToUpper(key)]
}

func isArmedRecoveryCard(card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot) bool {
	if !isUnpauseOrResetBreakerPayload(card.ProposedAction) {
		return false
	}
	pausedByBreaker := snap.Safety.PausedByBreaker || snap.Settings.PausedByBreaker
	mode := cmp.Or(strings.TrimSpace(snap.Safety.Mode), strings.TrimSpace(snap.Settings.Mode))
	return !pausedByBreaker && !strings.EqualFold(mode, coordinator.ModePaused)
}

func isUnpauseOrResetBreakerPayload(raw json.RawMessage) bool {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return false
	}
	var payload struct {
		Action string `json:"action"`
		Paused *bool  `json:"paused"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(payload.Action)) {
	case "reset_breaker", "unpause", "arm":
		return true
	}
	if payload.Paused != nil && !*payload.Paused {
		return true
	}
	mode := strings.ToLower(strings.TrimSpace(payload.Mode))
	return mode == coordinator.ModeSuggest || mode == coordinator.ModeArmed
}

func isStaleDispatchBatchCard(card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot) bool {
	var req coordinator.DispatchTargets
	if len(strings.TrimSpace(string(card.ProposedAction))) > 0 {
		if err := json.Unmarshal(card.ProposedAction, &req); err != nil {
			return false
		}
	}
	compatSet := buildCompatibleSet(snap)
	dispatchByID, dispatchByKey := buildDispatchMaps(snap.Dispatches)

	ids := append(slices.Clone(req.DispatchIDs), req.IDs...)
	if len(req.Parts) > 0 {
		hasLivePart := false
		for _, p := range req.Parts {
			key := partKeyPair(p.TaskKey, p.PartKey)
			if key == "" || !compatSet[key] {
				continue
			}
			if row, exists := dispatchByKey[key]; exists && row.Status != coordinator.DispatchPendingConfirm {
				continue
			}
			hasLivePart = true
			break
		}
		if !hasLivePart {
			return true
		}
	}
	if len(ids) > 0 {
		hasLiveDispatch := false
		for _, id := range ids {
			row, exists := dispatchByID[id]
			if !exists || row.Status != coordinator.DispatchPendingConfirm {
				continue
			}
			if !compatSet[partKeyPair(row.TaskKey, row.PartKey)] {
				continue
			}
			hasLiveDispatch = true
			break
		}
		if !hasLiveDispatch {
			return true
		}
	}
	if len(req.Parts) == 0 && len(ids) == 0 {
		if key := partKeyPair(card.TaskKey, card.PartKey); key != "" {
			if !compatSet[key] {
				return true
			}
			if row, exists := dispatchByKey[key]; exists && row.Status != coordinator.DispatchPendingConfirm {
				return true
			}
		}
	}
	return false
}

func buildCompatibleSet(snap ChiefStateSnapshot) map[string]bool {
	out := make(map[string]bool, len(snap.Schedule.Compatible)+len(snap.Report.Compatible))
	for _, p := range snap.Schedule.Compatible {
		if key := partKeyPair(p.TaskKey, p.PartKey); key != "" {
			out[key] = true
		}
	}
	for _, p := range snap.Report.Compatible {
		if key := partKeyPair(p.Task, p.Part); key != "" {
			out[key] = true
		}
	}
	return out
}

func buildDispatchMaps(dispatches []dbgen.CoordinatorDispatch) (map[int64]dbgen.CoordinatorDispatch, map[string]dbgen.CoordinatorDispatch) {
	byID := make(map[int64]dbgen.CoordinatorDispatch, len(dispatches))
	byKey := make(map[string]dbgen.CoordinatorDispatch, len(dispatches))
	for _, d := range dispatches {
		byID[d.ID] = d
		if key := partKeyPair(d.TaskKey, d.PartKey); key != "" {
			byKey[key] = d
		}
	}
	return byID, byKey
}

func partKeyPair(taskKey, partKey string) string {
	t := strings.ToUpper(strings.TrimSpace(taskKey))
	p := strings.ToUpper(strings.TrimSpace(partKey))
	if t == "" || p == "" {
		return ""
	}
	return t + ":" + p
}

func isStaleUnblockConflictCard(card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot) bool {
	var p coordinator.UnblockConflictPayload
	if len(strings.TrimSpace(string(card.ProposedAction))) > 0 {
		_ = json.Unmarshal(card.ProposedAction, &p)
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	reqID := cmp.Or(p.ReviewRequestID, p.RequestID)
	if action != "merge_result" && reqID <= 0 {
		return false
	}
	sha := strings.TrimSpace(p.SHA)
	taskKey := cmp.Or(strings.TrimSpace(p.TaskKey), strings.TrimSpace(card.TaskKey))
	partKey := cmp.Or(strings.TrimSpace(p.PartKey), strings.TrimSpace(p.Part), strings.TrimSpace(card.PartKey))
	if reqID <= 0 && sha == "" && taskKey == "" {
		return false
	}
	return !matchesPendingDecision(snap.PendingDecisions, reqID, 0, sha, taskKey, partKey)
}

func isStaleGateDecisionCard(card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot) bool {
	var p coordinator.GateDecisionPayload
	if len(strings.TrimSpace(string(card.ProposedAction))) > 0 {
		if err := json.Unmarshal(card.ProposedAction, &p); err != nil {
			return false
		}
	}
	sha := strings.TrimSpace(p.SHA)
	taskKey := cmp.Or(strings.TrimSpace(p.TaskKey), strings.TrimSpace(card.TaskKey))
	partKey := cmp.Or(strings.TrimSpace(p.PartKey), strings.TrimSpace(card.PartKey))
	if p.RequestID <= 0 && p.LetterID <= 0 && sha == "" && taskKey == "" {
		return false
	}
	return !matchesPendingDecision(snap.PendingDecisions, p.RequestID, p.LetterID, sha, taskKey, partKey)
}

func matchesPendingDecision(
	decisions []coordinator.ChiefPendingDecision,
	reqID, letterID int64,
	sha, taskKey, partKey string,
) bool {
	for _, d := range decisions {
		if reqID > 0 {
			if d.RequestID == reqID {
				return true
			}
			continue
		}
		if letterID > 0 {
			if d.LetterID == letterID {
				return true
			}
			continue
		}
		if sha != "" && strings.EqualFold(strings.TrimSpace(d.SHA), sha) {
			return true
		}
		if taskKey != "" && strings.EqualFold(strings.TrimSpace(d.TaskKey), taskKey) {
			if partKey == "" || strings.TrimSpace(d.PartKey) == "" || strings.EqualFold(strings.TrimSpace(d.PartKey), partKey) {
				return true
			}
		}
	}
	return false
}

func ttlExpiredReason(card dbgen.CoordinatorActionCard, now time.Time) string {
	if card.ExpiresAt != nil {
		if !card.ExpiresAt.After(now) {
			return staleReasonExplicitTTLElapsed
		}
		return ""
	}
	if card.CreatedAt.IsZero() {
		return ""
	}
	if card.CreatedAt.Add(DefaultActionCardTTL(card.Kind)).Before(now) {
		return staleReasonDefaultTTLElapsed
	}
	return ""
}

func loadTerminalTaskKeys(ctx context.Context, q *dbgen.Queries, cards []dbgen.CoordinatorActionCard) (map[string]bool, map[string]bool) {
	closed := make(map[string]bool)
	evidenceComplete := make(map[string]bool)
	checked := make(map[string]bool)
	for _, card := range cards {
		rawKey := strings.TrimSpace(card.TaskKey)
		if rawKey == "" {
			continue
		}
		upper := strings.ToUpper(rawKey)
		if checked[upper] {
			continue
		}
		checked[upper] = true
		num, ok := parseVRNTaskNumber(upper)
		if !ok {
			continue
		}
		row, err := q.WorkGetTaskForCloseByNumber(ctx, &num)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			pgops.LogNonFatalErrf(err, "chief.reconcile.task_state(%s)", upper)
			continue
		}
		if strings.TrimSpace(row.ClosedStatus) != "" {
			closed[upper] = true
			continue
		}
		switch strings.ToLower(strings.TrimSpace(row.WorkState)) {
		case "merged", "closed":
			closed[upper] = true
		case "evidence_complete":
			evidenceComplete[upper] = true
		}
	}
	return closed, evidenceComplete
}

func parseVRNTaskNumber(taskKey string) (int32, bool) {
	trimmed := strings.ToUpper(strings.TrimSpace(taskKey))
	if !strings.HasPrefix(trimmed, "VRN-") {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(trimmed, "VRN-"), 10, 32)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int32(n), true
}

func expirePendingCard(ctx context.Context, q *dbgen.Queries, cardID int64, reason string) bool {
	_, err := q.CoordinatorCardDecide(ctx, dbgen.CoordinatorCardDecideParams{
		DecisionStatus:    coordinator.CardStatusExpired,
		DecidedBy:         cardReconcileActor,
		DecisionNote:      reason,
		HasOverrideAction: false,
		ID:                cardID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		pgops.LogNonFatalErrf(err, "chief.reconcile.expire_card(id=%d)", cardID)
		return false
	}
	return true
}

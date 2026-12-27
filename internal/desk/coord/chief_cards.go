package coord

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
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

const (
	defaultChiefCardsLimit = 50
	maxChiefCardsLimit     = 200
)

var (
	ErrChiefCardNotFound = errors.New("карточка координатора не найдена")
	ErrChiefCardConflict = errors.New("конфликт состояния карточки координатора")
)

type ChiefConflictError struct{ Message string }

func (e ChiefConflictError) Error() string        { return e.Message }
func (e ChiefConflictError) Is(target error) bool { return target == ErrChiefCardConflict }
func (e ChiefConflictError) Unwrap() error        { return ErrChiefCardConflict }

type CoordinatorCardsListResponse struct {
	Cards       []CoordinatorActionCardView `json:"cards"`
	StateDigest string                      `json:"state_digest"`
	Rev         int64                       `json:"rev"`
}
type CoordinatorCardDecideRequest struct {
	Decision            string          `json:"decision"`
	ExpectedStateDigest string          `json:"expected_state_digest,omitempty"`
	Note                string          `json:"note,omitempty"`
	OverridePayload     json.RawMessage `json:"override_payload,omitempty"`
}

// CardSnapshotSource supplies the active project's schedule, control level and pending decisions.
type CardSnapshotSource interface {
	ScheduleWithState(ctx context.Context) (schedule.Report, json.RawMessage, error)
	ControlLevel(ctx context.Context, q *dbgen.Queries) string
	PendingDecisions(ctx context.Context, rawState json.RawMessage, ctrlLevel string) []coordinator.ChiefPendingDecision
}

// ChiefCards reads the active project's schedule and control level for each snapshot.
type ChiefCards struct {
	Source CardSnapshotSource
}

func (e ChiefCards) List(ctx context.Context, q *dbgen.Queries, status, kind, taskKey string, limit int, executable func(string, json.RawMessage) bool) (CoordinatorCardsListResponse, error) {
	if q == nil {
		return CoordinatorCardsListResponse{}, errors.New("база данных не инициализирована")
	}

	pgops.LogNonFatalErr("chief.expire_stale_cards", q.CoordinatorCardExpireStale(ctx))
	snap, err := e.Snapshot(ctx, q)
	var failure *schedule.AssessmentFailure
	if errors.As(err, &failure) {
		return CoordinatorCardsListResponse{}, err
	}
	pgops.LogNonFatalErr("chief.list_cards.snapshot", err)
	if limit <= 0 {
		limit = defaultChiefCardsLimit
	}
	rows, err := q.CoordinatorCardList(ctx, dbgen.CoordinatorCardListParams{
		StatusFilter: strings.TrimSpace(status), KindFilter: strings.TrimSpace(kind),
		TaskKeyFilter: strings.TrimSpace(taskKey), IncludePrivate: true, RowLimit: int32(min(limit, maxChiefCardsLimit)),
	})
	if err != nil {
		return CoordinatorCardsListResponse{}, err
	}
	out := make([]CoordinatorActionCardView, 0, len(rows))
	for _, r := range rows {
		out = append(out, MapCoordinatorCardRow(r, executable))
	}
	return CoordinatorCardsListResponse{Cards: out, StateDigest: snap.StateDigest, Rev: snap.Rev}, nil
}

type ChiefStateSnapshot struct {
	Rev              int64
	StateDigest      string
	Settings         dbgen.CoordinatorSetting
	ChiefSettings    dbgen.CoordinatorChiefGetSettingsRow
	Dispatches       []dbgen.CoordinatorDispatch
	Report           schedule.Report
	Schedule         coordinator.ChiefScheduleProjection
	OpenCards        []coordinator.ChiefOpenCard
	PendingDecisions []coordinator.ChiefPendingDecision
	Safety           coordinator.ChiefSafetyState
}

func (e ChiefCards) Snapshot(ctx context.Context, q *dbgen.Queries) (ChiefStateSnapshot, error) {
	return e.snapshot(ctx, q, true)
}

func (e ChiefCards) SnapshotReadOnly(ctx context.Context, q *dbgen.Queries) (ChiefStateSnapshot, error) {
	return e.snapshot(ctx, q, false)
}

func (e ChiefCards) snapshot(ctx context.Context, q *dbgen.Queries, reconcile bool) (ChiefStateSnapshot, error) {
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return ChiefStateSnapshot{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	chiefSettings, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("chief.snapshot.get_desk_rev", revErr)
	report, rawState, err := e.Source.ScheduleWithState(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	level := e.Source.ControlLevel(ctx, q)
	pendingDecisions := e.Source.PendingDecisions(ctx, rawState, level)
	dispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return ChiefStateSnapshot{}, err
	}
	activeTaints := ActiveTaintsFailClosed(ctx, q)
	dispatchIDByKey, activeRuns := BuildChiefActiveRuns(dispatches, report.Active)
	compatible := make([]coordinator.ChiefSchedulePart, 0, len(report.Compatible))
	for _, p := range report.Compatible {
		compatible = append(compatible, coordinator.ChiefSchedulePart{
			TaskKey: p.Task, PartKey: p.Part, Title: p.Title, Repo: p.Repo,
			PlanVersion: p.Plan, Priority: p.PriorityTier(),
			DispatchID: dispatchIDByKey[p.Task+":"+p.Part], Paths: slices.Clone(p.Paths),
		})
	}
	waiting := make([]coordinator.ChiefWaitingPart, 0, len(report.Waiting))
	for _, w := range report.Waiting {
		waiting = append(waiting, coordinator.ChiefWaitingPart{TaskKey: w.Task, PartKey: w.Part, Reason: w.Reason})
	}
	snap := ChiefStateSnapshot{
		Rev: rev, StateDigest: CanonicalStateDigest(settings, dispatches, report, activeTaints),
		Settings: settings, ChiefSettings: chiefSettings, Dispatches: dispatches, Report: report,
		Schedule:         coordinator.ChiefScheduleProjection{Compatible: compatible, Waiting: waiting, Active: activeRuns},
		PendingDecisions: pendingDecisions,
		Safety: coordinator.ChiefSafetyState{
			Mode: settings.Mode, ControlLevel: level, PausedByBreaker: settings.PausedByBreaker, PauseReason: settings.PauseReason,
			ActiveTaints: activeTaints, WaveUsed: int(settings.WaveUsed),
			WaveBudget: int(settings.WaveBudget), MaxParallel: int(settings.MaxParallel),
		},
	}
	if reconcile {
		ReconcilePendingCards(ctx, q, snap)
	}
	pendingCards, pendingErr := q.CoordinatorCardListPendingPublic(ctx, 32)
	pgops.LogNonFatalErr("chief.snapshot.list_pending_cards", pendingErr)
	openCards := make([]coordinator.ChiefOpenCard, 0, len(pendingCards))
	for _, c := range pendingCards {
		openCards = append(openCards, coordinator.ChiefOpenCard{
			ID: c.ID, Kind: c.Kind, Priority: int(c.Priority), RiskLevel: c.RiskLevel,
			DedupeKey: c.DedupeKey, StateDigest: c.StateDigest, TaskKey: c.TaskKey,
			PartKey: c.PartKey, Title: c.Title, Confidentiality: c.Confidentiality,
		})
	}
	snap.OpenCards = openCards
	return snap, nil
}

func ValidateCardDecisionRequest(req CoordinatorCardDecideRequest) (string, string, bool, error) {
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	targets := map[string]string{"accept": coordinator.CardStatusAccepted, "reject": coordinator.CardStatusRejected, "edit": coordinator.CardStatusEdited}
	target, ok := targets[decision]
	if !ok {
		return "", "", false, deskkit.Problem("Недопустимое решение (разрешены: accept, reject, edit)")
	}
	hasOverride := len(strings.TrimSpace(string(req.OverridePayload))) > 0
	if decision == "edit" && !hasOverride {
		return "", "", false, deskkit.Problem("Для решения edit требуется непустой override_payload")
	}
	if hasOverride {
		var obj map[string]any
		if err := json.Unmarshal(req.OverridePayload, &obj); err != nil || obj == nil {
			return "", "", false, deskkit.Problem("override_payload должен быть валидным JSON-объектом")
		}
	}
	return decision, target, hasOverride, nil
}

// CardVerificationRuntime exposes circuit-breaker state and event publication for card freshness checks.
type CardVerificationRuntime interface {
	BreakerOpen() bool
	PublishEvent(deskkit.StreamEvent)
}

type CardVerifier struct {
	Runtime CardVerificationRuntime
}

func (e CardVerifier) expireCardConflict(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, rev int64, msg string) error {
	if q != nil {
		if _, expErr := q.CoordinatorCardMarkExpired(ctx, card.ID); expErr != nil && !errors.Is(expErr, pgx.ErrNoRows) {
			pgops.LogNonFatalErrf(expErr, "chief.mark_card_expired(id=%d)", card.ID)
		}
	}
	if e.Runtime != nil {
		e.Runtime.PublishEvent(deskkit.StreamEvent{
			Rev: rev, Kind: "coordinator_card", Task: card.TaskKey, Request: card.ID,
			Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate,
		})
	}
	return ChiefConflictError{Message: msg}
}

func recoveryActionName(card dbgen.CoordinatorActionCard) (string, int64, bool) {
	if card.Kind != coordinator.CardKindRecoveryAction {
		return "", 0, false
	}
	var req coordinator.RecoveryTarget
	if err := json.Unmarshal(card.ProposedAction, &req); err != nil {
		return "", 0, false
	}
	return strings.ToLower(strings.TrimSpace(req.Action)), req.DispatchID, true
}

func isWorkerDispatchingCard(card dbgen.CoordinatorActionCard) bool {
	if card.Kind == coordinator.CardKindDispatchBatch {
		return true
	}
	if card.Kind == coordinator.CardKindRecoveryAction {
		action, _, _ := recoveryActionName(card)
		return action == "retry" || action == "resume"
	}
	return false
}

func (e CardVerifier) VerifyFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot, decision, expected string) error {
	expected = strings.TrimSpace(expected)
	cardDigest := strings.TrimSpace(card.StateDigest)
	if decision == "reject" {
		if expected != "" && expected != cardDigest {
			return ChiefConflictError{Message: "expected_state_digest не совпадает со state_digest карточки"}
		}
		return nil
	}
	if expected == "" {
		return deskkit.Problem("Для accept/edit обязателен expected_state_digest")
	}
	if cardDigest == "" {
		return ChiefConflictError{Message: "у карточки отсутствует state_digest"}
	}
	if expected != cardDigest {
		return ChiefConflictError{Message: fmt.Sprintf("expected_state_digest не совпадает со state_digest карточки: ожидался %s, у карточки %s", expected, cardDigest)}
	}
	if reason := ttlExpiredReason(card, time.Now().UTC()); reason != "" {
		return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("срок актуальности карточки истёк (%s)", reason))
	}
	if len(snap.Safety.ActiveTaints) > 0 {
		return e.expireCardConflict(ctx, q, card, snap.Rev, "состояние безопасности деградировало: активен taint")
	}
	breakerTripped := snap.Settings.PausedByBreaker || (e.Runtime != nil && e.Runtime.BreakerOpen())
	if isWorkerDispatchingCard(card) {
		if breakerTripped {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "состояние безопасности деградировало: сработал FailFastBreaker")
		}
		if snap.Settings.Mode == coordinator.ModePaused {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "состояние безопасности деградировало: координатор в режиме paused")
		}
	}
	digestDrifted := strings.TrimSpace(snap.StateDigest) != "" && strings.TrimSpace(snap.StateDigest) != cardDigest
	switch card.Kind {
	case coordinator.CardKindDispatchBatch:
		return e.verifyDispatchBatchFreshness(ctx, q, card, snap)
	case coordinator.CardKindRecoveryAction:
		return e.verifyRecoveryActionFreshness(ctx, q, card, snap, breakerTripped)
	case coordinator.CardKindGateDecision:
		if digestDrifted && isStaleGateDecisionCard(card, snap) {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "карточка gate_decision устарела: состояние изменилось и решение по гейту уже неактуально")
		}
		return nil
	case coordinator.CardKindUnblockConflict:
		if digestDrifted && isStaleUnblockConflictCard(card, snap) {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "карточка unblock_conflict устарела: состояние изменилось и конфликт уже разрешён")
		}
		return nil
	default:
		return nil
	}
}

func (e CardVerifier) verifyDispatchBatchFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot) error {
	var req coordinator.DispatchTargets
	if len(strings.TrimSpace(string(card.ProposedAction))) > 0 {
		if err := json.Unmarshal(card.ProposedAction, &req); err != nil {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "карточка dispatch_batch содержит некорректный proposed_action")
		}
	}
	compatSet := make(map[string]bool, len(snap.Report.Compatible))
	for _, p := range snap.Report.Compatible {
		compatSet[p.Task+":"+p.Part] = true
	}
	byID := make(map[int64]dbgen.CoordinatorDispatch, len(snap.Dispatches))
	byKey := make(map[string]dbgen.CoordinatorDispatch, len(snap.Dispatches))
	for _, d := range snap.Dispatches {
		byID[d.ID] = d
		byKey[d.TaskKey+":"+d.PartKey] = d
	}
	for _, p := range req.Parts {
		key := strings.TrimSpace(p.TaskKey) + ":" + strings.TrimSpace(p.PartKey)
		if !compatSet[key] {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s больше не совместима по MWIS", key))
		}
		if row, ok := byKey[key]; ok && row.Status != coordinator.DispatchPendingConfirm {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s уже имеет статус %s", key, row.Status))
		}
	}
	ids := append(slices.Clone(req.DispatchIDs), req.IDs...)
	for _, id := range ids {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: dispatch #%d больше не в статусе pending_confirm", id))
		}
		if !compatSet[row.TaskKey+":"+row.PartKey] {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s:%s больше не совместима по MWIS", row.TaskKey, row.PartKey))
		}
	}
	if len(req.Parts) == 0 && len(ids) == 0 {
		if key := strings.TrimSpace(card.TaskKey) + ":" + strings.TrimSpace(card.PartKey); strings.TrimSpace(card.TaskKey) != "" && strings.TrimSpace(card.PartKey) != "" {
			if !compatSet[key] {
				return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s больше не совместима по MWIS", key))
			}
			if row, ok := byKey[key]; ok && row.Status != coordinator.DispatchPendingConfirm {
				return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s уже имеет статус %s", key, row.Status))
			}
		}
	}
	return nil
}

func (e CardVerifier) verifyRecoveryActionFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap ChiefStateSnapshot, breakerTripped bool) error {
	action, dispatchID, ok := recoveryActionName(card)
	if !ok {
		return nil
	}
	switch action {
	case "reset_breaker":
		if !breakerTripped && snap.Settings.Mode != coordinator.ModePaused {
			return e.expireCardConflict(ctx, q, card, snap.Rev, "карточка recovery_action (reset_breaker) устарела: FailFastBreaker уже сброшен")
		}
		return nil
	case "retry", "resume":
		if dispatchID <= 0 {
			return nil
		}
		d, err := q.CoordinatorGetDispatchByID(ctx, dispatchID)
		if errors.Is(err, pgx.ErrNoRows) {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка recovery_action устарела: dispatch #%d не найден", dispatchID))
		}
		if err != nil {
			return err
		}
		applicable := d.Status == coordinator.DispatchFailed || d.Status == coordinator.DispatchStopped || d.Status == coordinator.DispatchStalled ||
			(action == "retry" && d.Status == coordinator.DispatchSkipped)
		if !applicable {
			return e.expireCardConflict(ctx, q, card, snap.Rev, fmt.Sprintf("карточка recovery_action (%s) устарела: dispatch #%d имеет статус %s", action, dispatchID, d.Status))
		}
		return nil
	default:
		return nil
	}
}

// RecoveryController executes operator-confirmed recovery actions (breaker reset, retry, resume).
type RecoveryController interface {
	ResetBreaker()
	RetryDispatch(ctx context.Context, id int64, profileID string) (coordinator.Dispatch, error)
	ResumeDispatch(ctx context.Context, id int64, req coordinator.ResumeRequest) (coordinator.Dispatch, error)
}

type RecoveryActions struct {
	Controller RecoveryController
}

func (e RecoveryActions) Execute(ctx context.Context, q *dbgen.Queries, payload json.RawMessage) ([]coordinator.Dispatch, string, error) {
	var req struct {
		coordinator.RecoveryTarget
		ProfileID string `json:"profile_id"`
		Prompt    string `json:"prompt"`
	}
	if len(strings.TrimSpace(string(payload))) > 0 {
		pgops.LogNonFatalErr("chief.recovery.unmarshal_payload", json.Unmarshal(payload, &req))
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "reset_breaker":
		e.Controller.ResetBreaker()
		cur, err := q.CoordinatorGetSettings(ctx)
		if err != nil {
			return nil, "", err
		}
		mode := cur.Mode
		if mode == coordinator.ModePaused {
			mode = coordinator.ModeSuggest
		}
		_, err = q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
			Mode: mode, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
			DefaultProfile: cur.DefaultProfile, PauseReason: "", PausedByBreaker: false,
		})
		return nil, "FailFastBreaker сброшен оператором через Контур 3", err
	case "retry":
		if req.DispatchID <= 0 {
			return nil, "", deskkit.Problem("Для recovery_action=retry требуется dispatch_id")
		}
		d, err := e.Controller.RetryDispatch(ctx, req.DispatchID, req.ProfileID)
		return []coordinator.Dispatch{d}, fmt.Sprintf("перезапущен dispatch #%d через Контур 3", d.ID), err
	case "resume":
		if req.DispatchID <= 0 {
			return nil, "", deskkit.Problem("Для recovery_action=resume требуется dispatch_id")
		}
		d, err := e.Controller.ResumeDispatch(ctx, req.DispatchID, coordinator.ResumeRequest{ProfileID: req.ProfileID, Prompt: req.Prompt})
		return []coordinator.Dispatch{d}, fmt.Sprintf("возобновлён dispatch #%d через Контур 3", d.ID), err
	default:
		return nil, "recovery_action зафиксирован оператором", nil
	}
}

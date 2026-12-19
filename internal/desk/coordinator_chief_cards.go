package desk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const (
	defaultChiefCardsLimit = 50
	maxChiefCardsLimit     = 200
)

var (
	errChiefCardNotFound = errors.New("карточка координатора не найдена")
	errChiefCardConflict = errors.New("конфликт состояния карточки координатора")
)

type chiefConflictError struct{ msg string }

func (e chiefConflictError) Error() string        { return e.msg }
func (e chiefConflictError) Is(target error) bool { return target == errChiefCardConflict }
func (e chiefConflictError) Unwrap() error        { return errChiefCardConflict }

func mapChiefSettingsRow(r dbgen.CoordinatorChiefGetSettingsRow) CoordinatorChiefSettingsView {
	return CoordinatorChiefSettingsView{
		ChiefEnabled: r.ChiefEnabled, ChiefProfile: r.ChiefProfile, IntakeProfile: r.IntakeProfile,
		CoalesceWindowMs: int(r.CoalesceWindowMs), MaxTurnsPerSession: int(r.MaxTurnsPerSession),
		InterventionBudgetPct: int(r.InterventionBudgetPct), UpdatedAt: r.UpdatedAt,
	}
}

func mapCoordinatorSessionRow(r dbgen.CoordinatorSession) CoordinatorSessionView {
	return CoordinatorSessionView{
		ID: r.ID, ProjectKey: r.ProjectKey, ProfileID: r.ProfileID, CliSessionID: r.CliSessionID,
		Status: r.Status, TurnCount: int(r.TurnCount), TokensIn: r.TokensIn, TokensOut: r.TokensOut,
		CompactionSummary: r.CompactionSummary, LastTurnAt: r.LastTurnAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func mapCoordinatorTurnRow(r dbgen.CoordinatorTurn) CoordinatorTurnView {
	var kinds []string
	if len(r.TriggerKinds) > 0 {
		_ = json.Unmarshal(r.TriggerKinds, &kinds)
	}
	if kinds == nil {
		kinds = []string{}
	}
	return CoordinatorTurnView{
		ID: r.ID, SessionID: r.SessionID, TriggerBatchID: r.TriggerBatchID, TriggerKinds: kinds,
		TriggerRev: r.TriggerRev, InputDigest: r.InputDigest, PacketBytes: int(r.PacketBytes),
		Status: r.Status, TurnSummary: r.TurnSummary, RawOutputBlobSHA256: r.RawOutputBlobSha256,
		ErrorMessage: r.ErrorMessage, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
}

func mapCoordinatorCardRow(r dbgen.CoordinatorActionCard) CoordinatorActionCardView {
	var rationale []string
	if len(r.Rationale) > 0 {
		_ = json.Unmarshal(r.Rationale, &rationale)
	}
	if rationale == nil {
		rationale = []string{}
	}
	action := r.ProposedAction
	if len(action) == 0 {
		action = json.RawMessage(`{}`)
	}
	return CoordinatorActionCardView{
		ID: r.ID, TurnID: r.TurnID, Kind: r.Kind, Priority: int(r.Priority), RiskLevel: r.RiskLevel,
		Confidentiality: r.Confidentiality, DedupeKey: r.DedupeKey, StateDigest: r.StateDigest,
		TaskKey: r.TaskKey, PartKey: r.PartKey, Title: r.Title, Summary: r.Summary,
		Rationale: rationale, ProposedAction: action, Foil: r.Foil, Status: r.Status,
		DecidedBy: r.DecidedBy, DecidedAt: r.DecidedAt, DecisionNote: r.DecisionNote,
		ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (e *deskChiefEngine) listCards(ctx context.Context, status, kind, taskKey string, limit int) (CoordinatorCardsListResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorCardsListResponse{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.db)
	_ = q.CoordinatorCardExpireStale(ctx)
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
		out = append(out, mapCoordinatorCardRow(r))
	}
	snap, err := e.buildStateSnapshot(ctx, q)
	var failure *schedule.AssessmentFailure
	if errors.As(err, &failure) {
		return CoordinatorCardsListResponse{}, err
	}
	return CoordinatorCardsListResponse{Cards: out, StateDigest: snap.stateDigest, Rev: snap.rev}, nil
}

type chiefStateSnapshot struct {
	rev              int64
	stateDigest      string
	settings         dbgen.CoordinatorSetting
	chiefSettings    dbgen.CoordinatorChiefGetSettingsRow
	dispatches       []dbgen.CoordinatorDispatch
	report           schedule.Report
	schedule         coordinator.ChiefScheduleProjection
	openCards        []coordinator.ChiefOpenCard
	pendingDecisions []coordinator.ChiefPendingDecision
	safety           coordinator.ChiefSafetyState
}

func (e *deskChiefEngine) buildStateSnapshot(ctx context.Context, q *dbgen.Queries) (chiefStateSnapshot, error) {
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return chiefStateSnapshot{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return chiefStateSnapshot{}, err
	}
	chiefSettings, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil {
		return chiefStateSnapshot{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	report, rawState, err := e.computeScheduleReportWithState(ctx)
	if err != nil {
		return chiefStateSnapshot{}, err
	}
	autonomyCfg, _ := loadAutonomySettings(ctx, q)
	pendingDecisions := e.loadPendingDecisionsForPacket(ctx, rawState, autonomyCfg.ControlLevel)
	dispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return chiefStateSnapshot{}, err
	}
	pendingCards, _ := q.CoordinatorCardListPendingPublic(ctx, 32)
	activeTaints := activeTaintsFailClosed(ctx, q)
	dispatchIDByKey, activeRuns := buildChiefActiveRuns(dispatches, report.Active)
	compatible := make([]coordinator.ChiefSchedulePart, 0, len(report.Compatible))
	for _, p := range report.Compatible {
		compatible = append(compatible, coordinator.ChiefSchedulePart{
			TaskKey: p.Task, PartKey: p.Part, Title: p.Title, Repo: p.Repo,
			PlanVersion: p.Plan, Priority: schedule.Priority(p.Title),
			DispatchID: dispatchIDByKey[p.Task+":"+p.Part], Paths: slices.Clone(p.Paths),
		})
	}
	waiting := make([]coordinator.ChiefWaitingPart, 0, len(report.Waiting))
	for _, w := range report.Waiting {
		waiting = append(waiting, coordinator.ChiefWaitingPart{TaskKey: w.Task, PartKey: w.Part, Reason: w.Reason})
	}
	openCards := make([]coordinator.ChiefOpenCard, 0, len(pendingCards))
	for _, c := range pendingCards {
		openCards = append(openCards, coordinator.ChiefOpenCard{
			ID: c.ID, Kind: c.Kind, Priority: int(c.Priority), RiskLevel: c.RiskLevel,
			DedupeKey: c.DedupeKey, StateDigest: c.StateDigest, TaskKey: c.TaskKey,
			PartKey: c.PartKey, Title: c.Title, Confidentiality: c.Confidentiality,
		})
	}
	return chiefStateSnapshot{
		rev: rev, stateDigest: computeCanonicalStateDigest(settings, dispatches, report, activeTaints),
		settings: settings, chiefSettings: chiefSettings, dispatches: dispatches, report: report,
		schedule:         coordinator.ChiefScheduleProjection{Compatible: compatible, Waiting: waiting, Active: activeRuns},
		openCards:        openCards,
		pendingDecisions: pendingDecisions,
		safety: coordinator.ChiefSafetyState{
			Mode: settings.Mode, ControlLevel: autonomyCfg.ControlLevel, PausedByBreaker: settings.PausedByBreaker, PauseReason: settings.PauseReason,
			ActiveTaints: activeTaints, WaveUsed: int(settings.WaveUsed),
			WaveBudget: int(settings.WaveBudget), MaxParallel: int(settings.MaxParallel),
		},
	}, nil
}

func buildChiefActiveRuns(dispatches []dbgen.CoordinatorDispatch, reportActive []schedule.Active) (map[string]int64, []coordinator.ChiefActiveRun) {
	dispatchIDByKey := make(map[string]int64, len(dispatches))
	activeRuns := make([]coordinator.ChiefActiveRun, 0, len(dispatches)+len(reportActive))
	seenKey := make(map[string]bool, len(dispatches))
	seenRunID := make(map[int64]bool, len(dispatches))
	for _, d := range dispatches {
		key := d.TaskKey + ":" + d.PartKey
		dispatchIDByKey[key] = d.ID
		if d.Status != coordinator.DispatchPendingConfirm {
			activeRuns = append(activeRuns, coordinator.ChiefActiveRun{
				DispatchID: d.ID, WorkRunID: d.WorkRunID, TaskKey: d.TaskKey,
				PartKey: d.PartKey, Holder: d.Holder, Status: d.Status, Branch: d.Branch,
			})
			seenKey[key] = true
			if d.WorkRunID > 0 {
				seenRunID[d.WorkRunID] = true
			}
		}
	}
	for _, r := range reportActive {
		key := r.Task + ":" + r.Part
		if seenKey[key] || (r.Run > 0 && seenRunID[r.Run]) {
			continue
		}
		activeRuns = append(activeRuns, coordinator.ChiefActiveRun{
			WorkRunID: r.Run, TaskKey: r.Task, PartKey: r.Part,
			Holder: r.Holder, Status: "active", Branch: r.Branch,
		})
		seenKey[key] = true
		if r.Run > 0 {
			seenRunID[r.Run] = true
		}
	}
	return dispatchIDByKey, activeRuns
}

func (e *deskChiefEngine) computeScheduleReport(ctx context.Context) (schedule.Report, error) {
	report, _, err := e.computeScheduleReportWithState(ctx)
	return report, err
}

func (e *deskChiefEngine) computeScheduleReportWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	if e.app == nil || e.app.db == nil {
		return schedule.Report{}, nil, errors.New("база данных не инициализирована")
	}
	var rawState json.RawMessage
	if err := e.app.db.QueryRow(ctx, stateQuery).Scan(&rawState); err != nil {
		return schedule.Report{}, nil, err
	}
	repos := make(map[string]schedule.Repo, len(e.app.repos))
	for k, r := range e.app.repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	snap, err := schedule.DecodeSnapshot(rawState, repos)
	if err != nil {
		return schedule.Report{}, rawState, err
	}
	if ab := e.app.activeBranch(); ab != "" {
		snap.ActiveBranch = ab
	}
	snap.LoadRepoDerivedPaths(ctx)
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return report, rawState, report.Failure
	}
	return report, rawState, nil
}

type waitingDigestRow struct {
	Task        string   `json:"task"`
	Part        string   `json:"part"`
	Plan        int64    `json:"plan"`
	ReasonCodes []string `json:"reason_codes"`
}

func normalizeWaitingForDigest(waiting []schedule.Waiting) []waitingDigestRow {
	rows := make([]waitingDigestRow, 0, len(waiting))
	for _, w := range waiting {
		codes := make([]string, 0, len(w.Reasons))
		for _, r := range w.Reasons {
			if code := strings.TrimSpace(r.Code); code != "" {
				codes = append(codes, code)
			}
		}
		slices.Sort(codes)
		codes = slices.Compact(codes)
		rows = append(rows, waitingDigestRow{Task: w.Task, Part: w.Part, Plan: w.Plan, ReasonCodes: codes})
	}
	slices.SortFunc(rows, func(a, b waitingDigestRow) int {
		return cmp.Or(cmp.Compare(a.Task, b.Task), cmp.Compare(a.Part, b.Part), cmp.Compare(a.Plan, b.Plan))
	})
	return rows
}

func computeCanonicalStateDigest(settings dbgen.CoordinatorSetting, dispatches []dbgen.CoordinatorDispatch, report schedule.Report, taints []string) string {
	type dRow struct {
		ID      int64  `json:"id"`
		TaskKey string `json:"task_key"`
		PartKey string `json:"part_key"`
		Plan    int64  `json:"plan"`
		Status  string `json:"status"`
	}
	type pRow struct {
		Task  string   `json:"task"`
		Part  string   `json:"part"`
		Plan  int64    `json:"plan"`
		Paths []string `json:"paths"`
	}
	ds, parts := make([]dRow, 0, len(dispatches)), make([]pRow, 0, len(report.Compatible))
	for _, d := range dispatches {
		ds = append(ds, dRow{ID: d.ID, TaskKey: d.TaskKey, PartKey: d.PartKey, Plan: d.PlanVersion, Status: d.Status})
	}
	slices.SortFunc(ds, func(a, b dRow) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.TaskKey, b.TaskKey), cmp.Compare(a.PartKey, b.PartKey))
	})
	for _, p := range report.Compatible {
		paths := slices.Clone(p.Paths)
		slices.Sort(paths)
		parts = append(parts, pRow{Task: p.Task, Part: p.Part, Plan: p.Plan, Paths: paths})
	}
	slices.SortFunc(parts, func(a, b pRow) int {
		return cmp.Or(cmp.Compare(a.Task, b.Task), cmp.Compare(a.Part, b.Part), cmp.Compare(a.Plan, b.Plan))
	})
	normTaints := slices.Clone(taints)
	slices.Sort(normTaints)
	normTaints = slices.Compact(normTaints)
	payload, _ := json.Marshal(struct {
		Mode       string             `json:"mode"`
		Breaker    bool               `json:"breaker"`
		WaveUsed   int32              `json:"wave_used"`
		Dispatches []dRow             `json:"dispatches"`
		Compatible []pRow             `json:"compatible"`
		Waiting    []waitingDigestRow `json:"waiting"`
		Taints     []string           `json:"taints"`
	}{settings.Mode, settings.PausedByBreaker, settings.WaveUsed, ds, parts, normalizeWaitingForDigest(report.Waiting), normTaints})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func (e *deskChiefEngine) computeStateDigest(ctx context.Context) (string, error) {
	if e.app == nil || e.app.db == nil {
		return "", errors.New("база данных не инициализирована")
	}
	snap, err := e.buildStateSnapshot(ctx, dbgen.New(e.app.db))
	if err != nil {
		return "", err
	}
	return snap.stateDigest, nil
}

func validateCardDecisionRequest(req CoordinatorCardDecideRequest) (string, string, bool, error) {
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	targets := map[string]string{"accept": coordinator.CardStatusAccepted, "reject": coordinator.CardStatusRejected, "edit": coordinator.CardStatusEdited}
	target, ok := targets[decision]
	if !ok {
		return "", "", false, problem("Недопустимое решение (разрешены: accept, reject, edit)")
	}
	hasOverride := len(strings.TrimSpace(string(req.OverridePayload))) > 0
	if decision == "edit" && !hasOverride {
		return "", "", false, problem("Для решения edit требуется непустой override_payload")
	}
	if hasOverride {
		var obj map[string]any
		if err := json.Unmarshal(req.OverridePayload, &obj); err != nil || obj == nil {
			return "", "", false, problem("override_payload должен быть валидным JSON-объектом")
		}
	}
	return decision, target, hasOverride, nil
}

func (e *deskChiefEngine) expireCardConflict(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, rev int64, msg string) error {
	_, _ = q.CoordinatorCardMarkExpired(ctx, card.ID)
	e.app.publishEvent(StreamEvent{
		Rev: rev, Kind: "coordinator_card", Task: card.TaskKey, Request: card.ID,
		Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate,
	})
	return chiefConflictError{msg: msg}
}

func (e *deskChiefEngine) isSupervisorBreakerOpen() bool {
	if e.app == nil {
		return false
	}
	sup, ok := e.app.coordinatorEngine().resolveSupervisor().(*DeskCoordinatorSupervisor)
	return ok && sup != nil && sup.breaker != nil && sup.breaker.IsOpen()
}

func recoveryActionName(card dbgen.CoordinatorActionCard) (string, int64, bool) {
	if card.Kind != coordinator.CardKindRecoveryAction {
		return "", 0, false
	}
	var req struct {
		Action     string `json:"action"`
		DispatchID int64  `json:"dispatch_id"`
	}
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

func (e *deskChiefEngine) verifyCardFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap chiefStateSnapshot, decision, expected string) error {
	if decision == "reject" {
		if expected != "" && expected != card.StateDigest {
			return chiefConflictError{msg: "expected_state_digest не совпадает со state_digest карточки"}
		}
		return nil
	}
	if expected == "" {
		return problem("Для accept/edit обязателен expected_state_digest")
	}
	if expected != card.StateDigest {
		return chiefConflictError{msg: fmt.Sprintf("expected_state_digest не совпадает со state_digest карточки: ожидался %s, у карточки %s", expected, card.StateDigest)}
	}
	if len(snap.safety.ActiveTaints) > 0 {
		return e.expireCardConflict(ctx, q, card, snap.rev, "состояние безопасности деградировало: активен taint")
	}
	breakerTripped := snap.settings.PausedByBreaker || e.isSupervisorBreakerOpen()
	if isWorkerDispatchingCard(card) {
		if breakerTripped {
			return e.expireCardConflict(ctx, q, card, snap.rev, "состояние безопасности деградировало: сработал FailFastBreaker")
		}
		if snap.settings.Mode == coordinator.ModePaused {
			return e.expireCardConflict(ctx, q, card, snap.rev, "состояние безопасности деградировало: координатор в режиме paused")
		}
	}
	switch card.Kind {
	case coordinator.CardKindDispatchBatch:
		return e.verifyDispatchBatchFreshness(ctx, q, card, snap)
	case coordinator.CardKindRecoveryAction:
		return e.verifyRecoveryActionFreshness(ctx, q, card, snap, breakerTripped)
	default:
		return nil
	}
}

func (e *deskChiefEngine) verifyDispatchBatchFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap chiefStateSnapshot) error {
	var req struct {
		DispatchIDs []int64 `json:"dispatch_ids"`
		IDs         []int64 `json:"ids"`
		Parts       []struct {
			TaskKey string `json:"task_key"`
			PartKey string `json:"part_key"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(card.ProposedAction, &req); err != nil {
		return nil
	}
	compatSet := make(map[string]bool, len(snap.report.Compatible))
	for _, p := range snap.report.Compatible {
		compatSet[p.Task+":"+p.Part] = true
	}
	byID := make(map[int64]dbgen.CoordinatorDispatch, len(snap.dispatches))
	byKey := make(map[string]dbgen.CoordinatorDispatch, len(snap.dispatches))
	for _, d := range snap.dispatches {
		byID[d.ID] = d
		byKey[d.TaskKey+":"+d.PartKey] = d
	}
	for _, p := range req.Parts {
		key := strings.TrimSpace(p.TaskKey) + ":" + strings.TrimSpace(p.PartKey)
		if !compatSet[key] {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s больше не совместима по MWIS", key))
		}
		if row, ok := byKey[key]; ok && row.Status != coordinator.DispatchPendingConfirm {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s уже имеет статус %s", key, row.Status))
		}
	}
	ids := append(slices.Clone(req.DispatchIDs), req.IDs...)
	for _, id := range ids {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка dispatch_batch устарела: dispatch #%d больше не в статусе pending_confirm", id))
		}
		if !compatSet[row.TaskKey+":"+row.PartKey] {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка dispatch_batch устарела: часть %s:%s больше не совместима по MWIS", row.TaskKey, row.PartKey))
		}
	}
	return nil
}

func (e *deskChiefEngine) verifyRecoveryActionFreshness(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, snap chiefStateSnapshot, breakerTripped bool) error {
	action, dispatchID, ok := recoveryActionName(card)
	if !ok {
		return nil
	}
	switch action {
	case "reset_breaker":
		if !breakerTripped && snap.settings.Mode != coordinator.ModePaused {
			return e.expireCardConflict(ctx, q, card, snap.rev, "карточка recovery_action (reset_breaker) устарела: FailFastBreaker уже сброшен")
		}
		return nil
	case "retry", "resume":
		if dispatchID <= 0 {
			return nil
		}
		d, err := q.CoordinatorGetDispatchByID(ctx, dispatchID)
		if errors.Is(err, pgx.ErrNoRows) {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка recovery_action устарела: dispatch #%d не найден", dispatchID))
		}
		if err != nil {
			return err
		}
		applicable := d.Status == coordinator.DispatchFailed || d.Status == coordinator.DispatchStopped || d.Status == coordinator.DispatchStalled ||
			(action == "retry" && d.Status == coordinator.DispatchSkipped)
		if !applicable {
			return e.expireCardConflict(ctx, q, card, snap.rev, fmt.Sprintf("карточка recovery_action (%s) устарела: dispatch #%d имеет статус %s", action, dispatchID, d.Status))
		}
		return nil
	default:
		return nil
	}
}

func (e *deskChiefEngine) routeRecoveryActionContour3(ctx context.Context, q *dbgen.Queries, coord *deskCoordinator, payload json.RawMessage) ([]CoordinatorDispatch, string, error) {
	var req struct {
		Action     string `json:"action"`
		DispatchID int64  `json:"dispatch_id"`
		ProfileID  string `json:"profile_id"`
		Prompt     string `json:"prompt"`
	}
	_ = json.Unmarshal(payload, &req)
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "reset_breaker":
		if sup, ok := coord.resolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil {
			sup.ResetBreaker()
		}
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
			return nil, "", problem("Для recovery_action=retry требуется dispatch_id")
		}
		d, err := coord.retryDispatch(ctx, req.DispatchID, req.ProfileID)
		return []CoordinatorDispatch{d}, fmt.Sprintf("перезапущен dispatch #%d через Контур 3", d.ID), err
	case "resume":
		if req.DispatchID <= 0 {
			return nil, "", problem("Для recovery_action=resume требуется dispatch_id")
		}
		d, err := coord.resumeDispatch(ctx, req.DispatchID, coordinator.ResumeRequest{ProfileID: req.ProfileID, Prompt: req.Prompt})
		return []CoordinatorDispatch{d}, fmt.Sprintf("возобновлён dispatch #%d через Контур 3", d.ID), err
	default:
		return nil, "recovery_action зафиксирован оператором", nil
	}
}

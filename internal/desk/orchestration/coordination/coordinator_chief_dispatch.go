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
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

type parsedDispatchBatch struct {
	dispatchIDs []int64
	parts       []coordinator.DispatchBatchPart
	profileID   string
}

func dispatchPartKey(taskKey, partKey string) string {
	return strings.ToUpper(strings.TrimSpace(taskKey)) + ":" + strings.ToUpper(strings.TrimSpace(partKey))
}

func parseDispatchBatchPayload(payload json.RawMessage) (parsedDispatchBatch, error) {
	if strings.TrimSpace(string(payload)) == "" {
		return parsedDispatchBatch{}, errors.New("В proposed_action dispatch_batch не указаны валидные dispatch_ids или parts")
	}
	var req coordinator.DispatchBatchPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return parsedDispatchBatch{}, errors.New("Некорректный JSON в proposed_action для dispatch_batch")
	}
	rawIDs := append(slices.Clone(req.DispatchIDs), req.IDs...)
	ids := make([]int64, 0, len(rawIDs))
	for _, id := range rawIDs {
		if id <= 0 {
			return parsedDispatchBatch{}, fmt.Errorf("В proposed_action dispatch_batch указан некорректный dispatch_id %d", id)
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	parts := make([]coordinator.DispatchBatchPart, 0, len(req.Parts))
	seenParts := make(map[string]bool, len(req.Parts))
	for _, p := range req.Parts {
		tk, pk := strings.TrimSpace(p.TaskKey), strings.TrimSpace(p.PartKey)
		if tk == "" || pk == "" {
			return parsedDispatchBatch{}, errors.New("В proposed_action dispatch_batch указана часть без task_key или part_key")
		}
		key := dispatchPartKey(tk, pk)
		if !seenParts[key] {
			seenParts[key] = true
			parts = append(parts, coordinator.DispatchBatchPart{TaskKey: tk, PartKey: pk})
		}
	}
	if len(ids) == 0 && len(parts) == 0 {
		return parsedDispatchBatch{}, errors.New("В proposed_action dispatch_batch не указаны валидные dispatch_ids или parts")
	}
	return parsedDispatchBatch{dispatchIDs: ids, parts: parts, profileID: strings.TrimSpace(req.ProfileID)}, nil
}

func (e *ChiefEngine) validatePersistCard(card coordinator.ActionCardDraft, snap ChiefStateSnapshot) error {
	if card.Kind != coordinator.CardKindDispatchBatch {
		return nil
	}
	parsed, err := parseDispatchBatchPayload(card.ProposedAction)
	if err != nil {
		return err
	}
	compatByKey := make(map[string]schedule.Part, len(snap.Report.Compatible))
	for _, p := range snap.Report.Compatible {
		compatByKey[dispatchPartKey(p.Task, p.Part)] = p
	}
	byID := make(map[int64]dbgen.CoordinatorDispatch, len(snap.Dispatches))
	byKey := make(map[string]dbgen.CoordinatorDispatch, len(snap.Dispatches))
	for _, d := range snap.Dispatches {
		byID[d.ID] = d
		byKey[dispatchPartKey(d.TaskKey, d.PartKey)] = d
	}
	for _, id := range parsed.dispatchIDs {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm {
			return fmt.Errorf("dispatch #%d не найден в статусе pending_confirm", id)
		}
		if _, ok := compatByKey[dispatchPartKey(row.TaskKey, row.PartKey)]; !ok {
			return fmt.Errorf("запуск #%d (%s:%s) несовместим по актуальному MWIS", id, row.TaskKey, row.PartKey)
		}
	}
	for _, p := range parsed.parts {
		key := dispatchPartKey(p.TaskKey, p.PartKey)
		if _, ok := compatByKey[key]; !ok {
			return fmt.Errorf("часть %s:%s несовместима по актуальному MWIS", p.TaskKey, p.PartKey)
		}
		if row, ok := byKey[key]; ok && row.Status != coordinator.DispatchPendingConfirm {
			return fmt.Errorf("часть %s:%s уже имеет запуск #%d в статусе %s", p.TaskKey, p.PartKey, row.ID, row.Status)
		}
	}
	return nil
}

func (e *ChiefEngine) expireDispatchBatchConflict(ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, msg string) error {
	if card.ID > 0 && q != nil {
		if _, err := q.CoordinatorCardMarkExpired(ctx, card.ID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			pgops.LogNonFatalErrf(err, "chief.mark_dispatch_batch_expired(id=%d)", card.ID)
		}
		if e != nil && e.app != nil {
			rev, revErr := q.GetDeskRev(ctx)
			pgops.LogNonFatalErr("chief.expire_dispatch_batch.get_desk_rev", revErr)
			e.app.PublishEvent(StreamEvent{
				Rev: rev, Kind: "coordinator_card", Task: card.TaskKey, Request: card.ID,
				Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate,
			})
		}
	}
	return coord.ChiefConflictError{Message: msg}
}

func (e *ChiefEngine) routeDispatchBatchContour3(
	ctx context.Context, q *dbgen.Queries, engine *Engine, card dbgen.CoordinatorActionCard, payload json.RawMessage,
) ([]CoordinatorDispatch, string, error) {
	parsed, err := parseDispatchBatchPayload(payload)
	if err != nil {
		return nil, "", deskkit.Problem(err.Error())
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := e.checkDispatchBatchSafety(ctx, q, engine, card, settings); err != nil {
		return nil, "", err
	}
	if _, err := engine.Refresh(ctx, "card_accept", 0); err != nil {
		return nil, "", err
	}
	engine.mu.RLock()
	compat := slices.Clone(engine.lastReport.Compatible)
	engine.mu.RUnlock()
	compatByKey := make(map[string]schedule.Part, len(compat))
	for _, p := range compat {
		compatByKey[dispatchPartKey(p.Task, p.Part)] = p
	}
	activeRows, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return nil, "", err
	}
	ids, byID, err := e.resolveDispatchBatchIDs(ctx, q, engine, card, settings, parsed, compatByKey, activeRows)
	if err != nil {
		return nil, "", err
	}
	verified := make([]int64, 0, len(ids))
	for _, id := range ids {
		row, ok := byID[id]
		if !ok || row.Status != coordinator.DispatchPendingConfirm {
			return nil, "", e.expireDispatchBatchConflict(ctx, q, card, fmt.Sprintf("запуск #%d больше не в статусе pending_confirm", id))
		}
		if _, compatOK := compatByKey[dispatchPartKey(row.TaskKey, row.PartKey)]; !compatOK {
			return nil, "", e.expireDispatchBatchConflict(ctx, q, card, fmt.Sprintf("запуск #%d больше не совместим по MWIS", id))
		}
		verified = append(verified, id)
	}
	dispatches, err := engine.ApproveDispatches(ctx, verified, parsed.profileID)
	if err != nil {
		return nil, "", err
	}
	return dispatches, coord.DispatchBatchNote(dispatches), nil
}

func (e *ChiefEngine) checkDispatchBatchSafety(
	ctx context.Context, q *dbgen.Queries, engine *Engine, card dbgen.CoordinatorActionCard, settings dbgen.CoordinatorSetting,
) error {
	if settings.PausedByBreaker {
		return e.expireDispatchBatchConflict(ctx, q, card, "Контур 3 заблокирован: сработал FailFastBreaker")
	}
	if sup, ok := engine.ResolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil && sup.breaker != nil && sup.breaker.IsOpen() {
		return e.expireDispatchBatchConflict(ctx, q, card, "Контур 3 заблокирован: circuit breaker в состоянии Open")
	}
	if settings.Mode == coordinator.ModePaused {
		return e.expireDispatchBatchConflict(ctx, q, card, "Контур 3 заблокирован: координатор в режиме paused")
	}
	if coord.HasActiveTaintFailClosed(ctx, q) {
		return deskkit.ErrTaintBlocked
	}
	return nil
}

func (e *ChiefEngine) resolveDispatchBatchIDs(
	ctx context.Context, q *dbgen.Queries, engine *Engine, card dbgen.CoordinatorActionCard,
	settings dbgen.CoordinatorSetting, parsed parsedDispatchBatch,
	compatByKey map[string]schedule.Part, activeRows []dbgen.CoordinatorDispatch,
) ([]int64, map[int64]dbgen.CoordinatorDispatch, error) {
	byID := make(map[int64]dbgen.CoordinatorDispatch, len(activeRows))
	byKey := make(map[string]dbgen.CoordinatorDispatch, len(activeRows))
	for _, r := range activeRows {
		byID[r.ID] = r
		byKey[dispatchPartKey(r.TaskKey, r.PartKey)] = r
	}
	ids := slices.Clone(parsed.dispatchIDs)
	var loadedSnap *schedule.Snapshot
	for _, p := range parsed.parts {
		key := dispatchPartKey(p.TaskKey, p.PartKey)
		part, ok := compatByKey[key]
		if !ok {
			return nil, nil, e.expireDispatchBatchConflict(ctx, q, card, fmt.Sprintf("часть %s:%s несовместима по актуальному MWIS (schedule.Build)", p.TaskKey, p.PartKey))
		}
		row, exists := byKey[key]
		if exists {
			if row.Status != coordinator.DispatchPendingConfirm {
				return nil, nil, e.expireDispatchBatchConflict(ctx, q, card, fmt.Sprintf("часть %s:%s уже имеет запуск #%d в статусе %s", part.Task, part.Part, row.ID, row.Status))
			}
		} else {
			if loadedSnap == nil {
				s, err := engine.LoadScheduleSnapshot(ctx)
				if err != nil {
					return nil, nil, err
				}
				loadedSnap = &s
			}
			var err error
			row, err = engine.materializePendingDispatchForPart(ctx, q, settings, *loadedSnap, activeRows, part, parsed.profileID)
			if err != nil {
				if errors.Is(err, coord.ErrChiefCardConflict) {
					return nil, nil, e.expireDispatchBatchConflict(ctx, q, card, err.Error())
				}
				return nil, nil, err
			}
			byID[row.ID] = row
			byKey[key] = row
			activeRows = append(activeRows, row)
		}
		if !slices.Contains(ids, row.ID) {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil, deskkit.Problem("В proposed_action dispatch_batch не указаны валидные dispatch_ids или parts")
	}
	return ids, byID, nil
}

func (c *Engine) materializePendingDispatchForPart(
	ctx context.Context, q *dbgen.Queries, settings dbgen.CoordinatorSetting,
	snap schedule.Snapshot, activeRows []dbgen.CoordinatorDispatch,
	part schedule.Part, requestedProfile string,
) (dbgen.CoordinatorDispatch, error) {
	partRepo := strings.TrimSpace(part.Repo)
	if partRepo == "" || (c.app.Project != "" && partRepo != c.app.Project) {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("часть %s:%s не принадлежит репозиторию рабочего проекта", part.Task, part.Part)}
	}
	available, err := withoutReservedDispatchesWith(snap, []schedule.Part{part}, activeRows)
	if err != nil {
		return dbgen.CoordinatorDispatch{}, err
	}
	if len(available) == 0 {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("часть %s:%s заблокирована активным запуском по пересечению путей", part.Task, part.Part)}
	}
	blocked, err := c.Dispatcher().PartBlockedForPlan(ctx, q, part)
	if err != nil {
		return dbgen.CoordinatorDispatch{}, err
	}
	if blocked {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("часть %s:%s заблокирована (skipped или исчерпан лимит повторов)", part.Task, part.Part)}
	}
	task, ok := findScheduleTaskByKey(snap.Tasks, part.Task)
	if !ok {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("задача %s для части %s больше не найдена в снимке состояния", part.Task, part.Part)}
	}
	if part.StackBase != nil && len(part.StackBase.ExtraParents) > 0 {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("часть %s:%s требует предварительной подготовки стек-базы", part.Task, part.Part)}
	}
	profileID := c.resolveMaterializeProfile(settings, requestedProfile)
	params := buildMaterializePendingParams(task, part, profileID, snap.Rev)
	row, err := q.CoordinatorUpsertPendingDispatch(ctx, params)
	if err != nil {
		return dbgen.CoordinatorDispatch{}, err
	}
	if row.Status != coordinator.DispatchPendingConfirm {
		return dbgen.CoordinatorDispatch{}, coord.ChiefConflictError{Message: fmt.Sprintf("часть %s:%s уже имеет запуск #%d в статусе %s", part.Task, part.Part, row.ID, row.Status)}
	}
	return row, nil
}

func (c *Engine) resolveMaterializeProfile(settings dbgen.CoordinatorSetting, requestedProfile string) string {
	c.mu.RLock()
	cfg, look := c.runnersCfg, c.lookPath
	c.mu.RUnlock()
	if settings.DefaultProfile != "" {
		cfg.DefaultProfile = settings.DefaultProfile
	}
	want := strings.TrimSpace(requestedProfile)
	if want == "" {
		want = strings.TrimSpace(settings.DefaultProfile)
	}
	if id, _, ok := coordinator.ResolveProfile(cfg, want, look); ok {
		return id
	}
	return want
}

func findScheduleTaskByKey(tasks []schedule.Task, taskKey string) (schedule.Task, bool) {
	want := strings.ToUpper(strings.TrimSpace(taskKey))
	for _, t := range tasks {
		if strings.ToUpper(strings.TrimSpace(t.Key())) == want {
			return t, true
		}
	}
	return schedule.Task{}, false
}

func buildMaterializePendingParams(t schedule.Task, part schedule.Part, profileID string, rev int64) dbgen.CoordinatorUpsertPendingDispatchParams {
	var taskID *string
	if deskkit.IsUUID(t.ID) {
		idCopy := t.ID
		taskID = &idCopy
	}
	baseRef, sbPart, sbBranch, sbSHA := t.Branch, "", "", ""
	if part.StackBase != nil {
		sbPart, sbBranch, sbSHA = part.StackBase.Part, part.StackBase.Branch, part.StackBase.SHA
		if sbSHA != "" {
			baseRef = sbSHA
		} else if sbBranch != "" {
			baseRef = sbBranch
		}
	}
	pathsJSON := []byte("[]")
	if len(part.Paths) > 0 {
		if raw, err := json.Marshal(part.Paths); err == nil && len(raw) > 0 {
			pathsJSON = raw
		}
	}
	return dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskID: taskID, TaskKey: part.Task, TaskTitle: part.Title, PartKey: part.Part,
		PlanVersion: part.Plan, Repo: part.Repo, Priority: int32(part.PriorityTier()),
		ProfileID: profileID, BaseRef: baseRef, StackBasePart: sbPart, StackBaseBranch: sbBranch,
		StackBaseSha: sbSHA, TriggerEvent: "card_accept", TriggerRev: rev, Paths: pathsJSON,
	}
}

type chiefScheduleCache struct {
	report   schedule.Report
	cachedAt time.Time
	hasCache bool
	timedOut bool
	buildFn  func(context.Context, schedule.Snapshot) schedule.Report
}

type scheduleCacheFallbackKey struct{}

type scheduleCacheFallback struct {
	degraded bool
	hasCache bool
	cachedAt time.Time
	reason   string
}

func withScheduleCacheFallback(ctx context.Context) (context.Context, *scheduleCacheFallback) {
	fb := &scheduleCacheFallback{}
	return context.WithValue(ctx, scheduleCacheFallbackKey{}, fb), fb
}

func scheduleFallbackFromContext(ctx context.Context) *scheduleCacheFallback {
	if ctx == nil {
		return nil
	}
	fb, _ := ctx.Value(scheduleCacheFallbackKey{}).(*scheduleCacheFallback)
	return fb
}

func (f *scheduleCacheFallback) markDegraded(cachedAt time.Time, hasCache bool, reason string) {
	f.degraded = true
	f.hasCache = hasCache
	f.cachedAt = cachedAt
	f.reason = strings.TrimSpace(reason)
}

func (f *scheduleCacheFallback) formatNote(now time.Time) string {
	return formatScheduleFreshnessNote(f.cachedAt, f.hasCache, now)
}

// SetScheduleBuilder overrides schedule.Build for deterministic testing; nil restores default.
func (e *ChiefEngine) SetScheduleBuilder(fn func(context.Context, schedule.Snapshot) schedule.Report) {
	e.mu.Lock()
	e.scheduleCache.buildFn = fn
	e.mu.Unlock()
}

func (e *ChiefEngine) buildScheduleReport(ctx context.Context, snap schedule.Snapshot) schedule.Report {
	e.mu.RLock()
	fn := e.scheduleCache.buildFn
	e.mu.RUnlock()
	if fn != nil {
		return fn(ctx, snap)
	}
	return schedule.Build(ctx, snap, "", schedule.Options{})
}

func (e *ChiefEngine) recordScheduleCache(report schedule.Report) {
	e.mu.Lock()
	e.scheduleCache.report = cloneScheduleReport(report)
	e.scheduleCache.cachedAt = time.Now().UTC()
	e.scheduleCache.hasCache = true
	e.scheduleCache.timedOut = false
	e.mu.Unlock()
}

func (e *ChiefEngine) recordScheduleTimeout() {
	e.mu.Lock()
	e.scheduleCache.timedOut = true
	e.mu.Unlock()
}

func (e *ChiefEngine) cachedScheduleReport() (schedule.Report, time.Time, bool) {
	e.mu.RLock()
	hasChiefCache := e.scheduleCache.hasCache
	chiefReport := cloneScheduleReport(e.scheduleCache.report)
	chiefAt := e.scheduleCache.cachedAt
	e.mu.RUnlock()
	if hasChiefCache {
		return chiefReport, chiefAt, true
	}
	if e != nil && e.app != nil {
		if eng := e.app.CoordinatorEngine(); eng != nil {
			eng.mu.RLock()
			cached := cloneScheduleReport(eng.lastReport)
			eng.mu.RUnlock()
			if len(cached.Compatible) > 0 || len(cached.Waiting) > 0 || len(cached.Active) > 0 {
				return cached, time.Time{}, true
			}
		}
	}
	return schedule.Report{Compatible: []schedule.Part{}, Waiting: []schedule.Waiting{}, Active: []schedule.Active{}}, time.Time{}, false
}

func (e *ChiefEngine) scheduleTimeoutFreshness(now time.Time) (string, bool) {
	e.mu.RLock()
	timedOut := e.scheduleCache.timedOut
	e.mu.RUnlock()
	if !timedOut {
		return "", false
	}
	_, cachedAt, hasCache := e.cachedScheduleReport()
	return formatScheduleFreshnessNote(cachedAt, hasCache, now), true
}

func isScheduleTimeoutFailure(f *schedule.AssessmentFailure) bool {
	return f != nil && (f.Code == "assessment_timeout" || errors.Is(f, context.DeadlineExceeded))
}

func (e *ChiefEngine) degradeScheduleReportOnTimeout(ctx context.Context, snap schedule.Snapshot, report schedule.Report) (schedule.Report, bool) {
	if !isScheduleTimeoutFailure(report.Failure) {
		return schedule.Report{}, false
	}
	e.recordScheduleTimeout()
	fb := scheduleFallbackFromContext(ctx)
	if fb == nil || ctx.Err() != nil {
		return schedule.Report{}, false
	}
	cached, cachedAt, hasCache := e.cachedScheduleReport()
	active, busyHolders, _, _ := schedule.CollectActiveRuns(snap.Tasks)
	cached.Active = active
	cached.BusyHolders = busyHolders
	cached.Failure = nil
	fb.markDegraded(cachedAt, hasCache, report.Failure.Message)
	pgops.LogNonFatalErr("chief.schedule_build.cache_fallback", report.Failure)
	return cached, true
}

func cloneScheduleReport(r schedule.Report) schedule.Report {
	out := r
	out.Compatible, out.Waiting, out.Active, out.BusyHolders, out.Failure = slices.Clone(r.Compatible), slices.Clone(r.Waiting), slices.Clone(r.Active), slices.Clone(r.BusyHolders), nil
	if out.Compatible == nil {
		out.Compatible = []schedule.Part{}
	}
	if out.Waiting == nil {
		out.Waiting = []schedule.Waiting{}
	}
	if out.Active == nil {
		out.Active = []schedule.Active{}
	}
	return out
}

func formatScheduleFreshnessNote(cachedAt time.Time, hasCache bool, now time.Time) string {
	if !hasCache {
		return "расписание не пересчитано из-за таймаута schedule.Build (кэш lastReport пуст; показаны активные запуски из БД)"
	}
	if cachedAt.IsZero() {
		return "расписание взято из кэша lastReport из-за таймаута schedule.Build (время последнего обновления неизвестно)"
	}
	age := max(now.Sub(cachedAt), 0).Round(time.Second)
	return fmt.Sprintf("расписание взято из кэша lastReport из-за таймаута schedule.Build (обновлено %s назад, %s)", age, cachedAt.UTC().Format(time.RFC3339))
}

func appendScheduleFreshnessHandoff(handoff, note string) string {
	line := "[schedule_cache_fallback] " + strings.TrimSpace(note)
	if strings.TrimSpace(handoff) == "" {
		return line
	}
	return strings.TrimSpace(handoff) + "\n" + line
}

func appendScheduleFreshnessFooter(summary, note string) string {
	trimmedSummary, trimmedNote := strings.TrimSpace(summary), strings.TrimSpace(note)
	if trimmedNote == "" {
		return summary
	}
	if strings.Contains(trimmedSummary, trimmedNote) || strings.Contains(strings.ToLower(trimmedSummary), "lastreport") {
		return summary
	}
	footer := "Примечание о свежести: " + trimmedNote + "."
	if trimmedSummary == "" {
		return footer
	}
	return trimmedSummary + "\n\n" + footer
}

func (e *ChiefEngine) buildWakeSnapshot(ctx context.Context, q *dbgen.Queries) (ChiefStateSnapshot, *scheduleCacheFallback, error) {
	snapCtx, fb := withScheduleCacheFallback(ctx)
	snap, err := e.cards().SnapshotReadOnly(snapCtx, q)
	if err != nil {
		return ChiefStateSnapshot{}, fb, err
	}
	if fb.degraded {
		coord.ReconcilePendingCardsLightweight(ctx, q)
	} else {
		coord.ReconcilePendingCards(ctx, q, snap)
	}
	pendingCards, pendingErr := q.CoordinatorCardListPendingPublic(ctx, 32)
	if pendingErr != nil {
		pgops.LogNonFatalErr("chief.wake_snapshot.list_pending_cards", pendingErr)
		return snap, fb, nil
	}
	openCards := make([]coordinator.ChiefOpenCard, 0, len(pendingCards))
	for _, c := range pendingCards {
		openCards = append(openCards, coordinator.ChiefOpenCard{
			ID: c.ID, Kind: c.Kind, Priority: int(c.Priority), RiskLevel: c.RiskLevel,
			DedupeKey: c.DedupeKey, StateDigest: c.StateDigest, TaskKey: c.TaskKey,
			PartKey: c.PartKey, Title: c.Title, Confidentiality: c.Confidentiality,
		})
	}
	snap.OpenCards = openCards
	return snap, fb, nil
}

func (e *ChiefEngine) executeWakeMainTurn(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	batch coordinator.CoalescedBatch, instr, profileID string, fb *scheduleCacheFallback,
) (dbgen.CoordinatorSession, dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, error) {
	turnSess := sess
	var freshnessNote string
	if fb != nil && fb.degraded {
		freshnessNote = fb.formatNote(time.Now().UTC())
		turnSess.CompactionSummary = appendScheduleFreshnessHandoff(sess.CompactionSummary, freshnessNote)
	}
	outSess, turn, cards, deferred, rejected, err := e.executeMainTurn(ctx, q, snap, turnSess, batch, instr, profileID)
	if err != nil {
		return outSess, turn, cards, deferred, rejected, err
	}
	if freshnessNote != "" && turn.Status == coordinator.TurnStatusCompleted {
		turn = e.applyWakeFreshnessFooter(ctx, q, turn, freshnessNote)
	}
	return outSess, turn, cards, deferred, rejected, nil
}

func (e *ChiefEngine) applyWakeFreshnessFooter(ctx context.Context, q *dbgen.Queries, turn dbgen.CoordinatorTurn, note string) dbgen.CoordinatorTurn {
	updatedSummary := appendScheduleFreshnessFooter(turn.TurnSummary, note)
	if updatedSummary == turn.TurnSummary {
		return turn
	}
	turn.TurnSummary = updatedSummary
	if q != nil && turn.ID > 0 {
		if saved, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
			ID: turn.ID, Status: turn.Status, TurnSummary: updatedSummary,
			RawOutputBlobSha256: turn.RawOutputBlobSha256, ErrorMessage: turn.ErrorMessage,
		}); err == nil {
			return saved
		} else {
			pgops.LogNonFatalErrf(err, "chief.apply_freshness_footer(turn=%d)", turn.ID)
		}
	}
	return turn
}

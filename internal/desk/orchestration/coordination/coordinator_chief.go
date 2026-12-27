package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/pgops"
	"vernier/internal/research"
	"vernier/internal/schedule"
)

type ChiefEngine struct {
	app                       *Services
	mu                        sync.RWMutex
	turnMu                    coordinator.ContextMutex
	executor                  coordinator.ChiefExecutor
	coalescer                 *coordinator.EventCoalescer
	stream                    *coord.ChiefTurnStreamHub
	lastIntakeID              int64
	synthesizedAboveWatermark map[int64]struct{}
	started                   bool
	stopped                   bool
	cancel                    context.CancelFunc
	wg                        sync.WaitGroup
	cardLocks                 chiefCardLocks
	preempt                   chiefTurnPreempt
}

func (e *ChiefEngine) streamHub() *coord.ChiefTurnStreamHub {
	e.mu.RLock()
	hub := e.stream
	e.mu.RUnlock()
	if hub != nil {
		return hub
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stream == nil {
		e.stream = coord.NewChiefTurnStreamHub()
	}
	return e.stream
}

func (a *Services) ChiefEngine() *ChiefEngine {
	services := &a.coordinatorServices
	services.mu.Lock()
	defer services.mu.Unlock()
	if services.chief != nil {
		return services.chief
	}
	eng := &ChiefEngine{app: a, stopped: services.closing, executor: coordinator.ChiefCLIExecutor{}}
	eng.coalescer = coordinator.NewEventCoalescer(coordinator.CoalescerConfig{StateDigestFunc: eng.computeStateDigest, OnBatch: eng.onCoalescedBatch})
	services.chief = eng
	return eng
}

func (a *Services) SetCoordinatorChiefExecutor(exec coordinator.ChiefExecutor) {
	eng := a.ChiefEngine()
	eng.mu.Lock()
	eng.executor = exec
	eng.mu.Unlock()
}

func (a *Services) StopCoordinatorChief() {
	services := &a.coordinatorServices
	services.mu.Lock()
	eng := services.chief
	services.chief = nil
	services.mu.Unlock()
	if eng == nil {
		return
	}
	eng.mu.Lock()
	eng.stopped = true
	cancel := eng.cancel
	eng.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	eng.streamHub().CancelTurn(0)
	eng.wg.Wait()
	eng.coalescer.Stop()
	eng.cardLocks.close()
}

func (e *ChiefEngine) ProjectKey() string {
	if e.app != nil && strings.TrimSpace(e.app.Project) != "" {
		return strings.TrimSpace(e.app.Project)
	}
	return "default"
}
func (e *ChiefEngine) Start() {
	if e.app == nil || e.app.DB == nil || e.app.WarmupCtx == nil {
		return
	}
	e.mu.Lock()
	if e.started || e.stopped {
		e.mu.Unlock()
		return
	}
	e.started = true
	ctx, cancel := context.WithCancel(e.app.WarmupCtx)
	e.cancel = cancel
	// Register workers before Stop can observe a started engine and wait.
	e.wg.Add(2)
	e.mu.Unlock()

	q := dbgen.New(e.app.DB)
	settingsCtx, cancelSettings := context.WithTimeout(ctx, coordinatorRefreshWindow)
	if settings, err := q.CoordinatorChiefGetSettings(settingsCtx); err == nil {
		e.coalescer.SetCoalesceWindow(time.Duration(settings.CoalesceWindowMs) * time.Millisecond)
	} else {
		pgops.LogNonFatalErr("chief.load_coalesce_window", err, context.Canceled)
	}
	cancelSettings()
	if latest, err := q.CoordinatorChiefGetLatestCompletedTurn(ctx, e.ProjectKey()); err == nil && latest.InputDigest != "" {
		e.coalescer.SetLastProcessedDigest(latest.InputDigest)
	} else if err != nil {
		pgops.LogNonFatalErr("chief.load_latest_completed_turn", err, pgx.ErrNoRows, context.Canceled)
	}
	if persisted := e.app.IntakeEngine().lastSynthesizedIntakeID(ctx); persisted > 0 {
		e.mu.Lock()
		e.lastIntakeID = max(e.lastIntakeID, persisted)
		e.mu.Unlock()
	}
	e.coalescer.Start(ctx)
	evCh, broker := make(chan StreamEvent, 32), e.app.Subscribe
	go func() {
		defer e.wg.Done()
		defer close(evCh)
		pgops.LogNonFatalErr("chief.sse_subscribe", broker(ctx, sse.Subscription{Client: &CoordinatorSSEAdapter{Events: evCh}, Topics: []string{e.app.OperatorTopic}}), context.Canceled, sse.ErrProviderClosed)
	}()
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				if ev.Kind == "" || ev.Kind == "connected" || ev.Kind == "coordinator_turn" || ev.Kind == "coordinator_card" || ev.Kind == "coordinator_log" {
					continue
				}
				e.pushChiefStreamEvent(ctx, q, ev)
			}
		}
	}()
}

func (e *ChiefEngine) onCoalescedBatch(ctx context.Context, batch coordinator.CoalescedBatch) {
	if e.app == nil || e.app.DB == nil {
		return
	}
	q := dbgen.New(e.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		pgops.LogNonFatalErr("chief.ensure_settings", err, context.Canceled)
		return
	}
	cs, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil {
		pgops.LogNonFatalErr("chief.get_settings", err, context.Canceled)
		return
	}
	e.coalescer.SetCoalesceWindow(time.Duration(cs.CoalesceWindowMs) * time.Millisecond)
	if !cs.ChiefEnabled {
		return
	}
	if err := e.turnMu.LockContext(ctx); err != nil {
		return
	}
	defer e.turnMu.Unlock()
	bgCtx, finishBg, ok := e.preempt.beginBackground(ctx)
	if !ok {
		return
	}
	defer finishBg()
	snap, err := e.BuildStateSnapshot(bgCtx, q)
	if err != nil {
		pgops.LogNonFatalErr("chief.build_state_snapshot", err, context.Canceled)
		return
	}
	if batch.StateDigest == "" {
		batch.StateDigest = snap.StateDigest
	}
	sess, err := e.ensureActiveSession(bgCtx, q, snap, "")
	if err != nil {
		pgops.LogNonFatalErr("chief.ensure_active_session", err, context.Canceled)
		return
	}
	hasIntake := slices.Contains(batch.TriggerKinds, "intake_ready")
	if !isIntakeOnlyBatch(batch) {
		_, _, _, _, _, turnErr := e.executeMainTurn(bgCtx, q, snap, sess, batch, "", "")
		pgops.LogNonFatalErr("chief.execute_main_turn", turnErr, context.Canceled)
	}
	if bgCtx.Err() == nil && hasIntake {
		_, _, _, _, _ = e.runEphemeralIntakeTurn(bgCtx, q, snap, sess.ID, "")
	}
}

func isIntakeOnlyBatch(batch coordinator.CoalescedBatch) bool {
	return !batch.HasOperatorMsg && !batch.HasUrgentFriction && len(batch.TriggerKinds) > 0 && !slices.ContainsFunc(batch.TriggerKinds, func(k string) bool { return k != "intake_ready" })
}

func (e *ChiefEngine) Wake(ctx context.Context, req CoordinatorChiefWakeRequest) (CoordinatorChiefWakeResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorChiefWakeResponse{}, errors.New("база данных не инициализирована")
	}
	instr := coord.TruncateOperatorInstruction(req.Instruction)
	if resp, handled, err := e.tryExecuteLockFreeFastChat(ctx, req, instr); handled || err != nil {
		return resp, err
	}
	releasePreempt, _ := e.preempt.preemptForInteractive()
	if err := e.turnMu.LockContext(ctx); err != nil {
		releasePreempt()
		return CoordinatorChiefWakeResponse{}, err
	}
	releasePreempt()
	defer e.turnMu.Unlock()
	q := dbgen.New(e.app.DB)
	snap, err := e.BuildStateSnapshot(ctx, q)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, err
	}
	now := time.Now().UTC()
	batch := coordinator.CoalescedBatch{
		BatchID: fmt.Sprintf("wake-%d", now.UnixMilli()), Priority: coordinator.PriorityP0,
		TriggerKinds: []string{"operator_message"}, TriggerRev: snap.Rev, StateDigest: snap.StateDigest,
		HasOperatorMsg: true, RawEventCount: 1, FirstEventAt: now, FlushedAt: now,
		Events: []coordinator.CoalescedEvent{{Kind: "operator_message", EntityKey: "operator", Priority: coordinator.PriorityP0, Rev: snap.Rev, Instruction: instr, CollapsedCount: 1, FirstSeenAt: now, LastSeenAt: now}},
	}
	e.coalescer.Budget().RecordProcessedEvents(1)
	sess, err := e.ensureActiveSession(ctx, q, snap, req.ProfileID)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, err
	}
	sess, turn, cards, deferred, rejected, err := e.executeMainTurn(ctx, q, snap, sess, batch, instr, req.ProfileID)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, err
	}
	var ephTurnView *CoordinatorTurnView
	if !shouldSkipWakeIntake(req) {
		if ephTurn, ephCards, ephDeferred, ephRejected, ran := e.maybeRunEphemeralIntake(ctx, q, snap, sess.ID, req); ran {
			v := coord.TurnViewFromRow(ephTurn)
			ephTurnView = &v
			cards, deferred, rejected = append(cards, ephCards...), deferred+ephDeferred, append(rejected, ephRejected...)
		}
	}
	return CoordinatorChiefWakeResponse{
		Session: coord.MapCoordinatorSessionRow(sess), Turn: coord.TurnViewFromRow(turn), EphemeralTurn: ephTurnView,
		Cards: cards, Silent: len(cards) == 0, DeferredCount: deferred, RejectedCards: rejected, StateDigest: snap.StateDigest,
	}, nil
}

func (e *ChiefEngine) ensureActiveSession(ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, requestedProfile string) (dbgen.CoordinatorSession, error) {
	profileID, _ := e.resolveChiefProfile(snap.ChiefSettings, requestedProfile)
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.ProjectKey())
	if err == nil {
		// Pre-turn check enforces turn limits; context-window pressure is evaluated
		// post-turn via ShouldCompactSessionWithRot using real StepInputTokens/ContextWindow.
		if ok, reason := coordinator.ShouldCompactSession(int(sess.TurnCount), int(snap.ChiefSettings.MaxTurnsPerSession), 0, 0, 0); ok {
			summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, reason)
			_, closeErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary})
			pgops.LogNonFatalErrf(closeErr, "chief.close_compacted_session(id=%d)", sess.ID)
			return q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.ProjectKey(), ProfileID: profileID, CompactionSummary: summary})
		}
		return sess, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return dbgen.CoordinatorSession{}, err
	}
	handoff, hErr := q.CoordinatorChiefGetLatestCompactionSummary(ctx, e.ProjectKey())
	pgops.LogNonFatalErr("chief.get_latest_compaction_summary", hErr, pgx.ErrNoRows)
	return q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.ProjectKey(), ProfileID: profileID, CompactionSummary: handoff})
}

func (e *ChiefEngine) PersistActionCards(
	ctx context.Context, q *dbgen.Queries, turnID int64, snap ChiefStateSnapshot, drafts []coordinator.ActionCardDraft, conf string,
) ([]CoordinatorActionCardView, int, []string, []string) {
	cards := make([]CoordinatorActionCardView, 0, len(drafts))
	var rejected, dedupeKeys []string
	deferred := 0
	for _, rawDraft := range drafts {
		card, err := coordinator.ValidateActionCard(rawDraft, snap.StateDigest)
		if err != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", rawDraft.DedupeKey, err))
			continue
		}
		if err := e.referenceVerifier().VerifyActionCardReferences(ctx, q, card); err != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", card.DedupeKey, err))
			continue
		}
		if err := e.verifyActionCardCitations(ctx, q, card); err != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", card.DedupeKey, err))
			continue
		}
		if existing, gErr := q.CoordinatorCardGetPendingByDedupeKey(ctx, card.DedupeKey); gErr == nil {
			if existing.StateDigest == card.StateDigest {
				continue
			}
			pgops.LogNonFatalErrf(q.CoordinatorCardSupersedePendingByDedupeKey(ctx, card.DedupeKey), "chief.supersede_pending_card(dedupe=%s)", card.DedupeKey)
		} else if !errors.Is(gErr, pgx.ErrNoRows) {
			pgops.LogNonFatalErrf(gErr, "chief.get_pending_card(dedupe=%s)", card.DedupeKey)
		}
		bDec := e.coalescer.Budget().EvaluateCard(coordinator.CardCandidate{Kind: card.Kind, DedupeKey: card.DedupeKey, StateDigest: card.StateDigest, Priority: coordinator.EventPriority(card.Priority), RiskLevel: card.RiskLevel, Title: card.Title})
		if bDec.Action != coordinator.BudgetActionAllow {
			if bDec.Action == coordinator.BudgetActionDeferDigest {
				deferred++
			}
			continue
		}
		rationaleJSON, rErr := json.Marshal(card.Rationale)
		pgops.LogNonFatalErr("chief.marshal_card_rationale", rErr)
		ttl := coord.DefaultActionCardTTL(card.Kind)
		if card.ExpiresInSeconds > 0 {
			ttl = time.Duration(card.ExpiresInSeconds) * time.Second
		}
		expTime := time.Now().UTC().Add(ttl)
		exp := &expTime
		inserted, iErr := q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
			TurnID: turnID, Kind: card.Kind, Priority: int32(card.Priority), RiskLevel: card.RiskLevel,
			Confidentiality: conf, DedupeKey: card.DedupeKey, StateDigest: card.StateDigest,
			TaskKey: card.TaskKey, PartKey: card.PartKey, Title: card.Title, Summary: card.Summary,
			Rationale: rationaleJSON, ProposedAction: card.ProposedAction, Foil: card.Foil, ExpiresAt: exp,
		})
		if iErr != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", card.DedupeKey, iErr))
			continue
		}
		if inserted.Kind == coordinator.CardKindGateDecision {
			inserted = e.maybeAutoExecuteGateDecisionCard(ctx, q, inserted)
		}
		view := MapCoordinatorCardRow(inserted)
		cards, dedupeKeys = append(cards, view), append(dedupeKeys, card.DedupeKey)
		e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_card", Task: view.TaskKey, Request: view.ID, Private: view.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	}
	return cards, deferred, rejected, dedupeKeys
}

func (e *ChiefEngine) DecideCard(ctx context.Context, cardID int64, req CoordinatorCardDecideRequest) (CoordinatorCardDecideResponse, error) {
	return e.decideCard(ctx, cardID, req)
}

func (e *ChiefEngine) decideCard(ctx context.Context, cardID int64, req CoordinatorCardDecideRequest) (CoordinatorCardDecideResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorCardDecideResponse{}, errors.New("база данных не инициализирована")
	}
	decision, targetStatus, hasOverride, err := coord.ValidateCardDecisionRequest(req)
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	unlock, err := e.lockChiefCard(ctx, cardID)
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	defer unlock()
	q := dbgen.New(e.app.DB)
	card, err := q.CoordinatorCardGetByID(ctx, cardID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorCardDecideResponse{}, coord.ErrChiefCardNotFound
	}
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	if card.Status != coordinator.CardStatusPending {
		return CoordinatorCardDecideResponse{}, coord.ChiefConflictError{Message: fmt.Sprintf("карточка #%d уже имеет статус %s", card.ID, card.Status)}
	}
	snap, err := e.cards().SnapshotReadOnly(ctx, q)
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	if card.ExpiresAt != nil && !card.ExpiresAt.After(time.Now().UTC()) {
		_, expErr := q.CoordinatorCardMarkExpired(ctx, card.ID)
		pgops.LogNonFatalErrf(expErr, "chief.mark_card_expired(id=%d)", card.ID)
		e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_card", Task: card.TaskKey, Request: card.ID, Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate})
		return CoordinatorCardDecideResponse{}, coord.ChiefConflictError{Message: "срок актуальности карточки истёк (expired)"}
	}
	verifier := coord.CardVerifier{Runtime: chiefCardVerificationRuntime{e: e}}
	if err := verifier.VerifyFreshness(ctx, q, card, snap, decision, strings.TrimSpace(req.ExpectedStateDigest)); err != nil {
		return CoordinatorCardDecideResponse{}, err
	}

	effectivePayload := card.ProposedAction
	if hasOverride {
		effectivePayload = req.OverridePayload
	}
	var dispatches []CoordinatorDispatch
	var execNote string
	if decision != "reject" {
		if dispatches, execNote, err = e.ExecuteCardContour3(ctx, q, card, effectivePayload); err != nil {
			return CoordinatorCardDecideResponse{}, err
		}
	}
	updated, err := q.CoordinatorCardDecide(ctx, dbgen.CoordinatorCardDecideParams{
		DecisionStatus: targetStatus, DecidedBy: "operator", DecisionNote: strings.TrimSpace(req.Note),
		HasOverrideAction: hasOverride, OverrideAction: req.OverridePayload, ID: card.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorCardDecideResponse{}, coord.ChiefConflictError{Message: "карточка уже была обработана"}
	}
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	newDigest, dErr := e.computeStateDigest(ctx)
	pgops.LogNonFatalErr("chief.decide_card.compute_state_digest", dErr)
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("chief.decide_card.get_desk_rev", revErr)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator_card", Task: updated.TaskKey, Request: updated.ID, Private: updated.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	return CoordinatorCardDecideResponse{Card: MapCoordinatorCardRow(updated), Dispatches: dispatches, ExecutionNote: execNote, StateDigest: newDigest}, nil
}

func (e *ChiefEngine) referenceVerifier() coord.ReferenceVerifier {
	if e.app == nil {
		return nil
	}
	dirs := make(coord.ReferenceVerifier, 0, len(e.app.Repos)+1)
	for _, repo := range e.app.Repos {
		dirs = append(dirs, repo.Path)
	}
	return append(dirs, e.ProjectWorkDir())
}
func chiefCardExecutable(kind string, action json.RawMessage) bool { return coordinator.IsCardActionExecutable(kind, action, hasValidCriteriaRows) }
func MapCoordinatorCardRow(r dbgen.CoordinatorActionCard) CoordinatorActionCardView { return coord.MapCoordinatorCardRow(r, chiefCardExecutable) }
func (e *ChiefEngine) ComputeScheduleReport(ctx context.Context) (schedule.Report, error) { r, _, err := e.computeScheduleReportWithState(ctx); return r, err }

func (e *ChiefEngine) computeScheduleReportWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	if e.app == nil || e.app.DB == nil {
		return schedule.Report{}, nil, errors.New("база данных не инициализирована")
	}
	rawState, err := e.app.ReadOpenState(ctx)
	if err != nil {
		return schedule.Report{}, nil, err
	}
	repos := make(map[string]schedule.Repo, len(e.app.Repos))
	for k, r := range e.app.Repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	snap, err := schedule.DecodeSnapshotWithPrefix(rawState, repos, effectiveTaskPrefix(e.app))
	if err != nil {
		return schedule.Report{}, rawState, err
	}
	if ab := e.app.ActiveBranch(); ab != "" {
		snap.ActiveBranch = ab
	}
	e.app.CoordinatorEngine().applyTaskPriorities(&snap)
	snap.LoadRepoDerivedPaths(ctx)
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return report, rawState, report.Failure
	}
	return report, rawState, nil
}

func (e *ChiefEngine) isSupervisorBreakerOpen() bool {
	if e.app == nil {
		return false
	}
	sup, ok := e.app.CoordinatorEngine().ResolveSupervisor().(*DeskCoordinatorSupervisor)
	return ok && sup != nil && sup.breaker != nil && sup.breaker.IsOpen()
}

type ChiefStateSnapshot = coord.ChiefStateSnapshot

func (e *ChiefEngine) cards() coord.ChiefCards {
	return coord.ChiefCards{Source: chiefCardSnapshotSource{e: e}}
}
func (e *ChiefEngine) BuildStateSnapshot(ctx context.Context, q *dbgen.Queries) (ChiefStateSnapshot, error) {
	return e.cards().Snapshot(ctx, q)
}
func (e *ChiefEngine) ListCards(ctx context.Context, status, kind, taskKey string, limit int) (CoordinatorCardsListResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return e.cards().List(ctx, nil, status, kind, taskKey, limit, chiefCardExecutable)
	}
	return e.cards().List(ctx, dbgen.New(e.app.DB), status, kind, taskKey, limit, chiefCardExecutable)
}
func (e *ChiefEngine) computeStateDigest(ctx context.Context) (string, error) {
	if e.app == nil || e.app.DB == nil {
		return "", errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.DB)
	snap, err := e.cards().SnapshotReadOnly(ctx, q)
	if err != nil {
		return "", err
	}
	e.enrichStateDigest(ctx, q, &snap, true)
	return snap.StateDigest, nil
}
func (e *ChiefEngine) enrichStateDigest(ctx context.Context, q *dbgen.Queries, snap *ChiefStateSnapshot, withCards bool) {
	sinceID, above := e.loadIntakeWatermarkState(ctx)
	briefs, _, _ := selectPendingIntakeBriefs(ctx, q, sinceID, above)
	intakeIDs := make([]int64, len(briefs))
	for i, b := range briefs {
		intakeIDs[i] = b.JobID
	}
	sig := coord.StateDigestSignals{PendingDecisions: snap.PendingDecisions, IntakeReadyIDs: intakeIDs, Friction: coord.FrictionContext(ctx, q, observability.ShortSkillSHA)}
	if withCards {
		sig.OpenCards = snap.OpenCards
	}
	snap.StateDigest = coord.EnrichCanonicalStateDigest(snap.StateDigest, sig)
}
func (e *ChiefEngine) verifyActionCardCitations(ctx context.Context, q *dbgen.Queries, card coordinator.ActionCardDraft) error {
	return research.CheckCitations(ctx, append([]string{card.Title, card.Summary, card.Foil}, card.Rationale...), func(c context.Context, ref research.CitationRef) (bool, error) {
		return q.ResearchPaperExistsForCitation(c, dbgen.ResearchPaperExistsForCitationParams{PaperID: ref.CanonicalID, Doi: ref.DOI})
	})
}
func (e *ChiefEngine) Stopped() bool { e.mu.RLock(); defer e.mu.RUnlock(); return e.stopped }
func (e *ChiefEngine) Coalescer() *coordinator.EventCoalescer { e.mu.RLock(); defer e.mu.RUnlock(); return e.coalescer }

const intakeInFlightScanLimit int32 = 1000

var publicInFlightIntakeStatuses = [...]string{coordinator.IntakeStatusQueued, coordinator.IntakeStatusMapping, coordinator.IntakeStatusReducing}

// ComputeSafeIntakeWatermark advances the intake watermark without skipping any in-flight
// or unsynthesized public intake job at or above minPendingID (> 0).
func ComputeSafeIntakeWatermark(sinceID int64, includedIDs []int64, synthesizedAbove map[int64]struct{}, minPendingID int64) (int64, map[int64]struct{}) {
	merged := make(map[int64]struct{}, len(synthesizedAbove)+len(includedIDs))
	for id := range synthesizedAbove {
		if id > sinceID {
			merged[id] = struct{}{}
		}
	}
	for _, id := range includedIDs {
		if id > sinceID {
			merged[id] = struct{}{}
		}
	}
	newWatermark := sinceID
	for id := range merged {
		if (minPendingID <= 0 || id < minPendingID) && id > newWatermark {
			newWatermark = id
		}
	}
	remaining := make(map[int64]struct{})
	for id := range merged {
		if id > newWatermark {
			remaining[id] = struct{}{}
		}
	}
	return newWatermark, remaining
}

func (e *ChiefEngine) loadIntakeWatermarkState(ctx context.Context) (int64, map[int64]struct{}) {
	e.mu.RLock()
	sinceID, above := e.lastIntakeID, make(map[int64]struct{}, len(e.synthesizedAboveWatermark))
	for id := range e.synthesizedAboveWatermark {
		above[id] = struct{}{}
	}
	e.mu.RUnlock()
	if persisted := e.app.IntakeEngine().lastSynthesizedIntakeID(ctx); persisted > sinceID {
		sinceID = persisted
		for id := range above {
			if id <= sinceID {
				delete(above, id)
			}
		}
	}
	return sinceID, above
}

func (e *ChiefEngine) storeIntakeWatermarkState(watermark int64, remaining map[int64]struct{}) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastIntakeID = max(e.lastIntakeID, watermark)
	pruned := make(map[int64]struct{}, len(remaining))
	for id := range remaining {
		if id > e.lastIntakeID {
			pruned[id] = struct{}{}
		}
	}
	e.synthesizedAboveWatermark = pruned
}

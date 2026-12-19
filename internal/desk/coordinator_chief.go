package desk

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
)

var appChiefEngines sync.Map // map[*App]*deskChiefEngine

type deskChiefEngine struct {
	app          *App
	mu           sync.RWMutex
	turnMu       sync.Mutex
	executor     coordinator.ChiefExecutor
	coalescer    *coordinator.EventCoalescer
	stream       *coord.ChiefTurnStreamHub
	lastIntakeID int64
	started      bool
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

func (e *deskChiefEngine) streamHub() *coord.ChiefTurnStreamHub {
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

func (a *App) chiefEngine() *deskChiefEngine {
	if v, ok := appChiefEngines.Load(a); ok {
		return v.(*deskChiefEngine)
	}
	eng := &deskChiefEngine{app: a, executor: coordinator.ChiefCLIExecutor{}}
	eng.coalescer = coordinator.NewEventCoalescer(coordinator.CoalescerConfig{
		StateDigestFunc: eng.computeStateDigest,
		OnBatch:         eng.onCoalescedBatch,
	})
	actual, _ := appChiefEngines.LoadOrStore(a, eng)
	return actual.(*deskChiefEngine)
}

func (a *App) SetCoordinatorChiefExecutor(exec coordinator.ChiefExecutor) {
	eng := a.chiefEngine()
	eng.mu.Lock()
	eng.executor = exec
	eng.mu.Unlock()
}

func (a *App) StopCoordinatorChief() {
	if v, ok := appChiefEngines.LoadAndDelete(a); ok {
		eng := v.(*deskChiefEngine)
		eng.mu.Lock()
		cancel := eng.cancel
		eng.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		eng.streamHub().CancelTurn(0)
		eng.coalescer.Stop()
		eng.wg.Wait()
	}
}

func (e *deskChiefEngine) projectKey() string {
	if e.app != nil && strings.TrimSpace(e.app.project) != "" {
		return strings.TrimSpace(e.app.project)
	}
	return "default"
}
func (e *deskChiefEngine) start() {
	if e.app == nil || e.app.db == nil || e.app.warmupCtx == nil {
		return
	}
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return
	}
	e.started = true
	ctx, cancel := context.WithCancel(e.app.warmupCtx)
	e.cancel = cancel
	e.mu.Unlock()

	q := dbgen.New(e.app.db)
	settingsCtx, cancelSettings := context.WithTimeout(ctx, coordinatorRefreshWindow)
	if settings, err := q.CoordinatorChiefGetSettings(settingsCtx); err == nil {
		e.coalescer.SetCoalesceWindow(time.Duration(settings.CoalesceWindowMs) * time.Millisecond)
	} else {
		logNonFatalErr("chief.load_coalesce_window", err, context.Canceled)
	}
	cancelSettings()
	if latest, err := q.CoordinatorChiefGetLatestCompletedTurn(ctx, e.projectKey()); err == nil && latest.InputDigest != "" {
		e.coalescer.SetLastProcessedDigest(latest.InputDigest)
	}
	if persisted := e.app.intakeEngine().lastSynthesizedIntakeID(ctx); persisted > 0 {
		e.mu.Lock()
		e.lastIntakeID = max(e.lastIntakeID, persisted)
		e.mu.Unlock()
	}
	e.coalescer.Start(ctx)
	evCh, broker := make(chan StreamEvent, 32), e.app.ensureBroker()
	e.wg.Add(2)
	go func() {
		defer e.wg.Done()
		defer close(evCh)
		logNonFatalErr("chief.sse_subscribe", broker.joe.Subscribe(ctx, sse.Subscription{Client: &coordinatorSSEAdapter{ch: evCh}, Topics: []string{sseTopicOperator}}), context.Canceled, sse.ErrProviderClosed)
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
				e.coalescer.Push(coordinator.CoalescerEvent{Kind: ev.Kind, Rev: ev.Rev, Task: ev.Task, Letter: ev.Letter, Request: ev.Request, Private: ev.Private})
			}
		}
	}()
}

func (e *deskChiefEngine) onCoalescedBatch(ctx context.Context, batch coordinator.CoalescedBatch) {
	if e.app == nil || e.app.db == nil {
		return
	}
	q := dbgen.New(e.app.db)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		logNonFatalErr("chief.ensure_settings", err, context.Canceled)
		return
	}
	cs, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil {
		logNonFatalErr("chief.get_settings", err, context.Canceled)
		return
	}
	e.coalescer.SetCoalesceWindow(time.Duration(cs.CoalesceWindowMs) * time.Millisecond)
	if !cs.ChiefEnabled {
		return
	}
	e.turnMu.Lock()
	defer e.turnMu.Unlock()
	snap, err := e.buildStateSnapshot(ctx, q)
	if err != nil {
		logNonFatalErr("chief.build_state_snapshot", err, context.Canceled)
		return
	}
	if batch.StateDigest == "" {
		batch.StateDigest = snap.stateDigest
	}
	sess, err := e.ensureActiveSession(ctx, q, snap, "")
	if err != nil {
		logNonFatalErr("chief.ensure_active_session", err, context.Canceled)
		return
	}
	_, _, _, _, _, turnErr := e.executeMainTurn(ctx, q, snap, sess, batch, "", "")
	logNonFatalErr("chief.execute_main_turn", turnErr, context.Canceled)
	if slices.Contains(batch.TriggerKinds, "intake_ready") {
		_, _, _, _, _ = e.runEphemeralIntakeTurn(ctx, q, snap, sess.ID, "")
	}
}

func (e *deskChiefEngine) wake(ctx context.Context, req CoordinatorChiefWakeRequest) (CoordinatorChiefWakeResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorChiefWakeResponse{}, errors.New("база данных не инициализирована")
	}
	e.turnMu.Lock()
	defer e.turnMu.Unlock()
	q := dbgen.New(e.app.db)
	snap, err := e.buildStateSnapshot(ctx, q)
	if err != nil {
		return CoordinatorChiefWakeResponse{}, err
	}
	now, instr := time.Now().UTC(), truncateOperatorInstruction(req.Instruction)
	batch := coordinator.CoalescedBatch{
		BatchID: fmt.Sprintf("wake-%d", now.UnixMilli()), Priority: coordinator.PriorityP0,
		TriggerKinds: []string{"operator_message"}, TriggerRev: snap.rev, StateDigest: snap.stateDigest,
		HasOperatorMsg: true, RawEventCount: 1, FirstEventAt: now, FlushedAt: now,
		Events: []coordinator.CoalescedEvent{{Kind: "operator_message", EntityKey: "operator", Priority: coordinator.PriorityP0, Rev: snap.rev, Instruction: instr, CollapsedCount: 1, FirstSeenAt: now, LastSeenAt: now}},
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
	if ephTurn, ephCards, ephDeferred, ephRejected, ran := e.maybeRunEphemeralIntake(ctx, q, snap, sess.ID, req); ran {
		v := turnViewFromRow(ephTurn)
		ephTurnView = &v
		cards, deferred, rejected = append(cards, ephCards...), deferred+ephDeferred, append(rejected, ephRejected...)
	}
	return CoordinatorChiefWakeResponse{
		Session: mapCoordinatorSessionRow(sess), Turn: turnViewFromRow(turn), EphemeralTurn: ephTurnView,
		Cards: cards, Silent: len(cards) == 0, DeferredCount: deferred, RejectedCards: rejected, StateDigest: snap.stateDigest,
	}, nil
}

func (e *deskChiefEngine) ensureActiveSession(ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, requestedProfile string) (dbgen.CoordinatorSession, error) {
	profileID, _ := e.resolveChiefProfile(snap.chiefSettings, requestedProfile)
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.projectKey())
	if err == nil {
		if ok, reason := coordinator.ShouldCompactSession(int(sess.TurnCount), int(snap.chiefSettings.MaxTurnsPerSession), sess.TokensIn, sess.TokensOut, coordinator.DefaultChiefMaxTokens); ok {
			summary := coordinator.BuildCompactionSummary(snap.openCards, snap.schedule, reason)
			_, closeErr := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary})
			logNonFatalErrf(closeErr, "chief.close_compacted_session(id=%d)", sess.ID)
			return q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.projectKey(), ProfileID: profileID, CompactionSummary: summary})
		}
		return sess, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return dbgen.CoordinatorSession{}, err
	}
	handoff, hErr := q.CoordinatorChiefGetLatestCompactionSummary(ctx, e.projectKey())
	logNonFatalErr("chief.get_latest_compaction_summary", hErr, pgx.ErrNoRows)
	return q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: e.projectKey(), ProfileID: profileID, CompactionSummary: handoff})
}

func (e *deskChiefEngine) persistActionCards(
	ctx context.Context, q *dbgen.Queries, turnID int64, snap chiefStateSnapshot, drafts []coordinator.ActionCardDraft, conf string,
) ([]CoordinatorActionCardView, int, []string, []string) {
	cards := make([]CoordinatorActionCardView, 0, len(drafts))
	var rejected, dedupeKeys []string
	deferred := 0
	for _, rawDraft := range drafts {
		card, err := coordinator.ValidateActionCard(rawDraft, snap.stateDigest)
		if err != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", rawDraft.DedupeKey, err))
			continue
		}
		if err := e.verifyActionCardReferences(ctx, q, card); err != nil {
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
			logNonFatalErrf(q.CoordinatorCardSupersedePendingByDedupeKey(ctx, card.DedupeKey), "chief.supersede_pending_card(dedupe=%s)", card.DedupeKey)
		}
		bDec := e.coalescer.Budget().EvaluateCard(coordinator.CardCandidate{Kind: card.Kind, DedupeKey: card.DedupeKey, StateDigest: card.StateDigest, Priority: coordinator.EventPriority(card.Priority), RiskLevel: card.RiskLevel, Title: card.Title})
		if bDec.Action != coordinator.BudgetActionAllow {
			if bDec.Action == coordinator.BudgetActionDeferDigest {
				deferred++
			}
			continue
		}
		rationaleJSON, rErr := json.Marshal(card.Rationale)
		logNonFatalErr("chief.marshal_card_rationale", rErr)
		var exp *time.Time
		if card.ExpiresInSeconds > 0 {
			t := time.Now().UTC().Add(time.Duration(card.ExpiresInSeconds) * time.Second)
			exp = &t
		}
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
		view := mapCoordinatorCardRow(inserted)
		cards, dedupeKeys = append(cards, view), append(dedupeKeys, card.DedupeKey)
		e.app.publishEvent(StreamEvent{Rev: snap.rev, Kind: "coordinator_card", Task: view.TaskKey, Request: view.ID, Private: view.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	}
	return cards, deferred, rejected, dedupeKeys
}

func (e *deskChiefEngine) decideCard(ctx context.Context, cardID int64, req CoordinatorCardDecideRequest) (CoordinatorCardDecideResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorCardDecideResponse{}, errors.New("база данных не инициализирована")
	}
	decision, targetStatus, hasOverride, err := validateCardDecisionRequest(req)
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	q := dbgen.New(e.app.db)
	card, err := q.CoordinatorCardGetByID(ctx, cardID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorCardDecideResponse{}, errChiefCardNotFound
	}
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	if card.Status != coordinator.CardStatusPending {
		return CoordinatorCardDecideResponse{}, chiefConflictError{msg: fmt.Sprintf("карточка #%d уже имеет статус %s", card.ID, card.Status)}
	}
	snap, err := e.buildStateSnapshot(ctx, q)
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	if card.ExpiresAt != nil && !card.ExpiresAt.After(time.Now().UTC()) {
		_, expErr := q.CoordinatorCardMarkExpired(ctx, card.ID)
		logNonFatalErrf(expErr, "chief.mark_card_expired(id=%d)", card.ID)
		e.app.publishEvent(StreamEvent{Rev: snap.rev, Kind: "coordinator_card", Task: card.TaskKey, Request: card.ID, Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate})
		return CoordinatorCardDecideResponse{}, chiefConflictError{msg: "срок актуальности карточки истёк (expired)"}
	}
	if err := e.verifyCardFreshness(ctx, q, card, snap, decision, strings.TrimSpace(req.ExpectedStateDigest)); err != nil {
		return CoordinatorCardDecideResponse{}, err
	}

	effectivePayload := card.ProposedAction
	if hasOverride {
		effectivePayload = req.OverridePayload
	}
	var dispatches []CoordinatorDispatch
	var execNote string
	if decision != "reject" {
		if dispatches, execNote, err = e.executeCardContour3(ctx, q, card, effectivePayload); err != nil {
			return CoordinatorCardDecideResponse{}, err
		}
	}
	updated, err := q.CoordinatorCardDecide(ctx, dbgen.CoordinatorCardDecideParams{
		DecisionStatus: targetStatus, DecidedBy: "operator", DecisionNote: strings.TrimSpace(req.Note),
		HasOverrideAction: hasOverride, OverrideAction: req.OverridePayload, ID: card.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorCardDecideResponse{}, chiefConflictError{msg: "карточка уже была обработана"}
	}
	if err != nil {
		return CoordinatorCardDecideResponse{}, err
	}
	newDigest, dErr := e.computeStateDigest(ctx)
	logNonFatalErr("chief.decide_card.compute_state_digest", dErr)
	rev, revErr := q.GetDeskRev(ctx)
	logNonFatalErr("chief.decide_card.get_desk_rev", revErr)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_card", Task: updated.TaskKey, Request: updated.ID, Private: updated.Confidentiality == coordinator.IntakeConfidentialityPrivate})
	return CoordinatorCardDecideResponse{Card: mapCoordinatorCardRow(updated), Dispatches: dispatches, ExecutionNote: execNote, StateDigest: newDigest}, nil
}

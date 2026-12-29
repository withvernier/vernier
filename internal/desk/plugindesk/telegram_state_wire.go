package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramStatePersistTimeout = 2 * time.Second
	telegramStateMaxPendingOps  = 256
)

// TelegramStateStoreProvider is an optional extension of TelegramDeskActions
// allowing Desk wiring to supply a custom TelegramStateStore directly.
type TelegramStateStoreProvider interface {
	TelegramStateStore(projectID, pluginID string) (TelegramStateStore, error)
}

type telegramStateQueriesProvider interface {
	TelegramStateQueries() (*dbgen.Queries, error)
}

type telegramStateOpKind uint8

const (
	stateOpAdvanceOffset telegramStateOpKind = iota + 1
	stateOpUpsertCorrelation
	stateOpMarkDecisionSeen
)

type telegramStateOp struct {
	kind       telegramStateOpKind
	offset     int64
	msgID      int64
	entry      TelegramCorrelationEntry
	decision   string
	seenAtUnix int64
}

type telegramStateWire struct {
	store TelegramStateStore
	now   func() time.Time

	mu            sync.Mutex
	loaded        bool
	corrMap       map[string]TelegramCorrelationEntry
	seenDecisions map[string]int64

	workerMu     sync.Mutex
	workerActive bool
	pendingOps   []telegramStateOp
	wakeCh       chan struct{}
	stopCh       chan struct{}
	workerDone   chan struct{}
}

// NewPGTelegramStateStoreFromQueries constructs a PostgreSQL-backed TelegramStateStore
// from an existing *dbgen.Queries instance scoped to (projectID, pluginID).
func NewPGTelegramStateStoreFromQueries(q *dbgen.Queries, projectID, pluginID string) (*PGTelegramStateStore, error) {
	if q == nil {
		return nil, errors.New("telegram state store: queries is required")
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("telegram state store: project_id is required")
	}
	pluginID = strings.TrimSpace(pluginID)
	if !isValidTelegramStatePluginID(pluginID) {
		return nil, fmt.Errorf("telegram state store: invalid plugin_id %q", pluginID)
	}
	return &PGTelegramStateStore{q: q, projectID: projectID, pluginID: pluginID, now: time.Now}, nil
}

func resolveTelegramStateStore(actions TelegramDeskActions, projectID, pluginID string) TelegramStateStore {
	if actions == nil {
		return nil
	}
	projID := cmp.Or(strings.TrimSpace(projectID), "local")
	plugID := cmp.Or(strings.TrimSpace(pluginID), DefaultTelegramPluginID)
	if provider, ok := actions.(TelegramStateStoreProvider); ok {
		store, err := provider.TelegramStateStore(projID, plugID)
		if err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: state store provider unavailable: %v", sanitizeTelegramErrorForLog(err)))
			return nil
		}
		return store
	}
	if qp, ok := actions.(telegramStateQueriesProvider); ok {
		q, err := qp.TelegramStateQueries()
		if err != nil || q == nil {
			return nil
		}
		store, err := NewPGTelegramStateStoreFromQueries(q, projID, plugID)
		if err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: pg state store init failed: %v", sanitizeTelegramErrorForLog(err)))
			return nil
		}
		return store
	}
	return nil
}

func (b *TelegramBridge) initStateWire(store TelegramStateStore) {
	b.stateWire = &telegramStateWire{
		store:         store,
		now:           b.now,
		loaded:        store == nil,
		corrMap:       map[string]TelegramCorrelationEntry{},
		seenDecisions: map[string]int64{},
	}
	if store != nil {
		b.ensureStateLoaded(context.Background())
	}
}

func (b *TelegramBridge) ensureStateLoaded(ctx context.Context) {
	if b == nil || b.stateWire == nil || b.stateWire.store == nil {
		return
	}
	w := b.stateWire
	w.mu.Lock()
	if w.loaded {
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()

	loadCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), telegramStatePersistTimeout)
	defer cancel()
	st, err := w.store.Load(loadCtx)
	if err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: failed to load persisted state: %v", sanitizeTelegramErrorForLog(err)))
		return
	}
	if st.PollOffset > 0 {
		b.mu.Lock()
		b.offset = max(b.offset, st.PollOffset)
		b.mu.Unlock()
	}
	w.mu.Lock()
	for k, v := range st.CorrMap {
		if key := strings.TrimSpace(k); key != "" {
			if prev, exists := w.corrMap[key]; !exists || v.RecordedAtUnix >= prev.RecordedAtUnix {
				w.corrMap[key] = v
			}
		}
	}
	for k, ts := range st.SeenDecisions {
		if key := strings.TrimSpace(k); key != "" {
			if prev, exists := w.seenDecisions[key]; !exists || ts > prev {
				w.seenDecisions[key] = ts
			}
		}
	}
	w.corrMap = normalizeAndPruneMap(w.corrMap, MaxTelegramCorrEntries, func(e TelegramCorrelationEntry) int64 { return e.RecordedAtUnix })
	w.seenDecisions = normalizeAndPruneMap(w.seenDecisions, MaxTelegramSeenDecisions, func(ts int64) int64 { return ts })
	w.loaded = true
	w.mu.Unlock()
}

func (b *TelegramBridge) startStateWorker() {
	if b == nil || b.stateWire == nil || b.stateWire.store == nil {
		return
	}
	w := b.stateWire
	w.workerMu.Lock()
	if w.workerActive {
		w.workerMu.Unlock()
		return
	}
	w.workerActive = true
	w.wakeCh = make(chan struct{}, 1)
	w.stopCh = make(chan struct{})
	w.workerDone = make(chan struct{})
	wakeCh, stopCh, doneCh := w.wakeCh, w.stopCh, w.workerDone
	w.workerMu.Unlock()
	go w.runWorker(wakeCh, stopCh, doneCh)
}

func (b *TelegramBridge) flushStateWorker() {
	if b == nil || b.stateWire == nil {
		return
	}
	w := b.stateWire
	w.workerMu.Lock()
	if !w.workerActive {
		w.workerMu.Unlock()
		return
	}
	w.workerActive = false
	stopCh, doneCh := w.stopCh, w.workerDone
	w.stopCh, w.wakeCh, w.workerDone = nil, nil, nil
	w.workerMu.Unlock()
	close(stopCh)
	<-doneCh
}

func (w *telegramStateWire) runWorker(wakeCh, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	for {
		select {
		case <-wakeCh:
			w.drainPending(context.Background())
		case <-stopCh:
			w.drainPending(context.Background())
			return
		}
	}
}

func (w *telegramStateWire) drainPending(ctx context.Context) {
	for {
		w.workerMu.Lock()
		if len(w.pendingOps) == 0 {
			w.workerMu.Unlock()
			return
		}
		batch := w.pendingOps
		w.pendingOps = nil
		w.workerMu.Unlock()
		for _, op := range batch {
			w.applyOp(ctx, op)
		}
	}
}

func (w *telegramStateWire) enqueueOrPersist(ctx context.Context, op telegramStateOp) {
	if w == nil || w.store == nil {
		return
	}
	w.workerMu.Lock()
	if w.workerActive {
		if op.kind == stateOpAdvanceOffset && len(w.pendingOps) > 0 && w.pendingOps[len(w.pendingOps)-1].kind == stateOpAdvanceOffset {
			w.pendingOps[len(w.pendingOps)-1].offset = max(w.pendingOps[len(w.pendingOps)-1].offset, op.offset)
		} else if len(w.pendingOps) < telegramStateMaxPendingOps {
			w.pendingOps = append(w.pendingOps, op)
		} else {
			slog.Warn(fmt.Sprintf("telegram bridge: state persistence queue full, dropping op kind=%d", op.kind))
		}
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
		w.workerMu.Unlock()
		return
	}
	w.workerMu.Unlock()
	w.applyOp(ctx, op)
}

func (w *telegramStateWire) applyOp(ctx context.Context, op telegramStateOp) {
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(cmp.Or(ctx, context.Background())), telegramStatePersistTimeout)
	defer cancel()
	var err error
	switch op.kind {
	case stateOpAdvanceOffset:
		_, err = w.store.AdvanceOffset(opCtx, op.offset)
	case stateOpUpsertCorrelation:
		err = w.store.UpsertCorrelation(opCtx, op.msgID, op.entry)
	case stateOpMarkDecisionSeen:
		err = w.store.MarkDecisionSeen(opCtx, op.decision, op.seenAtUnix)
	}
	if err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: state persist failed: %v", sanitizeTelegramErrorForLog(err)))
	}
}

func (b *TelegramBridge) advanceOffset(ctx context.Context, high int64) {
	if b == nil || high <= 0 {
		return
	}
	b.mu.Lock()
	if high <= b.offset {
		b.mu.Unlock()
		return
	}
	b.offset = high
	b.mu.Unlock()
	if b.stateWire != nil {
		b.stateWire.enqueueOrPersist(ctx, telegramStateOp{kind: stateOpAdvanceOffset, offset: high})
	}
}

// TrackCorrelation stores an outbound Telegram message correlation entry in RAM and persists it best-effort.
func (b *TelegramBridge) TrackCorrelation(ctx context.Context, msgID int64, entry TelegramCorrelationEntry) {
	if b == nil || b.stateWire == nil || msgID <= 0 {
		return
	}
	clean := TelegramCorrelationEntry{
		TaskKey:              strings.TrimSpace(entry.TaskKey),
		QuestionID:           strings.TrimSpace(entry.QuestionID),
		ReviewID:             strings.TrimSpace(entry.ReviewID),
		Rev:                  max(entry.Rev, 0),
		AwaitingReturnReason: entry.AwaitingReturnReason,
		RecordedAtUnix:       entry.RecordedAtUnix,
	}
	if clean.RecordedAtUnix <= 0 {
		clean.RecordedAtUnix = b.now().UTC().Unix()
	}
	key := strconv.FormatInt(msgID, 10)
	w := b.stateWire
	w.mu.Lock()
	w.corrMap[key] = clean
	if len(w.corrMap) > MaxTelegramCorrEntries {
		w.corrMap = normalizeAndPruneMap(w.corrMap, MaxTelegramCorrEntries, func(e TelegramCorrelationEntry) int64 { return e.RecordedAtUnix })
	}
	w.mu.Unlock()
	w.enqueueOrPersist(ctx, telegramStateOp{kind: stateOpUpsertCorrelation, msgID: msgID, entry: clean})
}

// LookupCorrelation retrieves persisted or in-memory correlation metadata for a Telegram message ID.
func (b *TelegramBridge) LookupCorrelation(msgID int64) (TelegramCorrelationEntry, bool) {
	if b == nil || b.stateWire == nil || msgID <= 0 {
		return TelegramCorrelationEntry{}, false
	}
	w := b.stateWire
	w.mu.Lock()
	defer w.mu.Unlock()
	entry, ok := w.corrMap[strconv.FormatInt(msgID, 10)]
	return entry, ok
}

// StateSnapshot returns a cloned snapshot of the bridge's current polling offset and maps.
func (b *TelegramBridge) StateSnapshot() TelegramBridgeState {
	out := emptyTelegramBridgeState()
	if b == nil {
		return out
	}
	b.mu.Lock()
	out.PollOffset = b.offset
	b.mu.Unlock()
	if b.stateWire != nil {
		w := b.stateWire
		w.mu.Lock()
		out.CorrMap = maps.Clone(w.corrMap)
		out.SeenDecisions = maps.Clone(w.seenDecisions)
		w.mu.Unlock()
	}
	return out
}

func (b *TelegramBridge) isDecisionSeen(key string) bool {
	if b == nil || b.stateWire == nil || strings.TrimSpace(key) == "" {
		return false
	}
	w := b.stateWire
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.seenDecisions[strings.TrimSpace(key)]
	return ok
}

func (b *TelegramBridge) markDecisionSeen(ctx context.Context, key string) {
	key = strings.TrimSpace(key)
	if b == nil || b.stateWire == nil || key == "" {
		return
	}
	ts := b.now().UTC().Unix()
	w := b.stateWire
	w.mu.Lock()
	if prev, ok := w.seenDecisions[key]; !ok || ts > prev {
		w.seenDecisions[key] = ts
	}
	if len(w.seenDecisions) > MaxTelegramSeenDecisions {
		w.seenDecisions = normalizeAndPruneMap(w.seenDecisions, MaxTelegramSeenDecisions, func(v int64) int64 { return v })
	}
	w.mu.Unlock()
	w.enqueueOrPersist(ctx, telegramStateOp{kind: stateOpMarkDecisionSeen, decision: key, seenAtUnix: ts})
}

func (b *TelegramBridge) sendNotificationTracked(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	res, err := b.client.SendNotification(ctx, b.pluginID, p)
	if err != nil || !res.Delivered {
		return res, err
	}
	if msgID, pErr := strconv.ParseInt(strings.TrimSpace(res.MessageID), 10, 64); pErr == nil && msgID > 0 {
		entry := correlationFromNotifyEvent(p.Event, b.now().UTC().Unix())
		if hasCorrelationContext(entry) {
			b.TrackCorrelation(ctx, msgID, entry)
		}
	}
	return res, nil
}

func (b *TelegramBridge) sendReplyTracked(ctx context.Context, ev TelegramInboundEvent, text, parseMode string, awaitingReturnReason bool, replyMarkup any) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if err := plugins.CheckOutboundCommentSafe(text); err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: outbound reply blocked by secret filter: %v", err))
		text, parseMode, awaitingReturnReason, replyMarkup = telegramSecretBlockedMsg, "", false, nil
	}
	chunks := chunkTelegramMessage(text, parseMode, maxTelegramReplyRunes)
	for i, chunk := range chunks {
		replyTo := int64(0)
		var markup any
		if i == 0 {
			replyTo, markup = ev.MessageID, replyMarkup
		}
		params := TelegramReplyParams{
			Text:                  chunk,
			ParseMode:             parseMode,
			ReplyToMessageID:      replyTo,
			TaskKey:               strings.TrimSpace(ev.TaskKey),
			QuestionID:            strings.TrimSpace(ev.QuestionID),
			ReviewID:              strings.TrimSpace(ev.ReviewID),
			Rev:                   ev.Rev,
			AwaitingReturnReason:  awaitingReturnReason && i == 0,
			ReplyMarkup:           markup,
			DisableWebPagePreview: true,
		}
		res, err := b.client.Reply(ctx, b.pluginID, params)
		if err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: reply delivery failed (chunk %d/%d): %v", i+1, len(chunks), sanitizeTelegramErrorForLog(err)))
			return
		}
		if i == 0 {
			b.recordReplyCorrelation(ctx, ev, params, res.MessageID)
		}
	}
}

func (b *TelegramBridge) recordReplyCorrelation(ctx context.Context, ev TelegramInboundEvent, params TelegramReplyParams, replyMsgID int64) {
	entry := TelegramCorrelationEntry{
		TaskKey:              params.TaskKey,
		QuestionID:           params.QuestionID,
		ReviewID:             params.ReviewID,
		Rev:                  max(params.Rev, 0),
		AwaitingReturnReason: params.AwaitingReturnReason,
		RecordedAtUnix:       b.now().UTC().Unix(),
	}
	if !hasCorrelationContext(entry) {
		return
	}
	if replyMsgID > 0 {
		b.TrackCorrelation(ctx, replyMsgID, entry)
	}
	if params.AwaitingReturnReason && ev.MessageID > 0 && ev.MessageID != replyMsgID {
		b.TrackCorrelation(ctx, ev.MessageID, entry)
	}
}

func (b *TelegramBridge) enrichInboundEvent(ev TelegramInboundEvent) TelegramInboundEvent {
	if b == nil || b.stateWire == nil {
		return ev
	}
	if ev.ReplyToMessageID > 0 {
		if entry, ok := b.LookupCorrelation(ev.ReplyToMessageID); ok {
			ev.TaskKey = cmp.Or(strings.TrimSpace(ev.TaskKey), entry.TaskKey)
			ev.ReviewID = cmp.Or(strings.TrimSpace(ev.ReviewID), entry.ReviewID)
			if ev.Rev <= 0 && entry.Rev > 0 {
				ev.Rev = entry.Rev
			}
			kind := strings.TrimSpace(ev.Kind)
			if entry.AwaitingReturnReason {
				if kind == "" || kind == "coordinator_chat" || kind == "reply" {
					ev.Kind = "return_reason"
				}
			} else {
				ev.QuestionID = cmp.Or(strings.TrimSpace(ev.QuestionID), entry.QuestionID)
				if kind == "coordinator_chat" && ev.QuestionID != "" {
					ev.Kind = "reply"
				}
			}
			return ev
		}
	}
	kind := strings.TrimSpace(ev.Kind)
	if ev.MessageID > 0 && (kind == "decision_callback" || kind == telegramQuestionCallbackKind || strings.TrimSpace(ev.CallbackQueryID) != "") {
		if entry, ok := b.LookupCorrelation(ev.MessageID); ok {
			ev.TaskKey = cmp.Or(strings.TrimSpace(ev.TaskKey), entry.TaskKey)
			ev.QuestionID = cmp.Or(strings.TrimSpace(ev.QuestionID), entry.QuestionID)
			ev.ReviewID = cmp.Or(strings.TrimSpace(ev.ReviewID), entry.ReviewID)
			if ev.Rev <= 0 && entry.Rev > 0 {
				ev.Rev = entry.Rev
			}
		}
	}
	return ev
}

func (b *TelegramBridge) handleWithStateDedup(reqCtx context.Context, ev TelegramInboundEvent, cmd pluginapi.IngressCommand) error {
	checkKey, recordKey := decisionKeysForInbound(ev, cmd)
	if checkKey != "" && b.isAuthorizedOrigin(cmd) && b.isDecisionSeen(checkKey) {
		if cmd.Action == telegramAnswerQuestionCmd {
			if qid, idx, err := extractQuestionCallbackTarget(ev, cmd); err != nil {
				return err
			} else if _, err := b.resolveQuestionOptionAnswer(reqCtx, qid, idx, ev.Text); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w: persisted decision %s", plugins.ErrIngressReplay, checkKey)
	}
	if err := b.gate.Handle(reqCtx, cmd); err != nil {
		return err
	}
	if recordKey != "" {
		b.markDecisionSeen(reqCtx, recordKey)
	}
	return nil
}

func decisionKeysForInbound(ev TelegramInboundEvent, cmd pluginapi.IngressCommand) (checkKey, recordKey string) {
	switch {
	case cmd.Kind == pluginapi.IngressKindDecision && cmd.ReviewID > 0 && cmd.Rev > 0:
		key := fmt.Sprintf("%d:%d", cmd.ReviewID, cmd.Rev)
		return key, key
	case cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == telegramAwaitReturnCmd && cmd.ReviewID > 0 && cmd.Rev > 0:
		return fmt.Sprintf("%d:%d", cmd.ReviewID, cmd.Rev), ""
	case cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == telegramActionCardCmd:
		cardID := cmd.ReviewID
		if cardID <= 0 {
			rawID := strings.TrimPrefix(strings.TrimSpace(ev.ReviewID), "card:")
			if parsed, err := strconv.ParseInt(rawID, 10, 64); err == nil && parsed > 0 {
				cardID = parsed
			}
		}
		if cardID > 0 {
			key := fmt.Sprintf("card:%d", cardID)
			return key, key
		}
	case cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == telegramAnswerQuestionCmd:
		if qKey := questionCallbackDecisionKey(ev); qKey != "" {
			return qKey, qKey
		}
	}
	return "", ""
}

func correlationFromNotifyEvent(ev pluginapi.NotifyEvent, nowUnix int64) TelegramCorrelationEntry {
	rev, _ := strconv.ParseInt(strings.TrimSpace(ev.Attributes["rev"]), 10, 64)
	return TelegramCorrelationEntry{
		TaskKey:        strings.TrimSpace(ev.TaskKey),
		QuestionID:     strings.TrimSpace(ev.Attributes["question_id"]),
		ReviewID:       strings.TrimSpace(ev.Attributes["review_id"]),
		Rev:            max(rev, 0),
		RecordedAtUnix: nowUnix,
	}
}

func hasCorrelationContext(e TelegramCorrelationEntry) bool {
	return e.TaskKey != "" || e.QuestionID != "" || e.ReviewID != "" || e.AwaitingReturnReason
}

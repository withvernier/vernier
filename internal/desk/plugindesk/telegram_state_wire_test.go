package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type numericFakeTelegramClient struct {
	fakeTelegramPluginClient
	nextMsgID atomic.Int64
}

func newNumericFakeTelegramClient(startMsgID int64, batches ...fakeTelegramPollBatch) *numericFakeTelegramClient {
	c := &numericFakeTelegramClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{batches: batches},
	}
	c.nextMsgID.Store(startMsgID - 1)
	return c
}

func (c *numericFakeTelegramClient) Reply(_ context.Context, _ string, params TelegramReplyParams) (TelegramReplyResult, error) {
	id := c.nextMsgID.Add(1)
	c.mu.Lock()
	c.replies = append(c.replies, params)
	ch := c.replyNotifyCh
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- int(id):
		default:
		}
	}
	return TelegramReplyResult{MessageID: id, ExternalID: strconv.FormatInt(id, 10)}, nil
}

func (c *numericFakeTelegramClient) SendNotification(_ context.Context, _ string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	id := c.nextMsgID.Add(1)
	c.mu.Lock()
	c.notifications = append(c.notifications, params)
	c.mu.Unlock()
	return pluginapi.NotifySendResult{Delivered: true, MessageID: strconv.FormatInt(id, 10), Provider: DefaultTelegramPluginID}, nil
}

type stateWireCardActions struct {
	fakeTelegramDeskActions
	cardDecisions []string
	queriesFn     func() (*dbgen.Queries, error)
}

func (a *stateWireCardActions) ListPendingCards(_ context.Context) ([]TelegramActionCard, error) {
	return nil, nil
}

func (a *stateWireCardActions) DecideActionCard(_ context.Context, cardID int64, decision string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cardDecisions = append(a.cardDecisions, fmt.Sprintf("%d:%s", cardID, decision))
	return fmt.Sprintf("card #%d -> %s", cardID, decision), nil
}

func (a *stateWireCardActions) TelegramStateQueries() (*dbgen.Queries, error) {
	if a.queriesFn == nil {
		return nil, errors.New("db unavailable")
	}
	return a.queriesFn()
}

func seedBridgeBeforeRestart(t *testing.T, ctx context.Context, store TelegramStateStore, policy plugins.IngressPolicy) int64 {
	t.Helper()
	replyCh1 := make(chan int, 16)
	client1 := newNumericFakeTelegramClient(500,
		fakeTelegramPollBatch{res: TelegramPollOnceResult{
			NextOffset: 104,
			Events: []TelegramInboundEvent{
				{Kind: "decision_callback", UpdateID: 101, MessageID: 550, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "approve"},
				{Kind: "decision_callback", UpdateID: 102, MessageID: 600, UserID: "86481605", ChatID: "86481605", ReviewID: "43", Rev: 9, Action: "return", AwaitingReason: true},
				{Kind: "command", UpdateID: 103, MessageID: 650, UserID: "86481605", ChatID: "86481605", Command: telegramActionCardCmd, ReviewID: "card:19", Action: "approve"},
			},
		}},
		fakeTelegramPollBatch{res: TelegramPollOnceResult{NextOffset: 104}},
	)
	client1.replyNotifyCh = replyCh1
	bridge1, err := NewTelegramBridge(client1, &stateWireCardActions{}, TelegramBridgeConfig{
		PollInterval: 10 * time.Millisecond,
		MaxBackoff:   40 * time.Millisecond,
		Policy:       policy,
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   store,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(1): %v", err)
	}
	if err := bridge1.Notify(ctx, pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      pluginapi.NotifyPriorityP0,
		TaskKey:       "VRN-1339",
		Title:         "Уточнение по хранилищу",
		Summary:       "Выбрать стратегию персистенции",
		DedupeKey:     "q:77",
		OccurredAt:    time.Now().UTC(),
		Attributes:    map[string]string{"question_id": "77"},
	}, "public"); err != nil {
		t.Fatalf("bridge1.Notify: %v", err)
	}
	bridge1.Start(ctx)
	var returnPromptMsgID int64
	for i := range 3 {
		select {
		case id := <-replyCh1:
			if i == 1 {
				returnPromptMsgID = int64(id)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for reply %d/3 from bridge1", i+1)
		}
	}
	if err := bridge1.Stop(ctx); err != nil {
		t.Fatalf("bridge1.Stop: %v", err)
	}
	if returnPromptMsgID <= 500 {
		t.Fatalf("expected return prompt msgID > 500, got %d", returnPromptMsgID)
	}
	return returnPromptMsgID
}

func assertPersistedBridgeState(t *testing.T, ctx context.Context, store TelegramStateStore, returnPromptMsgID int64) {
	t.Helper()
	persisted, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("store.Load after Stop: %v", err)
	}
	if persisted.PollOffset != 104 {
		t.Fatalf("persisted PollOffset = %d, want 104", persisted.PollOffset)
	}
	if persisted.CorrMap["500"].TaskKey != "VRN-1339" || persisted.CorrMap["500"].QuestionID != "77" {
		t.Fatalf("persisted CorrMap[500] = %+v", persisted.CorrMap["500"])
	}
	if got := persisted.CorrMap[strconv.FormatInt(returnPromptMsgID, 10)]; !got.AwaitingReturnReason || got.ReviewID != "43" || got.Rev != 9 {
		t.Fatalf("persisted return prompt correlation = %+v", got)
	}
	if _, ok := persisted.SeenDecisions["42:7"]; !ok {
		t.Fatalf("expected 42:7 in persisted SeenDecisions: %+v", persisted.SeenDecisions)
	}
	if _, ok := persisted.SeenDecisions["card:19"]; !ok {
		t.Fatalf("expected card:19 in persisted SeenDecisions: %+v", persisted.SeenDecisions)
	}
}

func TestTelegramStateWireIntegrationRestartWithPGStore(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	policy := plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}
	store1, err := NewPGTelegramStateStore(pool, "proj-wire-restart", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGTelegramStateStore(1): %v", err)
	}
	returnPromptMsgID := seedBridgeBeforeRestart(t, ctx, store1, policy)
	assertPersistedBridgeState(t, ctx, store1, returnPromptMsgID)

	// Simulate Desk restart with a brand-new PGTelegramStateStore + TelegramBridge.
	store2, err := NewPGTelegramStateStore(pool, "proj-wire-restart", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGTelegramStateStore(2): %v", err)
	}
	client2 := newNumericFakeTelegramClient(700,
		fakeTelegramPollBatch{res: TelegramPollOnceResult{
			NextOffset: 110,
			Events: []TelegramInboundEvent{
				{Kind: "decision_callback", UpdateID: 104, MessageID: 550, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "approve"},
				{Kind: "decision_callback", UpdateID: 105, MessageID: 550, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "return", AwaitingReason: true},
				{Kind: "command", UpdateID: 106, MessageID: 650, UserID: "86481605", ChatID: "86481605", Command: telegramActionCardCmd, ReviewID: "card:19", Action: "approve"},
				{Kind: "coordinator_chat", UpdateID: 107, MessageID: 701, ReplyToMessageID: 500, UserID: "86481605", ChatID: "86481605", Text: "Берём вариант PG"},
				{Kind: "coordinator_chat", UpdateID: 108, MessageID: 702, ReplyToMessageID: returnPromptMsgID, UserID: "86481605", ChatID: "86481605", Text: "Добавь тест перезапуска"},
				{Kind: "coordinator_chat", UpdateID: 109, MessageID: 703, ReplyToMessageID: returnPromptMsgID, UserID: "86481605", ChatID: "86481605", Text: "Повторная причина"},
			},
		}},
	)
	actions2 := &stateWireCardActions{}
	bridge2, err := NewTelegramBridge(client2, actions2, TelegramBridgeConfig{
		PollInterval: 10 * time.Millisecond,
		Policy:       policy,
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   store2,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(2): %v", err)
	}
	processed, err := bridge2.PollOnce(ctx)
	if err != nil || processed != 2 {
		t.Fatalf("bridge2.PollOnce = (%d, %v), want (2, nil)", processed, err)
	}
	_, _, offsets2 := client2.snapshot()
	if !slices.Equal(offsets2, []int64{104}) {
		t.Fatalf("bridge2 first poll offset = %v, want [104]", offsets2)
	}
	if len(actions2.cardDecisions) != 0 {
		t.Fatalf("replayed card decision executed after restart: %+v", actions2.cardDecisions)
	}
	if len(actions2.answers) != 1 || actions2.answers[0] != (fakeAnswerCall{taskKey: "VRN-1339", questionID: "77", text: "Берём вариант PG"}) {
		t.Fatalf("restored swipe-reply answers = %+v", actions2.answers)
	}
	wantDecisions2 := []fakeDecisionCall{{reviewID: 43, rev: 9, action: "return", reason: "Добавь тест перезапуска"}}
	if !slices.Equal(actions2.decisions, wantDecisions2) {
		t.Fatalf("bridge2 decisions = %+v, want %+v", actions2.decisions, wantDecisions2)
	}
	afterSecond, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("store2.Load: %v", err)
	}
	if afterSecond.PollOffset != 110 {
		t.Fatalf("afterSecond.PollOffset = %d, want 110", afterSecond.PollOffset)
	}
	if _, ok := afterSecond.SeenDecisions["43:9"]; !ok {
		t.Fatalf("expected 43:9 in SeenDecisions after restart: %+v", afterSecond.SeenDecisions)
	}
}

func TestTelegramStateWireNilStoreFallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	client := newNumericFakeTelegramClient(900, fakeTelegramPollBatch{res: TelegramPollOnceResult{
		NextOffset: 55,
		Events: []TelegramInboundEvent{
			{Kind: "command", UpdateID: 54, MessageID: 10, UserID: "86481605", ChatID: "86481605", Command: "status"},
		},
	}})
	actions := &fakeTelegramDeskActions{}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		PollInterval: 10 * time.Millisecond,
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   nil,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge(nil store): %v", err)
	}
	if err := bridge.Notify(ctx, pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      pluginapi.NotifyPriorityP0,
		TaskKey:       "VRN-1339",
		Title:         "RAM fallback",
		DedupeKey:     "ram:1",
		OccurredAt:    time.Now().UTC(),
		Attributes:    map[string]string{"question_id": "88"},
	}, "public"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	snap := bridge.StateSnapshot()
	if snap.PollOffset != 55 {
		t.Fatalf("StateSnapshot.PollOffset = %d, want 55", snap.PollOffset)
	}
	entry, ok := bridge.LookupCorrelation(900)
	if !ok || entry.TaskKey != "VRN-1339" || entry.QuestionID != "88" {
		t.Fatalf("LookupCorrelation(900) = (%+v, %v)", entry, ok)
	}
}

type failingTelegramStateStore struct {
	mu           sync.Mutex
	failLoad     bool
	failWrites   bool
	loadCalls    int
	state        TelegramBridgeState
	writeErrors  int
}

func (s *failingTelegramStateStore) Load(_ context.Context) (TelegramBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadCalls++
	if s.failLoad {
		return TelegramBridgeState{}, errors.New(`ERROR: relation "telegram_bridge_state" does not exist (SQLSTATE 42P01)`)
	}
	return s.state, nil
}

func (s *failingTelegramStateStore) Save(_ context.Context, st TelegramBridgeState) (TelegramBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return TelegramBridgeState{}, errors.New("db write timeout")
	}
	s.state = st
	return st, nil
}

func (s *failingTelegramStateStore) AdvanceOffset(_ context.Context, offset int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return 0, errors.New("db advance timeout")
	}
	s.state.PollOffset = max(s.state.PollOffset, offset)
	return s.state.PollOffset, nil
}

func (s *failingTelegramStateStore) UpsertCorrelation(_ context.Context, msgID int64, entry TelegramCorrelationEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return errors.New("db corr timeout")
	}
	if s.state.CorrMap == nil {
		s.state.CorrMap = map[string]TelegramCorrelationEntry{}
	}
	s.state.CorrMap[strconv.FormatInt(msgID, 10)] = entry
	return nil
}

func (s *failingTelegramStateStore) MarkDecisionSeen(_ context.Context, key string, ts int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return errors.New("db decision timeout")
	}
	if s.state.SeenDecisions == nil {
		s.state.SeenDecisions = map[string]int64{}
	}
	s.state.SeenDecisions[key] = ts
	return nil
}

func (s *failingTelegramStateStore) Delete(_ context.Context) error { return nil }

func TestTelegramStateWireFailingStoreResilience(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	badStore := &failingTelegramStateStore{
		failLoad:   true,
		failWrites: true,
		state: TelegramBridgeState{
			PollOffset:    333,
			CorrMap:       map[string]TelegramCorrelationEntry{},
			SeenDecisions: map[string]int64{"99:1": 1700000000},
		},
	}
	client := newNumericFakeTelegramClient(1000,
		fakeTelegramPollBatch{res: TelegramPollOnceResult{
			NextOffset: 400,
			Events: []TelegramInboundEvent{
				{Kind: "decision_callback", UpdateID: 399, MessageID: 50, UserID: "86481605", ChatID: "86481605", ReviewID: "99", Rev: 1, Action: "approve"},
			},
		}},
	)
	actions := &fakeTelegramDeskActions{}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		PollInterval: 10 * time.Millisecond,
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"86481605": true},
			AllowedChannelID:     "86481605",
			AllowRemoteDecisions: true,
		},
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   badStore,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge must be fail-open on store Load error: %v", err)
	}

	// Recover Load before Start -> Start retries Load and picks up PollOffset=333 and SeenDecisions[99:1].
	badStore.mu.Lock()
	badStore.failLoad = false
	badStore.mu.Unlock()

	bridge.Start(ctx)
	time.Sleep(40 * time.Millisecond)
	if err := bridge.Stop(ctx); err != nil {
		t.Fatalf("bridge.Stop: %v", err)
	}

	_, _, offsets := client.snapshot()
	if len(offsets) == 0 || offsets[0] != 333 {
		t.Fatalf("expected Start retry to restore offset 333, got offsets %v", offsets)
	}
	if len(actions.decisions) != 0 {
		t.Fatalf("expected restored seen decision 99:1 to block execution, got %+v", actions.decisions)
	}
	badStore.mu.Lock()
	wErrs := badStore.writeErrors
	badStore.mu.Unlock()
	if wErrs == 0 {
		t.Fatal("expected AdvanceOffset write error to be attempted and tolerated fail-open")
	}
}

func TestTelegramStateWireResolveFromQueriesProvider(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	// Nil and failing providers fall back to nil store cleanly.
	if got := resolveTelegramStateStore(nil, "proj-q", DefaultTelegramPluginID); got != nil {
		t.Fatalf("expected nil for nil actions, got %T", got)
	}
	if got := resolveTelegramStateStore(&stateWireCardActions{}, "proj-q", DefaultTelegramPluginID); got != nil {
		t.Fatalf("expected nil when TelegramStateQueries returns error, got %T", got)
	}
	if _, err := NewPGTelegramStateStoreFromQueries(nil, "proj-q", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for nil queries")
	}

	// Working TelegramStateQueries provider (same interface as runtime.TelegramDeskBridge) yields live PGTelegramStateStore.
	actions := &stateWireCardActions{
		queriesFn: func() (*dbgen.Queries, error) { return dbgen.New(pool), nil },
	}
	store := resolveTelegramStateStore(actions, "proj-q", DefaultTelegramPluginID)
	if store == nil {
		t.Fatal("expected non-nil PGTelegramStateStore from TelegramStateQueries provider")
	}
	if off, err := store.AdvanceOffset(ctx, 777); err != nil || off != 777 {
		t.Fatalf("AdvanceOffset(777) = (%d, %v), want (777, nil)", off, err)
	}
	loaded, err := store.Load(ctx)
	if err != nil || loaded.PollOffset != 777 {
		t.Fatalf("Load = (%+v, %v), want PollOffset=777", loaded, err)
	}
}

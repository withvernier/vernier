package plugindesk

import (
	"context"
	"errors"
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

type numericFakeChatClient struct {
	fakeChatPluginClient
	nextMsgID     atomic.Int64
	replyNotifyCh chan string
	pollNotifyCh  chan int
	pollCalls     atomic.Int32
}

func newNumericFakeChatClient(startMsgID int64, batches ...fakeChatPollBatch) *numericFakeChatClient {
	c := &numericFakeChatClient{
		fakeChatPluginClient: fakeChatPluginClient{batches: batches},
	}
	c.nextMsgID.Store(startMsgID - 1)
	return c
}

func (c *numericFakeChatClient) PollOnce(ctx context.Context, pluginID string, p pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	res, err := c.fakeChatPluginClient.PollOnce(ctx, pluginID, p)
	n := int(c.pollCalls.Add(1))
	if c.pollNotifyCh != nil {
		select {
		case c.pollNotifyCh <- n:
		default:
		}
	}
	return res, err
}

func (c *numericFakeChatClient) Reply(_ context.Context, _ string, params pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.ChatReplyResult{}, err
	}
	id := strconv.FormatInt(c.nextMsgID.Add(1), 10)
	c.mu.Lock()
	c.replies = append(c.replies, params)
	ch := c.replyNotifyCh
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- id:
		default:
		}
	}
	return pluginapi.ChatReplyResult{MessageID: id, Delivered: true}, nil
}

func (c *numericFakeChatClient) SendNotification(_ context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	id := strconv.FormatInt(c.nextMsgID.Add(1), 10)
	c.mu.Lock()
	c.notifications = append(c.notifications, params)
	c.mu.Unlock()
	return pluginapi.NotifySendResult{Delivered: true, MessageID: id, Provider: pluginID}, nil
}

func (c *numericFakeChatClient) snapshotCursors() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.pollCursors)
}

func seedBridgeBeforeRestart(t *testing.T, ctx context.Context, store ChatBridgeStateStore, policy plugins.IngressPolicy) string {
	t.Helper()
	replyCh1 := make(chan string, 16)
	client1 := newNumericFakeChatClient(500,
		fakeChatPollBatch{res: pluginapi.ChatPollOnceResult{
			NextCursor: "104",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindDecision, EventID: "101", MessageID: "550", ActionEventID: "cb-1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
				{Kind: pluginapi.ChatEventKindDecision, EventID: "102", MessageID: "600", ActionEventID: "cb-2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "43", Rev: 9, Decision: pluginapi.ChatDecisionReturn},
				{Kind: pluginapi.ChatEventKindAction, EventID: "103", MessageID: "650", ActionEventID: "cb-3", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:19:approve"},
			},
		}},
		fakeChatPollBatch{res: pluginapi.ChatPollOnceResult{NextCursor: "104"}},
	)
	client1.replyNotifyCh = replyCh1
	bridge1, err := NewChatBridge(client1, &fakeDeskChatFacade{}, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
		PollInterval: 10 * time.Millisecond,
		MaxBackoff:   40 * time.Millisecond,
		Policy:       policy,
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   store,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(1): %v", err)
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
	var returnPromptMsgID string
	for i := range 3 {
		select {
		case id := <-replyCh1:
			if i == 1 {
				returnPromptMsgID = id
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for reply %d/3 from bridge1", i+1)
		}
	}
	if err := bridge1.Stop(ctx); err != nil {
		t.Fatalf("bridge1.Stop: %v", err)
	}
	if parsed, err := strconv.ParseInt(returnPromptMsgID, 10, 64); err != nil || parsed <= 500 {
		t.Fatalf("expected return prompt msgID > 500, got %q (err=%v)", returnPromptMsgID, err)
	}
	return returnPromptMsgID
}

func assertPersistedBridgeState(t *testing.T, ctx context.Context, store ChatBridgeStateStore, returnPromptMsgID string) {
	t.Helper()
	persisted, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("store.Load after Stop: %v", err)
	}
	if persisted.Cursor != "104" {
		t.Fatalf("persisted Cursor = %q, want 104", persisted.Cursor)
	}
	if persisted.CorrMap["500"].TaskKey != "VRN-1339" || persisted.CorrMap["500"].QuestionID != "77" {
		t.Fatalf("persisted CorrMap[500] = %+v", persisted.CorrMap["500"])
	}
	if got := persisted.CorrMap[returnPromptMsgID]; !got.AwaitingReturnReason || got.ReviewID != "43" || got.Rev != 9 {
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
	store1, err := NewPGChatBridgeStateStore(pool, "proj-wire-restart", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(1): %v", err)
	}
	returnPromptMsgID := seedBridgeBeforeRestart(t, ctx, store1, policy)
	assertPersistedBridgeState(t, ctx, store1, returnPromptMsgID)

	// Simulate Desk restart with a brand-new PGChatBridgeStateStore + ChatBridge.
	store2, err := NewPGChatBridgeStateStore(pool, "proj-wire-restart", DefaultTelegramPluginID)
	if err != nil {
		t.Fatalf("NewPGChatBridgeStateStore(2): %v", err)
	}
	client2 := newNumericFakeChatClient(700,
		fakeChatPollBatch{res: pluginapi.ChatPollOnceResult{
			NextCursor: "110",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindDecision, EventID: "104", MessageID: "550", ActionEventID: "cb-4", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
				{Kind: pluginapi.ChatEventKindDecision, EventID: "105", MessageID: "550", ActionEventID: "cb-5", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionReturn},
				{Kind: pluginapi.ChatEventKindAction, EventID: "106", MessageID: "650", ActionEventID: "cb-6", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:19:approve"},
				{Kind: pluginapi.ChatEventKindMessage, EventID: "107", MessageID: "701", ReplyToMessageID: "500", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Берём вариант PG"},
				{Kind: pluginapi.ChatEventKindMessage, EventID: "108", MessageID: "702", ReplyToMessageID: returnPromptMsgID, UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Добавь тест перезапуска"},
				{Kind: pluginapi.ChatEventKindMessage, EventID: "109", MessageID: "703", ReplyToMessageID: returnPromptMsgID, UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Повторная причина"},
			},
		}},
	)
	facade2 := &fakeDeskChatFacade{}
	bridge2, err := NewChatBridge(client2, facade2, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
		PollInterval: 10 * time.Millisecond,
		Policy:       policy,
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   store2,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(2): %v", err)
	}
	processed, err := bridge2.PollOnce(ctx)
	if err != nil || processed != 2 {
		t.Fatalf("bridge2.PollOnce = (%d, %v), want (2, nil)", processed, err)
	}
	cursors2 := client2.snapshotCursors()
	if !slices.Equal(cursors2, []string{"104"}) {
		t.Fatalf("bridge2 first poll cursor = %v, want [104]", cursors2)
	}
	if len(facade2.cardDecisions) != 0 {
		t.Fatalf("replayed card decision executed after restart: %+v", facade2.cardDecisions)
	}
	if len(facade2.answers) != 1 || facade2.answers[0] != "VRN-1339#77=Берём вариант PG" {
		t.Fatalf("restored swipe-reply answers = %+v", facade2.answers)
	}
	wantDecisions2 := []string{"43:9:return:Добавь тест перезапуска"}
	if !slices.Equal(facade2.decisions, wantDecisions2) {
		t.Fatalf("bridge2 decisions = %+v, want %+v", facade2.decisions, wantDecisions2)
	}
	afterSecond, err := store2.Load(ctx)
	if err != nil {
		t.Fatalf("store2.Load: %v", err)
	}
	if afterSecond.Cursor != "110" {
		t.Fatalf("afterSecond.Cursor = %q, want 110", afterSecond.Cursor)
	}
	if _, ok := afterSecond.SeenDecisions["43:9"]; !ok {
		t.Fatalf("expected 43:9 in SeenDecisions after restart: %+v", afterSecond.SeenDecisions)
	}
}

func TestTelegramStateWireNilStoreFallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := t.Context()

	client := newNumericFakeChatClient(900, fakeChatPollBatch{res: pluginapi.ChatPollOnceResult{
		NextCursor: "55",
		Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindCommand, EventID: "54", MessageID: "10", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
		},
	}})
	facade := &fakeDeskChatFacade{}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
		PollInterval: 10 * time.Millisecond,
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
		NotifyBudget: coordinator.BudgetConfig{BudgetPct: 100},
		StateStore:   nil,
	})
	if err != nil {
		t.Fatalf("NewChatBridge(nil store): %v", err)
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
	if snap.Cursor != "55" {
		t.Fatalf("StateSnapshot.Cursor = %q, want 55", snap.Cursor)
	}
	entry, ok := bridge.LookupCorrelation("900")
	if !ok || entry.TaskKey != "VRN-1339" || entry.QuestionID != "88" {
		t.Fatalf("LookupCorrelation(900) = (%+v, %v)", entry, ok)
	}
}

type failingChatStateStore struct {
	mu          sync.Mutex
	failLoad    bool
	failWrites  bool
	loadCalls   int
	state       ChatBridgeState
	writeErrors int
}

func (s *failingChatStateStore) Load(_ context.Context) (ChatBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadCalls++
	if s.failLoad {
		return ChatBridgeState{}, errors.New(`ERROR: relation "plugin_bridge_state" does not exist (SQLSTATE 42P01)`)
	}
	return s.state, nil
}

func (s *failingChatStateStore) Save(_ context.Context, st ChatBridgeState) (ChatBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return ChatBridgeState{}, errors.New("db write timeout")
	}
	s.state = st
	return st, nil
}

func (s *failingChatStateStore) UpdateCursor(_ context.Context, cursor string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return "", errors.New("db cursor timeout")
	}
	s.state.Cursor = cursor
	return s.state.Cursor, nil
}

func (s *failingChatStateStore) UpsertCorrelation(_ context.Context, msgID string, entry ChatCorrelationEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return errors.New("db corr timeout")
	}
	if s.state.CorrMap == nil {
		s.state.CorrMap = map[string]ChatCorrelationEntry{}
	}
	s.state.CorrMap[msgID] = entry
	return nil
}

func (s *failingChatStateStore) MarkDecisionSeen(_ context.Context, key string, ts int64) error {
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

func (s *failingChatStateStore) SetMetadata(_ context.Context, key string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		s.writeErrors++
		return errors.New("db metadata timeout")
	}
	if s.state.Metadata == nil {
		s.state.Metadata = map[string]any{}
	}
	s.state.Metadata[key] = value
	return nil
}

func (s *failingChatStateStore) Delete(_ context.Context) error { return nil }

func TestTelegramStateWireFailingStoreResilience(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	badStore := &failingChatStateStore{
		failLoad:   true,
		failWrites: true,
		state: ChatBridgeState{
			Cursor:        "333",
			CorrMap:       map[string]ChatCorrelationEntry{},
			SeenDecisions: map[string]int64{"99:1": 1700000000},
			Metadata:      map[string]any{},
		},
	}
	pollCh := make(chan int, 8)
	client := newNumericFakeChatClient(1000,
		fakeChatPollBatch{res: pluginapi.ChatPollOnceResult{
			NextCursor: "400",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindDecision, EventID: "399", MessageID: "50", ActionEventID: "cb-99", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "99", Rev: 1, Decision: pluginapi.ChatDecisionApprove},
			},
		}},
	)
	client.pollNotifyCh = pollCh
	facade := &fakeDeskChatFacade{}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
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
		t.Fatalf("NewChatBridge must be fail-open on store Load error: %v", err)
	}

	// Recover Load before Start -> Start retries Load and picks up Cursor=333 and SeenDecisions[99:1].
	badStore.mu.Lock()
	badStore.failLoad = false
	badStore.mu.Unlock()

	bridge.Start(ctx)
	select {
	case <-pollCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first poll after Start")
	}
	if err := bridge.Stop(ctx); err != nil {
		t.Fatalf("bridge.Stop: %v", err)
	}

	cursors := client.snapshotCursors()
	if len(cursors) == 0 || cursors[0] != "333" {
		t.Fatalf("expected Start retry to restore cursor 333, got cursors %v", cursors)
	}
	if len(facade.decisions) != 0 {
		t.Fatalf("expected restored seen decision 99:1 to block execution, got %+v", facade.decisions)
	}
	badStore.mu.Lock()
	wErrs := badStore.writeErrors
	badStore.mu.Unlock()
	if wErrs == 0 {
		t.Fatal("expected UpdateCursor write error to be attempted and tolerated fail-open")
	}
}

func TestTelegramStateWireResolveFromQueriesProvider(t *testing.T) {
	pool := openTelegramStateTestPool(t)
	ctx := t.Context()

	// Default and failing facade ChatStateStore providers fall back cleanly.
	var unimpl UnimplementedDeskChatFacade
	if got, err := unimpl.ChatStateStore("proj-q", DefaultTelegramPluginID); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for UnimplementedDeskChatFacade, got (%T, %v)", got, err)
	}
	failFacade := &fakeDeskChatFacade{
		stateStoreForID: func(string, string) (ChatBridgeStateStore, error) {
			return nil, errors.New("db unavailable")
		},
	}
	if got, err := failFacade.ChatStateStore("proj-q", DefaultTelegramPluginID); err == nil || got != nil {
		t.Fatalf("expected error when ChatStateStore provider fails, got (%T, %v)", got, err)
	}
	if _, err := NewPGChatBridgeStateStoreFromQueries(nil, "proj-q", DefaultTelegramPluginID); err == nil {
		t.Fatal("expected error for nil queries")
	}

	// Working ChatStateStore provider yields live PGChatBridgeStateStore backed by *dbgen.Queries.
	facade := &fakeDeskChatFacade{
		stateStoreForID: func(projectID, pluginID string) (ChatBridgeStateStore, error) {
			return NewPGChatBridgeStateStoreFromQueries(dbgen.New(pool), projectID, pluginID)
		},
	}
	store, err := facade.ChatStateStore("proj-q", DefaultTelegramPluginID)
	if err != nil || store == nil {
		t.Fatalf("expected non-nil PGChatBridgeStateStore from facade.ChatStateStore, got (%v, %v)", store, err)
	}
	if cur, err := store.UpdateCursor(ctx, "777"); err != nil || cur != "777" {
		t.Fatalf("UpdateCursor(777) = (%q, %v), want (777, nil)", cur, err)
	}
	loaded, err := store.Load(ctx)
	if err != nil || loaded.Cursor != "777" {
		t.Fatalf("Load = (%+v, %v), want Cursor=777", loaded, err)
	}
}

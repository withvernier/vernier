package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeChatPollBatch struct {
	res pluginapi.ChatPollOnceResult
	err error
}

type fakeChatPluginClient struct {
	mu            sync.Mutex
	batches       []fakeChatPollBatch
	pollCursors   []string
	replies       []pluginapi.ChatReplyParams
	edits         []pluginapi.ChatEditMessageParams
	typings       []pluginapi.ChatTypingParams
	acks          []pluginapi.ChatAckActionParams
	notifications []pluginapi.NotifySendParams
	notifyErr     error
	editNotifyCh  chan int
}

func (f *fakeChatPluginClient) PollOnce(ctx context.Context, _ string, p pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	if err := ctx.Err(); err != nil {
		return pluginapi.ChatPollOnceResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pollCursors = append(f.pollCursors, p.Cursor)
	if len(f.batches) == 0 {
		return pluginapi.ChatPollOnceResult{}, nil
	}
	b := f.batches[0]
	f.batches = f.batches[1:]
	return b.res, b.err
}

func (f *fakeChatPluginClient) Reply(_ context.Context, _ string, p pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	if err := p.Validate(); err != nil {
		return pluginapi.ChatReplyResult{}, err
	}
	f.mu.Lock()
	f.replies = append(f.replies, p)
	id := len(f.replies)
	f.mu.Unlock()
	return pluginapi.ChatReplyResult{MessageID: fmt.Sprintf("msg-%d", id), Delivered: true}, nil
}

func (f *fakeChatPluginClient) EditMessage(_ context.Context, _ string, p pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error) {
	if err := p.Validate(); err != nil {
		return pluginapi.ChatEditMessageResult{}, err
	}
	f.mu.Lock()
	f.edits = append(f.edits, p)
	n, ch := len(f.edits), f.editNotifyCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- n:
		default:
		}
	}
	return pluginapi.ChatEditMessageResult{MessageID: p.MessageID, Edited: true}, nil
}

func (f *fakeChatPluginClient) Typing(_ context.Context, _ string, p pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	f.mu.Lock()
	f.typings = append(f.typings, p)
	f.mu.Unlock()
	return pluginapi.ChatTypingResult{OK: true}, nil
}

func (f *fakeChatPluginClient) AckAction(_ context.Context, _ string, p pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error) {
	f.mu.Lock()
	f.acks = append(f.acks, p)
	f.mu.Unlock()
	return pluginapi.ChatAckActionResult{OK: true}, nil
}

func (f *fakeChatPluginClient) SendNotification(_ context.Context, pluginID string, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.notifyErr != nil {
		return pluginapi.NotifySendResult{}, f.notifyErr
	}
	f.notifications = append(f.notifications, p)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: fmt.Sprintf("notif-%d", len(f.notifications)), Provider: pluginID}, nil
}

type memChatStateStore struct {
	mu    sync.Mutex
	state ChatBridgeState
}

func newMemChatStateStore() *memChatStateStore {
	return &memChatStateStore{state: emptyChatBridgeState()}
}

func (s *memChatStateStore) Load(context.Context) (ChatBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ChatBridgeState{Cursor: s.state.Cursor, CorrMap: maps.Clone(s.state.CorrMap), SeenDecisions: maps.Clone(s.state.SeenDecisions), Metadata: maps.Clone(s.state.Metadata), UpdatedAt: s.state.UpdatedAt}, nil
}
func (s *memChatStateStore) Save(_ context.Context, st ChatBridgeState) (ChatBridgeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = ChatBridgeState{Cursor: st.Cursor, CorrMap: maps.Clone(st.CorrMap), SeenDecisions: maps.Clone(st.SeenDecisions), Metadata: maps.Clone(st.Metadata), UpdatedAt: time.Now().UTC()}
	return s.state, nil
}
func (s *memChatStateStore) UpdateCursor(_ context.Context, c string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Cursor = c
	return c, nil
}
func (s *memChatStateStore) UpsertCorrelation(_ context.Context, id string, e ChatCorrelationEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CorrMap[id] = e
	return nil
}
func (s *memChatStateStore) MarkDecisionSeen(_ context.Context, k string, ts int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.SeenDecisions[k] = ts
	return nil
}
func (s *memChatStateStore) SetMetadata(_ context.Context, k string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v == nil {
		delete(s.state.Metadata, k)
	} else {
		s.state.Metadata[k] = v
	}
	return nil
}
func (s *memChatStateStore) Delete(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = emptyChatBridgeState()
	return nil
}

type fakeDeskChatFacade struct {
	UnimplementedDeskChatFacade
	mu              sync.Mutex
	prompts         []string
	promptReply     string
	streamDeltas    []string
	streamEnabled   bool
	answers         []string
	questionOpts    map[string][]string
	decisions       []string
	cardDecisions   []string
	pendingItems    []ChatPendingItem
	pendingCards    []ChatActionCard
	waveState       ChatWaveState
	mergeList       ChatMergeList
	mergeResult     ChatMergeResult
	reloadTarget    ChatReloadTarget
	reloadNotif     *ChatReloadNotification
	devCommands     []string
	stateStoreForID func(projectID, pluginID string) (ChatBridgeStateStore, error)
}

func (f *fakeDeskChatFacade) SendCoordinatorPrompt(_ context.Context, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts = append(f.prompts, text)
	if f.promptReply != "" {
		return f.promptReply, nil
	}
	return "Ответ Координатора: **готово**", nil
}
func (f *fakeDeskChatFacade) SendCoordinatorPromptStream(_ context.Context, text string, onDelta func(string)) (string, error) {
	f.mu.Lock()
	enabled, deltas, reply := f.streamEnabled, slices.Clone(f.streamDeltas), f.promptReply
	f.mu.Unlock()
	if !enabled {
		return "", ErrChatActionUnsupported
	}
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	f.mu.Unlock()
	for _, d := range deltas {
		onDelta(d)
	}
	return reply, nil
}
func (f *fakeDeskChatFacade) AnswerQuestion(_ context.Context, tk, qid, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, fmt.Sprintf("%s#%s=%s", tk, qid, text))
	return fmt.Sprintf("Записан ответ на #%s: %s", qid, text), nil
}
func (f *fakeDeskChatFacade) GetQuestionOptions(_ context.Context, qid string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.questionOpts[qid]), nil
}
func (f *fakeDeskChatFacade) GetShiftStatus(context.Context) (string, error) {
	return "Смена активна: 2 запуска", nil
}
func (f *fakeDeskChatFacade) GetCoordinatorMode(context.Context) (string, error) { return "armed", nil }
func (f *fakeDeskChatFacade) DecideReview(_ context.Context, rid, rev int64, act, reason string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decisions = append(f.decisions, fmt.Sprintf("%d:%d:%s:%s", rid, rev, act, reason))
	return fmt.Sprintf("OK %s #%d", act, rid), nil
}
func (f *fakeDeskChatFacade) ListPending(context.Context) ([]ChatPendingItem, error) {
	return slices.Clone(f.pendingItems), nil
}
func (f *fakeDeskChatFacade) ListPendingCards(context.Context) ([]ChatActionCard, error) {
	return slices.Clone(f.pendingCards), nil
}
func (f *fakeDeskChatFacade) DecideActionCard(_ context.Context, id int64, dec string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cardDecisions = append(f.cardDecisions, fmt.Sprintf("%d:%s", id, dec))
	return "", nil
}
func (f *fakeDeskChatFacade) GetWaveState(context.Context) (ChatWaveState, error) {
	return f.waveState, nil
}
func (f *fakeDeskChatFacade) UpdateWaveControl(_ context.Context, act, val string) (ChatWaveState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if act == "mode" {
		f.waveState.Mode = val
	}
	return f.waveState, nil
}
func (f *fakeDeskChatFacade) ListMerges(context.Context) (ChatMergeList, error) {
	return f.mergeList, nil
}
func (f *fakeDeskChatFacade) ExecuteMergeTask(_ context.Context, tk string, rev int64) (ChatMergeResult, error) {
	res := f.mergeResult
	res.MergedTasks, res.MergedCount, res.Rev = []string{tk}, 1, rev
	return res, nil
}
func (f *fakeDeskChatFacade) InspectReloadTarget(context.Context) (ChatReloadTarget, error) {
	return f.reloadTarget, nil
}
func (f *fakeDeskChatFacade) ConsumeReloadNotification(context.Context) (*ChatReloadNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.reloadNotif
	f.reloadNotif = nil
	return n, nil
}
func (f *fakeDeskChatFacade) RunDeveloperCommand(_ context.Context, action, target string, _ pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error) {
	f.mu.Lock()
	f.devCommands = append(f.devCommands, action+":"+target)
	f.mu.Unlock()
	if action == "prune" {
		return ChatSemanticMessage{Text: "**🧹 Аудит worktree**\n• Готовы к удалению: **1**", Format: pluginapi.ChatFormatMarkdown, Buttons: BuildChatDeveloperPruneConfirmButtons()}, nil
	}
	return ChatSemanticMessage{Text: "**🛠 " + action + "** ok", Format: pluginapi.ChatFormatMarkdown}, nil
}
func (f *fakeDeskChatFacade) ChatStateStore(projectID, pluginID string) (ChatBridgeStateStore, error) {
	if f.stateStoreForID != nil {
		return f.stateStoreForID(projectID, pluginID)
	}
	return nil, nil
}

func assertNoHTMLTags(t *testing.T, label, text string) {
	t.Helper()
	for _, tag := range []string{"<b>", "</b>", "<code>", "</code>", "<pre>", "</pre>", "<i>", "</i>"} {
		if strings.Contains(text, tag) {
			t.Fatalf("%s must not contain HTML tag %q: %s", label, tag, text)
		}
	}
}

func TestDeskChatFacadeSemanticFormatting(t *testing.T) {
	defer goleak.VerifyNone(t)

	cards := []ChatActionCard{{ID: 1, TaskKey: "VRN-10", Part: "R1", Title: "Public card", Confidentiality: "public"}, {ID: 2, TaskKey: "VRN-11", Title: "Secret card", Confidentiality: "private"}}
	items := []ChatPendingItem{
		{GateLevel: "A3", TaskKey: "VRN-12", ReviewID: 30, Title: "Critical blocker"},
		{GateLevel: "A4", TaskKey: "VRN-13", Title: "Ready merge"},
		{GateLevel: "A2", TaskKey: "VRN-14", ReviewID: 31, Title: "Private review", Confidentiality: "private"},
		{GateLevel: "A1", TaskKey: "VRN-15", QuestionID: "99", Title: "Question text"},
	}
	pendingMD := FormatChatPendingMarkdown(cards, items, pluginapi.NotifyRedactionSummary)
	assertNoHTMLTags(t, "pending", pendingMD)
	if strings.Contains(pendingMD, "Secret card") || strings.Contains(pendingMD, "Private review") || !strings.Contains(pendingMD, "VRN-10") {
		t.Fatalf("unexpected pending markdown: %s", pendingMD)
	}
	if metaOnly := FormatChatPendingMarkdown(cards, items, pluginapi.NotifyRedactionMetadataOnly); strings.Contains(metaOnly, "Public card") || strings.Contains(metaOnly, "Question text") {
		t.Fatalf("metadata_only leaked titles: %s", metaOnly)
	}

	outputs := map[string]string{
		"wave":     FormatChatWaveMarkdown(ChatWaveState{Mode: "armed", MaxParallel: 3, WaveBudget: 5, ActiveRuns: 2}),
		"merges":   FormatChatMergeListMarkdown(ChatMergeList{Project: "demo", Rev: 10, Ready: []ChatMergeItem{{TaskKey: "VRN-1", Target: "main", CanMerge: true, MergeMode: "ff", Title: "Task 1"}}}, pluginapi.NotifyRedactionSummary),
		"merged":   FormatChatMergeSuccessMarkdown(ChatMergeResult{Target: "main", MergedTasks: []string{"VRN-1"}, MergedCount: 1, Mode: "ff", Verified: true, Rev: 11}, false),
		"reload":   FormatChatReloadConfirmMarkdown(ChatReloadTarget{Project: "demo", RepoPath: "/repo", Branch: "main", ShortSHA: "abc1234", Strategy: "policy_command", ActiveRuns: 1, ActiveRunLines: []string{"VRN-2 R1"}}),
		"relnotif": FormatChatReloadNotificationMarkdown(ChatReloadNotification{Project: "demo", Branch: "main", ShortSHA: "abc1234", Success: false, Detail: "build err"}),
		"devpanel": FormatChatDeveloperPanelMarkdown(true, true),
	}
	for name, out := range outputs {
		assertNoHTMLTags(t, name, out)
		if strings.TrimSpace(out) == "" {
			t.Fatalf("%s markdown output is empty", name)
		}
	}
}

func TestDeskChatFacadeButtonBuildersAndUnimplemented(t *testing.T) {
	defer goleak.VerifyNone(t)

	grids := map[string][][]pluginapi.ChatButton{
		"decision":       BuildChatDecisionButtons("42", 100),
		"card":           BuildChatActionCardButtons(15),
		"question":       BuildChatQuestionOptionButtons("77", []string{"Вариант A", "Вариант B"}, 2),
		"wave":           BuildChatWaveButtons(ChatWaveState{Mode: "armed", MaxParallel: 3, WaveBudget: 0}),
		"merge":          BuildChatMergeButtons([]ChatMergeItem{{TaskKey: "VRN-42", CanMerge: true, Rev: 10}}, 10),
		"post_reload":    BuildChatPostMergeReloadButtons("vernier"),
		"reload_confirm": BuildChatReloadConfirmButtons(),
		"dev_panel":      BuildChatDeveloperPanelButtons(true),
		"dev_prune":      BuildChatDeveloperPruneConfirmButtons(),
	}
	for name, rows := range grids {
		if len(rows) == 0 {
			t.Fatalf("%s produced empty button grid", name)
		}
		if err := (ChatSemanticMessage{Text: "ok", Format: pluginapi.ChatFormatMarkdown, Buttons: rows}).Validate(); err != nil {
			t.Fatalf("%s failed ChatSemanticMessage.Validate: %v", name, err)
		}
	}
	var u UnimplementedDeskChatFacade
	if _, err := u.SendCoordinatorPrompt(t.Context(), "hi"); !errors.Is(err, ErrChatActionUnsupported) {
		t.Fatalf("expected ErrChatActionUnsupported, got %v", err)
	}
}

func newTestChatBridge(t *testing.T, client *fakeChatPluginClient, facade *fakeDeskChatFacade, store ChatBridgeStateStore, allowRemote bool) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: "vrn-plugin-chat-alpha", PollInterval: 10 * time.Millisecond,
		Policy:     plugins.IngressPolicy{AllowedUsers: map[string]bool{"u-1": true}, AllowedChannelID: "ch-1", AllowRemoteDecisions: allowRemote},
		StateStore: store, Now: func() time.Time { return time.Unix(1700000000, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestChatBridgePollCursorIngressAndSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)

	store, facade := newMemChatStateStore(), &fakeDeskChatFacade{}
	client := &fakeChatPluginClient{batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
		NextCursor: "cur-opaque-2",
		Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindMessage, EventID: "e1", UserID: "intruder", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "hi"},
			{Kind: pluginapi.ChatEventKindMessage, EventID: "e2", UserID: "u-1", ChannelID: "wrong-ch", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "hi"},
			{Kind: pluginapi.ChatEventKindMessage, EventID: "e3", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "ghp" + "_123456789012345678901234567890123456"},
			{Kind: pluginapi.ChatEventKindCommand, EventID: "e4", MessageID: "m4", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
			{Kind: pluginapi.ChatEventKindCommand, EventID: "e4", MessageID: "m4", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
		},
	}}}}
	b := newTestChatBridge(t, client, facade, store, true)
	if n, err := b.PollOnce(t.Context()); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.replies) != 1 || client.replies[0].Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("unexpected replies: %+v", client.replies)
	}
	if st, _ := store.Load(t.Context()); st.Cursor != "cur-opaque-2" {
		t.Fatalf("persisted cursor = %q, want cur-opaque-2", st.Cursor)
	}

	client2 := &fakeChatPluginClient{}
	b2 := newTestChatBridge(t, client2, facade, store, true)
	if _, err := b2.PollOnce(t.Context()); err != nil || len(client2.pollCursors) != 1 || client2.pollCursors[0] != "cur-opaque-2" {
		t.Fatalf("restored poll cursors = %v err=%v", client2.pollCursors, err)
	}
	facade.promptReply = "secret token " + "ghp" + "_123456789012345678901234567890123456"
	client2.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{Events: []pluginapi.ChatInboundEvent{
		{Kind: pluginapi.ChatEventKindMessage, EventID: "e5", MessageID: "m5", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "show"},
	}}}}
	if _, err := b2.PollOnce(t.Context()); err != nil || len(client2.replies) != 1 || client2.replies[0].Text != chatSecretBlockedMsg {
		t.Fatalf("expected secret blocked reply, got replies=%+v err=%v", client2.replies, err)
	}
}

func TestChatBridgeCommandsCardsQuestionsAndDecisions(t *testing.T) {
	defer goleak.VerifyNone(t)

	store := newMemChatStateStore()
	facade := &fakeDeskChatFacade{
		pendingItems: []ChatPendingItem{{GateLevel: "A4", TaskKey: "VRN-42", Title: "Ready"}, {GateLevel: "A2", TaskKey: "VRN-99", Title: "Hidden", Confidentiality: "private"}},
		mergeList:    ChatMergeList{Project: "demo", Rev: 10, Ready: []ChatMergeItem{{TaskKey: "VRN-42", CanMerge: true, Rev: 10}}},
		questionOpts: map[string][]string{"77": {"Вариант 1", "Вариант 2"}},
	}
	client := &fakeChatPluginClient{batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{Events: []pluginapi.ChatInboundEvent{
		{Kind: pluginapi.ChatEventKindCommand, EventID: "e1", MessageID: "m1", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
		{Kind: pluginapi.ChatEventKindCommand, EventID: "e2", MessageID: "m2", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch", TaskKey: "VRN-42"},
		{Kind: pluginapi.ChatEventKindDecision, EventID: "e3", MessageID: "m3", ActionEventID: "act-ret", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "55", Rev: 7, Decision: pluginapi.ChatDecisionReturn},
		{Kind: pluginapi.ChatEventKindAction, EventID: "e4", MessageID: "m4", ActionEventID: "act-card", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:15:approve"},
		{Kind: pluginapi.ChatEventKindAction, EventID: "e5", MessageID: "m5", ActionEventID: "act-q", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "q:77:2"},
		{Kind: pluginapi.ChatEventKindDecision, EventID: "e6", MessageID: "m6", ActionEventID: "act-grp", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopeGroup, ReviewID: "56", Rev: 8, Decision: pluginapi.ChatDecisionApprove},
	}}}}}
	b := newTestChatBridge(t, client, facade, store, true)
	if n, err := b.PollOnce(t.Context()); err != nil || n != 5 {
		t.Fatalf("PollOnce = (%d, %v), want (5, nil)", n, err)
	}
	if !b.IsTaskWatched("VRN-42") || len(client.replies[0].Buttons) == 0 || strings.Contains(client.replies[0].Text, "Hidden") {
		t.Fatalf("unexpected pending/watch state: reply=%+v", client.replies[0])
	}
	if client.replies[2].AwaitingInputKind != chatAwaitingReturnReason || len(facade.cardDecisions) != 1 || len(facade.answers) != 1 || facade.answers[0] != "#77=Вариант 2" {
		t.Fatalf("unexpected decision/card/question outcomes: reply2=%+v cards=%v answers=%v", client.replies[2], facade.cardDecisions, facade.answers)
	}

	b2 := newTestChatBridge(t, client, facade, store, true)
	client.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{Events: []pluginapi.ChatInboundEvent{
		{Kind: pluginapi.ChatEventKindMessage, EventID: "e7", MessageID: "m7", ReplyToMessageID: "msg-3", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Почините тест"},
		{Kind: pluginapi.ChatEventKindAction, EventID: "e8", MessageID: "m4", ActionEventID: "act-card-dup", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:15:approve"},
	}}}}
	if n2, err := b2.PollOnce(t.Context()); err != nil || n2 != 1 || len(facade.decisions) != 1 || facade.decisions[0] != "55:7:return:Почините тест" {
		t.Fatalf("b2.PollOnce = (%d, %v), decisions=%v", n2, err, facade.decisions)
	}
}

func TestChatBridgeWaveMergeReloadDeveloperAndStreaming(t *testing.T) {
	defer goleak.VerifyNone(t)

	prevStream := chatStreamPeriod
	chatStreamPeriod = time.Nanosecond
	defer func() { chatStreamPeriod = prevStream }()

	store := newMemChatStateStore()
	facade := &fakeDeskChatFacade{
		waveState:     ChatWaveState{Mode: "suggest", MaxParallel: 2, WaveBudget: 4},
		mergeResult:   ChatMergeResult{Project: "vernier", Target: "main", Mode: "ff", Verified: true, Reloadable: true},
		reloadTarget:  ChatReloadTarget{Project: "vernier", RepoPath: "/repo", Branch: "main", ShortSHA: "deadbeef", Strategy: "policy_command", Configured: true},
		reloadNotif:   &ChatReloadNotification{Project: "vernier", Branch: "main", ShortSHA: "deadbeef", Success: true},
		streamEnabled: true, streamDeltas: []string{"Часть 1 ", "Часть 2"}, promptReply: "**Итоговый ответ**",
	}
	client := &fakeChatPluginClient{
		editNotifyCh: make(chan int, 16),
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindAction, EventID: "e1", MessageID: "m-wave", ActionEventID: "a1", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "w:mode:armed"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "e2", MessageID: "m-merge", ActionEventID: "a2", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "m:VRN-42:10"},
			{Kind: pluginapi.ChatEventKindCommand, EventID: "e3", MessageID: "m-rel", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "reload"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "e4", MessageID: "m-dev", ActionEventID: "a4", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "dev:toggle"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "e5", MessageID: "m-prune", ActionEventID: "a5", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "dev:prune"},
		}}}},
	}
	b := newTestChatBridge(t, client, facade, store, true)
	if n, err := b.PollOnce(t.Context()); err != nil || n != 5 || len(client.edits) < 2 || !b.DeveloperMode() {
		t.Fatalf("PollOnce = (%d, %v), edits=%d dev=%v", n, err, len(client.edits), b.DeveloperMode())
	}
	if st, _ := store.Load(t.Context()); !st.DeveloperMode() {
		t.Fatal("expected developer_mode persisted in ChatBridgeStateStore metadata")
	}
	if err := b.Notify(t.Context(), pluginapi.NotifyEvent{Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1, Title: "Private"}, "private"); err != nil || len(client.notifications) != 0 || b.NotifyStats().Sent != 0 {
		t.Fatalf("private notification leaked: err=%v count=%d stats=%+v", err, len(client.notifications), b.NotifyStats())
	}

	client.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{Events: []pluginapi.ChatInboundEvent{
		{Kind: pluginapi.ChatEventKindMessage, EventID: "e-stream", MessageID: "m-stream", UserID: "u-1", ChannelID: "ch-1", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Помоги"},
	}}}}
	b.Start(t.Context())
	deadline := time.After(3 * time.Second)
	for {
		client.mu.Lock()
		done := slices.ContainsFunc(client.edits, func(e pluginapi.ChatEditMessageParams) bool {
			return e.Text == "**Итоговый ответ**" && e.Format == pluginapi.ChatFormatMarkdown
		})
		client.mu.Unlock()
		if done {
			break
		}
		select {
		case <-client.editNotifyCh:
		case <-deadline:
			t.Fatal("timed out waiting for streaming final edit")
		}
	}
	if err := b.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if len(facade.prompts) == 0 || !strings.HasPrefix(facade.prompts[0], chatDeveloperPromptPrefix) {
		t.Fatalf("expected developer mode prefix on prompt, got %v", facade.prompts)
	}
}

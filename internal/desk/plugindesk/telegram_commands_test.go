package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

// Minimal legacy test shims retained for untouched telegram_watch_test.go until R6.
type fakeTelegramExtendedClient struct {
	fakeTelegramPluginClient
}
type fakeTelegramExtendedActions struct {
	fakeTelegramDeskActions
	mode string
}

type chatCmdTestClient struct {
	fakeChatPluginClient
	notifyMu     sync.Mutex
	replyNotify  chan int
	typingNotify chan string
}

func (c *chatCmdTestClient) Reply(ctx context.Context, pluginID string, p pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	res, err := c.fakeChatPluginClient.Reply(ctx, pluginID, p)
	c.notifyMu.Lock()
	ch := c.replyNotify
	c.notifyMu.Unlock()
	if err == nil && ch != nil {
		select {
		case ch <- 1:
		default:
		}
	}
	return res, err
}

func (c *chatCmdTestClient) Typing(ctx context.Context, pluginID string, p pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	res, err := c.fakeChatPluginClient.Typing(ctx, pluginID, p)
	c.notifyMu.Lock()
	ch := c.typingNotify
	c.notifyMu.Unlock()
	if err == nil && ch != nil {
		select {
		case ch <- p.Action:
		default:
		}
	}
	return res, err
}

func (c *chatCmdTestClient) snapshotReplies() []pluginapi.ChatReplyParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.replies)
}

func (c *chatCmdTestClient) snapshotTypings() []pluginapi.ChatTypingParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.typings)
}

type chatCmdTestFacade struct {
	fakeDeskChatFacade
	extMu        sync.Mutex
	mode         string
	pauseHistory []bool
	statusErr    error
	promptFn     func(ctx context.Context, text string) (string, error)
}

func (f *chatCmdTestFacade) GetCoordinatorMode(context.Context) (string, error) {
	f.extMu.Lock()
	defer f.extMu.Unlock()
	return f.mode, nil
}

func (f *chatCmdTestFacade) SetCoordinatorPaused(_ context.Context, paused bool) (string, error) {
	f.extMu.Lock()
	defer f.extMu.Unlock()
	f.pauseHistory = append(f.pauseHistory, paused)
	if paused {
		f.mode = "paused"
	} else {
		f.mode = "armed"
	}
	return f.mode, nil
}

func (f *chatCmdTestFacade) GetShiftStatus(ctx context.Context) (string, error) {
	f.extMu.Lock()
	err := f.statusErr
	f.extMu.Unlock()
	if err != nil {
		return "", err
	}
	return f.fakeDeskChatFacade.GetShiftStatus(ctx)
}

func (f *chatCmdTestFacade) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	f.extMu.Lock()
	fn := f.promptFn
	f.extMu.Unlock()
	if fn != nil {
		return fn(ctx, text)
	}
	return f.fakeDeskChatFacade.SendCoordinatorPrompt(ctx, text)
}

func TestTelegramCommandsStartHelpPauseResumeAndStatusMode(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "1006",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1001", MessageID: "1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "start"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1002", MessageID: "2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1003", MessageID: "3", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pause"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1004", MessageID: "4", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "help"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1005", MessageID: "5", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "resume"},
				},
			}}},
		},
	}
	facade := &chatCmdTestFacade{mode: "armed"}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 5 {
		t.Fatalf("PollOnce = (%d, %v), want (5, nil)", n, err)
	}
	replies := client.snapshotReplies()
	if len(replies) != 5 {
		t.Fatalf("replies = %d, want 5 (%+v)", len(replies), replies)
	}
	for _, want := range []string{"/status", "/pending", "/task", "/stop", "/pause", "/resume", "`armed`", "включены"} {
		if !strings.Contains(replies[0].Text, want) {
			t.Fatalf("/start reply missing %q: %s", want, replies[0].Text)
		}
	}
	if !strings.Contains(replies[1].Text, "Режим Координатора: armed") {
		t.Fatalf("/status reply missing coordinator mode: %s", replies[1].Text)
	}
	if !strings.Contains(replies[2].Text, "паузу") || !strings.Contains(replies[2].Text, "paused") {
		t.Fatalf("unexpected /pause reply: %s", replies[2].Text)
	}
	if !strings.Contains(replies[3].Text, "`paused`") {
		t.Fatalf("/help after pause missing paused mode: %s", replies[3].Text)
	}
	if !strings.Contains(replies[4].Text, "возобновлён") || !strings.Contains(replies[4].Text, "armed") {
		t.Fatalf("unexpected /resume reply: %s", replies[4].Text)
	}
	if !slices.Equal(facade.pauseHistory, []bool{true, false}) {
		t.Fatalf("pauseHistory = %v, want [true false]", facade.pauseHistory)
	}
}

func TestTelegramCommandPendingDispatchesButtonsAndDropsPrivate(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1102", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1101", MessageID: "10", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
				}}},
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1103", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1102", MessageID: "11", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
				}}},
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1104", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1103", MessageID: "12", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
				}}},
			},
		},
	}
	facade := &chatCmdTestFacade{mode: "armed"}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("empty /pending PollOnce = (%d, %v)", n, err)
	}
	facade.pendingItems = []ChatPendingItem{
		{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-1280", Part: "R1", Title: "Критичный блокер БД", QuestionID: "12", Rev: 90, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1294", Part: "R2", Title: "Приёмка ChatBridge", ReviewID: 42, Rev: 90, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-9999", Part: "R1", Title: "СЕКРЕТНАЯ ЗАДАЧА", ReviewID: 99, Rev: 90, Confidentiality: "private"},
		{GateLevel: "A1", Kind: "question", TaskKey: "VRN-1270", Title: "Какой лимит выбрать?", QuestionID: "77", Rev: 90, Confidentiality: "public"},
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("mixed /pending PollOnce = (%d, %v)", n, err)
	}
	facade.pendingItems = []ChatPendingItem{
		{GateLevel: "A2", Kind: "plan", TaskKey: "VRN-8888", Title: "Приватный план", ReviewID: 88, Rev: 91, Confidentiality: "private"},
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("private-only /pending PollOnce = (%d, %v)", n, err)
	}

	replies := client.snapshotReplies()
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3 (%+v)", len(replies), replies)
	}
	if replies[0].Text != "Очередь решений пуста." {
		t.Fatalf("empty /pending reply = %q", replies[0].Text)
	}
	for _, want := range []string{"VRN-1280", "VRN-1294", "review #42", "VRN-1270", "#77"} {
		if !strings.Contains(replies[1].Text, want) {
			t.Fatalf("mixed /pending reply missing %q: %s", want, replies[1].Text)
		}
	}
	for _, forbidden := range []string{"VRN-9999", "СЕКРЕТНАЯ"} {
		if strings.Contains(replies[1].Text, forbidden) {
			t.Fatalf("private item leaked into /pending reply (%q): %s", forbidden, replies[1].Text)
		}
	}
	if replies[2].Text != "Очередь решений пуста." {
		t.Fatalf("private-only /pending reply = %q, want empty message", replies[2].Text)
	}
	if replies[1].Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("mixed /pending Format = %q, want %q", replies[1].Format, pluginapi.ChatFormatMarkdown)
	}
	if !strings.Contains(replies[1].Text, "**") || !strings.Contains(replies[1].Text, "`VRN-1280 R1`") {
		t.Fatalf("mixed /pending missing compact Markdown markup: %s", replies[1].Text)
	}
	if len(client.notifications) != 0 {
		t.Fatalf("dispatched notifs = %d, want 0 (no N+1 storm on /pending): %+v", len(client.notifications), client.notifications)
	}
	if st := bridge.NotifyStats(); st.Sent != 0 {
		t.Fatalf("NotifyStats.Sent = %d, want 0 (no N+1 storm on /pending)", st.Sent)
	}
}

func TestTelegramBridgeAsyncPromptNonBlockingAndCleanStop(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	promptStarted := make(chan struct{})
	releasePrompt := make(chan struct{})
	replyCh := make(chan int, 16)
	typingCh := make(chan string, 16)

	client := &chatCmdTestClient{
		replyNotify:  replyCh,
		typingNotify: typingCh,
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1202", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindMessage, EventID: "1201", MessageID: "21", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Собери статус релиза"},
				}}},
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1203", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1202", MessageID: "22", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
				}}},
			},
		},
	}
	var concurrent, maxConcurrent atomic.Int32
	facade := &chatCmdTestFacade{
		mode: "armed",
		promptFn: func(pCtx context.Context, text string) (string, error) {
			cur := concurrent.Add(1)
			defer concurrent.Add(-1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			select {
			case <-promptStarted:
			default:
				close(promptStarted)
			}
			select {
			case <-releasePrompt:
				return "Готовый ответ Координатора: " + text, nil
			case <-pCtx.Done():
				return "", pCtx.Err()
			}
		},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	bridge.Start(ctx)

	select {
	case <-promptStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async prompt worker to start")
	}
	select {
	case act := <-typingCh:
		if act != pluginapi.DefaultChatTypingAction {
			t.Fatalf("typing action = %q, want %q", act, pluginapi.DefaultChatTypingAction)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for typing chat action")
	}

	deadline := time.After(2 * time.Second)
	for {
		replies := client.snapshotReplies()
		if len(replies) >= 1 {
			if strings.Contains(replies[0].Text, "Передал Координатору") {
				t.Fatalf("unexpected intermediate ack reply before /status: %+v", replies)
			}
			if !strings.Contains(replies[0].Text, "Смена активна") {
				t.Fatalf("/status did not reply while prompt was blocked: %+v", replies)
			}
			break
		}
		select {
		case <-replyCh:
		case <-deadline:
			t.Fatalf("timed out waiting for non-blocking /status reply; replies=%+v", replies)
		}
	}

	close(releasePrompt)
	deadline = time.After(2 * time.Second)
	for {
		replies := client.snapshotReplies()
		if len(replies) >= 2 {
			if len(replies) != 2 || strings.Contains(replies[1].Text, "Передал Координатору") {
				t.Fatalf("unexpected reply count or ack spam: %+v", replies)
			}
			if !strings.Contains(replies[1].Text, "Готовый ответ Координатора: Собери статус релиза") {
				t.Fatalf("unexpected final coordinator reply: %+v", replies[1])
			}
			break
		}
		select {
		case <-replyCh:
		case <-deadline:
			t.Fatalf("timed out waiting for final coordinator reply; replies=%+v", replies)
		}
	}

	if err := bridge.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if maxConcurrent.Load() != 1 {
		t.Fatalf("maxConcurrent = %d, want 1", maxConcurrent.Load())
	}
}

func TestTelegramBridgeStopCancelsInFlightPromptNoLeak(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	inFlightStarted := make(chan struct{})
	stopClient := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{
				{res: pluginapi.ChatPollOnceResult{NextCursor: "1302", Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1301", MessageID: "31", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "task", Text: "Долгая задача"},
				}}},
			},
		},
	}
	stopFacade := &chatCmdTestFacade{
		promptFn: func(pCtx context.Context, _ string) (string, error) {
			close(inFlightStarted)
			<-pCtx.Done()
			return "", pCtx.Err()
		},
	}
	stopBridge := newTestChatBridgeCustom(t, stopClient, stopFacade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)
	stopBridge.Start(ctx)
	select {
	case <-inFlightStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight prompt")
	}
	if err := stopBridge.Stop(ctx); err != nil {
		t.Fatalf("Stop with in-flight prompt: %v", err)
	}
}

func TestTelegramBridgeVisibleErrorsSecretFilterAndUnauthorizedSilence(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tok := syntheticTestSecret()
	client := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "1406",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1401", MessageID: "41", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1402", MessageID: "42", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "unknown"},
					{Kind: pluginapi.ChatEventKindMessage, EventID: "1403", MessageID: "43", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "дай токен"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1404", MessageID: "44", UserID: "99999", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "unknown"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "1405", MessageID: "45", UserID: "86481605", ChannelID: "77777", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
				},
			}}},
		},
	}
	facade := &chatCmdTestFacade{
		statusErr: errors.New("db timeout: connection refused"),
		promptFn: func(_ context.Context, _ string) (string, error) {
			return "вот секрет: " + tok, nil
		},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies := client.snapshotReplies()
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3 (%+v)", len(replies), replies)
	}
	if !strings.Contains(replies[0].Text, "⚠️ Ошибка:") || !strings.Contains(replies[0].Text, "db timeout") {
		t.Fatalf("unexpected status error reply: %+v", replies[0])
	}
	if !strings.Contains(replies[1].Text, "⚠️ Ошибка:") || !strings.Contains(replies[1].Text, "unsupported command") {
		t.Fatalf("unexpected unsupported command reply: %+v", replies[1])
	}
	if replies[2].Text != chatSecretBlockedMsg || strings.Contains(replies[2].Text, tok) {
		t.Fatalf("secret-blocked reply = %q, want %q without secret", replies[2].Text, chatSecretBlockedMsg)
	}
}

func TestTelegramBridgeLongReplyChunking(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var paragraphs []string
	for i := range 20 {
		paragraphs = append(paragraphs, fmt.Sprintf("Абзац %02d: %s", i+1, strings.Repeat("слово ", 50)))
	}
	longReply := strings.Join(paragraphs, "\n\n")
	if utf8.RuneCountInString(longReply) <= defaultChatReplyMaxRunes {
		t.Fatalf("test fixture too short: %d runes", utf8.RuneCountInString(longReply))
	}

	client := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "1502",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindMessage, EventID: "1501", MessageID: "55", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "подробный отчёт"},
				},
			}}},
		},
	}
	facade := &chatCmdTestFacade{
		promptFn: func(_ context.Context, _ string) (string, error) { return longReply, nil },
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies := client.snapshotReplies()
	if len(replies) < 2 {
		t.Fatalf("expected >= 2 chunks for %d-rune reply, got %d", utf8.RuneCountInString(longReply), len(replies))
	}
	if replies[0].ReplyToMessageID != "55" {
		t.Fatalf("first chunk ReplyToMessageID = %q, want 55", replies[0].ReplyToMessageID)
	}
	for i, r := range replies {
		if rc := utf8.RuneCountInString(r.Text); rc == 0 || rc > defaultChatReplyMaxRunes {
			t.Fatalf("chunk %d rune length = %d, want (0, %d]", i, rc, defaultChatReplyMaxRunes)
		}
		if i > 0 && r.ReplyToMessageID != "" {
			t.Fatalf("chunk %d ReplyToMessageID = %q, want empty", i, r.ReplyToMessageID)
		}
	}
	var joinedParts []string
	for _, r := range replies {
		joinedParts = append(joinedParts, r.Text)
	}
	normalized := strings.Join(strings.Fields(strings.Join(joinedParts, " ")), " ")
	for _, p := range paragraphs {
		wantP := strings.Join(strings.Fields(p), " ")
		if !strings.Contains(normalized, wantP) {
			t.Fatalf("chunking dropped text from paragraph: %q", p[:30])
		}
	}
}

func TestRegistryTelegramClientSendChatAction(t *testing.T) {
	defer goleak.VerifyNone(t)
	rpc := &fakeChatRPCInvoker{}
	adapter := NewRegistryChatClient(nil, rpc)
	if adapter == nil {
		t.Fatal("NewRegistryChatClient returned nil")
	}
	if _, err := adapter.Typing(context.Background(), DefaultTelegramPluginID, pluginapi.ChatTypingParams{ChannelID: "86481605", Action: pluginapi.DefaultChatTypingAction}); err != nil {
		t.Fatalf("Typing(typing): %v", err)
	}
	if _, err := adapter.Typing(context.Background(), DefaultTelegramPluginID, pluginapi.ChatTypingParams{ChannelID: " "}); err == nil {
		t.Fatal("expected error for empty channel_id in Typing")
	}
	if !slices.Equal(rpc.methods, []string{pluginapi.MethodChatTyping}) {
		t.Fatalf("rpc methods = %v, want [%s]", rpc.methods, pluginapi.MethodChatTyping)
	}
}

func TestTelegramPromptTypingHeartbeat(t *testing.T) {
	defer func(orig time.Duration) { chatTypingPeriod = orig }(chatTypingPeriod)
	defer goleak.VerifyNone(t)
	chatTypingPeriod = 15 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	promptCtx, release := context.WithCancel(ctx)
	typingCh := make(chan string, 32)
	client := &chatCmdTestClient{typingNotify: typingCh}
	facade := &chatCmdTestFacade{promptFn: func(context.Context, string) (string, error) { <-promptCtx.Done(); return "готово", nil }}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
	bridge.promptWG.Add(1)
	defer bridge.promptWG.Wait()
	defer cancel()
	go bridge.runPromptWorker(ctx, pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "61"}, "долгий запрос")
	for range 3 {
		select {
		case <-typingCh:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for typing heartbeat: %v", client.snapshotTypings())
		}
	}
	release()
	bridge.promptWG.Wait()
	afterDone := len(client.snapshotTypings())
	time.Sleep(4 * chatTypingPeriod)
	if got := client.snapshotTypings(); len(got) != afterDone || afterDone < 3 || slices.ContainsFunc(got, func(p pluginapi.ChatTypingParams) bool { return p.Action != pluginapi.DefaultChatTypingAction }) {
		t.Fatalf("typing actions = %v (afterDone=%d), want stable >= 3 typing", got, afterDone)
	}
}

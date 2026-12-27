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

type fakeTelegramExtendedClient struct {
	fakeTelegramPluginClient
	actionMu     sync.Mutex
	chatActions  []string
	actionNotify chan string
	replyErr     error
}

func (f *fakeTelegramExtendedClient) SendChatAction(_ context.Context, _ string, action string) error {
	f.actionMu.Lock()
	f.chatActions = append(f.chatActions, action)
	ch := f.actionNotify
	f.actionMu.Unlock()
	if ch != nil {
		select {
		case ch <- action:
		default:
		}
	}
	return nil
}

func (f *fakeTelegramExtendedClient) Reply(ctx context.Context, pluginID string, params TelegramReplyParams) (TelegramReplyResult, error) {
	f.actionMu.Lock()
	err := f.replyErr
	f.actionMu.Unlock()
	if err != nil {
		return TelegramReplyResult{}, err
	}
	return f.fakeTelegramPluginClient.Reply(ctx, pluginID, params)
}

func (f *fakeTelegramExtendedClient) snapshotActions() []string {
	f.actionMu.Lock()
	defer f.actionMu.Unlock()
	return slices.Clone(f.chatActions)
}

type fakeTelegramExtendedActions struct {
	fakeTelegramDeskActions
	extMu        sync.Mutex
	mode         string
	pending      []TelegramPendingItem
	pendingErr   error
	pauseErr     error
	statusErr    error
	statusReply  string
	promptFn     func(ctx context.Context, text string) (string, error)
	pauseHistory []bool
}

func (a *fakeTelegramExtendedActions) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	a.extMu.Lock()
	fn := a.promptFn
	a.extMu.Unlock()
	if fn != nil {
		return fn(ctx, text)
	}
	return a.fakeTelegramDeskActions.SendCoordinatorPrompt(ctx, text)
}

func (a *fakeTelegramExtendedActions) GetShiftStatus(ctx context.Context) (string, error) {
	a.extMu.Lock()
	err, custom := a.statusErr, a.statusReply
	a.extMu.Unlock()
	if err != nil {
		return "", err
	}
	if custom != "" {
		a.mu.Lock()
		a.statusCalls++
		a.mu.Unlock()
		return custom, nil
	}
	return a.fakeTelegramDeskActions.GetShiftStatus(ctx)
}

func (a *fakeTelegramExtendedActions) ListPending(_ context.Context) ([]TelegramPendingItem, error) {
	a.extMu.Lock()
	defer a.extMu.Unlock()
	if a.pendingErr != nil {
		return nil, a.pendingErr
	}
	return slices.Clone(a.pending), nil
}

func (a *fakeTelegramExtendedActions) SetCoordinatorPaused(_ context.Context, paused bool) (string, error) {
	a.extMu.Lock()
	defer a.extMu.Unlock()
	if a.pauseErr != nil {
		return "", a.pauseErr
	}
	a.pauseHistory = append(a.pauseHistory, paused)
	if paused {
		a.mode = "paused"
	} else {
		a.mode = "armed"
	}
	return a.mode, nil
}

func (a *fakeTelegramExtendedActions) GetCoordinatorMode(_ context.Context) (string, error) {
	a.extMu.Lock()
	defer a.extMu.Unlock()
	return a.mode, nil
}

func TestTelegramCommandsStartHelpPauseResumeAndStatusMode(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 1006,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 1001, MessageID: 1, UserID: "86481605", ChatID: "86481605", Command: "start"},
					{Kind: "command", UpdateID: 1002, MessageID: 2, UserID: "86481605", ChatID: "86481605", Command: "status"},
					{Kind: "command", UpdateID: 1003, MessageID: 3, UserID: "86481605", ChatID: "86481605", Command: "pause"},
					{Kind: "command", UpdateID: 1004, MessageID: 4, UserID: "86481605", ChatID: "86481605", Command: "help"},
					{Kind: "command", UpdateID: 1005, MessageID: 5, UserID: "86481605", ChatID: "86481605", Command: "resume"},
				},
			}}},
		},
	}
	actions := &fakeTelegramExtendedActions{mode: "armed"}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 5 {
		t.Fatalf("PollOnce = (%d, %v), want (5, nil)", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 5 {
		t.Fatalf("replies = %d, want 5 (%+v)", len(replies), replies)
	}
	for _, want := range []string{"/status", "/pending", "/task", "/stop", "/pause", "/resume", "/help", "Режим Координатора: armed", "Удалённые решения: включены"} {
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
	if !strings.Contains(replies[3].Text, "Режим Координатора: paused") {
		t.Fatalf("/help after pause missing paused mode: %s", replies[3].Text)
	}
	if !strings.Contains(replies[4].Text, "возобновлён") || !strings.Contains(replies[4].Text, "armed") {
		t.Fatalf("unexpected /resume reply: %s", replies[4].Text)
	}
	if !slices.Equal(actions.pauseHistory, []bool{true, false}) {
		t.Fatalf("pauseHistory = %v, want [true false]", actions.pauseHistory)
	}
}

func TestTelegramCommandPendingDispatchesButtonsAndDropsPrivate(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{
				{res: TelegramPollOnceResult{NextOffset: 1102, Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 1101, MessageID: 10, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				}}},
				{res: TelegramPollOnceResult{NextOffset: 1103, Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 1102, MessageID: 11, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				}}},
				{res: TelegramPollOnceResult{NextOffset: 1104, Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 1103, MessageID: 12, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				}}},
			},
		},
	}
	actions := &fakeTelegramExtendedActions{mode: "armed"}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	// 1) Empty queue.
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("empty /pending PollOnce = (%d, %v)", n, err)
	}

	// 2) Mixed public + private items.
	actions.extMu.Lock()
	actions.pending = []TelegramPendingItem{
		{GateLevel: "A3", Kind: "critical", TaskKey: "VRN-1280", Part: "R1", Title: "Критичный блокер БД", QuestionID: "12", Rev: 90, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1294", Part: "R2", Title: "Приёмка TelegramBridge", ReviewID: 42, Rev: 90, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-9999", Part: "R1", Title: "СЕКРЕТНАЯ ЗАДАЧА", ReviewID: 99, Rev: 90, Confidentiality: "private"},
		{GateLevel: "A1", Kind: "question", TaskKey: "VRN-1270", Title: "Какой лимит выбрать?", QuestionID: "77", Rev: 90, Confidentiality: "public"},
	}
	actions.extMu.Unlock()
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("mixed /pending PollOnce = (%d, %v)", n, err)
	}

	// 3) Only private items -> treated as empty, zero notifications.
	actions.extMu.Lock()
	actions.pending = []TelegramPendingItem{
		{GateLevel: "A2", Kind: "plan", TaskKey: "VRN-8888", Title: "Приватный план", ReviewID: 88, Rev: 91, Confidentiality: "private"},
	}
	actions.extMu.Unlock()
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("private-only /pending PollOnce = (%d, %v)", n, err)
	}

	replies, notifs, _ := client.snapshot()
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
	// /pending renders compact HTML without firing an N+1 notify/send storm.
	if replies[1].ParseMode != telegramParseModeHTML {
		t.Fatalf("mixed /pending ParseMode = %q, want %q", replies[1].ParseMode, telegramParseModeHTML)
	}
	if !strings.Contains(replies[1].Text, "<b>") || !strings.Contains(replies[1].Text, "<code>VRN-1280 R1</code>") {
		t.Fatalf("mixed /pending missing compact HTML markup: %s", replies[1].Text)
	}
	if len(notifs) != 0 {
		t.Fatalf("dispatched notifs = %d, want 0 (no N+1 storm on /pending): %+v", len(notifs), notifs)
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
	actionCh := make(chan string, 16)

	client := &fakeTelegramExtendedClient{
		actionNotify: actionCh,
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			replyNotifyCh: replyCh,
			batches: []fakeTelegramPollBatch{
				{res: TelegramPollOnceResult{NextOffset: 1202, Events: []TelegramInboundEvent{
					{Kind: "coordinator_chat", UpdateID: 1201, MessageID: 21, UserID: "86481605", ChatID: "86481605", Text: "Собери статус релиза"},
				}}},
				{res: TelegramPollOnceResult{NextOffset: 1203, Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 1202, MessageID: 22, UserID: "86481605", ChatID: "86481605", Command: "status"},
				}}},
			},
		},
	}
	var concurrent, maxConcurrent atomic.Int32
	actions := &fakeTelegramExtendedActions{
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
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	bridge.Start(ctx)

	// Wait for prompt worker to start, typing indicator, ack reply, AND /status reply while prompt is STILL blocked!
	select {
	case <-promptStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async prompt worker to start")
	}
	select {
	case act := <-actionCh:
		if act != "typing" {
			t.Fatalf("chat action = %q, want typing", act)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for typing chat action")
	}

	// Wait for /status reply while releasePrompt is still open — handlePrompt must NOT send any intermediate ack bubble.
	deadline := time.After(2 * time.Second)
	for {
		replies, _, _ := client.snapshot()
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

	// Unblock Coordinator and verify final reply arrives without any ack spam bubble.
	close(releasePrompt)
	deadline = time.After(2 * time.Second)
	for {
		replies, _, _ := client.snapshot()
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
	stopClient := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{
				{res: TelegramPollOnceResult{NextOffset: 1302, Events: []TelegramInboundEvent{
					{Kind: "task_prompt", UpdateID: 1301, MessageID: 31, UserID: "86481605", ChatID: "86481605", Text: "Долгая задача"},
				}}},
			},
		},
	}
	stopActions := &fakeTelegramExtendedActions{
		promptFn: func(pCtx context.Context, _ string) (string, error) {
			close(inFlightStarted)
			<-pCtx.Done()
			return "", pCtx.Err()
		},
	}
	stopBridge := newTestTelegramBridge(t, stopClient, stopActions, plugins.IngressPolicy{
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
	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 1406,
				Events: []TelegramInboundEvent{
					// Authorized error from handler -> visible sanitized reply.
					{Kind: "command", UpdateID: 1401, MessageID: 41, UserID: "86481605", ChatID: "86481605", Command: "status"},
					// Authorized unsupported command -> visible error reply.
					{Kind: "command", UpdateID: 1402, MessageID: 42, UserID: "86481605", ChatID: "86481605", Command: "unknown"},
					// Authorized reply containing secret -> blocked by outbound filter with warning, zero secret leak.
					{Kind: "coordinator_chat", UpdateID: 1403, MessageID: 43, UserID: "86481605", ChatID: "86481605", Text: "дай токен"},
					// Unauthorized user sending unsupported command -> ZERO reply (fail-closed!).
					{Kind: "command", UpdateID: 1404, MessageID: 44, UserID: "99999", ChatID: "86481605", Command: "unknown"},
					// Unauthorized channel sending valid command -> ZERO reply (fail-closed!).
					{Kind: "command", UpdateID: 1405, MessageID: 45, UserID: "86481605", ChatID: "77777", Command: "status"},
				},
			}}},
		},
	}
	actions := &fakeTelegramExtendedActions{
		statusErr: errors.New("db timeout: connection refused"),
		promptFn: func(_ context.Context, _ string) (string, error) {
			return "вот секрет: " + tok, nil
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3 (%+v)", len(replies), replies)
	}
	if !strings.Contains(replies[0].Text, "⚠️ Ошибка:") || !strings.Contains(replies[0].Text, "db timeout") {
		t.Fatalf("unexpected status error reply: %+v", replies[0])
	}
	if !strings.Contains(replies[1].Text, "⚠️ Ошибка:") || !strings.Contains(replies[1].Text, "unsupported command") {
		t.Fatalf("unexpected unsupported command reply: %+v", replies[1])
	}
	if replies[2].Text != telegramSecretBlockedMsg || strings.Contains(replies[2].Text, tok) {
		t.Fatalf("secret-blocked reply = %q, want %q without secret", replies[2].Text, telegramSecretBlockedMsg)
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
	if utf8.RuneCountInString(longReply) <= maxTelegramReplyRunes {
		t.Fatalf("test fixture too short: %d runes", utf8.RuneCountInString(longReply))
	}

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 1502,
				Events: []TelegramInboundEvent{
					{Kind: "coordinator_chat", UpdateID: 1501, MessageID: 55, UserID: "86481605", ChatID: "86481605", Text: "подробный отчёт"},
				},
			}}},
		},
	}
	actions := &fakeTelegramExtendedActions{
		promptFn: func(_ context.Context, _ string) (string, error) { return longReply, nil },
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) < 2 {
		t.Fatalf("expected >= 2 chunks for %d-rune reply, got %d", utf8.RuneCountInString(longReply), len(replies))
	}
	if replies[0].ReplyToMessageID != 55 {
		t.Fatalf("first chunk ReplyToMessageID = %d, want 55", replies[0].ReplyToMessageID)
	}
	for i, r := range replies {
		if rc := utf8.RuneCountInString(r.Text); rc == 0 || rc > maxTelegramReplyRunes {
			t.Fatalf("chunk %d rune length = %d, want (0, %d]", i, rc, maxTelegramReplyRunes)
		}
		if i > 0 && r.ReplyToMessageID != 0 {
			t.Fatalf("chunk %d ReplyToMessageID = %d, want 0", i, r.ReplyToMessageID)
		}
	}
	joined := ""
	for _, r := range replies {
		joined += "\n\n" + r.Text
	}
	for _, p := range paragraphs {
		if !strings.Contains(joined, strings.TrimSpace(p)) {
			t.Fatalf("chunking dropped or split paragraph: %q", p[:30])
		}
	}
}

func TestRegistryTelegramClientSendChatAction(t *testing.T) {
	defer goleak.VerifyNone(t)
	rpc := &fakeRPCInvoker{}
	adapter := NewRegistryTelegramClient(nil, rpc)
	actionClient, ok := adapter.(TelegramChatActionClient)
	if !ok {
		t.Fatal("NewRegistryTelegramClient must implement TelegramChatActionClient")
	}
	if err := actionClient.SendChatAction(context.Background(), DefaultTelegramPluginID, "typing"); err != nil {
		t.Fatalf("SendChatAction(typing): %v", err)
	}
	if err := actionClient.SendChatAction(context.Background(), DefaultTelegramPluginID, " "); err == nil {
		t.Fatal("expected error for empty chat action")
	}
	if !slices.Equal(rpc.methods, []string{telegramMethodChatAction}) {
		t.Fatalf("rpc methods = %v, want [%s]", rpc.methods, telegramMethodChatAction)
	}
}

func TestTelegramPromptTypingHeartbeat(t *testing.T) {
	defer func(orig time.Duration) { telegramTypingInterval = orig }(telegramTypingInterval)
	defer goleak.VerifyNone(t)
	telegramTypingInterval = 15 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	promptCtx, release := context.WithCancel(ctx)
	actionCh := make(chan string, 32)
	client := &fakeTelegramExtendedClient{actionNotify: actionCh}
	actions := &fakeTelegramExtendedActions{promptFn: func(context.Context, string) (string, error) { <-promptCtx.Done(); return "готово", nil }}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
	bridge.promptWG.Add(1)
	defer bridge.promptWG.Wait()
	defer cancel()
	go bridge.runPromptWorker(ctx, TelegramInboundEvent{MessageID: 61}, "долгий запрос")
	for range 3 {
		select {
		case <-actionCh:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for typing heartbeat: %v", client.snapshotActions())
		}
	}
	release()
	bridge.promptWG.Wait()
	afterDone := len(client.snapshotActions())
	time.Sleep(4 * telegramTypingInterval)
	if got := client.snapshotActions(); len(got) != afterDone || afterDone < 3 || slices.ContainsFunc(got, func(a string) bool { return a != "typing" }) {
		t.Fatalf("typing actions = %v (afterDone=%d), want stable >= 3 typing", got, afterDone)
	}
}

package plugindesk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type chatWaveStreamFacade struct {
	fakeDeskChatFacade
	waveMu   sync.Mutex
	wave     ChatWaveState
	streamFn func(ctx context.Context, text string, onDelta func(string)) (string, error)
}

func (f *chatWaveStreamFacade) GetWaveState(_ context.Context) (ChatWaveState, error) {
	f.waveMu.Lock()
	defer f.waveMu.Unlock()
	return f.wave, nil
}

func (f *chatWaveStreamFacade) UpdateWaveControl(_ context.Context, action, value string) (ChatWaveState, error) {
	f.waveMu.Lock()
	defer f.waveMu.Unlock()
	switch action {
	case "mode":
		f.wave.Mode = value
	case "parallel":
		if value == "inc" {
			f.wave.MaxParallel++
		} else if value == "dec" && f.wave.MaxParallel > 1 {
			f.wave.MaxParallel--
		}
	case "budget":
		switch value {
		case "inc":
			f.wave.WaveBudget += 5
		case "dec":
			f.wave.WaveBudget = max(f.wave.WaveBudget-5, 0)
		case "unlim":
			f.wave.WaveBudget = 0
		}
	}
	return f.wave, nil
}

func (f *chatWaveStreamFacade) SendCoordinatorPromptStream(ctx context.Context, text string, onDelta func(string)) (string, error) {
	if f.streamFn != nil {
		return f.streamFn(ctx, text, onDelta)
	}
	return f.SendCoordinatorPrompt(ctx, text)
}

func (c *chatCmdTestClient) snapshotEdits() []pluginapi.ChatEditMessageParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.edits)
}

func TestTelegramWaveCommandAndCallbackControlsAndFailClosed(t *testing.T) {
	ctx := context.Background()
	client := &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "610",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "601", MessageID: "10", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "wave"},
					{Kind: pluginapi.ChatEventKindAction, EventID: "602", MessageID: "55", ActionEventID: "a602", ActionData: "w:mode:paused", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate},
					{Kind: pluginapi.ChatEventKindAction, EventID: "603", MessageID: "55", ActionEventID: "a603", ActionData: "w:parallel:inc", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate},
					{Kind: pluginapi.ChatEventKindAction, EventID: "604", MessageID: "55", ActionEventID: "a604", ActionData: "w:budget:unlim", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate},
					{Kind: pluginapi.ChatEventKindAction, EventID: "605", MessageID: "56", ActionEventID: "a605", ActionData: "w:mode:armed", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopeGroup},
				},
			}}},
		},
	}
	facade := &chatWaveStreamFacade{
		wave: ChatWaveState{Mode: "armed", MaxParallel: 2, WaveBudget: 10, ActiveRuns: 1, PendingCards: 2},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 4 {
		t.Fatalf("PollOnce = (%d, %v), want (4, nil) with group rejected", n, err)
	}
	replies := client.snapshotReplies()
	if len(replies) != 1 || replies[0].Format != pluginapi.ChatFormatMarkdown || len(replies[0].Buttons) == 0 {
		t.Fatalf("unexpected /wave reply: %+v", replies)
	}
	if !strings.Contains(replies[0].Text, "Управление волной") {
		t.Fatalf("missing wave title: %s", replies[0].Text)
	}
	edits := client.snapshotEdits()
	if len(edits) != 3 {
		t.Fatalf("edits = %d, want 3 in-place updates", len(edits))
	}
	if edits[2].MessageID != "55" || len(edits[2].Buttons) == 0 || !strings.Contains(edits[2].Text, "`paused`") || !strings.Contains(edits[2].Text, "**3**") || !strings.Contains(edits[2].Text, "без лимита") {
		t.Fatalf("unexpected final wave edit: %+v", edits[2])
	}

	noDecBridge := newTestChatBridgeCustom(t, &chatCmdTestClient{
		fakeChatPluginClient: fakeChatPluginClient{
			batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
				NextCursor: "620",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindAction, EventID: "611", MessageID: "60", ActionEventID: "a611", ActionData: "w:mode:paused", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate},
				},
			}}},
		},
	}, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)
	if processed, pErr := noDecBridge.PollOnce(ctx); pErr != nil || processed != 0 {
		t.Fatalf("disabled remote decisions PollOnce = (%d, %v), want (0, nil)", processed, pErr)
	}
}

func TestTelegramStreamEditMessageThrottlingAndFinalFlush(t *testing.T) {
	defer goleak.VerifyNone(t)
	origInterval := chatStreamPeriod
	chatStreamPeriod = 1200 * time.Millisecond
	defer func() { chatStreamPeriod = origInterval }()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	client := &chatCmdTestClient{}
	facade := &chatWaveStreamFacade{
		streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
			onDelta("Первая часть ")
			advance(300 * time.Millisecond)
			onDelta("вторая часть ")
			advance(1300 * time.Millisecond)
			onDelta("**готово**")
			return "Первая часть вторая часть **готово**", nil
		},
	}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: DefaultTelegramPluginID,
		Policy:   plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605"},
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}

	bridge.promptWG.Add(1)
	bridge.runPromptWorker(context.Background(), pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "77"}, "как дела?")

	typings := client.snapshotTypings()
	if len(typings) == 0 || slices.ContainsFunc(typings, func(p pluginapi.ChatTypingParams) bool { return p.Action != pluginapi.DefaultChatTypingAction }) {
		t.Fatalf("expected typing actions, got %v", typings)
	}
	replies := client.snapshotReplies()
	if len(replies) != 1 || replies[0].Text != "Первая часть" || replies[0].Format != pluginapi.ChatFormatMarkdown || replies[0].ReplyToMessageID != "77" {
		t.Fatalf("expected 1 lazy initial delta reply, got %+v", replies)
	}
	if strings.Contains(replies[0].Text, "Думаю") {
		t.Fatalf("unexpected placeholder text in initial reply: %+v", replies[0])
	}
	edits := client.snapshotEdits()
	if len(edits) != 2 {
		t.Fatalf("expected 2 throttled+final edits, got %d (%+v)", len(edits), edits)
	}
	if edits[1].MessageID != "msg-1" || edits[1].Format != pluginapi.ChatFormatMarkdown || !strings.Contains(edits[1].Text, "**готово**") {
		t.Fatalf("unexpected final streamed edit: %+v", edits[1])
	}

	rpc := &fakeChatRPCInvoker{}
	regClient := NewRegistryChatClient(nil, rpc)
	if _, err := regClient.EditMessage(context.Background(), DefaultTelegramPluginID, pluginapi.ChatEditMessageParams{
		ChannelID: "86481605", MessageID: "99", Text: "обновлено", Format: pluginapi.ChatFormatMarkdown,
	}); err != nil {
		t.Fatalf("registry EditMessage: %v", err)
	}
	if _, err := regClient.EditMessage(context.Background(), DefaultTelegramPluginID, pluginapi.ChatEditMessageParams{
		ChannelID: "86481605", MessageID: "99", Text: "leak=" + syntheticTestSecret(),
	}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("secret EditMessage = %v, want ErrOutboundSecretBlocked", err)
	}
	if !slices.Equal(rpc.methods, []string{pluginapi.MethodChatEditMessage}) {
		t.Fatalf("rpc methods = %v, want [%s]", rpc.methods, pluginapi.MethodChatEditMessage)
	}
}

func TestTelegramWaveStreamingTypingAndLazyFirstMessage(t *testing.T) {
	defer goleak.VerifyNone(t)
	defer func(orig time.Duration) { chatTypingPeriod = orig }(chatTypingPeriod)
	defer func(orig time.Duration) { chatStreamPeriod = orig }(chatStreamPeriod)
	chatTypingPeriod = 15 * time.Millisecond
	chatStreamPeriod = 1200 * time.Millisecond

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	typingCh := make(chan string, 32)
	client := &chatCmdTestClient{typingNotify: typingCh}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var actionsAtFirstDelta int
	facade := &chatWaveStreamFacade{
		streamFn: func(sCtx context.Context, _ string, onDelta func(string)) (string, error) {
			for range 2 {
				select {
				case <-typingCh:
				case <-sCtx.Done():
					return "", sCtx.Err()
				}
			}
			if replies := client.snapshotReplies(); len(replies) != 0 {
				t.Errorf("expected no placeholder replies before first delta, got %+v", replies)
			}
			onDelta("   ")
			if replies := client.snapshotReplies(); len(replies) != 0 {
				t.Errorf("expected no replies after whitespace delta, got %+v", replies)
			}

			onDelta("Шаг 1 ")
			actionsAtFirstDelta = len(client.snapshotTypings())
			time.Sleep(4 * chatTypingPeriod)
			if got := len(client.snapshotTypings()); got != actionsAtFirstDelta {
				t.Errorf("typing heartbeat continued after first delta: before=%d after=%d", actionsAtFirstDelta, got)
			}

			advance(300 * time.Millisecond)
			onDelta("шаг 2 ")
			advance(1300 * time.Millisecond)
			onDelta("**финал**")
			return "Шаг 1 шаг 2 **финал**", nil
		},
	}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID: DefaultTelegramPluginID,
		Policy:   plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605"},
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}

	bridge.promptWG.Add(1)
	bridge.runPromptWorker(ctx, pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "88"}, "статус?")

	typings := client.snapshotTypings()
	if len(typings) < 2 || slices.ContainsFunc(typings, func(p pluginapi.ChatTypingParams) bool { return p.Action != pluginapi.DefaultChatTypingAction }) {
		t.Fatalf("typing actions = %v, want >= 2 typing actions", typings)
	}
	replies := client.snapshotReplies()
	if len(replies) != 1 || replies[0].Text != "Шаг 1" || replies[0].ReplyToMessageID != "88" || replies[0].Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("replies = %+v, want 1 lazy Markdown reply 'Шаг 1'", replies)
	}
	if strings.Contains(replies[0].Text, "Думаю") {
		t.Fatalf("placeholder leaked into reply: %+v", replies[0])
	}
	edits := client.snapshotEdits()
	if len(edits) != 2 || edits[0].MessageID != "msg-1" || edits[1].MessageID != "msg-1" || !strings.Contains(edits[1].Text, "**финал**") {
		t.Fatalf("edits = %+v, want 2 edits updating msg-1 with bold final", edits)
	}
}

func TestTelegramWaveStreamingNoDeltasAndEdgeCases(t *testing.T) {
	t.Run("no_deltas_deep_chat_single_final_and_stops_typing", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		defer func(orig time.Duration) { chatTypingPeriod = orig }(chatTypingPeriod)
		chatTypingPeriod = 15 * time.Millisecond

		typingCh := make(chan string, 32)
		client := &chatCmdTestClient{typingNotify: typingCh}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		facade := &chatWaveStreamFacade{
			streamFn: func(sCtx context.Context, _ string, _ func(string)) (string, error) {
				for range 2 {
					select {
					case <-typingCh:
					case <-sCtx.Done():
						return "", sCtx.Err()
					}
				}
				return "Глубокий **анализ** завершён", nil
			},
		}
		bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
		bridge.promptWG.Add(1)
		bridge.runPromptWorker(ctx, pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "91"}, "глубокий вопрос")

		afterDone := len(client.snapshotTypings())
		time.Sleep(4 * chatTypingPeriod)
		typings := client.snapshotTypings()
		if len(typings) != afterDone || afterDone < 2 || slices.ContainsFunc(typings, func(p pluginapi.ChatTypingParams) bool { return p.Action != pluginapi.DefaultChatTypingAction }) {
			t.Fatalf("typing actions = %v (afterDone=%d), want stable >= 2 typing", typings, afterDone)
		}
		replies := client.snapshotReplies()
		if len(replies) != 1 || replies[0].Format != pluginapi.ChatFormatMarkdown || !strings.Contains(replies[0].Text, "**анализ**") || replies[0].ReplyToMessageID != "91" {
			t.Fatalf("replies = %+v, want 1 final Markdown reply", replies)
		}
		if edits := client.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("expected 0 edits for no-delta deep chat, got %+v", edits)
		}
	})

	t.Run("error_without_and_with_deltas", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		clientNoDelta := &chatCmdTestClient{}
		facadeNoDelta := &chatWaveStreamFacade{streamFn: func(context.Context, string, func(string)) (string, error) { return "", errors.New("stream boom") }}
		b1 := newTestChatBridgeCustom(t, clientNoDelta, facadeNoDelta, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
		b1.promptWG.Add(1)
		b1.runPromptWorker(context.Background(), pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "92"}, "err")
		if replies := clientNoDelta.snapshotReplies(); len(replies) != 1 || !strings.Contains(replies[0].Text, "stream boom") {
			t.Fatalf("no-delta error replies = %+v, want 1 error reply", replies)
		}
		if edits := clientNoDelta.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("no-delta error edits = %+v, want 0", edits)
		}
		clientWithDelta := &chatCmdTestClient{}
		facadeWithDelta := &chatWaveStreamFacade{streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
			onDelta("Начало")
			return "", errors.New("mid-stream boom")
		}}
		b2 := newTestChatBridgeCustom(t, clientWithDelta, facadeWithDelta, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
		b2.promptWG.Add(1)
		b2.runPromptWorker(context.Background(), pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "93"}, "err2")
		if replies := clientWithDelta.snapshotReplies(); len(replies) != 1 || replies[0].Text != "Начало" {
			t.Fatalf("with-delta replies = %+v, want 1 initial reply", replies)
		}
		if edits := clientWithDelta.snapshotEdits(); len(edits) != 1 || !strings.Contains(edits[0].Text, "mid-stream boom") {
			t.Fatalf("with-delta error edits = %+v, want 1 error edit", edits)
		}
	})

	t.Run("context_cancel_and_secret_filter", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		defer func(orig time.Duration) { chatTypingPeriod = orig }(chatTypingPeriod)
		chatTypingPeriod = 15 * time.Millisecond

		ctx, cancel := context.WithCancel(context.Background())
		typingCh := make(chan string, 16)
		cancelClient := &chatCmdTestClient{typingNotify: typingCh}
		cancelFacade := &chatWaveStreamFacade{
			streamFn: func(sCtx context.Context, _ string, _ func(string)) (string, error) {
				<-typingCh
				cancel()
				<-sCtx.Done()
				return "", sCtx.Err()
			},
		}
		bCancel := newTestChatBridgeCustom(t, cancelClient, cancelFacade, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
		bCancel.promptWG.Add(1)
		bCancel.runPromptWorker(ctx, pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "94"}, "cancel")
		if replies := cancelClient.snapshotReplies(); len(replies) != 0 {
			t.Fatalf("canceled stream replies = %+v, want 0", replies)
		}

		secret := syntheticTestSecret()
		secClient := &chatCmdTestClient{}
		secFacade := &chatWaveStreamFacade{
			streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
				onDelta("leak=" + secret)
				return "leak=" + secret, nil
			},
		}
		bSec := newTestChatBridgeCustom(t, secClient, secFacade, plugins.IngressPolicy{AllowedChannelID: "86481605"}, pluginapi.NotifyRedactionSummary)
		bSec.promptWG.Add(1)
		bSec.runPromptWorker(context.Background(), pluginapi.ChatInboundEvent{ChannelID: "86481605", MessageID: "95"}, "secret")
		replies := secClient.snapshotReplies()
		if len(replies) != 1 || replies[0].Text != chatSecretBlockedMsg || strings.Contains(replies[0].Text, secret) {
			t.Fatalf("secret stream replies = %+v, want blocked msg without secret", replies)
		}
		if edits := secClient.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("secret stream edits = %+v, want 0", edits)
		}
	})
}

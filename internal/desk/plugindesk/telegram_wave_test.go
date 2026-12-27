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

type fakeWaveStreamClient struct {
	fakeTelegramPluginClient
	editMu       sync.Mutex
	edits        []TelegramEditMessageParams
	actionMu     sync.Mutex
	actions      []string
	actionNotify chan string
}

func (c *fakeWaveStreamClient) EditMessage(_ context.Context, _ string, params TelegramEditMessageParams) (TelegramEditMessageResult, error) {
	c.editMu.Lock()
	c.edits = append(c.edits, params)
	c.editMu.Unlock()
	return TelegramEditMessageResult{MessageID: params.MessageID}, nil
}

func (c *fakeWaveStreamClient) SendChatAction(_ context.Context, _ string, action string) error {
	c.actionMu.Lock()
	c.actions = append(c.actions, action)
	ch := c.actionNotify
	c.actionMu.Unlock()
	if ch != nil {
		select {
		case ch <- action:
		default:
		}
	}
	return nil
}

func (c *fakeWaveStreamClient) snapshotEdits() []TelegramEditMessageParams {
	c.editMu.Lock()
	defer c.editMu.Unlock()
	return slices.Clone(c.edits)
}

func (c *fakeWaveStreamClient) snapshotActions() []string {
	c.actionMu.Lock()
	defer c.actionMu.Unlock()
	return slices.Clone(c.actions)
}

type fakeWaveStreamActions struct {
	fakeTelegramExtendedActions
	waveMu   sync.Mutex
	wave     TelegramWaveState
	streamFn func(ctx context.Context, text string, onDelta func(string)) (string, error)
}

func (a *fakeWaveStreamActions) GetWaveState(_ context.Context) (TelegramWaveState, error) {
	a.waveMu.Lock()
	defer a.waveMu.Unlock()
	return a.wave, nil
}

func (a *fakeWaveStreamActions) UpdateWaveControl(_ context.Context, action, value string) (TelegramWaveState, error) {
	a.waveMu.Lock()
	defer a.waveMu.Unlock()
	switch action {
	case "mode":
		a.wave.Mode = value
	case "parallel":
		if value == "inc" {
			a.wave.MaxParallel++
		} else if value == "dec" && a.wave.MaxParallel > 1 {
			a.wave.MaxParallel--
		}
	case "budget":
		switch value {
		case "inc":
			a.wave.WaveBudget += 5
		case "dec":
			a.wave.WaveBudget = max(a.wave.WaveBudget-5, 0)
		case "unlim":
			a.wave.WaveBudget = 0
		}
	}
	return a.wave, nil
}

func (a *fakeWaveStreamActions) SendCoordinatorPromptStream(ctx context.Context, text string, onDelta func(string)) (string, error) {
	if a.streamFn != nil {
		return a.streamFn(ctx, text, onDelta)
	}
	return a.SendCoordinatorPrompt(ctx, text)
}

func TestTelegramWaveCommandAndCallbackControlsAndFailClosed(t *testing.T) {
	ctx := context.Background()
	client := &fakeWaveStreamClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 610,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 601, MessageID: 10, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave"},
					{Kind: "command", UpdateID: 602, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "mode", Text: "paused"},
					{Kind: "command", UpdateID: 603, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "parallel", Text: "inc"},
					{Kind: "command", UpdateID: 604, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "budget", Text: "unlim"},
					// Group chat must be rejected fail-closed.
					{Kind: "command", UpdateID: 605, MessageID: 56, UserID: "86481605", ChatID: "86481605", ChatType: "group", Command: "wave_action", Action: "mode", Text: "armed"},
				},
			}}},
		},
	}
	actions := &fakeWaveStreamActions{
		wave: TelegramWaveState{Mode: "armed", MaxParallel: 2, WaveBudget: 10, ActiveRuns: 1, PendingCards: 2},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 4 {
		t.Fatalf("PollOnce = (%d, %v), want (4, nil) with group rejected", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 1 || replies[0].ParseMode != telegramParseModeHTML || replies[0].ReplyMarkup == nil {
		t.Fatalf("unexpected /wave reply: %+v", replies)
	}
	if !strings.Contains(replies[0].Text, "Управление волной") {
		t.Fatalf("missing wave title: %s", replies[0].Text)
	}
	edits := client.snapshotEdits()
	if len(edits) != 3 {
		t.Fatalf("edits = %d, want 3 in-place updates", len(edits))
	}
	if edits[2].MessageID != 55 || edits[2].ReplyMarkup == nil || !strings.Contains(edits[2].Text, "<code>paused</code>") || !strings.Contains(edits[2].Text, "<b>3</b>") || !strings.Contains(edits[2].Text, "без лимита") {
		t.Fatalf("unexpected final wave edit: %+v", edits[2])
	}

	// Disabled remote decisions must reject wave_action fail-closed.
	noDecBridge := newTestTelegramBridge(t, &fakeWaveStreamClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 620,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 611, MessageID: 60, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "mode", Text: "paused"},
				},
			}}},
		},
	}, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: false,
	}, pluginapi.NotifyRedactionSummary)
	if processed, pErr := noDecBridge.PollOnce(ctx); pErr != nil || processed != 0 {
		t.Fatalf("disabled remote decisions PollOnce = (%d, %v), want (0, nil)", processed, pErr)
	}
}

func TestTelegramStreamEditMessageThrottlingAndFinalFlush(t *testing.T) {
	defer goleak.VerifyNone(t)
	origInterval := telegramStreamEditInterval
	telegramStreamEditInterval = 1200 * time.Millisecond
	defer func() { telegramStreamEditInterval = origInterval }()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	client := &fakeWaveStreamClient{}
	actions := &fakeWaveStreamActions{
		streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
			onDelta("Первая часть ")
			advance(300 * time.Millisecond) // throttled (< 1200ms)
			onDelta("вторая часть ")
			advance(1300 * time.Millisecond) // triggers throttled edit
			onDelta("**готово**")
			return "Первая часть вторая часть **готово**", nil
		},
	}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}

	bridge.promptWG.Add(1)
	bridge.runPromptWorker(context.Background(), TelegramInboundEvent{MessageID: 77}, "как дела?")

	chatActions := client.snapshotActions()
	if len(chatActions) == 0 || slices.ContainsFunc(chatActions, func(a string) bool { return a != "typing" }) {
		t.Fatalf("expected typing chat actions, got %v", chatActions)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 1 || replies[0].Text != "Первая часть" || replies[0].ParseMode != telegramParseModeHTML || replies[0].ReplyToMessageID != 77 {
		t.Fatalf("expected 1 lazy initial delta reply, got %+v", replies)
	}
	if strings.Contains(replies[0].Text, "Думаю") {
		t.Fatalf("unexpected placeholder text in initial reply: %+v", replies[0])
	}
	edits := client.snapshotEdits()
	// Edit 1: after 1300ms throttle window; Edit 2: final flush.
	if len(edits) != 2 {
		t.Fatalf("expected 2 throttled+final edits, got %d (%+v)", len(edits), edits)
	}
	if edits[1].MessageID != 1 || edits[1].ParseMode != telegramParseModeHTML || !strings.Contains(edits[1].Text, "<b>готово</b>") {
		t.Fatalf("unexpected final streamed edit: %+v", edits[1])
	}

	// Verify registryTelegramClient.EditMessage enforces outbound secret guard and calls telegram/edit_message.
	rpc := &fakeRPCInvoker{}
	regClient := NewRegistryTelegramClient(nil, rpc).(TelegramEditMessageClient)
	if _, err := regClient.EditMessage(context.Background(), DefaultTelegramPluginID, TelegramEditMessageParams{
		MessageID: 99, Text: "обновлено", ParseMode: telegramParseModeHTML,
	}); err != nil {
		t.Fatalf("registry EditMessage: %v", err)
	}
	if _, err := regClient.EditMessage(context.Background(), DefaultTelegramPluginID, TelegramEditMessageParams{
		MessageID: 99, Text: "leak=" + syntheticTestSecret(),
	}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("secret EditMessage = %v, want ErrOutboundSecretBlocked", err)
	}
	if !slices.Equal(rpc.methods, []string{telegramMethodEditMessage}) {
		t.Fatalf("rpc methods = %v, want [%s]", rpc.methods, telegramMethodEditMessage)
	}
}

func TestTelegramWaveStreamingTypingAndLazyFirstMessage(t *testing.T) {
	defer goleak.VerifyNone(t)
	defer func(orig time.Duration) { telegramTypingInterval = orig }(telegramTypingInterval)
	defer func(orig time.Duration) { telegramStreamEditInterval = orig }(telegramStreamEditInterval)
	telegramTypingInterval = 15 * time.Millisecond
	telegramStreamEditInterval = 1200 * time.Millisecond

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	actionCh := make(chan string, 32)
	client := &fakeWaveStreamClient{actionNotify: actionCh}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var actionsAtFirstDelta int
	actions := &fakeWaveStreamActions{
		streamFn: func(sCtx context.Context, _ string, onDelta func(string)) (string, error) {
			for range 2 {
				select {
				case <-actionCh:
				case <-sCtx.Done():
					return "", sCtx.Err()
				}
			}
			// Before first non-empty delta, no placeholder reply or edit may be sent.
			if replies, _, _ := client.snapshot(); len(replies) != 0 {
				t.Errorf("expected no placeholder replies before first delta, got %+v", replies)
			}
			onDelta("   ") // whitespace-only must not create message
			if replies, _, _ := client.snapshot(); len(replies) != 0 {
				t.Errorf("expected no replies after whitespace delta, got %+v", replies)
			}

			onDelta("Шаг 1 ")
			actionsAtFirstDelta = len(client.snapshotActions())
			time.Sleep(4 * telegramTypingInterval)
			if got := len(client.snapshotActions()); got != actionsAtFirstDelta {
				t.Errorf("typing heartbeat continued after first delta: before=%d after=%d", actionsAtFirstDelta, got)
			}

			advance(300 * time.Millisecond)
			onDelta("шаг 2 ")
			advance(1300 * time.Millisecond)
			onDelta("**финал**")
			return "Шаг 1 шаг 2 **финал**", nil
		},
	}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}

	bridge.runStreamingPromptWorker(ctx, TelegramInboundEvent{MessageID: 88}, "статус?", actions, client)

	chatActions := client.snapshotActions()
	if len(chatActions) < 2 || slices.ContainsFunc(chatActions, func(a string) bool { return a != "typing" }) {
		t.Fatalf("chat actions = %v, want >= 2 typing actions", chatActions)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 1 || replies[0].Text != "Шаг 1" || replies[0].ReplyToMessageID != 88 || replies[0].ParseMode != telegramParseModeHTML {
		t.Fatalf("replies = %+v, want 1 lazy HTML reply 'Шаг 1'", replies)
	}
	if strings.Contains(replies[0].Text, "Думаю") {
		t.Fatalf("placeholder leaked into reply: %+v", replies[0])
	}
	edits := client.snapshotEdits()
	if len(edits) != 2 || edits[0].MessageID != 1 || edits[1].MessageID != 1 || !strings.Contains(edits[1].Text, "<b>финал</b>") {
		t.Fatalf("edits = %+v, want 2 edits updating msgID=1 with bold final", edits)
	}
}

func TestTelegramWaveStreamingNoDeltasAndEdgeCases(t *testing.T) {
	t.Run("no_deltas_deep_chat_single_final_and_stops_typing", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		defer func(orig time.Duration) { telegramTypingInterval = orig }(telegramTypingInterval)
		telegramTypingInterval = 15 * time.Millisecond

		actionCh := make(chan string, 32)
		client := &fakeWaveStreamClient{actionNotify: actionCh}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		actions := &fakeWaveStreamActions{
			streamFn: func(sCtx context.Context, _ string, _ func(string)) (string, error) {
				for range 2 {
					select {
					case <-actionCh:
					case <-sCtx.Done():
						return "", sCtx.Err()
					}
				}
				return "Глубокий **анализ** завершён", nil
			},
		}
		bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
		bridge.runStreamingPromptWorker(ctx, TelegramInboundEvent{MessageID: 91}, "глубокий вопрос", actions, client)

		afterDone := len(client.snapshotActions())
		time.Sleep(4 * telegramTypingInterval)
		chatActions := client.snapshotActions()
		if len(chatActions) != afterDone || afterDone < 2 || slices.ContainsFunc(chatActions, func(a string) bool { return a != "typing" }) {
			t.Fatalf("typing actions = %v (afterDone=%d), want stable >= 2 typing", chatActions, afterDone)
		}
		replies, _, _ := client.snapshot()
		if len(replies) != 1 || replies[0].ParseMode != telegramParseModeHTML || !strings.Contains(replies[0].Text, "<b>анализ</b>") || replies[0].ReplyToMessageID != 91 {
			t.Fatalf("replies = %+v, want 1 final HTML reply", replies)
		}
		if edits := client.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("expected 0 edits for no-delta deep chat, got %+v", edits)
		}
	})

	t.Run("error_without_and_with_deltas", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		clientNoDelta := &fakeWaveStreamClient{}
		actionsNoDelta := &fakeWaveStreamActions{
			streamFn: func(context.Context, string, func(string)) (string, error) {
				return "", errors.New("stream boom")
			},
		}
		b1 := newTestTelegramBridge(t, clientNoDelta, actionsNoDelta, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
		b1.runStreamingPromptWorker(context.Background(), TelegramInboundEvent{MessageID: 92}, "err", actionsNoDelta, clientNoDelta)
		if replies, _, _ := clientNoDelta.snapshot(); len(replies) != 1 || !strings.Contains(replies[0].Text, "stream boom") {
			t.Fatalf("no-delta error replies = %+v, want 1 error reply", replies)
		}
		if edits := clientNoDelta.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("no-delta error edits = %+v, want 0", edits)
		}

		clientWithDelta := &fakeWaveStreamClient{}
		actionsWithDelta := &fakeWaveStreamActions{
			streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
				onDelta("Начало")
				return "", errors.New("mid-stream boom")
			},
		}
		b2 := newTestTelegramBridge(t, clientWithDelta, actionsWithDelta, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
		b2.runStreamingPromptWorker(context.Background(), TelegramInboundEvent{MessageID: 93}, "err2", actionsWithDelta, clientWithDelta)
		if replies, _, _ := clientWithDelta.snapshot(); len(replies) != 1 || replies[0].Text != "Начало" {
			t.Fatalf("with-delta replies = %+v, want 1 initial reply", replies)
		}
		if edits := clientWithDelta.snapshotEdits(); len(edits) != 1 || !strings.Contains(edits[0].Text, "mid-stream boom") {
			t.Fatalf("with-delta error edits = %+v, want 1 error edit", edits)
		}
	})

	t.Run("context_cancel_and_secret_filter", func(t *testing.T) {
		defer goleak.VerifyNone(t)
		defer func(orig time.Duration) { telegramTypingInterval = orig }(telegramTypingInterval)
		telegramTypingInterval = 15 * time.Millisecond

		ctx, cancel := context.WithCancel(context.Background())
		actionCh := make(chan string, 16)
		cancelClient := &fakeWaveStreamClient{actionNotify: actionCh}
		cancelActions := &fakeWaveStreamActions{
			streamFn: func(sCtx context.Context, _ string, _ func(string)) (string, error) {
				<-actionCh
				cancel()
				<-sCtx.Done()
				return "", sCtx.Err()
			},
		}
		bCancel := newTestTelegramBridge(t, cancelClient, cancelActions, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
		bCancel.runStreamingPromptWorker(ctx, TelegramInboundEvent{MessageID: 94}, "cancel", cancelActions, cancelClient)
		if replies, _, _ := cancelClient.snapshot(); len(replies) != 0 {
			t.Fatalf("canceled stream replies = %+v, want 0", replies)
		}

		secret := syntheticTestSecret()
		secClient := &fakeWaveStreamClient{}
		secActions := &fakeWaveStreamActions{
			streamFn: func(_ context.Context, _ string, onDelta func(string)) (string, error) {
				onDelta("leak=" + secret)
				return "leak=" + secret, nil
			},
		}
		bSec := newTestTelegramBridge(t, secClient, secActions, plugins.IngressPolicy{}, pluginapi.NotifyRedactionSummary)
		bSec.runStreamingPromptWorker(context.Background(), TelegramInboundEvent{MessageID: 95}, "secret", secActions, secClient)
		replies, _, _ := secClient.snapshot()
		if len(replies) != 1 || replies[0].Text != telegramSecretBlockedMsg || strings.Contains(replies[0].Text, secret) {
			t.Fatalf("secret stream replies = %+v, want blocked msg without secret", replies)
		}
		if edits := secClient.snapshotEdits(); len(edits) != 0 {
			t.Fatalf("secret stream edits = %+v, want 0", edits)
		}
	})
}

package plugindesk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeWaveStreamClient struct {
	fakeTelegramPluginClient
	editMu sync.Mutex
	edits  []TelegramEditMessageParams
}

func (c *fakeWaveStreamClient) EditMessage(_ context.Context, _ string, params TelegramEditMessageParams) (TelegramEditMessageResult, error) {
	c.editMu.Lock()
	c.edits = append(c.edits, params)
	c.editMu.Unlock()
	return TelegramEditMessageResult{MessageID: params.MessageID}, nil
}

func (c *fakeWaveStreamClient) snapshotEdits() []TelegramEditMessageParams {
	c.editMu.Lock()
	defer c.editMu.Unlock()
	return slices.Clone(c.edits)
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

	replies, _, _ := client.snapshot()
	if len(replies) != 1 || replies[0].Text != telegramStreamPlaceholder {
		t.Fatalf("expected 1 placeholder reply, got %+v", replies)
	}
	edits := client.snapshotEdits()
	// Edit 1: initial delta; Edit 2: after 1300ms throttle window; Edit 3: final flush.
	if len(edits) != 3 {
		t.Fatalf("expected 3 throttled+final edits, got %d (%+v)", len(edits), edits)
	}
	if edits[2].ParseMode != telegramParseModeHTML || !strings.Contains(edits[2].Text, "<b>готово</b>") {
		t.Fatalf("unexpected final streamed edit: %+v", edits[2])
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

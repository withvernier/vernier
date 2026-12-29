package plugindesk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func TestTelegramWatchCommands(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if key, ok := NormalizeWatchTaskKey("  vrn-1348 "); !ok || key != "VRN-1348" {
		t.Fatalf("NormalizeWatchTaskKey(valid) = (%q, %v), want (VRN-1348, true)", key, ok)
	}
	if key, ok := NormalizeWatchTaskKey("bad-key"); ok || key != "" {
		t.Fatalf("NormalizeWatchTaskKey(invalid) = (%q, %v), want ('', false)", key, ok)
	}

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2009",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2001", MessageID: "1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2002", MessageID: "2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch", TaskKey: "vrn-1348"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2003", MessageID: "3", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch", TaskKey: "proj-42"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2004", MessageID: "4", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch", TaskKey: "VRN-1348"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2005", MessageID: "5", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2006", MessageID: "6", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "unwatch", TaskKey: "vrn-1348"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2007", MessageID: "7", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "unwatch", TaskKey: "VRN-1348"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2008", MessageID: "8", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "watch", TaskKey: "bad-key"},
			},
		}}},
	}
	bridge, err := NewChatBridge(client, &fakeDeskChatFacade{}, ChatBridgeConfig{
		PluginID: DefaultTelegramPluginID, RedactionMode: pluginapi.NotifyRedactionSummary,
		Policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605"},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 7 {
		t.Fatalf("PollOnce = (%d, %v), want (7, nil)", n, err)
	}
	client.mu.Lock()
	replies := slices.Clone(client.replies)
	client.mu.Unlock()
	if len(replies) != 8 {
		t.Fatalf("replies = %d, want 8 (%+v)", len(replies), replies)
	}
	if !strings.Contains(replies[0].Text, "Активных подписок нет") {
		t.Fatalf("empty /watch reply = %q", replies[0].Text)
	}
	if !strings.Contains(replies[1].Text, "VRN-1348") || !strings.Contains(replies[1].Text, "оформлена") {
		t.Fatalf("/watch vrn-1348 reply = %q", replies[1].Text)
	}
	if !strings.Contains(replies[2].Text, "PROJ-42") || !strings.Contains(replies[2].Text, "оформлена") {
		t.Fatalf("/watch proj-42 reply = %q", replies[2].Text)
	}
	if !strings.Contains(replies[3].Text, "уже подписаны") || !strings.Contains(replies[3].Text, "VRN-1348") {
		t.Fatalf("idempotent /watch reply = %q", replies[3].Text)
	}
	if !strings.Contains(replies[4].Text, "PROJ-42") || !strings.Contains(replies[4].Text, "VRN-1348") || !strings.Contains(replies[4].Text, "(2)") {
		t.Fatalf("list /watch reply = %q", replies[4].Text)
	}
	if !strings.Contains(replies[5].Text, "снята") || !strings.Contains(replies[5].Text, "VRN-1348") {
		t.Fatalf("/unwatch reply = %q", replies[5].Text)
	}
	if !strings.Contains(replies[6].Text, "не была активна") {
		t.Fatalf("repeat /unwatch reply = %q", replies[6].Text)
	}
	if !strings.Contains(replies[7].Text, "некорректный ключ") {
		t.Fatalf("invalid /watch reply = %q", replies[7].Text)
	}

	if bridge.IsTaskWatched("VRN-1348") || !bridge.IsTaskWatched("proj-42") {
		t.Fatalf("watched state mismatch: VRN-1348=%v PROJ-42=%v", bridge.IsTaskWatched("VRN-1348"), bridge.IsTaskWatched("proj-42"))
	}
	if got := bridge.ListWatchedTasks(); !slices.Equal(got, []string{"PROJ-42"}) {
		t.Fatalf("ListWatchedTasks() = %v, want [PROJ-42]", got)
	}

	// Enforce 64-task cap, preserving idempotency at the cap and allowing additions after unwatch.
	for i := 1; i < chatMaxWatchedTasks; i++ {
		added, wErr := bridge.WatchTask(fmt.Sprintf("TASK-%d", i))
		if wErr != nil || !added {
			t.Fatalf("WatchTask(TASK-%d) = (%v, %v), want (true, nil)", i, added, wErr)
		}
	}
	if len(bridge.ListWatchedTasks()) != chatMaxWatchedTasks {
		t.Fatalf("watched len = %d, want %d", len(bridge.ListWatchedTasks()), chatMaxWatchedTasks)
	}
	if added, wErr := bridge.WatchTask("PROJ-42"); wErr != nil || added {
		t.Fatalf("WatchTask(existing at cap) = (%v, %v), want (false, nil)", added, wErr)
	}
	if added, wErr := bridge.WatchTask("OVER-65"); wErr == nil || added {
		t.Fatalf("WatchTask(65th) = (%v, %v), want limit error", added, wErr)
	}
	if !bridge.UnwatchTask("TASK-1") {
		t.Fatal("UnwatchTask(TASK-1) = false, want true")
	}
	if added, wErr := bridge.WatchTask("OVER-65"); wErr != nil || !added {
		t.Fatalf("WatchTask(after unwatch) = (%v, %v), want (true, nil)", added, wErr)
	}

	// Concurrent safety under -race.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			key := fmt.Sprintf("CONC-%d", g+1)
			for range 20 {
				_, _ = bridge.WatchTask(key)
				_ = bridge.IsTaskWatched(key)
				_ = bridge.ListWatchedTasks()
				_ = bridge.UnwatchTask(key)
			}
		})
	}
	wg.Wait()
}

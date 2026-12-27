package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestDefaultBotCommandsIncludesWaveMergeReload(t *testing.T) {
	cmds := DefaultBotCommands()
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		if !botCommandNameRe.MatchString(cmd.Command) || strings.TrimSpace(cmd.Description) == "" {
			t.Fatalf("invalid default bot command: %+v", cmd)
		}
		names = append(names, cmd.Command)
	}
	for _, want := range []string{"wave", "merge", "reload", "status", "pending", "task", "stop", "pause", "resume", "help"} {
		if !slices.Contains(names, want) {
			t.Fatalf("DefaultBotCommands missing %q (got %v)", want, names)
		}
	}
	if cmd := MergeBotCommand(); cmd.Command != MergeCommandName || strings.TrimSpace(cmd.Description) == "" {
		t.Fatalf("unexpected MergeBotCommand: %+v", cmd)
	}
	if cmd := ReloadBotCommand(); cmd.Command != ReloadCommandName || strings.TrimSpace(cmd.Description) == "" {
		t.Fatalf("unexpected ReloadBotCommand: %+v", cmd)
	}
}

func TestMergeReloadSlashCommandParsing(t *testing.T) {
	cfg := PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
		BotToken:             "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ_012345",
	}
	router := NewInboundRouter(cfg, nil)

	valid := []struct {
		id      int64
		text    string
		wantCmd string
		wantKey string
		wantTxt string
	}{
		{1, "/merge", MergeCommandName, "", ""},
		{2, "/merge@VernierBot", MergeCommandName, "", ""},
		{3, "/merge vrn-1343", MergeCommandName, "VRN-1343", "VRN-1343"},
		{4, "/merge@VernierBot VRN-42", MergeCommandName, "VRN-42", "VRN-42"},
		{5, "/merge all", MergeCommandName, "", "all"},
		{6, "/merge ALL", MergeCommandName, "", "all"},
		{7, "/reload", ReloadCommandName, "", ""},
		{8, "/reload@VernierBot", ReloadCommandName, "", ""},
	}
	for _, tc := range valid {
		ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: tc.id,
			Message: &Message{
				MessageID: tc.id + 100,
				From:      &BotUser{ID: 86481605},
				Chat:      Chat{ID: 86481605, Type: "private"},
				Text:      tc.text,
			},
		})
		if err != nil || ev == nil {
			t.Fatalf("RouteUpdate(%q) = (%+v, %v), want event", tc.text, ev, err)
		}
		if ev.Kind != KindCommand || ev.Command != tc.wantCmd || ev.TaskKey != tc.wantKey || ev.Text != tc.wantTxt || ev.ChatType != "private" {
			t.Fatalf("RouteUpdate(%q) = %+v, want cmd=%q key=%q text=%q", tc.text, ev, tc.wantCmd, tc.wantKey, tc.wantTxt)
		}
	}

	invalid := []string{
		"/merge foo",
		"/merge VRN-0",
		"/merge VRN-1 extra",
		"/reload --force",
		"/reload; rm -rf /",
	}
	for i, text := range invalid {
		ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(50 + i),
			Message: &Message{
				MessageID: int64(150 + i),
				From:      &BotUser{ID: 86481605},
				Chat:      Chat{ID: 86481605, Type: "private"},
				Text:      text,
			},
		})
		if err != nil || ev != nil {
			t.Fatalf("RouteUpdate(%q) must reject invalid args, got (%+v, %v)", text, ev, err)
		}
	}
}

func TestMergeReloadCallbackParsingAndKeyboards(t *testing.T) {
	validMerge := []struct {
		raw, wantAct, wantKey string
		wantRev               int64
	}{
		{"m:all", "all", "", 0},
		{"m:VRN-1343", "single", "VRN-1343", 0},
		{"m:vrn-42", "single", "VRN-42", 0},
		{"m:VRN-1343:13829", "single", "VRN-1343", 13829},
	}
	for _, tc := range validMerge {
		act, key, rev, ok := ParseMergeCallback(tc.raw)
		if !ok || act != tc.wantAct || key != tc.wantKey || rev != tc.wantRev {
			t.Fatalf("ParseMergeCallback(%q) = (%q,%q,%d,%v), want (%q,%q,%d,true)", tc.raw, act, key, rev, ok, tc.wantAct, tc.wantKey, tc.wantRev)
		}
	}
	for _, bad := range []string{"", "m:", "m:all:1", "m:VRN-0", "m:foo", "m:VRN-1:0", "m:VRN-1:-5", "m:VRN-1:abc", "m:VRN-1:2:3", "w:mode:armed", "m:" + strings.Repeat("1", 70)} {
		if act, key, rev, ok := ParseMergeCallback(bad); ok {
			t.Fatalf("ParseMergeCallback(%q) unexpectedly succeeded: (%q,%q,%d)", bad, act, key, rev)
		}
	}

	for _, act := range []string{"confirm", "cancel"} {
		got, ok := ParseReloadCallback("rel:" + act)
		if !ok || got != act {
			t.Fatalf("ParseReloadCallback(rel:%s) = (%q,%v), want (%q,true)", act, got, ok, act)
		}
	}
	for _, bad := range []string{"", "rel:", "rel:now", "rel:confirm:extra", "m:all"} {
		if got, ok := ParseReloadCallback(bad); ok {
			t.Fatalf("ParseReloadCallback(%q) unexpectedly succeeded: %q", bad, got)
		}
	}

	mergeKB := BuildMergeKeyboard([]MergeCandidate{
		{TaskKey: "vrn-1343", Rev: 13829},
		{TaskKey: "VRN-1344"},
		{TaskKey: "invalid"},
	}, true)
	if mergeKB == nil || len(mergeKB.InlineKeyboard) != 3 {
		t.Fatalf("unexpected merge keyboard: %+v", mergeKB)
	}
	for _, row := range mergeKB.InlineKeyboard {
		for _, btn := range row {
			if _, _, _, ok := ParseMergeCallback(btn.CallbackData); !ok {
				t.Fatalf("merge button %q failed ParseMergeCallback", btn.CallbackData)
			}
		}
	}
	if BuildMergeKeyboard([]MergeCandidate{{TaskKey: "bad"}}, true) != nil {
		t.Fatal("expected nil keyboard when no valid merge candidates")
	}

	relKB := BuildReloadConfirmKeyboard()
	if relKB == nil || len(relKB.InlineKeyboard) != 1 || len(relKB.InlineKeyboard[0]) != 2 {
		t.Fatalf("unexpected reload keyboard: %+v", relKB)
	}
	for _, btn := range relKB.InlineKeyboard[0] {
		if _, ok := ParseReloadCallback(btn.CallbackData); !ok {
			t.Fatalf("reload button %q failed ParseReloadCallback", btn.CallbackData)
		}
	}
}

func newCallbackMockServer(t *testing.T) (*BotClient, func() ([]string, int)) {
	t.Helper()
	var mu sync.Mutex
	var answered []string
	var cleared int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			answered = append(answered, body["text"].(string))
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			cleared++
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	t.Cleanup(srv.Close)

	bot, err := newBotClientWithBaseURL(srv.URL, "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ_012345", DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return bot, func() ([]string, int) {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), answered...), cleared
	}
}

func TestMergeReloadCallbackRouting(t *testing.T) {
	bot, stats := newCallbackMockServer(t)

	// Authorized single-user private chat with deferred callback ack.
	router := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	router.deferCallbackAck = true

	evSingle, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-merge-1",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 40, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "m:VRN-1343:13829",
		},
	})
	if err != nil || evSingle == nil || evSingle.Kind != KindCommand || evSingle.Command != MergeCallbackCommandName ||
		evSingle.Action != "single" || evSingle.TaskKey != "VRN-1343" || evSingle.Rev != 13829 || evSingle.Text != "VRN-1343" || evSingle.CallbackQueryID != "cb-merge-1" {
		t.Fatalf("authorized single merge callback = (%+v, %v)", evSingle, err)
	}

	evAll, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 11,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-merge-2",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 40, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "m:all",
		},
	})
	if err != nil || evAll == nil || evAll.Command != MergeCallbackCommandName || evAll.Action != "all" || evAll.TaskKey != "" || evAll.Text != "all" {
		t.Fatalf("authorized merge all callback = (%+v, %v)", evAll, err)
	}

	evRelConfirm, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 12,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-rel-1",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 41, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "rel:confirm",
		},
	})
	if err != nil || evRelConfirm == nil || evRelConfirm.Command != ReloadCallbackCommandName || evRelConfirm.Action != "confirm" || evRelConfirm.Text != "confirm" {
		t.Fatalf("authorized reload confirm callback = (%+v, %v)", evRelConfirm, err)
	}

	// Non-deferred mode acknowledges and clears markup on reload cancel.
	immRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	evRelCancel, err := immRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 13,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-rel-2",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 42, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "rel:cancel",
		},
	})
	if err != nil || evRelCancel == nil || evRelCancel.Command != ReloadCallbackCommandName || evRelCancel.Action != "cancel" {
		t.Fatalf("immediate reload cancel callback = (%+v, %v)", evRelCancel, err)
	}

	answered, cleared := stats()
	if cleared != 1 || len(answered) != 1 {
		t.Fatalf("expected 1 ClearReplyMarkup and 1 callback answer, got cleared=%d answered=%v", cleared, answered)
	}
}

func TestMergeReloadCallbackFailClosedPolicy(t *testing.T) {
	bot, stats := newCallbackMockServer(t)

	// Fail-closed when AllowRemoteDecisions=false.
	disabledRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}, bot)
	for i, data := range []string{"m:VRN-1343", "rel:confirm"} {
		evBlocked, err := disabledRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(20 + i),
			CallbackQuery: &CallbackQuery{
				ID:      "cb-disabled",
				From:    BotUser{ID: 86481605},
				Message: &Message{MessageID: 44, Chat: Chat{ID: 86481605, Type: "private"}},
				Data:    data,
			},
		})
		if err != nil || evBlocked != nil {
			t.Fatalf("disabled remote decisions must block %q, got (%+v, %v)", data, evBlocked, err)
		}
	}

	// Fail-closed in group chat even when AllowRemoteDecisions=true.
	groupRouter := NewInboundRouter(PluginConfig{
		ChatID:               "-100123",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	for i, data := range []string{"m:all", "rel:cancel"} {
		evGroup, err := groupRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(30 + i),
			CallbackQuery: &CallbackQuery{
				ID:      "cb-group",
				From:    BotUser{ID: 86481605},
				Message: &Message{MessageID: 45, Chat: Chat{ID: -100123, Type: "supergroup"}},
				Data:    data,
			},
		})
		if err != nil || evGroup != nil {
			t.Fatalf("group chat must block %q, got (%+v, %v)", data, evGroup, err)
		}
	}

	answered, cleared := stats()
	if cleared != 0 || len(answered) != 4 {
		t.Fatalf("expected 0 clears and 4 refusal answers, got cleared=%d answered=%v", cleared, answered)
	}
}

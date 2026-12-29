package telegram

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestDefaultBotCommandsIncludesClose(t *testing.T) {
	cmds := DefaultBotCommands()
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		if !botCommandNameRe.MatchString(cmd.Command) || strings.TrimSpace(cmd.Description) == "" {
			t.Fatalf("invalid default bot command: %+v", cmd)
		}
		names = append(names, cmd.Command)
	}
	if !slices.Contains(names, CloseCommandName) {
		t.Fatalf("DefaultBotCommands missing %q (got %v)", CloseCommandName, names)
	}
	if cmd := CloseBotCommand(); cmd.Command != CloseCommandName || strings.TrimSpace(cmd.Description) == "" {
		t.Fatalf("unexpected CloseBotCommand: %+v", cmd)
	}
}

func TestCloseSlashCommandParsing(t *testing.T) {
	cfg := PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}
	router := NewInboundRouter(cfg, nil)
	exact2000 := strings.Repeat("а", maxCloseReasonRunes)

	valid := []struct {
		id      int64
		text    string
		wantKey string
		wantTxt string
	}{
		{1, "/close VRN-1401", "VRN-1401", ""},
		{2, "/close vrn-1401", "VRN-1401", ""},
		{3, "/close@VernierBot VRN-1401 дубликат задачи", "VRN-1401", "дубликат задачи"},
		{4, "/CLOSE VRN-42 строка 1\nстрока 2", "VRN-42", "строка 1\nстрока 2"},
		{5, "/close VRN-1401 " + exact2000, "VRN-1401", exact2000},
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
		if ev.Kind != KindCommand || ev.Command != CloseCommandName || ev.TaskKey != tc.wantKey || ev.Text != tc.wantTxt || ev.ChatType != "private" {
			t.Fatalf("RouteUpdate(%q) = %+v, want cmd=%q key=%q textLen=%d", tc.text, ev, CloseCommandName, tc.wantKey, len(tc.wantTxt))
		}
	}

	// Custom task prefix is respected.
	appCfg := cfg
	appCfg.TaskPrefix = "app"
	appRouter := NewInboundRouter(appCfg, nil)
	evApp, err := appRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 20,
		Message: &Message{
			MessageID: 120,
			From:      &BotUser{ID: 86481605},
			Chat:      Chat{ID: 86481605, Type: "private"},
			Text:      "/close app-77 устарела",
		},
	})
	if err != nil || evApp == nil || evApp.Command != CloseCommandName || evApp.TaskKey != "APP-77" || evApp.Text != "устарела" {
		t.Fatalf("custom prefix /close = (%+v, %v), want APP-77", evApp, err)
	}

	// Fail-closed: invalid task keys and reason > 2000 runes must be rejected.
	invalid := []string{
		"/close",
		"/close   ",
		"/close invalid",
		"/close VRN-0",
		"/close VRN-0 причина",
		"/close 123-45 причина",
		"/close APP-42 причина",
		"/close VRN-1401 " + strings.Repeat("б", maxCloseReasonRunes+1),
		"/close VRN-1401 " + strings.Repeat("в", maxCloseReasonRunes+500),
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
			t.Fatalf("RouteUpdate(%q) must reject fail-closed, got (%+v, %v)", text[:min(len(text), 40)], ev, err)
		}
	}
}

func TestCloseCallbackParsingAndKeyboard(t *testing.T) {
	valid := []struct {
		raw, wantAct, wantKey string
	}{
		{"cl:VRN-1401:confirm", "confirm", "VRN-1401"},
		{"cl:vrn-42:confirm", "confirm", "VRN-42"},
		{"cl:VRN-1401:cancel", "cancel", "VRN-1401"},
		{"cl:cancel", "cancel", ""},
	}
	for _, tc := range valid {
		act, key, ok := ParseCloseCallback(tc.raw)
		if !ok || act != tc.wantAct || key != tc.wantKey {
			t.Fatalf("ParseCloseCallback(%q) = (%q,%q,%v), want (%q,%q,true)", tc.raw, act, key, ok, tc.wantAct, tc.wantKey)
		}
	}

	appKeyRe, _ := compileTaskRegexes("APP")
	if act, key, ok := ParseCloseCallback("cl:app-9:confirm", appKeyRe); !ok || act != "confirm" || key != "APP-9" {
		t.Fatalf("ParseCloseCallback custom prefix = (%q,%q,%v), want (confirm,APP-9,true)", act, key, ok)
	}

	invalid := []string{
		"", "cl:", "cl:confirm", "cl:cancel:extra", "cl:VRN-0:confirm",
		"cl:bad:confirm", "cl:VRN-1401:delete", "cl:VRN-1401:confirm:extra",
		"m:VRN-1401", "cl:" + strings.Repeat("1", 70),
	}
	for _, bad := range invalid {
		if act, key, ok := ParseCloseCallback(bad); ok {
			t.Fatalf("ParseCloseCallback(%q) unexpectedly succeeded: (%q,%q)", bad, act, key)
		}
	}

	kb := BuildCloseConfirmKeyboard("vrn-1401")
	if kb == nil || len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 2 {
		t.Fatalf("unexpected close confirm keyboard: %+v", kb)
	}
	if kb.InlineKeyboard[0][0].CallbackData != "cl:VRN-1401:confirm" || kb.InlineKeyboard[0][1].CallbackData != "cl:cancel" {
		t.Fatalf("unexpected close callback data: %+v", kb.InlineKeyboard[0])
	}
	for _, btn := range kb.InlineKeyboard[0] {
		if _, _, ok := ParseCloseCallback(btn.CallbackData); !ok {
			t.Fatalf("keyboard button %q failed ParseCloseCallback", btn.CallbackData)
		}
	}
	if BuildCloseConfirmKeyboard("bad") != nil || BuildCloseConfirmKeyboard("VRN-0") != nil || BuildCloseConfirmKeyboard("") != nil {
		t.Fatal("BuildCloseConfirmKeyboard must return nil for invalid task key")
	}
}

func TestCloseCallbackRouting(t *testing.T) {
	bot, stats := newCallbackMockServer(t)

	// Deferred ack mode in authorized single-user private chat.
	router := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	router.deferCallbackAck = true

	evConfirm, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-close-1",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 40, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "cl:VRN-1401:confirm",
		},
	})
	if err != nil || evConfirm == nil || evConfirm.Kind != KindCommand || evConfirm.Command != CloseCallbackCommandName ||
		evConfirm.Action != "confirm" || evConfirm.TaskKey != "VRN-1401" || evConfirm.CallbackQueryID != "cb-close-1" || evConfirm.CallbackData != "cl:VRN-1401:confirm" {
		t.Fatalf("authorized close confirm callback = (%+v, %v)", evConfirm, err)
	}

	evCancel, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 11,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-close-2",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 40, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "cl:cancel",
		},
	})
	if err != nil || evCancel == nil || evCancel.Command != CloseCallbackCommandName || evCancel.Action != "cancel" || evCancel.TaskKey != "" {
		t.Fatalf("authorized close cancel callback = (%+v, %v)", evCancel, err)
	}

	// Immediate mode acknowledges and clears markup.
	immRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	evImm, err := immRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 12,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-close-3",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 41, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "cl:cancel",
		},
	})
	if err != nil || evImm == nil || evImm.Command != CloseCallbackCommandName || evImm.Action != "cancel" {
		t.Fatalf("immediate close cancel callback = (%+v, %v)", evImm, err)
	}

	answered, cleared := stats()
	if cleared != 1 || len(answered) != 1 || answered[0] != "Закрытие отменено" {
		t.Fatalf("expected 1 ClearReplyMarkup and 1 cancel answer, got cleared=%d answered=%v", cleared, answered)
	}
}

func TestCloseFailClosedPolicy(t *testing.T) {
	bot, stats := newCallbackMockServer(t)

	// 1. AllowRemoteDecisions=false blocks both /close slash command and cl: callbacks.
	disabledRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}, bot)
	if ev, err := disabledRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 1,
		Message:  &Message{MessageID: 10, From: &BotUser{ID: 86481605}, Chat: Chat{ID: 86481605, Type: "private"}, Text: "/close VRN-1401 дубликат"},
	}); err != nil || ev != nil {
		t.Fatalf("disabled remote decisions must block /close, got (%+v, %v)", ev, err)
	}
	for i, data := range []string{"cl:VRN-1401:confirm", "cl:cancel"} {
		if ev, err := disabledRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(2 + i),
			CallbackQuery: &CallbackQuery{
				ID:      "cb-disabled",
				From:    BotUser{ID: 86481605},
				Message: &Message{MessageID: 11, Chat: Chat{ID: 86481605, Type: "private"}},
				Data:    data,
			},
		}); err != nil || ev != nil {
			t.Fatalf("disabled remote decisions must block %q, got (%+v, %v)", data, ev, err)
		}
	}

	// 2. Group chat blocks both /close and cl: callbacks even when AllowRemoteDecisions=true.
	groupRouter := NewInboundRouter(PluginConfig{
		ChatID:               "-100123",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	if ev, err := groupRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		Message:  &Message{MessageID: 20, From: &BotUser{ID: 86481605}, Chat: Chat{ID: -100123, Type: "group"}, Text: "/close VRN-1401"},
	}); err != nil || ev != nil {
		t.Fatalf("group chat must block /close, got (%+v, %v)", ev, err)
	}
	for i, data := range []string{"cl:VRN-1401:confirm", "cl:cancel"} {
		if ev, err := groupRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(11 + i),
			CallbackQuery: &CallbackQuery{
				ID:      "cb-group",
				From:    BotUser{ID: 86481605},
				Message: &Message{MessageID: 21, Chat: Chat{ID: -100123, Type: "supergroup"}},
				Data:    data,
			},
		}); err != nil || ev != nil {
			t.Fatalf("group chat must block %q, got (%+v, %v)", data, ev, err)
		}
	}

	// 3. Multiple allowed users fail closed even in private chat.
	multiRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605", "999999"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	if ev, err := multiRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 20,
		Message:  &Message{MessageID: 30, From: &BotUser{ID: 86481605}, Chat: Chat{ID: 86481605, Type: "private"}, Text: "/close VRN-1401"},
	}); err != nil || ev != nil {
		t.Fatalf("multi-user config must block /close, got (%+v, %v)", ev, err)
	}

	answered, cleared := stats()
	if cleared != 0 || len(answered) != 4 {
		t.Fatalf("expected 0 clears and 4 callback refusal answers, got cleared=%d answered=%v", cleared, answered)
	}
}

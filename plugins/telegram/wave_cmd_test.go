package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vernier/pkg/pluginapi"
)

func TestWaveCommandSlashParsingAndMenu(t *testing.T) {
	if cmd := WaveBotCommand(); cmd.Command != WaveCommandName || strings.TrimSpace(cmd.Description) == "" {
		t.Fatalf("unexpected WaveBotCommand: %+v", cmd)
	}
	cfg := PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
		BotToken:             "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ_012345",
	}
	router := NewInboundRouter(cfg, nil)

	ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 1,
		Message: &Message{
			MessageID: 10,
			From:      &BotUser{ID: 86481605},
			Chat:      Chat{ID: 86481605, Type: "private"},
			Text:      "/wave",
		},
	})
	if err != nil || ev == nil || ev.Kind != KindCommand || ev.Command != WaveCommandName || ev.ChatType != "private" {
		t.Fatalf("RouteUpdate(/wave) = (%+v, %v)", ev, err)
	}

	evArg, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 2,
		Message: &Message{
			MessageID: 11,
			From:      &BotUser{ID: 86481605},
			Chat:      Chat{ID: 86481605, Type: "private"},
			Text:      "/wave@VernierBot armed",
		},
	})
	if err != nil || evArg == nil || evArg.Command != WaveCommandName || evArg.Text != "armed" {
		t.Fatalf("RouteUpdate(/wave@VernierBot armed) = (%+v, %v)", evArg, err)
	}
}

func TestWaveKeyboardFormatAndCallbackParsing(t *testing.T) {
	st := WaveControlState{
		Mode:         "armed",
		MaxParallel:  4,
		WaveBudget:   10,
		ActiveRuns:   2,
		PendingCards: 1,
	}
	kb := BuildWaveControlKeyboard(st)
	if kb == nil || len(kb.InlineKeyboard) != 3 {
		t.Fatalf("unexpected wave keyboard: %+v", kb)
	}
	if !strings.HasPrefix(kb.InlineKeyboard[0][0].Text, "• ") {
		t.Fatalf("expected active armed marker, got %q", kb.InlineKeyboard[0][0].Text)
	}
	for rIdx, row := range kb.InlineKeyboard {
		for cIdx, btn := range row {
			if len(btn.CallbackData) == 0 || len(btn.CallbackData) > maxCallbackDataBytes {
				t.Fatalf("button [%d][%d] invalid callback_data length: %q", rIdx, cIdx, btn.CallbackData)
			}
			if _, _, ok := ParseWaveCallback(btn.CallbackData); !ok {
				t.Fatalf("button [%d][%d] callback_data %q failed ParseWaveCallback", rIdx, cIdx, btn.CallbackData)
			}
		}
	}

	htmlText := FormatWaveControlHTML(WaveControlState{Mode: "suggest<script>", MaxParallel: 3, WaveBudget: 0, ActiveRuns: 1})
	for _, want := range []string{"suggest&lt;script&gt;", "<b>3</b>", "без лимита (∞)", "Активных запусков: <b>1</b>"} {
		if !strings.Contains(htmlText, want) {
			t.Fatalf("FormatWaveControlHTML missing %q:\n%s", want, htmlText)
		}
	}

	valid := []struct {
		raw, wantAct, wantVal string
	}{
		{"w:mode:armed", "mode", "armed"},
		{"w:mode:suggest", "mode", "suggest"},
		{"w:mode:paused", "mode", "paused"},
		{"w:parallel:dec", "parallel", "dec"},
		{"w:parallel:inc", "parallel", "inc"},
		{"w:parallel:8", "parallel", "8"},
		{"w:budget:dec", "budget", "dec"},
		{"w:budget:inc", "budget", "inc"},
		{"w:budget:unlim", "budget", "unlim"},
		{"w:budget:0", "budget", "0"},
		{"w:budget:25", "budget", "25"},
		{"w:refresh", "refresh", ""},
	}
	for _, tc := range valid {
		act, val, ok := ParseWaveCallback(tc.raw)
		if !ok || act != tc.wantAct || val != tc.wantVal {
			t.Fatalf("ParseWaveCallback(%q) = (%q,%q,%v), want (%q,%q,true)", tc.raw, act, val, ok, tc.wantAct, tc.wantVal)
		}
	}

	for _, bad := range []string{"", "w:", "w:mode:turbo", "w:parallel:0", "w:parallel:100", "w:budget:-1", "w:other:1", "c:1:approve"} {
		if act, val, ok := ParseWaveCallback(bad); ok {
			t.Fatalf("ParseWaveCallback(%q) unexpectedly succeeded: (%q,%q)", bad, act, val)
		}
	}
}

func TestWaveCallbackRoutingAndFailClosedPolicy(t *testing.T) {
	var mu sync.Mutex
	var answered []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			mu.Lock()
			answered = append(answered, body["text"].(string))
			mu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	defer srv.Close()

	bot, err := newBotClientWithBaseURL(srv.URL, "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ_012345", DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}

	// Authorized single-user private chat with AllowRemoteDecisions=true.
	router := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	router.deferCallbackAck = true

	ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-wave-1",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 44, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "w:mode:paused",
		},
	})
	if err != nil || ev == nil || ev.Kind != KindCommand || ev.Command != WaveCallbackCommandName || ev.Action != "mode" || ev.Text != "paused" || ev.CallbackQueryID != "cb-wave-1" {
		t.Fatalf("authorized wave callback = (%+v, %v)", ev, err)
	}

	// Fail-closed when AllowRemoteDecisions=false.
	disabledRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}, bot)
	evBlocked, err := disabledRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 11,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-wave-2",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 44, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "w:parallel:inc",
		},
	})
	if err != nil || evBlocked != nil {
		t.Fatalf("disabled remote decisions must block wave callback, got (%+v, %v)", evBlocked, err)
	}

	// Fail-closed in group chat even when AllowRemoteDecisions=true.
	groupRouter := NewInboundRouter(PluginConfig{
		ChatID:               "-100123",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	evGroup, err := groupRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 12,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-wave-3",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 45, Chat: Chat{ID: -100123, Type: "supergroup"}},
			Data:    "w:budget:dec",
		},
	})
	if err != nil || evGroup != nil {
		t.Fatalf("group chat must block wave callback, got (%+v, %v)", evGroup, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(answered) != 2 {
		t.Fatalf("expected 2 refusal callback answers, got %v", answered)
	}
}

func TestTelegramEditMessageRPCAndReplyMarkup(t *testing.T) {
	var mu sync.Mutex
	var calls []map[string]any
	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		body["_method"] = strings.TrimPrefix(r.URL.Path[strings.LastIndex(r.URL.Path, "/"):], "/")
		calls = append(calls, body)
		curMode := mode
		mu.Unlock()

		switch body["_method"] {
		case "setMyCommands":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		case "sendMessage":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 77, "chat": map[string]any{"id": 86481605, "type": "private"}}})
		case "editMessageText":
			switch curMode {
			case "not_modified":
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message is not modified: specified new message content and reply markup are exactly the same"})
			case "html_fallback":
				if body["parse_mode"] == "HTML" {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: can't parse entities: Unsupported start tag"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 77}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 77}})
			}
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		}
	}))
	defer srv.Close()

	token := "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ_012345"
	p, err := newPluginWithBaseURL(map[string]string{"bot_token": token}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.onInitialize(context.Background(), pluginapi.InitContext{
		Config: map[string]any{
			"chat_id":                "86481605",
			"allowed_user_ids":       []any{"86481605"},
			"redaction_mode":         RedactionSummary,
			"allow_remote_decisions": true,
			"poll_timeout_seconds":   25,
		},
		Secrets: map[string]string{"bot_token": token},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. chat/reply forwards optional Buttons as ReplyMarkup (used for /wave panel).
	buttons := [][]pluginapi.ChatButton{
		{{Label: "🟢 Armed", ActionData: "w:mode:armed"}, {Label: "⏸ Paused", ActionData: "w:mode:paused"}},
	}
	rawReply, _ := json.Marshal(pluginapi.ChatReplyParams{
		ChannelID: "86481605",
		Text:      "**Управление волной**",
		Format:    pluginapi.ChatFormatMarkdown,
		Buttons:   buttons,
	})
	if _, err := p.handleChatReply(context.Background(), rawReply); err != nil {
		t.Fatalf("handleChatReply with Buttons: %v", err)
	}

	// 2. chat/edit_message happy path.
	rawEdit, _ := json.Marshal(pluginapi.ChatEditMessageParams{
		ChannelID: "86481605",
		MessageID: "77",
		Text:      "**Стрим ответа Шефа**…",
		Format:    pluginapi.ChatFormatMarkdown,
		Buttons:   buttons,
	})
	res, err := p.handleChatEditMessage(context.Background(), rawEdit)
	if err != nil {
		t.Fatalf("handleChatEditMessage: %v", err)
	}
	editRes := res.(pluginapi.ChatEditMessageResult)
	if editRes.MessageID != "77" || !editRes.Edited {
		t.Fatalf("unexpected editRes: %+v", editRes)
	}

	// 3. chat/edit_message treats "message is not modified" as idempotent no-op.
	mu.Lock()
	mode = "not_modified"
	mu.Unlock()
	resNotMod, err := p.handleChatEditMessage(context.Background(), rawEdit)
	if err != nil {
		t.Fatalf("handleChatEditMessage not_modified: %v", err)
	}
	if resNotMod.(pluginapi.ChatEditMessageResult).Edited {
		t.Fatalf("expected Edited=false, got %+v", resNotMod)
	}

	// 4. chat/edit_message falls back to plain text on HTML parse error.
	mu.Lock()
	mode = "html_fallback"
	mu.Unlock()
	if _, err := p.handleChatEditMessage(context.Background(), rawEdit); err != nil {
		t.Fatalf("handleChatEditMessage html_fallback: %v", err)
	}

	// 5. Validation errors.
	for _, badJSON := range []string{
		`{"channel_id":"86481605","message_id":"0","text":"hi"}`,
		`{"channel_id":"86481605","message_id":"77","text":"  "}`,
		`{"channel_id":"86481605","message_id":"77","text":"hi","format":"html"}`,
		`{"channel_id":"86481605","message_id":"77","text":"hi","unknown":1}`,
	} {
		if _, err := p.handleChatEditMessage(context.Background(), json.RawMessage(badJSON)); err == nil {
			t.Fatalf("expected invalid params error for %s", badJSON)
		}
	}
}

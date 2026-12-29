package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestDefaultBotCommandsIncludesShow(t *testing.T) {
	cmds := DefaultBotCommands()
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		if !botCommandNameRe.MatchString(cmd.Command) || strings.TrimSpace(cmd.Description) == "" {
			t.Fatalf("invalid default bot command: %+v", cmd)
		}
		names = append(names, cmd.Command)
	}
	if !slices.Contains(names, ShowCommandName) {
		t.Fatalf("DefaultBotCommands missing %q (got %v)", ShowCommandName, names)
	}
	if cmd := ShowBotCommand(); cmd.Command != ShowCommandName || strings.TrimSpace(cmd.Description) == "" {
		t.Fatalf("unexpected ShowBotCommand: %+v", cmd)
	}
}

func TestShowSlashCommandParsing(t *testing.T) {
	cfg := PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}
	router := NewInboundRouter(cfg, nil)

	valid := []struct {
		id       int64
		chatType string
		text     string
		wantKey  string
	}{
		{1, "private", "/show VRN-1402", "VRN-1402"},
		{2, "private", "/show vrn-1402", "VRN-1402"},
		{3, "private", "/show@VernierBot VRN-42", "VRN-42"},
		{4, "group", "/SHOW   VRN-7  ", "VRN-7"},
	}
	for _, tc := range valid {
		ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: tc.id,
			Message: &Message{
				MessageID: tc.id + 100,
				From:      &BotUser{ID: 86481605},
				Chat:      Chat{ID: 86481605, Type: tc.chatType},
				Text:      tc.text,
			},
		})
		if err != nil || ev == nil {
			t.Fatalf("RouteUpdate(%q) = (%+v, %v), want event", tc.text, ev, err)
		}
		if ev.Kind != KindCommand || ev.Command != ShowCommandName || ev.TaskKey != tc.wantKey || ev.Text != "" || ev.ChatType != tc.chatType {
			t.Fatalf("RouteUpdate(%q) = %+v, want cmd=%q key=%q chatType=%q", tc.text, ev, ShowCommandName, tc.wantKey, tc.chatType)
		}
	}

	appCfg := cfg
	appCfg.TaskPrefix = "app"
	appRouter := NewInboundRouter(appCfg, nil)
	evApp, err := appRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 20,
		Message: &Message{
			MessageID: 120,
			From:      &BotUser{ID: 86481605},
			Chat:      Chat{ID: 86481605, Type: "private"},
			Text:      "/show app-77",
		},
	})
	if err != nil || evApp == nil || evApp.Command != ShowCommandName || evApp.TaskKey != "APP-77" {
		t.Fatalf("custom prefix /show = (%+v, %v), want APP-77", evApp, err)
	}
}

func TestShowInvalidKeyFailClosedHintWithoutDesk(t *testing.T) {
	type sentMsg struct {
		ChatID  string `json:"chat_id"`
		Text    string `json:"text"`
		ReplyTo int64  `json:"reply_to_message_id"`
	}
	var mu sync.Mutex
	var sent []sentMsg
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.NotFound(w, r)
			return
		}
		var req sentMsg
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode sendMessage: %v", err)
		}
		withMu(&mu, func() { sent = append(sent, req) })
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":9001}}`)
	}))
	defer srv.Close()

	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	router := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}, bot)

	invalid := []string{
		"/show",
		"/show   ",
		"/show@VernierBot",
		"/show invalid",
		"/show VRN-0",
		"/show 123-45",
		"/show APP-42",
		"/show VRN-1402 extra",
	}
	for i, text := range invalid {
		msgID := int64(200 + i)
		ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(1 + i),
			Message: &Message{
				MessageID: msgID,
				From:      &BotUser{ID: 86481605},
				Chat:      Chat{ID: 86481605, Type: "private"},
				Text:      text,
			},
		})
		if err != nil || ev != nil {
			t.Fatalf("RouteUpdate(%q) must fail closed without Desk event, got (%+v, %v)", text, ev, err)
		}
	}

	var got []sentMsg
	withMu(&mu, func() { got = append([]sentMsg(nil), sent...) })
	if len(got) != len(invalid) {
		t.Fatalf("sent %d hints, want %d (%+v)", len(got), len(invalid), got)
	}
	wantHint := "Укажите ключ задачи: /show VRN-N"
	for i, m := range got {
		if m.ChatID != "86481605" || m.ReplyTo != int64(200+i) || m.Text != wantHint {
			t.Fatalf("hint[%d] for %q = %+v, want text=%q replyTo=%d", i, invalid[i], m, wantHint, 200+i)
		}
	}

	// Custom task prefix is reflected in the fail-closed hint.
	withMu(&mu, func() { sent = nil })
	appRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
		TaskPrefix:           "APP",
	}, bot)
	for i, text := range []string{"/show", "/show VRN-1"} {
		ev, err := appRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(100 + i),
			Message: &Message{
				MessageID: int64(300 + i),
				From:      &BotUser{ID: 86481605},
				Chat:      Chat{ID: 86481605, Type: "private"},
				Text:      text,
			},
		})
		if err != nil || ev != nil {
			t.Fatalf("custom prefix RouteUpdate(%q) = (%+v, %v), want nil", text, ev, err)
		}
	}
	withMu(&mu, func() { got = append([]sentMsg(nil), sent...) })
	if len(got) != 2 || got[0].Text != "Укажите ключ задачи: /show APP-N" || got[1].Text != "Укажите ключ задачи: /show APP-N" {
		t.Fatalf("unexpected custom prefix hints: %+v", got)
	}

	// Unauthorized user receives no hint and produces no Desk event.
	withMu(&mu, func() { sent = nil })
	if ev, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 500,
		Message: &Message{
			MessageID: 600,
			From:      &BotUser{ID: 999999},
			Chat:      Chat{ID: 86481605, Type: "private"},
			Text:      "/show",
		},
	}); err != nil || ev != nil {
		t.Fatalf("unauthorized /show = (%+v, %v), want nil", ev, err)
	}
	withMu(&mu, func() { got = append([]sentMsg(nil), sent...) })
	if len(got) != 0 {
		t.Fatalf("unauthorized user must not receive hint, got %+v", got)
	}
}

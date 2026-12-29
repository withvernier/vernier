package telegram

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/pkg/pluginapi"
)

func TestChatInteractiveManifestCapability(t *testing.T) {
	diskBytes, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	diskManifest, err := pluginapi.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("ParseManifest(disk): %v", err)
	}
	embedManifest, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	for name, m := range map[string]pluginapi.Manifest{"disk": diskManifest, "embed": embedManifest} {
		for _, want := range []pluginapi.Capability{"notify.send", "signal.telegram", pluginapi.CapabilityChatInteractive} {
			if !slices.Contains(m.Capabilities, want) {
				t.Fatalf("%s manifest missing capability %q: got %v", name, want, m.Capabilities)
			}
		}
	}
}

func TestChatInteractiveMarkdownToHTMLAndEscaping(t *testing.T) {
	plainOut, plainMode, err := RenderChatTextToTelegram("a < b & **literal**", pluginapi.ChatFormatPlain)
	if err != nil || plainMode != "" || plainOut != "a < b & **literal**" {
		t.Fatalf("plain render = (%q, %q, %v)", plainOut, plainMode, err)
	}
	if _, mode, err := RenderChatTextToTelegram("default plain", ""); err != nil || mode != "" {
		t.Fatalf("empty format must default to plain, got mode=%q err=%v", mode, err)
	}
	if _, _, err := RenderChatTextToTelegram("<b>bad</b>", pluginapi.ChatTextFormat("html")); !errors.Is(err, pluginapi.ErrInvalidChatInteractive) {
		t.Fatalf("html format must be rejected, got %v", err)
	}

	md := strings.Join([]string{
		"## Статус VRN-1362 & <script>alert(1)</script>",
		"Текст с **жирным**, __подчёркнутым__, *курсивом*, ~~зачёркнутым~~ и snake_case_name.",
		"Инлайн `a < b && **raw**` и [безопасная](https://vernier.example/r?a=1&b=2) + [xss](javascript:alert(1)).",
		"> Цитата с <b>raw html</b>",
		"```go",
		"if a < b && **not_bold** {",
		"}",
		"```",
	}, "\n")
	rendered, mode, err := RenderChatTextToTelegram(md, pluginapi.ChatFormatMarkdown)
	if err != nil || mode != ParseModeHTML {
		t.Fatalf("markdown render failed: mode=%q err=%v", mode, err)
	}
	for _, want := range []string{
		"<b>Статус VRN-1362 &amp; &lt;script&gt;alert(1)&lt;/script&gt;</b>",
		"<b>жирным</b>",
		"<b>подчёркнутым</b>",
		"<i>курсивом</i>",
		"<s>зачёркнутым</s>",
		"snake_case_name",
		"<code>a &lt; b &amp;&amp; **raw**</code>",
		`<a href="https://vernier.example/r?a=1&amp;b=2">безопасная</a>`,
		"[xss](javascript:alert(1))",
		"<blockquote>Цитата с &lt;b&gt;raw html&lt;/b&gt;</blockquote>",
		"<pre><code>if a &lt; b &amp;&amp; **not_bold** {\n}</code></pre>",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered HTML missing %q\nfull output:\n%s", want, rendered)
		}
	}
	for _, forbidden := range []string{"<script>", `href="javascript:`, "<b>raw html</b>"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("rendered HTML leaked forbidden %q\nfull output:\n%s", forbidden, rendered)
		}
	}
	if unclosed := RenderMarkdownToTelegramHTML("```\nx < y"); unclosed != "<pre><code>x &lt; y</code></pre>" {
		t.Fatalf("unclosed fenced code block = %q", unclosed)
	}
}

func TestChatInteractiveButtonsConversion(t *testing.T) {
	if kb, err := ConvertChatButtonsToTelegramMarkup(nil); err != nil || kb != nil {
		t.Fatalf("nil buttons = (%+v, %v), want (nil, nil)", kb, err)
	}
	rows := [][]pluginapi.ChatButton{
		{
			{Label: "✅ Принять", ActionData: "vrn:d:rev-1:2:approve", Style: pluginapi.ChatButtonStylePrimary},
			{Label: "↩ Вернуть", ActionData: "vrn:d:rev-1:2:return", Style: pluginapi.ChatButtonStyleDanger},
		},
		{{Label: "Обновить", ActionData: "w:refresh", Style: pluginapi.ChatButtonStyleSecondary}},
	}
	kb, err := ConvertChatButtonsToTelegramMarkup(rows)
	if err != nil || kb == nil || len(kb.InlineKeyboard) != 2 {
		t.Fatalf("ConvertChatButtonsToTelegramMarkup = (%+v, %v)", kb, err)
	}
	if kb.InlineKeyboard[0][0].Text != "✅ Принять" || kb.InlineKeyboard[0][0].CallbackData != "vrn:d:rev-1:2:approve" {
		t.Fatalf("unexpected row[0][0]: %+v", kb.InlineKeyboard[0][0])
	}
	if kb.InlineKeyboard[1][0].Text != "Обновить" || kb.InlineKeyboard[1][0].CallbackData != "w:refresh" {
		t.Fatalf("unexpected row[1][0]: %+v", kb.InlineKeyboard[1][0])
	}
	if _, err := ConvertChatButtonsToTelegramMarkup([][]pluginapi.ChatButton{{{Label: "Big", ActionData: strings.Repeat("a", 65)}}}); !errors.Is(err, pluginapi.ErrInvalidChatInteractive) {
		t.Fatalf("expected invalid error for >64B action_data, got %v", err)
	}
	if _, err := ConvertChatButtonsToTelegramMarkup([][]pluginapi.ChatButton{{{Label: "Bad", ActionData: "ok", Style: "neon"}}}); !errors.Is(err, pluginapi.ErrInvalidChatInteractive) {
		t.Fatalf("expected invalid error for unknown style, got %v", err)
	}
}

func TestChatInteractiveEventMappingAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		in        InboundEvent
		rawAction string
		replyTo   int64
		wantKind  pluginapi.ChatInboundEventKind
		wantScope pluginapi.ChatChannelScope
	}{
		{"message", InboundEvent{Kind: KindCoordinatorChat, UpdateID: 10, MessageID: 100, UserID: testUserID, ChatID: testChatID, ChatType: "private", Text: "Привет"}, "", 0, pluginapi.ChatEventKindMessage, pluginapi.ChatChannelScopePrivate},
		{"command", InboundEvent{Kind: KindCommand, UpdateID: 11, MessageID: 101, UserID: testUserID, ChatID: "-100500", ChatType: "supergroup", Command: "status"}, "", 0, pluginapi.ChatEventKindCommand, pluginapi.ChatChannelScopeGroup},
		{"task_prompt", InboundEvent{Kind: KindTaskPrompt, UpdateID: 12, MessageID: 102, UserID: testUserID, ChatID: testChatID, ChatType: "private", Command: "task", Text: "Сделать R2"}, "", 0, pluginapi.ChatEventKindCommand, pluginapi.ChatChannelScopePrivate},
		{"decision_callback", InboundEvent{Kind: KindDecisionCallback, UpdateID: 13, MessageID: 103, CallbackQueryID: "cb-13", UserID: testUserID, ChatID: testChatID, ChatType: "private", TaskKey: "VRN-1362", ReviewID: "3768", Rev: 5, Action: "return", AwaitingReason: true}, "vrn:d:3768:5:return", 0, pluginapi.ChatEventKindDecision, pluginapi.ChatChannelScopePrivate},
		{"question_callback", InboundEvent{Kind: KindQuestionCallback, UpdateID: 14, MessageID: 104, CallbackQueryID: "cb-14", UserID: testUserID, ChatID: testChatID, ChatType: "private", TaskKey: "VRN-1362", QuestionID: "42", Action: "q:42:2", Command: questionAnswerCommand, Text: "q:42:2"}, "q:42:2", 0, pluginapi.ChatEventKindAction, pluginapi.ChatChannelScopePrivate},
		{"card_action_callback", InboundEvent{Kind: KindCommand, UpdateID: 15, MessageID: 105, CallbackQueryID: "cb-15", UserID: testUserID, ChatID: testChatID, ChatType: "private", ReviewID: "55", Command: "decide_card", Action: "approve", Text: "approve"}, "c:55:approve", 0, pluginapi.ChatEventKindAction, pluginapi.ChatChannelScopePrivate},
		{"reply", InboundEvent{Kind: KindReply, UpdateID: 16, MessageID: 106, UserID: testUserID, ChatID: testChatID, ChatType: "private", TaskKey: "VRN-1362", QuestionID: "42", Text: "Вариант 2"}, "", 500, pluginapi.ChatEventKindReply, pluginapi.ChatChannelScopePrivate},
		{"return_reason_input", InboundEvent{Kind: KindReturnReason, UpdateID: 17, MessageID: 107, UserID: testUserID, ChatID: testChatID, ChatType: "private", TaskKey: "VRN-1362", ReviewID: "3768", Rev: 5, Text: "Нужны тесты"}, "", 501, pluginapi.ChatEventKindInput, pluginapi.ChatChannelScopePrivate},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatEv, err := inboundEventToChatEvent(tc.in, tc.rawAction, tc.replyTo, now)
			if err != nil {
				t.Fatalf("inboundEventToChatEvent: %v", err)
			}
			if chatEv.Kind != tc.wantKind || chatEv.ChannelScope != tc.wantScope {
				t.Fatalf("got kind=%q scope=%q, want kind=%q scope=%q", chatEv.Kind, chatEv.ChannelScope, tc.wantKind, tc.wantScope)
			}
			if err := chatEv.Validate(); err != nil {
				t.Fatalf("ChatInboundEvent.Validate: %v", err)
			}
			roundTrip, err := ChatEventToInboundEvent(chatEv)
			if err != nil {
				t.Fatalf("ChatEventToInboundEvent: %v", err)
			}
			if roundTrip.Kind != tc.in.Kind || roundTrip.UpdateID != tc.in.UpdateID || roundTrip.UserID != tc.in.UserID || roundTrip.ChatID != tc.in.ChatID {
				t.Fatalf("round-trip mismatch: got %+v, want %+v", roundTrip, tc.in)
			}
		})
	}
	if _, err := InboundEventToChatEvent(InboundEvent{Kind: "unknown", UpdateID: 1, UserID: testUserID, ChatID: testChatID}); !errors.Is(err, pluginapi.ErrInvalidChatInteractive) {
		t.Fatalf("unknown inbound kind must fail validation, got %v", err)
	}
	if _, err := ChatEventToInboundEvent(pluginapi.ChatInboundEvent{Kind: pluginapi.ChatEventKindDecision}); !errors.Is(err, pluginapi.ErrInvalidChatInteractive) {
		t.Fatalf("invalid ChatInboundEvent must fail conversion, got %v", err)
	}
}

type chatMockTelegram struct {
	srv             *httptest.Server
	mu              sync.Mutex
	reqs            []chatMockReq
	nextMsgID       int64
	editNotModified bool
	updatesJSON     string
}

type chatMockReq struct {
	Method string
	Body   map[string]any
}

func newChatMockTelegram(t *testing.T) *chatMockTelegram {
	t.Helper()
	m := &chatMockTelegram{nextMsgID: 800, updatesJSON: `[]`}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]
		m.mu.Lock()
		m.reqs = append(m.reqs, chatMockReq{Method: method, Body: body})
		notMod, updPayload := m.editNotModified, m.updatesJSON
		m.mu.Unlock()
		switch method {
		case "setMyCommands", "sendChatAction", "answerCallbackQuery":
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case "editMessageReplyMarkup":
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		case "sendMessage":
			m.mu.Lock()
			m.nextMsgID++
			id := m.nextMsgID
			m.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":700001,"type":"private"}}}`, id)
		case "editMessageText":
			if notMod {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case "getUpdates":
			_, _ = io.WriteString(w, `{"ok":true,"result":`+updPayload+`}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func TestChatInteractiveHandlersReplyEditAndTyping(t *testing.T) {
	mock := newChatMockTelegram(t)
	p, err := newPluginWithBaseURL(nil, mock.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})

	replyRaw, _ := json.Marshal(pluginapi.ChatReplyParams{
		ChannelID: testChatID, ReplyToMessageID: "42", Text: "**VRN-1362** готов <check>",
		Format:            pluginapi.ChatFormatMarkdown,
		Buttons:           [][]pluginapi.ChatButton{{{Label: "Принять", ActionData: "vrn:d:rev9:3:approve", Style: pluginapi.ChatButtonStylePrimary}}},
		AwaitingInputKind: "return_reason", CorrelationID: "VRN-1362", ReviewID: "rev9", Rev: 3,
	})
	replyAny, err := p.handleChatReply(t.Context(), replyRaw)
	if err != nil || !replyAny.(pluginapi.ChatReplyResult).Delivered || replyAny.(pluginapi.ChatReplyResult).MessageID != "801" {
		t.Fatalf("handleChatReply = (%+v, %v)", replyAny, err)
	}

	editRaw, _ := json.Marshal(pluginapi.ChatEditMessageParams{
		ChannelID: testChatID, MessageID: "801", Text: "Обновлено `ok`", Format: pluginapi.ChatFormatMarkdown,
		Buttons: [][]pluginapi.ChatButton{{{Label: "Повторить", ActionData: "custom:retry"}}},
	})
	if editAny, err := p.handleChatEditMessage(t.Context(), editRaw); err != nil || !editAny.(pluginapi.ChatEditMessageResult).Edited {
		t.Fatalf("handleChatEditMessage(modified) = (%+v, %v)", editAny, err)
	}
	mock.mu.Lock()
	mock.editNotModified = true
	mock.mu.Unlock()
	if editAny2, err := p.handleChatEditMessage(t.Context(), editRaw); err != nil || editAny2.(pluginapi.ChatEditMessageResult).Edited {
		t.Fatalf("handleChatEditMessage(not_modified) = (%+v, %v)", editAny2, err)
	}

	typingRaw, _ := json.Marshal(pluginapi.ChatTypingParams{ChannelID: testChatID})
	if typingAny, err := p.handleChatTyping(t.Context(), typingRaw); err != nil || !typingAny.(pluginapi.ChatTypingResult).OK {
		t.Fatalf("handleChatTyping = (%+v, %v)", typingAny, err)
	}

	badReply, _ := json.Marshal(pluginapi.ChatReplyParams{ChannelID: "999999", Text: "hi"})
	if _, err := p.handleChatReply(t.Context(), badReply); err == nil {
		t.Fatal("chat/reply with wrong channel_id must fail")
	}
	badTyping, _ := json.Marshal(pluginapi.ChatTypingParams{ChannelID: "999999"})
	if _, err := p.handleChatTyping(t.Context(), badTyping); err == nil {
		t.Fatal("chat/typing with wrong channel_id must fail")
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	var sawSendHTML, sawTyping bool
	for _, r := range mock.reqs {
		if r.Method == "sendMessage" && r.Body["parse_mode"] == ParseModeHTML && strings.Contains(fmt.Sprint(r.Body["text"]), "<b>VRN-1362</b> готов &lt;check&gt;") {
			sawSendHTML = true
		}
		if r.Method == "sendChatAction" && r.Body["action"] == ChatActionTyping {
			sawTyping = true
		}
	}
	if !sawSendHTML || !sawTyping {
		t.Fatalf("missing Telegram calls: sendHTML=%v typing=%v", sawSendHTML, sawTyping)
	}
}

func TestChatInteractiveHandlersPollAndAckAction(t *testing.T) {
	mock := newChatMockTelegram(t)
	p, err := newPluginWithBaseURL(nil, mock.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})

	replyRaw, _ := json.Marshal(pluginapi.ChatReplyParams{
		ChannelID: testChatID, Text: "Укажите причину", AwaitingInputKind: "return_reason", CorrelationID: "VRN-1362", ReviewID: "rev9", Rev: 3,
	})
	if _, err := p.handleChatReply(t.Context(), replyRaw); err != nil {
		t.Fatalf("handleChatReply: %v", err)
	}

	mock.mu.Lock()
	mock.updatesJSON = `[
		{"update_id":100,"message":{"message_id":901,"date":1766872800,"from":{"id":700001},"chat":{"id":700001,"type":"private"},"text":"Нужно поправить тест","reply_to_message":{"message_id":801,"chat":{"id":700001,"type":"private"}}}},
		{"update_id":101,"callback_query":{"id":"cb-101","from":{"id":700001},"message":{"message_id":801,"date":1766872805,"chat":{"id":700001,"type":"private"}},"data":"custom:retry"}}
	]`
	mock.mu.Unlock()

	poll1Raw, _ := json.Marshal(pluginapi.ChatPollOnceParams{TimeoutSeconds: 0, Limit: 1})
	poll1Any, err := p.handleChatPollOnce(t.Context(), poll1Raw)
	if err != nil {
		t.Fatalf("handleChatPollOnce(1): %v", err)
	}
	poll1 := poll1Any.(pluginapi.ChatPollOnceResult)
	if len(poll1.Events) != 1 || poll1.NextCursor != "101" || poll1.Events[0].Kind != pluginapi.ChatEventKindInput || poll1.Events[0].ReviewID != "rev9" || poll1.Events[0].ReplyToMessageID != "801" {
		t.Fatalf("unexpected poll1: %+v", poll1)
	}

	poll2Raw, _ := json.Marshal(pluginapi.ChatPollOnceParams{Cursor: poll1.NextCursor, TimeoutSeconds: 0, Limit: 10})
	poll2Any, err := p.handleChatPollOnce(t.Context(), poll2Raw)
	if err != nil {
		t.Fatalf("handleChatPollOnce(2): %v", err)
	}
	poll2 := poll2Any.(pluginapi.ChatPollOnceResult)
	if len(poll2.Events) != 1 || poll2.Events[0].Kind != pluginapi.ChatEventKindAction || poll2.Events[0].ActionData != "custom:retry" || poll2.NextCursor != "102" {
		t.Fatalf("unexpected poll2: %+v", poll2)
	}

	ackRaw, _ := json.Marshal(pluginapi.ChatAckActionParams{
		ActionEventID: "cb-101", MessageID: "801", DecisionKey: "custom:retry:801", Accepted: true, AckText: "Принято",
	})
	if ackAny, err := p.handleChatAckAction(t.Context(), ackRaw); err != nil || !ackAny.(pluginapi.ChatAckActionResult).OK {
		t.Fatalf("handleChatAckAction = (%+v, %v)", ackAny, err)
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	var sawAck, sawClear bool
	for _, r := range mock.reqs {
		if r.Method == "answerCallbackQuery" && r.Body["callback_query_id"] == "cb-101" && r.Body["text"] == "Принято" {
			sawAck = true
		}
		if r.Method == "editMessageReplyMarkup" {
			sawClear = true
		}
	}
	if !sawAck || !sawClear {
		t.Fatalf("missing ack calls: ack=%v clear=%v", sawAck, sawClear)
	}
}

func TestChatInteractiveDualModeNDJSONParity(t *testing.T) {
	var mu sync.Mutex
	pollCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/setMyCommands"),
			strings.HasSuffix(r.URL.Path, "/sendChatAction"),
			strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"),
			strings.HasSuffix(r.URL.Path, "/editMessageText"):
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":910,"chat":{"id":700001,"type":"private"}}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			pollCalls++
			n := pollCalls
			mu.Unlock()
			if n == 1 {
				_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":200,"message":{"message_id":301,"from":{"id":700001},"chat":{"id":700001,"type":"private"},"text":"/status"}}]}`)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":200,"message":{"message_id":301,"from":{"id":700001},"chat":{"id":700001,"type":"private"},"text":"/status"}},{"update_id":201,"callback_query":{"id":"cb-201","from":{"id":700001},"message":{"message_id":910,"chat":{"id":700001,"type":"private"}},"data":"vrn:d:rev7:4:approve"}}]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin, err := newPluginWithBaseURL(map[string]string{"bot_token": testBotToken}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	requests := []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-telegram","config":{"chat_id":"%s","allowed_user_ids":["%s"],"allow_remote_decisions":true}}}`, testChatID, testUserID),
		`{"jsonrpc":"2.0","id":2,"method":"chat/poll_once","params":{"timeout_seconds":0}}`,
		`{"jsonrpc":"2.0","id":3,"method":"chat/poll_once","params":{"timeout_seconds":0}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"chat/reply","params":{"channel_id":"%s","text":"**chat** ok","format":"markdown"}}`, testChatID),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"chat/edit_message","params":{"channel_id":"%s","message_id":"910","text":"edited","format":"plain"}}`, testChatID),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":8,"method":"chat/typing","params":{"channel_id":"%s"}}`, testChatID),
		`{"jsonrpc":"2.0","id":9,"method":"chat/ack_action","params":{"action_event_id":"cb-201","message_id":"910","decision_key":"rev7:4","accepted":true,"ack_text":"OK"}}`,
		`{"jsonrpc":"2.0","id":11,"method":"telegram/poll_once","params":{"timeout_seconds":0}}`,
		`{"jsonrpc":"2.0","id":12,"method":"telegram/reply","params":{"text":"removed"}}`,
		`{"jsonrpc":"2.0","id":13,"method":"telegram/chat_action","params":{"action":"typing"}}`,
		`{"jsonrpc":"2.0","id":14,"method":"telegram/ack_callback","params":{"callback_query_id":"cb-201","accepted":true}}`,
		`{"jsonrpc":"2.0","id":15,"method":"telegram/edit_message","params":{"message_id":910,"text":"removed"}}`,
		`{"jsonrpc":"2.0","id":10,"method":"plugin/shutdown"}`,
	}
	legacyIDs := map[string]bool{"11": true, "12": true, "13": true, "14": true, "15": true}

	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- plugin.Server().Serve(context.Background(), reqR, respW); _ = respW.Close() }()

	reader := bufio.NewReader(respR)
	responses := make(map[string]pluginapi.Response, len(requests))
	for _, line := range requests {
		if _, err := io.WriteString(reqW, line+"\n"); err != nil {
			t.Fatalf("write: %v", err)
		}
		frame, err := pluginapi.ReadFrame(reader, pluginapi.DefaultMaxFrameBytes)
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(frame, &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		id := string(resp.ID)
		if legacyIDs[id] {
			if resp.Error == nil || resp.Error.Code != pluginapi.ErrCodeMethodNotFound {
				t.Fatalf("legacy rpc id=%s expected method_not_found, got result=%s err=%v", id, string(resp.Result), resp.Error)
			}
		} else if resp.Error != nil {
			t.Fatalf("rpc id=%s error: %v", id, resp.Error)
		}
		responses[id] = resp
	}
	_ = reqW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}

	var chatPoll1 pluginapi.ChatPollOnceResult
	if err := json.Unmarshal(responses["2"].Result, &chatPoll1); err != nil || len(chatPoll1.Events) != 1 || chatPoll1.Events[0].Command != "status" || chatPoll1.NextCursor != "201" {
		t.Fatalf("first chat poll result = %s", string(responses["2"].Result))
	}
	var chatPoll pluginapi.ChatPollOnceResult
	if err := json.Unmarshal(responses["3"].Result, &chatPoll); err != nil || len(chatPoll.Events) != 1 || chatPoll.Events[0].Kind != pluginapi.ChatEventKindDecision || chatPoll.Events[0].Decision != pluginapi.ChatDecisionApprove || chatPoll.NextCursor != "202" {
		t.Fatalf("chat poll result = %s", string(responses["3"].Result))
	}
	var chatReply pluginapi.ChatReplyResult
	if err := json.Unmarshal(responses["5"].Result, &chatReply); err != nil || !chatReply.Delivered || chatReply.MessageID != "910" {
		t.Fatalf("chat/reply result = %s", string(responses["5"].Result))
	}
	var chatEdit pluginapi.ChatEditMessageResult
	if err := json.Unmarshal(responses["6"].Result, &chatEdit); err != nil || !chatEdit.Edited || chatEdit.MessageID != "910" {
		t.Fatalf("chat/edit_message result = %s", string(responses["6"].Result))
	}
}

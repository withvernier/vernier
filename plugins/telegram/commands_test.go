package telegram

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

type capturedSendMsg struct {
	Text             string                `json:"text"`
	ParseMode        string                `json:"parse_mode"`
	ReplyToMessageID int64                 `json:"reply_to_message_id"`
	ReplyMarkup      *InlineKeyboardMarkup `json:"reply_markup"`
}

func newNotifyCaptureServer(t *testing.T, rejectHTML func() bool, msgID int64) (*httptest.Server, func() []capturedSendMsg) {
	t.Helper()
	var mu sync.Mutex
	var reqs []capturedSendMsg
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/setMyCommands") {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.NotFound(w, r)
			return
		}
		var b capturedSendMsg
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Errorf("decode sendMessage: %v", err)
		}
		mu.Lock()
		reqs = append(reqs, b)
		mu.Unlock()
		if rejectHTML != nil && rejectHTML() && b.ParseMode == ParseModeHTML {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: Unsupported start tag"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":700001,"type":"private"}}}`, msgID)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []capturedSendMsg {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedSendMsg(nil), reqs...)
	}
}

func TestOnInitializeRegistersSetMyCommandsBestEffort(t *testing.T) {
	var mu sync.Mutex
	var registered []BotCommand
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/setMyCommands") {
			http.NotFound(w, r)
			return
		}
		var body struct{ Commands []BotCommand `json:"commands"` }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode setMyCommands: %v", err)
		}
		mu.Lock(); registered = body.Commands; mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}))
	defer okSrv.Close()
	p, err := newPluginWithBaseURL(nil, okSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}})
	mu.Lock(); got := append([]BotCommand(nil), registered...); mu.Unlock()
	want := []string{"status", "pending", "wave", "merge", "reload", "developer", "task", "watch", "unwatch", "stop", "pause", "resume", "help"}
	if len(got) != len(want) {
		t.Fatalf("registered %d commands (%+v), want %d", len(got), got, len(want))
	}
	for i, name := range want {
		if got[i].Command != name || strings.TrimSpace(got[i].Description) == "" {
			t.Fatalf("command[%d] = %+v, want command=%q with description", i, got[i], name)
		}
	}
	// Best-effort: failing setMyCommands must NEVER fail onInitialize.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":500,"description":"temporary failure"}`)
	}))
	defer failSrv.Close()
	pFail, err := newPluginWithBaseURL(nil, failSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, pFail, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}})
	bot, err := newBotClientWithBaseURL(okSrv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := bot.SetMyCommands(t.Context(), nil); err == nil {
		t.Fatal("expected error for empty commands slice")
	}
	if err := bot.SetMyCommands(t.Context(), []BotCommand{{Command: "BAD CMD!", Description: "x"}}); err == nil {
		t.Fatal("expected error for invalid command name")
	}
}

func TestTelegramChatActionRPCAndTokenScrubbing(t *testing.T) {
	var mu sync.Mutex
	var actions []map[string]string
	failNext := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/setMyCommands") {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/sendChatAction") {
			http.NotFound(w, r)
			return
		}
		mu.Lock(); shouldFail := failNext; mu.Unlock()
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":500,"description":"upstream error for bot%s"}`, testBotToken)
			return
		}
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode sendChatAction: %v", err)
		}
		mu.Lock(); actions = append(actions, req); mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	plugin, err := newPluginWithBaseURL(map[string]string{"bot_token": testBotToken}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- plugin.Server().Serve(context.Background(), reqR, respW); _ = respW.Close() }()
	reader := bufio.NewReader(respR)
	call := func(line string) pluginapi.Response {
		t.Helper()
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
		return resp
	}
	initReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-telegram","config":{"chat_id":"%s","allowed_user_ids":["%s"]}}}`, testChatID, testUserID)
	if r := call(initReq); r.Error != nil {
		t.Fatalf("initialize failed: %+v", r.Error)
	}
	if r := call(`{"jsonrpc":"2.0","id":2,"method":"telegram/chat_action","params":{"action":"typing"}}`); r.Error != nil {
		t.Fatalf("chat_action typing failed: %+v", r.Error)
	}
	if r := call(`{"jsonrpc":"2.0","id":3,"method":"telegram/chat_action"}`); r.Error != nil {
		t.Fatalf("chat_action default failed: %+v", r.Error)
	}
	if r := call(`{"jsonrpc":"2.0","id":4,"method":"telegram/chat_action","params":{"action":"dance"}}`); r.Error == nil {
		t.Fatal("expected invalid params error for unsupported action")
	}
	mu.Lock()
	failNext = true
	mu.Unlock()
	rErr := call(`{"jsonrpc":"2.0","id":5,"method":"telegram/chat_action","params":{"action":"typing"}}`)
	if rErr.Error == nil || strings.Contains(rErr.Error.Message, testBotToken) {
		t.Fatalf("expected scrubbed error on 500, got %+v", rErr.Error)
	}
	srv.Close()
	rNet := call(`{"jsonrpc":"2.0","id":6,"method":"telegram/chat_action","params":{"action":"typing"}}`)
	if rNet.Error == nil || strings.Contains(rNet.Error.Message, testBotToken) {
		t.Fatalf("expected scrubbed error on network failure, got %+v", rNet.Error)
	}
	_ = call(`{"jsonrpc":"2.0","id":7,"method":"plugin/shutdown"}`)
	_ = reqW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 2 {
		t.Fatalf("got %d sendChatAction requests, want 2", len(actions))
	}
	for i, a := range actions {
		if a["chat_id"] != testChatID || a["action"] != ChatActionTyping {
			t.Fatalf("action[%d] = %+v, want chat_id=%s action=typing", i, a, testChatID)
		}
	}
}

func TestExtendedSlashCommands(t *testing.T) {
	router := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, RedactionMode: RedactionSummary}, nil)
	cases := []struct{ text, want string }{
		{"/start", "start"}, {"/start@WithVernierBot", "start"}, {"/help", "help"}, {"/HELP@WithVernierBot", "help"},
		{"/pending", "pending"}, {"/pending@WithVernierBot", "pending"}, {"/pause", "pause"}, {"/pause@WithVernierBot", "pause"},
		{"/resume", "resume"}, {"/resume@WithVernierBot", "resume"}, {"/status@WithVernierBot", "status"},
	}
	for i, tc := range cases {
		ev, err := router.RouteUpdate(t.Context(), makeUserMsg(int64(i+1), int64(100+i), "private", tc.text, nil))
		if err != nil || ev == nil {
			t.Fatalf("RouteUpdate(%q) = ev=%+v err=%v", tc.text, ev, err)
		}
		if ev.Kind != KindCommand || ev.Command != tc.want {
			t.Fatalf("RouteUpdate(%q) = kind=%q cmd=%q, want kind=%q cmd=%q", tc.text, ev.Kind, ev.Command, KindCommand, tc.want)
		}
	}
	ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 99, Message: &Message{MessageID: 999, From: &BotUser{ID: 888888}, Chat: Chat{ID: 700001, Type: "private"}, Text: "/pause@WithVernierBot"}})
	if err != nil || ev != nil {
		t.Fatalf("unauthorized /pause must be dropped: ev=%+v err=%v", ev, err)
	}
}

func TestSplitMessageChunksAndMultiMessageSend(t *testing.T) {
	if got := SplitMessageChunks("   \n\t ", 3500); len(got) != 0 {
		t.Fatalf("blank text should yield nil chunks, got %v", got)
	}

	// Build a >7200 rune Cyrillic message with paragraph breaks.
	para := strings.Repeat("Сводка статуса задачи Vernier. ", 60) // ~1860 runes
	longText := para + "\n" + para + "\n" + para + "\n" + para
	chunks := SplitMessageChunks(longText, maxMessageRunes)
	if len(chunks) < 3 {
		t.Fatalf("expected >=3 chunks for %d runes, got %d", utf8.RuneCountInString(longText), len(chunks))
	}
	for i, ch := range chunks {
		if n := utf8.RuneCountInString(ch); n == 0 || n > maxMessageRunes {
			t.Fatalf("chunk[%d] rune count = %d, want 1..%d", i, n, maxMessageRunes)
		}
	}
	joined := strings.Join(chunks, " ")
	if !strings.HasPrefix(joined, "Сводка статуса") || !strings.HasSuffix(joined, "Vernier.") {
		t.Fatalf("chunking dropped text boundaries")
	}

	// Single unbroken token > 3500 runes must hard-split without losing any rune.
	unbroken := strings.Repeat("Я", 7050)
	hardChunks := SplitMessageChunks(unbroken, maxMessageRunes)
	if len(hardChunks) != 3 || utf8.RuneCountInString(strings.Join(hardChunks, "")) != 7050 {
		t.Fatalf("unbroken chunks len=%d total=%d, want 3 / 7050", len(hardChunks), utf8.RuneCountInString(strings.Join(hardChunks, "")))
	}

	// Verify BotClient.SendMessage sends sequential chunks with reply_to on first and reply_markup on last.
	var mu sync.Mutex
	var sent []capturedSendMsg
	nextID := int64(500)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.NotFound(w, r)
			return
		}
		var p capturedSendMsg
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode sendMessage: %v", err)
		}
		mu.Lock()
		nextID++
		id := nextID
		sent = append(sent, p)
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":700001,"type":"private"}}}`, id)
	}))
	defer srv.Close()
	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	lastID, err := bot.SendMessage(t.Context(), SendMessageParams{ChatID: testChatID, Text: longText, ReplyToMessageID: 42, ReplyMarkup: BuildDecisionKeyboard("rev-9", 2, "")})
	if err != nil {
		t.Fatalf("SendMessage(longText): %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != len(chunks) {
		t.Fatalf("sent %d requests, want %d", len(sent), len(chunks))
	}
	if lastID != 500+int64(len(chunks)) {
		t.Fatalf("lastID = %d, want %d", lastID, 500+int64(len(chunks)))
	}
	if sent[0].ReplyToMessageID != 42 || sent[0].ReplyMarkup != nil {
		t.Fatalf("first chunk reply_to/markup mismatch: %+v", sent[0])
	}
	if last := sent[len(sent)-1]; last.ReplyToMessageID != 0 || last.ReplyMarkup == nil {
		t.Fatalf("last chunk reply_to/markup mismatch: %+v", last)
	}
}

func TestHTMLParseModeEscapingAndFallback(t *testing.T) {
	ev := NotifyEvent{EventType: "decision.blocked", TaskKey: "VRN-1294", GateLevel: "A2", Title: "Check <script> & \"quotes\"", Summary: "1 < 2 && 3 > 1", DeepLinkURI: "https://vernier.example.invalid/reviews/42?a=1&b=2"}
	htmlSummary := FormatHTMLNotifyMessage(ev, RedactionSummary)
	if !strings.Contains(htmlSummary, "<b>[VRN] VRN-1294 · decision.blocked · A2</b>") || !strings.Contains(htmlSummary, "&lt;script&gt; &amp; &#34;quotes&#34;") || !strings.Contains(htmlSummary, "1 &lt; 2 &amp;&amp; 3 &gt; 1") || !strings.Contains(htmlSummary, `<a href="https://vernier.example.invalid/reviews/42?a=1&amp;b=2">`) {
		t.Fatalf("unexpected FormatHTMLNotifyMessage(summary): %q", htmlSummary)
	}
	if htmlMeta := FormatHTMLNotifyMessage(ev, RedactionMetadataOnly); strings.Contains(htmlMeta, "script") || strings.Contains(htmlMeta, "1 &lt; 2") {
		t.Fatalf("metadata_only HTML leaked title/summary: %q", htmlMeta)
	}
	var mu sync.Mutex
	rejectHTML := false
	srv, getReqs := newNotifyCaptureServer(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return rejectHTML
	}, 801)
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	rawOK, _ := json.Marshal(TelegramReplyParams{Text: "<b>Готово</b>", ParseMode: "HTML"})
	if _, err := p.handleTelegramReply(t.Context(), rawOK); err != nil {
		t.Fatalf("handleTelegramReply(HTML): %v", err)
	}
	mu.Lock()
	rejectHTML = true
	mu.Unlock()
	rawBad, _ := json.Marshal(TelegramReplyParams{Text: "<b>Status</b>: 1 < 2 &amp; ok", ParseMode: "HTML"})
	res, err := p.handleTelegramReply(t.Context(), rawBad)
	if err != nil || res.(TelegramReplyResult).MessageID != 801 {
		t.Fatalf("handleTelegramReply(HTML fallback): res=%+v err=%v", res, err)
	}
	ev.ReviewID, ev.Rev = "rev-42", 3
	rawNotify, _ := json.Marshal(ev)
	nRes, err := p.handleNotifySend(t.Context(), rawNotify)
	if err != nil || nRes.(NotifySendResult).Status != NotifyStatusDelivered {
		t.Fatalf("handleNotifySend(HTML fallback): res=%+v err=%v", nRes, err)
	}
	rawInvalid, _ := json.Marshal(TelegramReplyParams{Text: "hi", ParseMode: "MarkdownV2"})
	if _, err := p.handleTelegramReply(t.Context(), rawInvalid); err == nil {
		t.Fatal("expected error for unsupported parse_mode")
	}
	reqs := getReqs()
	if len(reqs) != 5 {
		t.Fatalf("captured %d sendMessage calls, want 5", len(reqs))
	}
	if reqs[0].ParseMode != ParseModeHTML || reqs[1].ParseMode != ParseModeHTML || reqs[2].ParseMode != "" {
		t.Fatalf("unexpected reply parse_mode sequence: %+v", reqs[:3])
	}
	if reqs[2].Text != "Status: 1 < 2 & ok" {
		t.Fatalf("fallback plain text = %q, want %q", reqs[2].Text, "Status: 1 < 2 & ok")
	}
	if reqs[3].ParseMode != ParseModeHTML || reqs[4].ParseMode != "" || reqs[4].ReplyMarkup == nil {
		t.Fatalf("notify/send fallback mismatch: %+v / %+v", reqs[3], reqs[4])
	}
	if strings.Contains(reqs[4].Text, "<b>") || !strings.Contains(reqs[4].Text, `Check <script> & "quotes"`) {
		t.Fatalf("notify/send fallback text = %q", reqs[4].Text)
	}
}

func TestFallbackReplyCorrelationAfterRestart(t *testing.T) {
	// Fresh router with empty corrMap simulates Vernier.app restart.
	router := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, RedactionMode: RedactionSummary}, nil)
	ev1, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 10, "private", "Добавьте тест на fallback", &Message{MessageID: 9001, Text: "Ответьте на это сообщение с причиной возврата для review #42 (rev 7)."}))
	if err != nil || ev1 == nil || ev1.Kind != KindReturnReason || ev1.ReviewID != "42" || ev1.Rev != 7 || ev1.Text != "Добавьте тест на fallback" {
		t.Fatalf("unexpected fallback return_reason event: ev=%+v err=%v", ev1, err)
	}
	ev2, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 11, "private", "Missing edge case", &Message{MessageID: 9002, Text: "[VRN] VRN-1294 · decision.blocked · A2\nReply with return reason for review #108 rev 3"}))
	if err != nil || ev2 == nil || ev2.Kind != KindReturnReason || ev2.TaskKey != "VRN-1294" || ev2.ReviewID != "108" || ev2.Rev != 3 {
		t.Fatalf("unexpected fallback English return_reason event: ev=%+v err=%v", ev2, err)
	}
	ev3, err := router.RouteUpdate(t.Context(), makeUserMsg(3, 12, "private", "Используй 15s", &Message{MessageID: 9003, Text: "[VRN] VRN-1294 · question.asked\nвопрос #77: Какой таймаут выбрать?"}))
	if err != nil || ev3 == nil || ev3.Kind != KindReply || ev3.TaskKey != "VRN-1294" || ev3.QuestionID != "77" || ev3.Text != "Используй 15s" {
		t.Fatalf("unexpected fallback Russian question reply: ev=%+v err=%v", ev3, err)
	}
	ev4, err := router.RouteUpdate(t.Context(), makeUserMsg(4, 13, "private", "Proceed", &Message{MessageID: 9004, Text: "VRN-512 question #q-19: Confirm deploy?"}))
	if err != nil || ev4 == nil || ev4.Kind != KindReply || ev4.TaskKey != "VRN-512" || ev4.QuestionID != "q-19" {
		t.Fatalf("unexpected fallback English question reply: ev=%+v err=%v", ev4, err)
	}
	ev5, err := router.RouteUpdate(t.Context(), makeUserMsg(5, 14, "private", "Хорошо, понял", &Message{MessageID: 9005, Text: "Смена активна, блокировок нет."}))
	if err != nil || ev5 == nil || ev5.Kind != KindCoordinatorChat || ev5.Text != "Хорошо, понял" {
		t.Fatalf("unrelated reply should route to coordinator_chat: ev=%+v err=%v", ev5, err)
	}
	appRouter := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, TaskPrefix: "app"}, nil)
	if evApp, err := appRouter.RouteUpdate(t.Context(), makeUserMsg(6, 15, "private", "Готово", &Message{MessageID: 9006, Text: "[APP] APP-42 · question.asked\nвопрос #77: Проверить?"})); err != nil || evApp == nil || evApp.Kind != KindReply || evApp.TaskKey != "APP-42" || evApp.QuestionID != "77" {
		t.Fatalf("custom prefix fallback reply = (%+v, %v), want APP-42 q#77", evApp, err)
	}
}

func TestActionCardHTMLRenderingAndRedaction(t *testing.T) {
	evDup := NotifyEvent{EventType: "decision.blocked", TaskKey: "VRN-1301", GateLevel: "CARD", Title: "Слить <ветку> & R1", Summary: "  слить <ветку> & r1 \n", ReviewID: "card:42", DeepLinkURI: "https://vernier.example.invalid/cards/42?a=1&b=2"}
	gotHTML := FormatHTMLNotifyMessage(evDup, RedactionSummary)
	if strings.Contains(gotHTML, "decision.blocked") || strings.Contains(gotHTML, "CARD") || strings.Contains(gotHTML, "[VRN]") {
		t.Fatalf("card HTML must not expose machine header: %q", gotHTML)
	}
	if !strings.Contains(gotHTML, "<b>📋 Карточка Координатора #42</b> · <code>VRN-1301</code>") || strings.Count(gotHTML, "Слить &lt;ветку&gt; &amp; R1") != 1 || strings.Contains(gotHTML, "слить &lt;ветку&gt;") {
		t.Fatalf("unexpected deduplicated card HTML: %q", gotHTML)
	}
	if gotPlain := FormatNotifyMessage(evDup, RedactionSummary); strings.Contains(gotPlain, "decision.blocked") || strings.Contains(gotPlain, "CARD") || strings.Count(strings.ToLower(gotPlain), "слить <ветку>") != 1 {
		t.Fatalf("unexpected deduplicated card plain text: %q", gotPlain)
	}
	evFull := evDup
	evFull.Summary = "Все проверки зелёные: 1 < 2 & OK"
	if gotFull := FormatHTMLNotifyMessage(evFull, RedactionSummary); !strings.Contains(gotFull, "<b>Слить &lt;ветку&gt; &amp; R1</b>") || !strings.Contains(gotFull, "Все проверки зелёные: 1 &lt; 2 &amp; OK") {
		t.Fatalf("card HTML with distinct summary mismatch: %q", gotFull)
	}
	if gotMeta := FormatHTMLNotifyMessage(evFull, RedactionMetadataOnly); strings.Contains(gotMeta, "Слить") || strings.Contains(gotMeta, "проверки") || strings.Contains(gotMeta, "decision.blocked") || strings.Contains(gotMeta, "CARD") || !strings.Contains(gotMeta, "<code>VRN-1301</code>") {
		t.Fatalf("card metadata_only HTML leaked or broke header: %q", gotMeta)
	}
	if gotMetaPlain := FormatNotifyMessage(evFull, RedactionMetadataOnly); strings.Contains(gotMetaPlain, "Слить") || strings.Contains(gotMetaPlain, "проверки") || strings.Contains(gotMetaPlain, "decision.blocked") {
		t.Fatalf("card metadata_only plain leaked or broke header: %q", gotMetaPlain)
	}
	srv, getReqs := newNotifyCaptureServer(t, func() bool { return true }, 911)
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "redaction_mode": RedactionMetadataOnly, "allow_remote_decisions": false})
	rawCard, _ := json.Marshal(evFull)
	if res, err := p.handleNotifySend(t.Context(), rawCard); err != nil || res.(NotifySendResult).Status != NotifyStatusDelivered {
		t.Fatalf("card fallback notify/send failed: res=%+v err=%v", res, err)
	}
	gotReqs := getReqs()
	if len(gotReqs) != 2 || gotReqs[0].ParseMode != ParseModeHTML || gotReqs[1].ParseMode != "" || gotReqs[0].ReplyMarkup != nil || gotReqs[1].ReplyMarkup != nil {
		t.Fatalf("unexpected card fallback requests: %+v", gotReqs)
	}
	if strings.Contains(gotReqs[1].Text, "Слить") || strings.Contains(gotReqs[1].Text, "проверки") || strings.Contains(gotReqs[1].Text, "decision.blocked") || strings.Contains(gotReqs[1].Text, "<b>") {
		t.Fatalf("card metadata_only fallback leaked or retained HTML: %q", gotReqs[1].Text)
	}
}

func TestActionCardButtonsAndCallbackRouting(t *testing.T) {
	var mu sync.Mutex
	var sends []capturedSendMsg
	var answers []string
	cleared := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/setMyCommands"):
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body capturedSendMsg
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock(); sends = append(sends, body); mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":701,"chat":{"id":700001,"type":"private"}}}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			mu.Lock(); cleared++; mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			var body struct{ Text string `json:"text"` }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock(); answers = append(answers, body.Text); mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pOn, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, pOn, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	for _, ev := range []NotifyEvent{
		{EventType: "coordinator.card", GateLevel: "CARD", ReviewID: "42", TaskKey: "VRN-1295", Title: "Слить ветку", Summary: "Слить ветку"},
		{EventType: "decision.blocked", GateLevel: "CARD", ReviewID: "card:77", TaskKey: "VRN-1296", Title: "Запустить 2 части"},
	} {
		raw, _ := json.Marshal(ev)
		if _, err := pOn.handleNotifySend(t.Context(), raw); err != nil {
			t.Fatalf("handleNotifySend(%+v): %v", ev, err)
		}
	}
	pOff, _ := newPluginWithBaseURL(nil, srv.URL)
	initPluginForTest(t, pOff, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "redaction_mode": RedactionMetadataOnly, "allow_remote_decisions": false})
	rawOff, _ := json.Marshal(NotifyEvent{EventType: "decision.blocked", GateLevel: "CARD", ReviewID: "card:99", Title: "Secret Card", Summary: "Secret Summary"})
	if _, err := pOff.handleNotifySend(t.Context(), rawOff); err != nil {
		t.Fatalf("handleNotifySend(off): %v", err)
	}
	mu.Lock()
	if len(sends) != 3 || sends[0].ReplyMarkup == nil || sends[1].ReplyMarkup == nil || sends[2].ReplyMarkup != nil {
		t.Fatalf("sends = %+v, want [kb, kb, nil]", sends)
	}
	for i, s := range sends {
		if s.ParseMode != ParseModeHTML || strings.Contains(s.Text, "decision.blocked") || strings.Contains(s.Text, "CARD") {
			t.Fatalf("send[%d] must be clean HTML card, got %+v", i, s)
		}
	}
	if strings.Count(sends[0].Text, "Слить ветку") != 1 || strings.Contains(sends[2].Text, "Secret") {
		t.Fatalf("card dedupe/redaction failed: s0=%q s2=%q", sends[0].Text, sends[2].Text)
	}
	if r0, r1 := sends[0].ReplyMarkup.InlineKeyboard[0], sends[1].ReplyMarkup.InlineKeyboard[0]; r0[0].CallbackData != "c:42:approve" || r0[1].CallbackData != "c:42:dismiss" || r1[0].CallbackData != "c:77:approve" || r1[1].CallbackData != "c:77:dismiss" {
		t.Fatalf("unexpected card buttons: %+v / %+v", r0, r1)
	}
	mu.Unlock()

	bot, _ := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	rOn := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: true}, bot)
	mkCB := func(updID int64, cbID, data, chatType string) TelegramUpdate {
		return TelegramUpdate{UpdateID: updID, CallbackQuery: &CallbackQuery{ID: cbID, From: BotUser{ID: 700001}, Message: &Message{MessageID: 701, Chat: Chat{ID: 700001, Type: chatType}}, Data: data}}
	}
	ev1, err := rOn.RouteUpdate(t.Context(), mkCB(1, "cb1", "c:42:approve", "private"))
	if err != nil || ev1 == nil || ev1.Kind != KindCommand || ev1.Command != "decide_card" || ev1.ReviewID != "42" || ev1.Action != "approve" || ev1.Text != "approve" {
		t.Fatalf("approve callback = (%+v, %v)", ev1, err)
	}
	if dup, err := rOn.RouteUpdate(t.Context(), mkCB(2, "cb2", "c:42:dismiss", "private")); err != nil || dup != nil {
		t.Fatalf("replay card callback must be dropped: (%+v, %v)", dup, err)
	}
	ev2, err := rOn.RouteUpdate(t.Context(), mkCB(3, "cb3", "c:77:dismiss", "private"))
	if err != nil || ev2 == nil || ev2.Command != "decide_card" || ev2.ReviewID != "77" || ev2.Action != "dismiss" {
		t.Fatalf("dismiss callback = (%+v, %v)", ev2, err)
	}
	rOff := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: false}, bot)
	if denied, err := rOff.RouteUpdate(t.Context(), mkCB(4, "cb4", "c:99:approve", "private")); err != nil || denied != nil {
		t.Fatalf("disabled remote decision must fail closed: (%+v, %v)", denied, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if cleared != 3 || len(answers) != 4 || answers[0] != "Принято" || answers[1] != "Решение уже обработано" || answers[2] != "Отклонено" || !strings.Contains(answers[3], "отключены") {
		t.Fatalf("cleared=%d answers=%v", cleared, answers)
	}
}

func TestCompletionAndMergeHTMLRenderingNoButtons(t *testing.T) {
	if kb := BuildDecisionKeyboard("", 0, "https://vernier.example.invalid/tasks/VRN-1301"); kb != nil {
		t.Fatalf("BuildDecisionKeyboard(empty, 0) = %+v, want nil", kb)
	}
	evDup := NotifyEvent{EventType: "shift.summary", TaskKey: "VRN-1301", Title: "✅ VRN-1301 влита в <main> & готова", Summary: "  ✅ VRN-1301 влита в <main> & готова \n"}
	gotDup := FormatHTMLNotifyMessage(evDup, RedactionSummary)
	if gotDup != "✅ <b>VRN-1301</b> — влита в &lt;main&gt; &amp; готова" {
		t.Fatalf("deduped merge HTML = %q", gotDup)
	}
	evFull := NotifyEvent{EventType: "merge_completed", TaskKey: "VRN-1304", Title: "Telegram UX & <HTML>", Summary: "Коммит abc123 влит в main (1 < 2)", DeepLinkURI: "https://vernier.example.invalid/tasks/1304?a=1&b=2"}
	gotFull := FormatHTMLNotifyMessage(evFull, RedactionSummary)
	for _, want := range []string{"✅ <b>VRN-1304</b> — Telegram UX &amp; &lt;HTML&gt;", "Коммит abc123 влит в main (1 &lt; 2)", `<a href="https://vernier.example.invalid/tasks/1304?a=1&amp;b=2">`} {
		if !strings.Contains(gotFull, want) {
			t.Fatalf("merge_completed HTML missing %q: %q", want, gotFull)
		}
	}
	for _, noise := range []string{"shift.summary", "merge_completed", "MERGE", "[VRN]"} {
		if strings.Contains(gotFull, noise) || strings.Contains(gotDup, noise) {
			t.Fatalf("completion HTML leaked machine noise %q: %q / %q", noise, gotFull, gotDup)
		}
	}
	gotMeta := FormatHTMLNotifyMessage(evFull, RedactionMetadataOnly)
	if !strings.HasPrefix(gotMeta, "✅ <b>VRN-1304</b>\n") || strings.Contains(gotMeta, "Telegram UX") || strings.Contains(gotMeta, "Коммит") {
		t.Fatalf("metadata_only completion HTML leaked or malformed: %q", gotMeta)
	}
	srv, getSends := newNotifyCaptureServer(t, nil, 950)
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	for _, ev := range []NotifyEvent{
		{EventType: "shift.summary", TaskKey: "VRN-1301", Title: "влита в main"},
		{EventType: "merge_completed", TaskKey: "VRN-1302", Title: "готово", ReviewID: "99", Rev: 5},
		{EventType: "merge.completed", GateLevel: "MERGE", TaskKey: "VRN-1303", Title: "merged"},
	} {
		raw, _ := json.Marshal(ev)
		if res, err := p.handleNotifySend(t.Context(), raw); err != nil || res.(NotifySendResult).Status != NotifyStatusDelivered {
			t.Fatalf("handleNotifySend(%+v) = (%+v, %v)", ev, res, err)
		}
	}
	sends := getSends()
	if len(sends) != 3 {
		t.Fatalf("captured %d sends, want 3", len(sends))
	}
	for i, s := range sends {
		if s.ParseMode != ParseModeHTML || s.ReplyMarkup != nil || !strings.HasPrefix(s.Text, "✅ <b>VRN-") {
			t.Fatalf("send[%d] must be clean HTML without inline buttons: %+v", i, s)
		}
	}
}

func TestWatchSlashCommands(t *testing.T) {
	for _, tc := range []struct{ text, cmd, key string }{
		{"/watch", "watch", ""}, {"/watch@VernierBot", "watch", ""},
		{"/watch VRN-1348", "watch", "VRN-1348"}, {"/watch vrn-1348", "watch", "VRN-1348"},
		{"/watch PROJ-42", "watch", "PROJ-42"}, {"/watch@VernierBot proj-42", "watch", "PROJ-42"},
		{"/unwatch VRN-1348", "unwatch", "VRN-1348"}, {"/unwatch proj-42", "unwatch", "PROJ-42"},
	} {
		ev := parseSlashCommand(1, 10, testUserID, testChatID, tc.text)
		if ev == nil || ev.Kind != KindCommand || ev.Command != tc.cmd || ev.TaskKey != tc.key {
			t.Fatalf("parseSlashCommand(%q) = %+v, want cmd=%q key=%q", tc.text, ev, tc.cmd, tc.key)
		}
	}
	for _, bad := range []string{"/watch bad", "/watch VRN-0", "/watch 123-45", "/watch VRN-1 extra", "/unwatch", "/unwatch invalid", "/unwatch PROJ-0"} {
		if ev := parseSlashCommand(2, 11, testUserID, testChatID, bad); ev != nil {
			t.Fatalf("parseSlashCommand(%q) = %+v, want nil", bad, ev)
		}
	}
}

package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

func TestReturnReasonAwaitingFlagAndChatTypeTaskCommand(t *testing.T) {
	srv, _ := newNotifyCaptureServer(t, nil, 901)
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{
		"chat_id":                testChatID,
		"allowed_user_ids":       []string{testUserID},
		"allow_remote_decisions": true,
	})

	// 1. chat/reply with AwaitingInputKind stores the awaiting_return_reason flag in corrMap.
	rawReply, _ := json.Marshal(pluginapi.ChatReplyParams{
		ChannelID:         testChatID,
		Text:              "Ответьте на это сообщение с причиной возврата для review #42 (rev 7).",
		CorrelationID:     "VRN-1317",
		ReviewID:          "42",
		Rev:               7,
		AwaitingInputKind: "return_reason",
	})
	res, err := p.handleChatReply(t.Context(), rawReply)
	if err != nil {
		t.Fatalf("handleChatReply: %v", err)
	}
	if res.(pluginapi.ChatReplyResult).MessageID != "901" {
		t.Fatalf("promptMsgID = %q, want 901", res.(pluginapi.ChatReplyResult).MessageID)
	}
	promptMsgID := int64(901)

	_, _, router, err := p.requireState()
	if err != nil {
		t.Fatal(err)
	}
	// Swipe-reply to the bot prompt must route as KindReturnReason (not KindReply with empty QuestionID).
	ev, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 1001, "private", "Добавьте тест на retry_after", &Message{MessageID: promptMsgID}))
	if err != nil || ev == nil {
		t.Fatalf("RouteUpdate(return_reason) = (%+v, %v)", ev, err)
	}
	if ev.Kind != KindReturnReason || ev.ReviewID != "42" || ev.Rev != 7 || ev.TaskKey != "VRN-1317" || ev.QuestionID != "" || ev.ChatType != "private" || ev.Text != "Добавьте тест на retry_after" {
		t.Fatalf("unexpected return_reason event: %+v", ev)
	}

	// 2. /task sets Command="task", Kind=KindTaskPrompt, and preserves ChatType.
	evTask, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 1002, "private", "/task Починить чанкинг HTML", nil))
	if err != nil || evTask == nil {
		t.Fatalf("RouteUpdate(/task) = (%+v, %v)", evTask, err)
	}
	if evTask.Kind != KindTaskPrompt || evTask.Command != "task" || evTask.Text != "Починить чанкинг HTML" || evTask.ChatType != "private" {
		t.Fatalf("unexpected /task event: %+v", evTask)
	}

	// 3. Callbacks and coordinator_chat preserve ChatType.
	evChat, err := router.RouteUpdate(t.Context(), makeUserMsg(3, 1003, "private", "Как дела по смене?", nil))
	if err != nil || evChat == nil || evChat.Kind != KindCoordinatorChat || evChat.ChatType != "private" {
		t.Fatalf("unexpected coordinator_chat event: %+v err=%v", evChat, err)
	}
	evDec, err := router.RouteUpdate(t.Context(), makeCallbackUpd(4, 902, "private", "cb-dec", "vrn:d:42:7:approve"))
	if err != nil || evDec == nil || evDec.Kind != KindDecisionCallback || evDec.ChatType != "private" {
		t.Fatalf("unexpected decision callback event: %+v err=%v", evDec, err)
	}
	evCard, err := router.RouteUpdate(t.Context(), makeCallbackUpd(5, 903, "private", "cb-card", "c:77:approve"))
	if err != nil || evCard == nil || evCard.Command != "decide_card" || evCard.ChatType != "private" {
		t.Fatalf("unexpected card callback event: %+v err=%v", evCard, err)
	}
}

func TestLocalReplyForInvalidSlashAndMediaWithoutLLM(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 555)
	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	router := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, bot)

	// Invalid slash commands must return nil event (no LLM wake) and send a local hint.
	slashCases := []struct {
		text     string
		wantHint string
	}{
		{"/stop", "/stop VRN-N"},
		{"/stop not-a-key", "/stop VRN-N"},
		{"/task", "/task"},
		{"/task   ", "/task"},
		{"/unknown", "/help"},
		{"/unknown@VernierBot arg", "/help"},
	}
	updID := int64(10)
	for _, tc := range slashCases {
		updID++
		ev, err := router.RouteUpdate(t.Context(), makeUserMsg(updID, updID+100, "private", tc.text, nil))
		if err != nil || ev != nil {
			t.Fatalf("invalid slash %q must not emit InboundEvent: ev=%+v err=%v", tc.text, ev, err)
		}
	}

	// Media messages must return nil event (no LLM wake) and send a local unsupported-media reply.
	mediaUpdates := []TelegramUpdate{
		{UpdateID: 30, Message: &Message{MessageID: 130, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: "private"}, Photo: json.RawMessage(`[{"file_id":"p1"}]`), Caption: "Скриншот ошибки"}},
		{UpdateID: 31, Message: &Message{MessageID: 131, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: "private"}, Document: json.RawMessage(`{"file_id":"d1"}`)}},
		{UpdateID: 32, Message: &Message{MessageID: 132, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: "private"}, Voice: json.RawMessage(`{"file_id":"v1"}`)}},
		{UpdateID: 33, Message: &Message{MessageID: 133, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: "private"}, Sticker: json.RawMessage(`{"file_id":"s1"}`)}},
	}
	for _, upd := range mediaUpdates {
		ev, err := router.RouteUpdate(t.Context(), upd)
		if err != nil || ev != nil {
			t.Fatalf("media update %d must not emit InboundEvent: ev=%+v err=%v", upd.UpdateID, ev, err)
		}
	}

	// Service message (no text, no media, no caption) and unauthorized messages must NOT trigger local replies.
	if ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 40, Message: &Message{MessageID: 140, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: "private"}}}); err != nil || ev != nil {
		t.Fatalf("service message: ev=%+v err=%v", ev, err)
	}
	if ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 41, Message: &Message{MessageID: 141, From: &BotUser{ID: 999999}, Chat: Chat{ID: 700001, Type: "private"}, Text: "/unknown"}}); err != nil || ev != nil {
		t.Fatalf("unauthorized /unknown: ev=%+v err=%v", ev, err)
	}
	if ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 42, Message: &Message{MessageID: 142, From: &BotUser{ID: 999999}, Chat: Chat{ID: 700001, Type: "private"}, Photo: json.RawMessage(`[{"file_id":"p2"}]`)}}); err != nil || ev != nil {
		t.Fatalf("unauthorized media: ev=%+v err=%v", ev, err)
	}

	reqs := getReqs()
	wantTotal := len(slashCases) + len(mediaUpdates)
	if len(reqs) != wantTotal {
		t.Fatalf("local replies count = %d, want %d: %+v", len(reqs), wantTotal, reqs)
	}
	for i, tc := range slashCases {
		if !strings.Contains(reqs[i].Text, tc.wantHint) || reqs[i].ReplyToMessageID == 0 {
			t.Fatalf("slash reply[%d] for %q = %+v, want hint %q", i, tc.text, reqs[i], tc.wantHint)
		}
	}
	for i := len(slashCases); i < len(reqs); i++ {
		if !strings.Contains(strings.ToLower(reqs[i].Text), "медиа") || reqs[i].ReplyToMessageID == 0 {
			t.Fatalf("media reply[%d] = %+v, want media unsupported hint", i, reqs[i])
		}
	}
}

func TestBotClientRetryAfter429AndExponentialBackoff(t *testing.T) {
	// 1. HTTP 429 with JSON parameters.retry_after + HTTP Retry-After header.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 3","parameters":{"retry_after":3}}`)
		case 2:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests"}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":777,"chat":{"id":700001,"type":"private"}}}`)
		}
	}))
	defer srv.Close()

	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var slept []time.Duration
	bot.sleepFn = func(_ context.Context, d time.Duration) error {
		mu.Lock()
		slept = append(slept, d)
		mu.Unlock()
		return nil
	}

	msgID, err := bot.SendMessage(t.Context(), SendMessageParams{ChatID: testChatID, Text: "ping"})
	if err != nil || msgID != 777 {
		t.Fatalf("SendMessage(429 retry) = (%d, %v), want (777, nil)", msgID, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
	if len(slept) != 2 || slept[0] != 3*time.Second || slept[1] != 2*time.Second {
		t.Fatalf("slept durations = %v, want [3s 2s]", slept)
	}

	// 2. HTTP 503 exponential backoff without retry_after.
	var calls5xx atomic.Int32
	srv5xx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls5xx.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":503,"description":"service unavailable"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":123,"is_bot":true,"username":"vrn_bot"}}`)
	}))
	defer srv5xx.Close()

	bot5xx, err := newBotClientWithBaseURL(srv5xx.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	slept = nil
	bot5xx.sleepFn = func(_ context.Context, d time.Duration) error {
		mu.Lock()
		slept = append(slept, d)
		mu.Unlock()
		return nil
	}
	me, err := bot5xx.GetMe(t.Context())
	if err != nil || me.ID != 123 {
		t.Fatalf("GetMe(503 retry) = (%+v, %v)", me, err)
	}
	if len(slept) != 2 || slept[0] != 100*time.Millisecond || slept[1] != 200*time.Millisecond {
		t.Fatalf("exponential backoff = %v, want [100ms 200ms]", slept)
	}

	// 3. Context cancellation stops backoff immediately.
	ctx, cancel := context.WithCancel(t.Context())
	botCancel, _ := newBotClientWithBaseURL(srv5xx.URL, testBotToken, DefaultRequestTimeout)
	calls5xx.Store(0)
	botCancel.sleepFn = func(_ context.Context, _ time.Duration) error {
		cancel()
		return context.Canceled
	}
	if _, err := botCancel.GetMe(ctx); err == nil || strings.Contains(err.Error(), testBotToken) {
		t.Fatalf("expected scrubbed cancellation error, got %v", err)
	}
}

func TestHTMLSafeChunkingAndSendMessage(t *testing.T) {
	// Nested tags + link with attributes + HTML entities across chunk boundaries.
	longHTML := "<b>Сводка задачи VRN-1317:</b>\n" +
		"<i>" + strings.Repeat("Проверка &amp; экранирования &lt;тегов&gt; в длинном сообщении. ", 8) + "</i>\n" +
		`<a href="https://vernier.example.invalid/tasks/VRN-1317?a=1&amp;b=2">` + strings.Repeat("Ссылка на обзор задачи ", 6) + "</a>\n" +
		"<pre><code>" + strings.Repeat("line := fmt.Sprintf(\"x=%d & y=%d\", 1, 2)\n", 8) + "</code></pre>"

	const limit = 180
	chunks := SplitHTMLMessageChunks(longHTML, limit)
	if len(chunks) < 4 {
		t.Fatalf("expected >=4 HTML chunks for limit=%d, got %d", limit, len(chunks))
	}
	brokenTagRe := regexp.MustCompile(`<[^>]*$|^[^<]*>`)
	brokenEntityRe := regexp.MustCompile(`&[a-zA-Z0-9#]{1,10}$`)
	for i, ch := range chunks {
		if n := utf8.RuneCountInString(ch); n == 0 || n > limit {
			t.Fatalf("chunk[%d] rune count = %d, want 1..%d: %q", i, n, limit, ch)
		}
		if brokenTagRe.MatchString(ch) {
			t.Fatalf("chunk[%d] contains broken HTML tag boundary: %q", i, ch)
		}
		if brokenEntityRe.MatchString(ch) {
			t.Fatalf("chunk[%d] contains broken HTML entity boundary: %q", i, ch)
		}
		if err := assertBalancedTelegramHTML(ch); err != nil {
			t.Fatalf("chunk[%d] has unbalanced HTML (%v): %q", i, err, ch)
		}
	}

	// Verify BotClient.SendMessage uses HTML-safe chunking for long HTML payloads (>3500 runes).
	veryLongHTML := "<b>Заголовок отчёта</b>\n<pre><code>" + strings.Repeat("func check(a, b int) bool { return a &lt; b &amp;&amp; b &gt; 0 }\n", 80) + "</code></pre>"
	srv, getReqs := newNotifyCaptureServer(t, nil, 888)
	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.SendMessage(t.Context(), SendMessageParams{
		ChatID:           testChatID,
		Text:             veryLongHTML,
		ParseMode:        ParseModeHTML,
		ReplyToMessageID: 55,
		ReplyMarkup:      BuildDecisionKeyboard("rev-7", 3, ""),
	}); err != nil {
		t.Fatalf("SendMessage(veryLongHTML): %v", err)
	}
	reqs := getReqs()
	if len(reqs) < 2 {
		t.Fatalf("expected >=2 sent HTML chunks, got %d", len(reqs))
	}
	for i, req := range reqs {
		if req.ParseMode != ParseModeHTML {
			t.Fatalf("req[%d].ParseMode = %q, want HTML", i, req.ParseMode)
		}
		if err := assertBalancedTelegramHTML(req.Text); err != nil {
			t.Fatalf("sent chunk[%d] has unbalanced HTML (%v)", i, err)
		}
	}
	if reqs[0].ReplyToMessageID != 55 || reqs[0].ReplyMarkup != nil {
		t.Fatalf("first HTML chunk reply_to/markup mismatch: %+v", reqs[0])
	}
	if last := reqs[len(reqs)-1]; last.ReplyToMessageID != 0 || last.ReplyMarkup == nil {
		t.Fatalf("last HTML chunk reply_to/markup mismatch: %+v", last)
	}
}

func assertBalancedTelegramHTML(s string) error {
	var stack []string
	for _, m := range telegramHTMLTagRe.FindAllString(s, -1) {
		if strings.HasPrefix(m, "</") {
			name := parseHTMLTagName(m[2:])
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return fmt.Errorf("unexpected closing tag %q (stack=%v)", m, stack)
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, parseHTMLTagName(m[1:]))
	}
	if len(stack) != 0 {
		return fmt.Errorf("unclosed tags: %v", stack)
	}
	return nil
}

func TestRouteTrackedReplyWithoutQuestionID(t *testing.T) {
	// 1. Private chat: swipe-reply to tracked non-question notification (TaskKey/ReviewID, empty QuestionID)
	// must fall through to KindCoordinatorChat instead of emitting KindReply without QuestionID.
	router := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)
	router.TrackMessage(CorrelationEntry{MessageID: 501, TaskKey: "VRN-1351", ReviewID: "card:88", Rev: 3})
	router.TrackMessage(CorrelationEntry{MessageID: 502, TaskKey: "VRN-1351", QuestionID: "   "})
	router.TrackMessage(CorrelationEntry{MessageID: 503, TaskKey: "VRN-1351", QuestionID: "q-42"})
	router.TrackMessage(CorrelationEntry{MessageID: 504, TaskKey: "VRN-1351", ReviewID: "99", Rev: 5, AwaitingReturnReason: true})

	evCardReply, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 1001, "private", "Какой контекст по карточке?", &Message{MessageID: 501}))
	if err != nil || evCardReply == nil {
		t.Fatalf("RouteUpdate(private tracked non-question) = (%+v, %v)", evCardReply, err)
	}
	if evCardReply.Kind != KindCoordinatorChat || evCardReply.ChatType != "private" || evCardReply.QuestionID != "" || evCardReply.Text != "Какой контекст по карточке?" {
		t.Fatalf("expected KindCoordinatorChat in private chat, got %+v", evCardReply)
	}

	evBlankQID, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 1002, "private", "Уточнение по задаче", &Message{MessageID: 502}))
	if err != nil || evBlankQID == nil || evBlankQID.Kind != KindCoordinatorChat {
		t.Fatalf("expected KindCoordinatorChat for whitespace QuestionID, got (%+v, %v)", evBlankQID, err)
	}

	// Control 1: tracked A1 question with non-empty QuestionID still emits KindReply with QuestionID.
	evQuestion, err := router.RouteUpdate(t.Context(), makeUserMsg(3, 1003, "private", "Выбирай вариант B", &Message{MessageID: 503}))
	if err != nil || evQuestion == nil {
		t.Fatalf("RouteUpdate(tracked question) = (%+v, %v)", evQuestion, err)
	}
	if evQuestion.Kind != KindReply || evQuestion.QuestionID != "q-42" || evQuestion.TaskKey != "VRN-1351" || evQuestion.ChatType != "private" || evQuestion.Text != "Выбирай вариант B" {
		t.Fatalf("expected KindReply with QuestionID=q-42, got %+v", evQuestion)
	}

	// Control 2: tracked prompt with AwaitingReturnReason=true still emits KindReturnReason.
	evReturn, err := router.RouteUpdate(t.Context(), makeUserMsg(4, 1004, "private", "Нужно поправить бюджет строк", &Message{MessageID: 504}))
	if err != nil || evReturn == nil {
		t.Fatalf("RouteUpdate(tracked return_reason) = (%+v, %v)", evReturn, err)
	}
	if evReturn.Kind != KindReturnReason || evReturn.ReviewID != "99" || evReturn.Rev != 5 || evReturn.TaskKey != "VRN-1351" || evReturn.QuestionID != "" {
		t.Fatalf("expected KindReturnReason, got %+v", evReturn)
	}

	// 2. Group chat: swipe-reply to tracked non-question notification must return nil (dropped),
	// whereas tracked A1 question reply in group chat still routes as KindReply.
	const groupChatID = "-100700001"
	groupRouter := NewInboundRouter(PluginConfig{
		ChatID:         groupChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)
	groupRouter.TrackMessage(CorrelationEntry{MessageID: 601, TaskKey: "VRN-1351", ReviewID: "card:88", Rev: 3})
	groupRouter.TrackMessage(CorrelationEntry{MessageID: 602, TaskKey: "VRN-1351", QuestionID: "q-77"})

	groupNonQuestion := TelegramUpdate{
		UpdateID: 10,
		Message: &Message{
			MessageID:      2001,
			From:           &BotUser{ID: 700001},
			Chat:           Chat{ID: -100700001, Type: "group"},
			Text:           "Обсуждение уведомления в группе",
			ReplyToMessage: &Message{MessageID: 601},
		},
	}
	if ev, err := groupRouter.RouteUpdate(t.Context(), groupNonQuestion); err != nil || ev != nil {
		t.Fatalf("expected nil event for group swipe-reply without QuestionID, got (%+v, %v)", ev, err)
	}

	groupQuestion := TelegramUpdate{
		UpdateID: 11,
		Message: &Message{
			MessageID:      2002,
			From:           &BotUser{ID: 700001},
			Chat:           Chat{ID: -100700001, Type: "group"},
			Text:           "Ответ на вопрос в группе",
			ReplyToMessage: &Message{MessageID: 602},
		},
	}
	if ev, err := groupRouter.RouteUpdate(t.Context(), groupQuestion); err != nil || ev == nil || ev.Kind != KindReply || ev.QuestionID != "q-77" || ev.ChatType != "group" {
		t.Fatalf("expected KindReply in group for tracked QuestionID, got (%+v, %v)", ev, err)
	}
}

func TestInboundReplyToMessageIDAndWaveAckPreservesMarkup(t *testing.T) {
	router := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, RedactionMode: RedactionSummary}, nil)
	router.TrackMessage(CorrelationEntry{MessageID: 503, TaskKey: "VRN-1354", QuestionID: "q-42"})
	router.TrackMessage(CorrelationEntry{MessageID: 504, TaskKey: "VRN-1354", ReviewID: "99", Rev: 5, AwaitingReturnReason: true})

	evRestart, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 1001, "private", "Ответ после рестарта", &Message{MessageID: 500}))
	if err != nil || evRestart == nil || evRestart.Kind != KindCoordinatorChat || evRestart.ReplyToMessageID != 500 {
		t.Fatalf("untracked private swipe-reply = (%+v, %v), want ReplyToMessageID=500", evRestart, err)
	}
	if rawJSON, _ := json.Marshal(evRestart); !strings.Contains(string(rawJSON), `"reply_to_message_id":500`) {
		t.Fatalf("expected reply_to_message_id in JSON: %s", rawJSON)
	}
	evPlain, _ := router.RouteUpdate(t.Context(), makeUserMsg(2, 1002, "private", "Обычное сообщение", nil))
	if plainJSON, _ := json.Marshal(evPlain); evPlain == nil || evPlain.ReplyToMessageID != 0 || strings.Contains(string(plainJSON), "reply_to_message_id") {
		t.Fatalf("non-reply must omit reply_to_message_id: ev=%+v json=%s", evPlain, plainJSON)
	}
	if evQ, _ := router.RouteUpdate(t.Context(), makeUserMsg(3, 1003, "private", "Вариант 1", &Message{MessageID: 503})); evQ == nil || evQ.Kind != KindReply || evQ.ReplyToMessageID != 503 {
		t.Fatalf("tracked question reply = %+v, want ReplyToMessageID=503", evQ)
	}
	if evRet, _ := router.RouteUpdate(t.Context(), makeUserMsg(4, 1004, "private", "Причина возврата", &Message{MessageID: 504})); evRet == nil || evRet.Kind != KindReturnReason || evRet.ReplyToMessageID != 504 {
		t.Fatalf("tracked return_reason = %+v, want ReplyToMessageID=504", evRet)
	}
	if evCmd, _ := router.RouteUpdate(t.Context(), makeUserMsg(5, 1005, "private", "/status", &Message{MessageID: 505})); evCmd == nil || evCmd.Kind != KindCommand || evCmd.ReplyToMessageID != 505 {
		t.Fatalf("slash reply = %+v, want ReplyToMessageID=505", evCmd)
	}

	var mu sync.Mutex
	var cleared []int64
	var answered []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		if strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup") {
			if id, ok := body["message_id"].(float64); ok {
				cleared = append(cleared, int64(id))
			}
		} else if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			if txt, ok := body["text"].(string); ok {
				answered = append(answered, txt)
			}
		}
		mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()

	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	for _, ack := range []pluginapi.ChatAckActionParams{
		{ActionEventID: "cb-wave-1", MessageID: "77", Accepted: true, AckText: "Принято"},
		{ActionEventID: "cb-card-1", MessageID: "88", DecisionKey: "card:12", Accepted: true, AckText: "Принято"},
		{ActionEventID: "cb-ret-1", MessageID: "99", Accepted: true, AwaitingInputKind: "return_reason", ReviewID: "42", Rev: 3, AckText: "Причина"},
	} {
		raw, _ := json.Marshal(ack)
		if _, err := p.handleChatAckAction(t.Context(), raw); err != nil {
			t.Fatalf("handleChatAckAction(%s): %v", ack.ActionEventID, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cleared) != 2 || cleared[0] != 88 || cleared[1] != 99 || len(answered) != 3 {
		t.Fatalf("cleared=%v (want [88 99]), answered=%v (want 3)", cleared, answered)
	}
}

func TestHTMLChunkPreCutStackNoEmptyTagChunksAndSafeHTMLTruncation(t *testing.T) {
	preChunks := SplitHTMLMessageChunks("Intro:\n<pre>line1  \n  indented_line_2\n  indented_line_3</pre>", 36)
	if len(preChunks) < 2 || !strings.Contains(preChunks[0], "line1  \n</pre>") || !strings.HasPrefix(preChunks[1], "<pre>  indented") {
		t.Fatalf("unexpected pre chunks (cutStack whitespace loss): %q", preChunks)
	}
	for i, ch := range preChunks {
		if err := assertBalancedTelegramHTML(ch); err != nil || !hasVisibleHTMLContent(ch) {
			t.Fatalf("preChunks[%d] invalid (%v): %q", i, err, ch)
		}
	}
	if got := SplitHTMLMessageChunks("<b>   \n</b>", 40); len(got) != 0 {
		t.Fatalf("tag-only input must yield nil chunks, got %q", got)
	}
	for _, sample := range []string{
		"<b>" + strings.Repeat("a", 33) + "\n</b>",
		"<pre><code>" + strings.Repeat("x", 22) + "\n   </code></pre>",
		"<b>" + strings.Repeat("w", 28) + " </b><i>   </i>",
	} {
		chunks := SplitHTMLMessageChunks(sample, 40)
		if len(chunks) == 0 {
			t.Fatalf("expected non-empty chunks for %q", sample)
		}
		for i, ch := range chunks {
			if err := assertBalancedTelegramHTML(ch); err != nil || !hasVisibleHTMLContent(ch) {
				t.Fatalf("invalid/empty chunk[%d] for %q (%v): %q", i, sample, err, ch)
			}
		}
	}

	qHTML := FormatHTMLNotifyMessage(NotifyEvent{
		EventType: "decision.blocked", TaskKey: "VRN-1354", GateLevel: "A1", QuestionID: "77",
		Title: strings.Repeat("<tag>&", 200), Summary: strings.Repeat("a<b&c>d ", 180),
		Options: []string{strings.Repeat("<opt>&", 20), strings.Repeat("val>", 20)}, Recommended: 1,
		DeepLinkURI: "https://vernier.local/q/77?a=1&b=2",
	}, RedactionSummary)
	if utf8.RuneCountInString(qHTML) <= maxMessageRunes || assertBalancedTelegramHTML(qHTML) != nil || !strings.Contains(qHTML, `</a>`) {
		t.Fatalf("formatQuestionHTMLNotifyMessage truncated/broke HTML (runes=%d)", utf8.RuneCountInString(qHTML))
	}

	var mu sync.Mutex
	var edited []map[string]any
	var sent []capturedSendMsg
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			edited = append(edited, body)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":77}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body capturedSendMsg
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, body)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":78,"chat":{"id":700001,"type":"private"}}}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		}
	}))
	defer srv.Close()

	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	_, bot, _, err := p.requireState()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.EditMessageText(t.Context(), testChatID, 77, "<b>Стрим</b>\n<pre><code>"+strings.Repeat("if a &lt; b &amp;&amp; b &gt; 0 { ok() }\n", 120)+"</code></pre>", ParseModeHTML, nil, true); err != nil {
		t.Fatalf("EditMessageText(longHTML): %v", err)
	}
	rawReply, _ := json.Marshal(pluginapi.ChatReplyParams{ChannelID: testChatID, Format: pluginapi.ChatFormatMarkdown, Text: "**Отчёт**\n```\n" + strings.Repeat("x := a < b && c > d\n", 400) + "```"})
	if _, err := p.handleChatReply(t.Context(), rawReply); err != nil {
		t.Fatalf("handleChatReply(veryLongHTML): %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	editText, _ := edited[0]["text"].(string)
	if len(edited) != 1 || edited[0]["parse_mode"] != ParseModeHTML || assertBalancedTelegramHTML(editText) != nil || utf8.RuneCountInString(editText) > maxMessageRunes {
		t.Fatalf("editMessageText invalid HTML/size: calls=%d runes=%d", len(edited), utf8.RuneCountInString(editText))
	}
	if len(sent) < 2 {
		t.Fatalf("expected >=2 HTML chunks from handleChatReply, got %d", len(sent))
	}
	for i, req := range sent {
		if req.ParseMode != ParseModeHTML || assertBalancedTelegramHTML(req.Text) != nil || !hasVisibleHTMLContent(req.Text) {
			t.Fatalf("sent[%d] invalid HTML: parse_mode=%q", i, req.ParseMode)
		}
	}
}

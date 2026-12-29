package telegram

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/pkg/pluginapi"
)

const (
	testBotToken = "123456789:AABBCCDDEEFFGGHHIIJJKKLLMMNNOOPPQQRRSST"
	testChatID   = "700001"
	testUserID   = "700001"
)

func TestManifestAndModuleIsolation(t *testing.T) {
	diskBytes, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	mDisk, err := pluginapi.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("ParseManifest(disk): %v", err)
	}
	mEmbed, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if mDisk.ID != "vrn-plugin-telegram" || mEmbed.ID != mDisk.ID || mDisk.Version != "1.0.0" {
		t.Fatalf("unexpected manifest identity: disk=%+v embed=%+v", mDisk, mEmbed)
	}
	if keys := mDisk.SecretKeys(); len(keys) != 1 || keys[0] != "bot_token" {
		t.Fatalf("SecretKeys = %v, want [bot_token]", keys)
	}
	if len(mDisk.Permissions.FileAccess) != 0 {
		t.Fatalf("telegram plugin must not request file_access, got %v", mDisk.Permissions.FileAccess)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "bot_token": testBotToken}, nil); !errors.Is(err, pluginapi.ErrInvalidConfig) {
		t.Fatalf("plaintext bot_token in config must be rejected, got %v", err)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "redaction_mode": "metadata_only", "allow_remote_decisions": true, "poll_timeout_seconds": 25}, map[string]string{"bot_token": testBotToken}); err != nil {
		t.Fatalf("valid config+secrets rejected: %v", err)
	}

	// Guard: standalone plugin module must never import vernier/internal/* or 3rd-party packages.
	fset := token.NewFileSet()
	for _, dir := range []string{".", filepath.Join("cmd", "vrn-plugin-telegram")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(p, "vernier/internal/") {
					t.Fatalf("%s imports forbidden internal package %q", entry.Name(), p)
				}
				if strings.Contains(p, ".") {
					t.Fatalf("%s imports non-stdlib third-party package %q", entry.Name(), p)
				}
			}
		}
	}
}

func TestNotifySendRedactionAndInlineButtons(t *testing.T) {
	type sentReq struct {
		ChatID      string                `json:"chat_id"`
		Text        string                `json:"text"`
		ParseMode   string                `json:"parse_mode"`
		ReplyMarkup *InlineKeyboardMarkup `json:"reply_markup"`
	}
	var mu sync.Mutex
	var captured []sentReq
	nextMsgID := int64(100)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.NotFound(w, r)
			return
		}
		var req sentReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode sendMessage: %v", err)
		}
		mu.Lock()
		nextMsgID++
		id := nextMsgID
		captured = append(captured, req)
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":700001,"type":"private"}}}`, id)
	}))
	defer srv.Close()

	ev := NotifyEvent{EventType: "decision.blocked", TaskKey: "VRN-1270", GateLevel: "A2", Title: "Чувствительный заголовок", Summary: "Подробное описание для режима summary", DeepLinkURI: "https://vernier.example.invalid/reviews/rev-42", ReviewID: "rev-42", Rev: 7}

	// Case 1: summary + allow_remote_decisions=true -> full text + inline buttons + link button.
	p1, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p1, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "redaction_mode": RedactionSummary, "allow_remote_decisions": true})
	rawEv, _ := json.Marshal(ev)
	res1, err := p1.handleNotifySend(t.Context(), rawEv)
	if err != nil {
		t.Fatalf("handleNotifySend(summary): %v", err)
	}
	if nr1 := res1.(NotifySendResult); nr1.Status != NotifyStatusDelivered || nr1.ExternalID != "101" {
		t.Fatalf("unexpected notify result: %+v", nr1)
	}

	// Case 2: metadata_only + allow_remote_decisions=false -> strips title/summary, no buttons.
	p2, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p2, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "redaction_mode": RedactionMetadataOnly, "allow_remote_decisions": false})
	res2, err := p2.handleNotifySend(t.Context(), rawEv)
	if err != nil {
		t.Fatalf("handleNotifySend(metadata_only): %v", err)
	}
	if res2.(NotifySendResult).Status != NotifyStatusDelivered {
		t.Fatalf("unexpected metadata_only result: %+v", res2)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("captured %d requests, want 2", len(captured))
	}
	if captured[0].ParseMode != ParseModeHTML || captured[1].ParseMode != ParseModeHTML {
		t.Fatalf("notify/send must use HTML parse_mode, got %q / %q", captured[0].ParseMode, captured[1].ParseMode)
	}
	if !strings.Contains(captured[0].Text, ev.Title) || !strings.Contains(captured[0].Text, ev.Summary) {
		t.Fatalf("summary mode missing title/summary: %q", captured[0].Text)
	}
	if captured[0].ReplyMarkup == nil || len(captured[0].ReplyMarkup.InlineKeyboard) != 2 {
		t.Fatalf("expected 2 inline keyboard rows, got %+v", captured[0].ReplyMarkup)
	}
	row0 := captured[0].ReplyMarkup.InlineKeyboard[0]
	if len(row0) != 2 || row0[0].CallbackData != "vrn:d:rev-42:7:approve" || row0[1].CallbackData != "vrn:d:rev-42:7:return" {
		t.Fatalf("unexpected decision buttons: %+v", row0)
	}
	if captured[0].ReplyMarkup.InlineKeyboard[1][0].URL != ev.DeepLinkURI {
		t.Fatalf("unexpected deep link button: %+v", captured[0].ReplyMarkup.InlineKeyboard[1])
	}

	if strings.Contains(captured[1].Text, ev.Title) || strings.Contains(captured[1].Text, ev.Summary) {
		t.Fatalf("metadata_only leaked title or summary: %q", captured[1].Text)
	}
	if !strings.Contains(captured[1].Text, "[VRN] VRN-1270 · decision.blocked · A2") || !strings.Contains(captured[1].Text, ev.DeepLinkURI) {
		t.Fatalf("metadata_only format mismatch: %q", captured[1].Text)
	}
	if captured[1].ReplyMarkup != nil {
		t.Fatalf("allow_remote_decisions=false must omit reply_markup, got %+v", captured[1].ReplyMarkup)
	}
}

func TestBotTokenNeverLeaksInErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":500,"description":"upstream failed for bot%s"}`, testBotToken)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			http.Redirect(w, r, "https://evil.example.invalid/steal", http.StatusFound)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":401,"description":"bad token %s"}`, testBotToken)
		}
	}))
	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := bot.GetMe(t.Context()); err == nil || strings.Contains(err.Error(), testBotToken) {
		t.Fatalf("GetMe HTTP 500 error missing or leaked token: %v", err)
	}
	if _, err := bot.SendMessage(t.Context(), SendMessageParams{ChatID: testChatID, Text: "hi"}); err == nil || strings.Contains(err.Error(), testBotToken) {
		t.Fatalf("SendMessage redirect error missing or leaked token: %v", err)
	}

	// Close server to trigger real net/http *url.Error containing the request URL with /bot<TOKEN>/.
	srv.Close()
	if _, err := bot.GetUpdates(t.Context(), 1, 0); err == nil || strings.Contains(err.Error(), testBotToken) {
		t.Fatalf("network error missing or leaked token: %v", err)
	}
}

func TestInboundAllowlistCommandsRepliesAndChat(t *testing.T) {
	router := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, RedactionMode: RedactionSummary}, nil)
	router.TrackMessage(CorrelationEntry{MessageID: 500, TaskKey: "VRN-1270", QuestionID: "q-99"})

	// Unauthorized user -> silently dropped.
	if ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 1, Message: &Message{MessageID: 10, From: &BotUser{ID: 999999}, Chat: Chat{ID: 700001, Type: "private"}, Text: "/status"}}); err != nil || ev != nil {
		t.Fatalf("unauthorized user must be dropped: ev=%+v err=%v", ev, err)
	}

	// Wrong chat -> silently dropped.
	if ev, err := router.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 2, Message: &Message{MessageID: 11, From: &BotUser{ID: 700001}, Chat: Chat{ID: -100777, Type: "group"}, Text: "/status"}}); err != nil || ev != nil {
		t.Fatalf("wrong chat must be dropped: ev=%+v err=%v", ev, err)
	}
	var ev *InboundEvent

	// /task command.
	ev, _ = router.RouteUpdate(t.Context(), makeUserMsg(3, 12, "private", "/task Реализовать Long Polling", nil))
	if ev == nil || ev.Kind != KindTaskPrompt || ev.Text != "Реализовать Long Polling" {
		t.Fatalf("unexpected /task event: %+v", ev)
	}

	// Free-text message in private chat -> coordinator_chat.
	ev, _ = router.RouteUpdate(t.Context(), makeUserMsg(4, 13, "private", "Какой статус по спринту?", nil))
	if ev == nil || ev.Kind != KindCoordinatorChat || ev.Text != "Какой статус по спринту?" {
		t.Fatalf("unexpected coordinator_chat event: %+v", ev)
	}

	// Reply to tracked bot message -> correlated reply with TaskKey and QuestionID.
	ev, _ = router.RouteUpdate(t.Context(), makeUserMsg(5, 14, "private", "Используй metadata_only", &Message{MessageID: 500}))
	if ev == nil || ev.Kind != KindReply || ev.TaskKey != "VRN-1270" || ev.QuestionID != "q-99" || ev.Text != "Используй metadata_only" {
		t.Fatalf("unexpected reply event: %+v", ev)
	}

	// /status command.
	ev, _ = router.RouteUpdate(t.Context(), makeUserMsg(6, 15, "private", "/status", nil))
	if ev == nil || ev.Kind != KindCommand || ev.Command != "status" {
		t.Fatalf("unexpected /status event: %+v", ev)
	}

	// /stop VRN-1270 command.
	ev, _ = router.RouteUpdate(t.Context(), makeUserMsg(7, 16, "private", "/stop vrn-1270", nil))
	if ev == nil || ev.Kind != KindCommand || ev.Command != "stop" || ev.TaskKey != "VRN-1270" {
		t.Fatalf("unexpected /stop event: %+v", ev)
	}
}

func TestInlineDecisionCallbacksAndReplayProtection(t *testing.T) {
	var mu sync.Mutex
	var answered []string
	var cleared []int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			var p struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			answered = append(answered, p.Text)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			var p struct {
				MessageID int64 `json:"message_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			cleared = append(cleared, p.MessageID)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Single-user private chat with allow_remote_decisions=true: Approve + replay rejection.
	router := NewInboundRouter(PluginConfig{
		ChatID:               testChatID,
		AllowedUserIDs:       []string{testUserID},
		AllowRemoteDecisions: true,
	}, bot)
	router.TrackMessage(CorrelationEntry{MessageID: 201, TaskKey: "VRN-1270", ReviewID: "r1", Rev: 3})
	router.TrackMessage(CorrelationEntry{MessageID: 202, TaskKey: "VRN-1270", ReviewID: "r2", Rev: 4})

	ev, err := router.RouteUpdate(t.Context(), makeCallbackUpd(10, 201, "private", "cb-1", "vrn:d:r1:3:approve"))
	if err != nil || ev == nil || ev.Kind != KindDecisionCallback || ev.Action != "approve" || ev.ReviewID != "r1" || ev.Rev != 3 || ev.TaskKey != "VRN-1270" {
		t.Fatalf("unexpected approve event: ev=%+v err=%v", ev, err)
	}

	// Replay same update_id -> rejected.
	if dup, _ := router.RouteUpdate(t.Context(), makeCallbackUpd(10, 201, "private", "cb-1", "vrn:d:r1:3:approve")); dup != nil {
		t.Fatalf("duplicate update_id must be rejected: %+v", dup)
	}
	// Replay same (review_id, rev) with higher update_id -> rejected.
	if dup, _ := router.RouteUpdate(t.Context(), makeCallbackUpd(11, 201, "private", "cb-2", "vrn:d:r1:3:approve")); dup != nil {
		t.Fatalf("duplicate (review_id, rev) must be rejected: %+v", dup)
	}

	// 2. Return callback + follow-up return reason reply.
	retEv, err := router.RouteUpdate(t.Context(), makeCallbackUpd(12, 202, "private", "cb-3", "vrn:d:r2:4:return"))
	if err != nil || retEv == nil || retEv.Action != "return" || !retEv.AwaitingReason {
		t.Fatalf("unexpected return event: ev=%+v err=%v", retEv, err)
	}
	reasonEv, err := router.RouteUpdate(t.Context(), makeUserMsg(13, 203, "private", "Добавьте тест на редирект", &Message{MessageID: 202}))
	if err != nil || reasonEv == nil || reasonEv.Kind != KindReturnReason || reasonEv.ReviewID != "r2" || reasonEv.Rev != 4 || reasonEv.Text != "Добавьте тест на редирект" {
		t.Fatalf("unexpected return_reason event: ev=%+v err=%v", reasonEv, err)
	}

	// 3. Blocked in group chat even if allow_remote_decisions=true.
	groupRouter := NewInboundRouter(PluginConfig{ChatID: "-100500", AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: true}, bot)
	if ev, _ := groupRouter.RouteUpdate(t.Context(), TelegramUpdate{UpdateID: 1, CallbackQuery: &CallbackQuery{ID: "cb-group", From: BotUser{ID: 700001}, Message: &Message{MessageID: 301, Chat: Chat{ID: -100500, Type: "group"}}, Data: "vrn:d:r3:1:approve"}}); ev != nil {
		t.Fatalf("group chat decision must be blocked: %+v", ev)
	}
	// 4. Blocked when allow_remote_decisions=false.
	disabledRouter := NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: false}, bot)
	if ev, _ := disabledRouter.RouteUpdate(t.Context(), makeCallbackUpd(1, 302, "private", "cb-off", "vrn:d:r4:1:approve")); ev != nil {
		t.Fatalf("disabled remote decision must be blocked: %+v", ev)
	}
	// 5. Blocked when multiple allowed users configured.
	if NewInboundRouter(PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID, "700002"}, AllowRemoteDecisions: true}, bot).CanAcceptRemoteDecision("private") {
		t.Fatal("multi-user config must never allow remote decisions")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(cleared) < 2 {
		t.Fatalf("expected inline keyboard markup to be cleared on decision clicks, got %v", cleared)
	}
	if len(answered) < 4 {
		t.Fatalf("expected callback queries to be answered, got %v", answered)
	}
}

func TestServerNDJSONRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":777,"chat":{"id":700001,"type":"private"}}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":42,"message":{"message_id":43,"from":{"id":700001},"chat":{"id":700001,"type":"private"},"text":"/status"}}]}`)
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":123456789,"is_bot":true,"username":"vernier_test_bot"}}`)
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
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-telegram","config":{"chat_id":"%s","allowed_user_ids":["%s"],"redaction_mode":"summary","allow_remote_decisions":false,"poll_timeout_seconds":25},"secrets":{"bot_token":"%s"}}}`, testChatID, testUserID, testBotToken),
		`{"jsonrpc":"2.0","id":2,"method":"notify/send","params":{"event_type":"shift.summary","task_key":"VRN-1270","title":"Готово","summary":"Сводка смены"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"chat/poll_once","params":{"timeout_seconds":0}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"chat/reply","params":{"channel_id":"%s","text":"Все гейты зелёные","reply_to_message_id":"43","correlation_id":"VRN-1270"}}`, testChatID),
		`{"jsonrpc":"2.0","id":5,"method":"plugin/health"}`,
		`{"jsonrpc":"2.0","id":6,"method":"plugin/shutdown"}`,
	}

	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- plugin.Server().Serve(context.Background(), reqR, respW)
		_ = respW.Close()
	}()

	reader := bufio.NewReader(respR)
	responses := make(map[string]pluginapi.Response, len(requests))
	for _, line := range requests {
		if _, err := io.WriteString(reqW, line+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		frame, err := pluginapi.ReadFrame(reader, pluginapi.DefaultMaxFrameBytes)
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(frame, &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.Error != nil {
			t.Fatalf("rpc id=%s returned error: %v", string(resp.ID), resp.Error)
		}
		responses[string(resp.ID)] = resp
	}
	_ = reqW.Close()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve: %v", err)
	}

	if len(responses) != 6 {
		t.Fatalf("got %d responses, want 6", len(responses))
	}
	var notifyRes NotifySendResult
	if err := json.Unmarshal(responses["2"].Result, &notifyRes); err != nil || notifyRes.Status != NotifyStatusDelivered || notifyRes.ExternalID != "777" {
		t.Fatalf("unexpected notify/send result: %s", string(responses["2"].Result))
	}
	var pollRes pluginapi.ChatPollOnceResult
	if err := json.Unmarshal(responses["3"].Result, &pollRes); err != nil || pollRes.NextCursor != "43" || len(pollRes.Events) != 1 || pollRes.Events[0].Command != "status" {
		t.Fatalf("unexpected chat/poll_once result: %s", string(responses["3"].Result))
	}
	var replyRes pluginapi.ChatReplyResult
	if err := json.Unmarshal(responses["4"].Result, &replyRes); err != nil || !replyRes.Delivered || replyRes.MessageID != "777" {
		t.Fatalf("unexpected chat/reply result: %s", string(responses["4"].Result))
	}
	var healthRes pluginapi.HealthResult
	if err := json.Unmarshal(responses["5"].Result, &healthRes); err != nil || healthRes.Status != pluginapi.HealthStatusOK {
		t.Fatalf("unexpected plugin/health result: %s", string(responses["5"].Result))
	}
}

func initPluginForTest(t *testing.T, p *Plugin, cfg map[string]any) {
	t.Helper()
	if err := p.onInitialize(t.Context(), pluginapi.InitContext{Config: cfg, Secrets: map[string]string{"bot_token": testBotToken}}); err != nil {
		t.Fatalf("onInitialize: %v", err)
	}
}

func makeUserMsg(updateID, msgID int64, chatType, text string, replyTo *Message) TelegramUpdate {
	return TelegramUpdate{UpdateID: updateID, Message: &Message{MessageID: msgID, From: &BotUser{ID: 700001}, Chat: Chat{ID: 700001, Type: chatType}, Text: text, ReplyToMessage: replyTo}}
}

func makeCallbackUpd(updateID, msgID int64, chatType, cbID, data string) TelegramUpdate {
	return TelegramUpdate{UpdateID: updateID, CallbackQuery: &CallbackQuery{ID: cbID, From: BotUser{ID: 700001}, Message: &Message{MessageID: msgID, Chat: Chat{ID: 700001, Type: chatType}}, Data: data}}
}

func TestServerNDJSONInitializeFromFDSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":123456789,"is_bot":true,"username":"vernier_fd_bot"}}`)
			return
		}
		http.NotFound(w, r)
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
	if r := call(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-telegram","config":{"chat_id":"%s","allowed_user_ids":["%s"]}}}`, testChatID, testUserID)); r.Error != nil {
		t.Fatalf("initialize with fd secrets failed: %+v", r.Error)
	}
	var health pluginapi.HealthResult
	if r := call(`{"jsonrpc":"2.0","id":2,"method":"plugin/health"}`); r.Error != nil || json.Unmarshal(r.Result, &health) != nil || health.Status != pluginapi.HealthStatusOK {
		t.Fatalf("health after fd init = %+v", r)
	}
	_ = call(`{"jsonrpc":"2.0","id":3,"method":"plugin/shutdown"}`)
	_ = reqW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

func TestDeferredCallbackAckAfterDeskResponse(t *testing.T) {
	var mu sync.Mutex
	var answered []string
	cleared := 0
	updatesJSON := `[{"update_id":50,"callback_query":{"id":"cb-50","from":{"id":700001},"message":{"message_id":901,"chat":{"id":700001,"type":"private"}},"data":"c:55:approve"}}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/setMyCommands"):
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			_, _ = io.WriteString(w, `{"ok":true,"result":`+updatesJSON+`}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			mu.Lock()
			cleared++
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			var p struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			answered = append(answered, p.Text)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	res, err := p.handleChatPollOnce(t.Context(), json.RawMessage(`{"timeout_seconds":0}`))
	if err != nil {
		t.Fatalf("poll_once: %v", err)
	}
	evs := res.(pluginapi.ChatPollOnceResult).Events
	if len(evs) != 1 || evs[0].ActionEventID != "cb-50" || evs[0].Command != "decide_card" || evs[0].ReviewID != "55" {
		t.Fatalf("unexpected deferred callback event: %+v", evs)
	}
	mu.Lock()
	if cleared != 0 || len(answered) != 0 {
		t.Fatalf("must not clear/answer before Desk ack: cleared=%d answered=%v", cleared, answered)
	}
	mu.Unlock()
	rawFail, _ := json.Marshal(pluginapi.ChatAckActionParams{ActionEventID: "cb-50", MessageID: "901", DecisionKey: "card:55", Accepted: false, AckText: "⚠️ Ошибка: stale"})
	if _, err := p.handleChatAckAction(t.Context(), rawFail); err != nil {
		t.Fatalf("ack_action(fail): %v", err)
	}
	mu.Lock()
	if cleared != 0 || len(answered) != 1 || !strings.Contains(answered[0], "stale") {
		t.Fatalf("failed Desk response must keep buttons: cleared=%d answered=%v", cleared, answered)
	}
	mu.Unlock()
	// Retry after Desk failure is allowed (not in seenDecisions yet).
	updatesJSON = `[{"update_id":51,"callback_query":{"id":"cb-51","from":{"id":700001},"message":{"message_id":901,"chat":{"id":700001,"type":"private"}},"data":"c:55:approve"}}]`
	if retryRes, err := p.handleChatPollOnce(t.Context(), json.RawMessage(`{"timeout_seconds":0}`)); err != nil || len(retryRes.(pluginapi.ChatPollOnceResult).Events) != 1 {
		t.Fatalf("retry after Desk error must pass through: res=%+v err=%v", retryRes, err)
	}
	rawOK, _ := json.Marshal(pluginapi.ChatAckActionParams{ActionEventID: "cb-51", MessageID: "901", DecisionKey: "card:55", Accepted: true, AckText: "Принято"})
	if _, err := p.handleChatAckAction(t.Context(), rawOK); err != nil {
		t.Fatalf("ack_action(ok): %v", err)
	}
	// Duplicate after Accepted=true is now blocked by seenDecisions.
	updatesJSON = `[{"update_id":52,"callback_query":{"id":"cb-52","from":{"id":700001},"message":{"message_id":901,"chat":{"id":700001,"type":"private"}},"data":"c:55:approve"}}]`
	if dupRes, err := p.handleChatPollOnce(t.Context(), json.RawMessage(`{"timeout_seconds":0}`)); err != nil || len(dupRes.(pluginapi.ChatPollOnceResult).Events) != 0 {
		t.Fatalf("duplicate after accepted ack must be dropped: res=%+v err=%v", dupRes, err)
	}
	mu.Lock()
	if cleared != 2 || len(answered) != 3 || answered[1] != "Принято" || answered[2] != "Решение уже обработано" {
		t.Fatalf("unexpected final ack state: cleared=%d answered=%v", cleared, answered)
	}
	mu.Unlock()
}

func TestCustomTaskPrefixRoutingAndFallback(t *testing.T) {
	cfgApp, err := ConfigFromInit(pluginapi.InitContext{Config: map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "task_prefix": " app "}, Secrets: map[string]string{"bot_token": testBotToken}}, nil)
	cfgDef, err2 := ConfigFromInit(pluginapi.InitContext{Config: map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}}, Secrets: map[string]string{"bot_token": testBotToken}}, nil)
	if err != nil || cfgApp.TaskPrefix != "APP" || err2 != nil || cfgDef.TaskPrefix != DefaultTaskPrefix {
		t.Fatalf("ConfigFromInit: app=(%+v,%v) def=(%+v,%v)", cfgApp, err, cfgDef, err2)
	}
	appRouter, defRouter := NewInboundRouter(cfgApp, nil), NewInboundRouter(cfgDef, nil)
	appRouter.TrackMessage(CorrelationEntry{MessageID: 600, TaskKey: "APP-42", QuestionID: "q-42"})
	for i, tc := range []struct {
		r                    *InboundRouter
		text, kind, cmd, key string
	}{{appRouter, "/task app-42", KindTaskPrompt, "task", "APP-42"}, {appRouter, "/stop app-42", KindCommand, "stop", "APP-42"}, {defRouter, "/task VRN-99", KindTaskPrompt, "task", "VRN-99"}, {defRouter, "/stop vrn-99", KindCommand, "stop", "VRN-99"}} {
		if ev, err := tc.r.RouteUpdate(t.Context(), makeUserMsg(int64(i+1), int64(20+i), "private", tc.text, nil)); err != nil || ev == nil || ev.Kind != tc.kind || ev.Command != tc.cmd || ev.TaskKey != tc.key {
			t.Fatalf("%s = (%+v, %v)", tc.text, ev, err)
		}
	}
	if ev, err := appRouter.RouteUpdate(t.Context(), makeUserMsg(5, 24, "private", "/stop VRN-42", nil)); err != nil || ev != nil {
		t.Fatalf("/stop VRN-42 on APP prefix must be rejected: (%+v, %v)", ev, err)
	}
	if ev, err := appRouter.RouteUpdate(t.Context(), makeUserMsg(6, 25, "private", "Ок", &Message{MessageID: 600})); err != nil || ev == nil || ev.Kind != KindReply || ev.TaskKey != "APP-42" || ev.QuestionID != "q-42" {
		t.Fatalf("tracked APP-42 reply = (%+v, %v)", ev, err)
	}
	if ev, err := appRouter.RouteUpdate(t.Context(), makeUserMsg(7, 26, "private", "Фикс", &Message{MessageID: 601, Text: "[APP] APP-42 · decision.blocked\nReply with return reason for review #108 rev 3"})); err != nil || ev == nil || ev.Kind != KindReturnReason || ev.TaskKey != "APP-42" || ev.ReviewID != "108" || ev.Rev != 3 {
		t.Fatalf("fallback APP-42 return_reason = (%+v, %v)", ev, err)
	}
}

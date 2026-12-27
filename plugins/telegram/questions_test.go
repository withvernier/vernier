package telegram

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestQuestionHTMLRenderingAndFallbackQuestRe(t *testing.T) {
	ev := NotifyEvent{
		EventType:   "decision.blocked",
		TaskKey:     "VRN-1318",
		GateLevel:   "A1",
		QuestionID:  "42",
		Title:       "Выбрать формат конфига <yaml> & json?",
		Summary:     "Нужно решить, какой формат <хранить> в репозитории.\nВажно учесть читаемость.",
		Options:     []string{"JSON", "YAML <strict>", "  ", "TOML"},
		Recommended: 2,
		DeepLinkURI: "https://vernier.local/q/42?a=1&b=2",
	}

	gotHTML := FormatHTMLNotifyMessage(ev, RedactionSummary)
	wantSubstrings := []string{
		"💬 <b>Вопрос #42</b> · <code>VRN-1318</code>",
		"<b>Выбрать формат конфига &lt;yaml&gt; &amp; json?</b>",
		"Нужно решить, какой формат &lt;хранить&gt; в репозитории.",
		"1. JSON",
		"2. ⭐ <b>YAML &lt;strict&gt;</b> <i>(рекомендуется)</i>",
		"3. TOML",
		"↩️ Свайп-ответ для своего текста",
		`<a href="https://vernier.local/q/42?a=1&amp;b=2">`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(gotHTML, want) {
			t.Errorf("FormatHTMLNotifyMessage(summary) missing %q\ngot:\n%s", want, gotHTML)
		}
	}
	if strings.Contains(gotHTML, "decision.blocked") || strings.Contains(gotHTML, "[VRN]") {
		t.Errorf("FormatHTMLNotifyMessage(summary) leaked raw wire header: %s", gotHTML)
	}

	// Stripped HTML text must remain compatible with fallbackQuestRe and fallbackTaskRe.
	strippedSummary := stripHTMLFallback(gotHTML)
	corr, ok := extractFallbackCorrelation(strippedSummary)
	if !ok || corr.TaskKey != "VRN-1318" || corr.QuestionID != "42" || corr.AwaitingReturnReason {
		t.Fatalf("extractFallbackCorrelation(summary) = (%+v, %v), want TaskKey=VRN-1318 QuestionID=42", corr, ok)
	}

	// metadata_only must hide title, body, options, and recommendation while preserving #ID, task, hint, and fallbackQuestRe.
	gotMeta := FormatHTMLNotifyMessage(ev, RedactionMetadataOnly)
	if !strings.Contains(gotMeta, "💬 <b>Вопрос #42</b> · <code>VRN-1318</code>") || !strings.Contains(gotMeta, "↩️ Свайп-ответ для своего текста") {
		t.Fatalf("FormatHTMLNotifyMessage(metadata_only) missing header/hint:\n%s", gotMeta)
	}
	for _, forbidden := range []string{"Выбрать формат", "репозитории", "JSON", "YAML", "TOML", "рекомендуется"} {
		if strings.Contains(gotMeta, forbidden) {
			t.Errorf("FormatHTMLNotifyMessage(metadata_only) leaked %q:\n%s", forbidden, gotMeta)
		}
	}
	corrMeta, ok := extractFallbackCorrelation(stripHTMLFallback(gotMeta))
	if !ok || corrMeta.TaskKey != "VRN-1318" || corrMeta.QuestionID != "42" {
		t.Fatalf("extractFallbackCorrelation(metadata_only) = (%+v, %v), want TaskKey=VRN-1318 QuestionID=42", corrMeta, ok)
	}

	// Plain text renderer also respects summary and metadata_only.
	gotPlain := FormatNotifyMessage(ev, RedactionSummary)
	if !strings.Contains(gotPlain, "💬 Вопрос #42 · VRN-1318") || !strings.Contains(gotPlain, "2. ⭐ YAML <strict> (рекомендуется)") || !strings.Contains(gotPlain, "↩️ Свайп-ответ для своего текста") {
		t.Fatalf("FormatNotifyMessage(summary) unexpected:\n%s", gotPlain)
	}
	gotPlainMeta := FormatNotifyMessage(ev, RedactionMetadataOnly)
	if strings.Contains(gotPlainMeta, "JSON") || strings.Contains(gotPlainMeta, "Выбрать формат") || !strings.Contains(gotPlainMeta, "💬 Вопрос #42 · VRN-1318") {
		t.Fatalf("FormatNotifyMessage(metadata_only) unexpected:\n%s", gotPlainMeta)
	}
}

func TestQuestionOptionsKeyboard64ByteLimitAndNotifySend(t *testing.T) {
	kb := BuildQuestionOptionsKeyboard("42", []string{"JSON", strings.Repeat("Длинный вариант ", 10), "TOML"}, 2, "https://vernier.local/q/42")
	if kb == nil || len(kb.InlineKeyboard) != 4 {
		t.Fatalf("BuildQuestionOptionsKeyboard = %+v, want 4 rows (3 options + deep link)", kb)
	}
	if kb.InlineKeyboard[0][0].CallbackData != "q:42:1" || kb.InlineKeyboard[0][0].Text != "1. JSON" {
		t.Fatalf("unexpected button 1: %+v", kb.InlineKeyboard[0][0])
	}
	if kb.InlineKeyboard[1][0].CallbackData != "q:42:2" || !strings.HasPrefix(kb.InlineKeyboard[1][0].Text, "⭐ 2. ") || !strings.HasSuffix(kb.InlineKeyboard[1][0].Text, "…") {
		t.Fatalf("unexpected recommended button 2: %+v", kb.InlineKeyboard[1][0])
	}
	if kb.InlineKeyboard[2][0].CallbackData != "q:42:3" {
		t.Fatalf("unexpected button 3: %+v", kb.InlineKeyboard[2][0])
	}
	if kb.InlineKeyboard[3][0].URL != "https://vernier.local/q/42" {
		t.Fatalf("unexpected deep link row: %+v", kb.InlineKeyboard[3][0])
	}
	for rowIdx, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if len(btn.CallbackData) > maxCallbackDataBytes {
				t.Fatalf("row %d callback_data exceeds 64 bytes: %d", rowIdx, len(btn.CallbackData))
			}
		}
	}

	// Exact 64-byte boundary: "q:" (2) + 60 digits + ":1" (2) = 64 bytes -> allowed; 61 digits = 65 bytes -> rejected.
	id60 := strings.Repeat("9", 60)
	if kb60 := BuildQuestionOptionsKeyboard(id60, []string{"Yes"}, 0, ""); kb60 == nil || len(kb60.InlineKeyboard[0][0].CallbackData) != 64 {
		t.Fatalf("64-byte boundary keyboard failed: %+v", kb60)
	}
	id61 := strings.Repeat("9", 61)
	if kb61 := BuildQuestionOptionsKeyboard(id61, []string{"Yes"}, 0, ""); kb61 != nil {
		t.Fatalf("65-byte callback_data must return nil, got %+v", kb61)
	}
	if _, _, ok := ParseQuestionCallback("q:" + id61 + ":1"); ok {
		t.Fatal("ParseQuestionCallback must reject >64-byte callback_data")
	}
	for _, invalid := range []string{"", "q:", "q:42", "q:42:0", "q:42:9", "q:42:01", "q:abc:1", "q:0:1", "c:42:1", "q:42:1:extra"} {
		if _, _, ok := ParseQuestionCallback(invalid); ok {
			t.Errorf("ParseQuestionCallback(%q) should fail", invalid)
		}
	}

	// handleNotifySend attaches option keyboard only when remote decisions enabled and redaction != metadata_only.
	runNotifyCase := func(redaction string, allowRemote bool) capturedSendMsg {
		srv, getReqs := newNotifyCaptureServer(t, nil, 701)
		p, err := newPluginWithBaseURL(nil, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		initPluginForTest(t, p, map[string]any{
			"chat_id":                testChatID,
			"allowed_user_ids":       []string{testUserID},
			"redaction_mode":         redaction,
			"allow_remote_decisions": allowRemote,
		})
		raw, _ := json.Marshal(NotifyEvent{
			EventType:   "decision.blocked",
			TaskKey:     "VRN-1318",
			GateLevel:   "A1",
			QuestionID:  "77",
			Title:       "Какой бэкенд?",
			Summary:     "Детали вопроса",
			Options:     []string{"PostgreSQL", "SQLite"},
			Recommended: 1,
		})
		res, err := p.handleNotifySend(t.Context(), raw)
		if err != nil || res.(NotifySendResult).Status != NotifyStatusDelivered {
			t.Fatalf("handleNotifySend(%s,%v) = (%+v, %v)", redaction, allowRemote, res, err)
		}
		reqs := getReqs()
		if len(reqs) != 1 {
			t.Fatalf("expected 1 sendMessage, got %d", len(reqs))
		}
		return reqs[0]
	}

	reqAllowed := runNotifyCase(RedactionSummary, true)
	if reqAllowed.ReplyMarkup == nil || len(reqAllowed.ReplyMarkup.InlineKeyboard) != 2 || reqAllowed.ReplyMarkup.InlineKeyboard[0][0].CallbackData != "q:77:1" {
		t.Fatalf("expected 2 option buttons in summary+remote mode, got %+v", reqAllowed.ReplyMarkup)
	}
	reqMeta := runNotifyCase(RedactionMetadataOnly, true)
	if reqMeta.ReplyMarkup != nil || strings.Contains(reqMeta.Text, "PostgreSQL") {
		t.Fatalf("metadata_only must suppress options and keyboard, got %+v", reqMeta)
	}
	reqNoRemote := runNotifyCase(RedactionSummary, false)
	if reqNoRemote.ReplyMarkup != nil {
		t.Fatalf("allow_remote_decisions=false must suppress keyboard, got %+v", reqNoRemote.ReplyMarkup)
	}
}

func TestQuestionCallbackRoutingDeduplicationAndCanAcceptRemoteDecision(t *testing.T) {
	var mu sync.Mutex
	var answered []string
	var cleared int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			var body struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			answered = append(answered, body.Text)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			mu.Lock()
			cleared++
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bot, err := newBotClientWithBaseURL(srv.URL, testBotToken, DefaultRequestTimeout)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Immediate mode: routes q:77:2, populates fields, deduplicates second click on q:77:1.
	router := NewInboundRouter(PluginConfig{
		ChatID:               testChatID,
		AllowedUserIDs:       []string{testUserID},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
	}, bot)
	router.TrackMessage(CorrelationEntry{MessageID: 801, TaskKey: "VRN-1318", QuestionID: "77"})

	ev, err := router.RouteUpdate(t.Context(), makeCallbackUpd(1, 801, "private", "cb-1", "q:77:2"))
	if err != nil || ev == nil {
		t.Fatalf("RouteUpdate(q:77:2) = (%+v, %v)", ev, err)
	}
	if ev.Kind != KindQuestionCallback || ev.QuestionID != "77" || ev.TaskKey != "VRN-1318" || ev.Action != "q:77:2" || ev.Command != "answer_question" || ev.ChatType != "private" || ev.CallbackQueryID != "cb-1" {
		t.Fatalf("unexpected question callback event: %+v", ev)
	}
	// Duplicate click on another option of the same question must be deduplicated.
	dupEv, err := router.RouteUpdate(t.Context(), makeCallbackUpd(2, 801, "private", "cb-2", "q:77:1"))
	if err != nil || dupEv != nil {
		t.Fatalf("duplicate question callback must be dropped: ev=%+v err=%v", dupEv, err)
	}

	// 2. Deferred AckCallback mode: deduplicates after AckCallback(DecisionKey="q:88", Accepted=true).
	routerDeferred := NewInboundRouter(PluginConfig{
		ChatID:               testChatID,
		AllowedUserIDs:       []string{testUserID},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
	}, bot)
	routerDeferred.deferCallbackAck = true
	ev88, err := routerDeferred.RouteUpdate(t.Context(), makeCallbackUpd(10, 802, "private", "cb-88", "q:88:1"))
	if err != nil || ev88 == nil || ev88.QuestionID != "88" {
		t.Fatalf("deferred RouteUpdate(q:88:1) = (%+v, %v)", ev88, err)
	}
	routerDeferred.AckCallback(t.Context(), TelegramAckCallbackParams{
		CallbackQueryID: "cb-88",
		MessageID:       802,
		DecisionKey:     "q:88",
		Accepted:        true,
		AckText:         "Ответ принят",
	})
	dup88, err := routerDeferred.RouteUpdate(t.Context(), makeCallbackUpd(11, 802, "private", "cb-88-dup", "q:88:2"))
	if err != nil || dup88 != nil {
		t.Fatalf("deferred duplicate q:88 must be dropped: ev=%+v err=%v", dup88, err)
	}

	// 3. Fail-closed CanAcceptRemoteDecision: remote disabled, group chat, multi-user allowlist.
	denyCases := []struct {
		name     string
		cfg      PluginConfig
		chatType string
	}{
		{"remote_disabled", PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: false}, "private"},
		{"group_chat", PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID}, AllowRemoteDecisions: true}, "group"},
		{"multi_user", PluginConfig{ChatID: testChatID, AllowedUserIDs: []string{testUserID, "700002"}, AllowRemoteDecisions: true}, "private"},
	}
	for i, tc := range denyCases {
		rDeny := NewInboundRouter(tc.cfg, bot)
		got, err := rDeny.RouteUpdate(t.Context(), makeCallbackUpd(int64(20+i), 810, tc.chatType, "cb-deny", "q:99:1"))
		if err != nil || got != nil {
			t.Fatalf("CanAcceptRemoteDecision fail-closed (%s): got=(%+v, %v), want (nil, nil)", tc.name, got, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if cleared < 3 || len(answered) < 6 {
		t.Fatalf("expected markup clears >=3 and callback answers >=6, got cleared=%d answered=%v", cleared, answered)
	}
}

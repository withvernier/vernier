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
	"strings"
	"testing"
	"time"

	"vernier/pkg/pluginapi"
)

func sampleCanonicalTime() time.Time {
	return time.Date(2026, 12, 29, 4, 30, 0, 0, time.UTC)
}

func makeV1Event(kind pluginapi.NotifyEventKind, taskKey, title, summary, deepLink string, attrs map[string]string) pluginapi.NotifySendParams {
	return pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{
			SchemaVersion: pluginapi.NotifySchemaVersion,
			Kind:          kind,
			Priority:      pluginapi.NotifyPriorityP1,
			RiskLevel:     pluginapi.NotifyRiskHigh,
			RedactionMode: pluginapi.NotifyRedactionSummary,
			ProjectID:     "proj-vernier",
			TaskKey:       taskKey,
			OccurredAt:    sampleCanonicalTime(),
			Title:         title,
			Summary:       summary,
			DeepLink:      deepLink,
			Attributes:    attrs,
		},
		Channel: testChatID,
	}
}

func mustSendNotifyV1(t *testing.T, p *Plugin, params pluginapi.NotifySendParams) pluginapi.NotifySendResult {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal NotifySendParams: %v", err)
	}
	res, err := p.handleNotifySend(t.Context(), raw)
	if err != nil {
		t.Fatalf("handleNotifySend(v1): %v", err)
	}
	out, ok := res.(pluginapi.NotifySendResult)
	if !ok {
		t.Fatalf("handleNotifySend(v1) result type = %T, want pluginapi.NotifySendResult", res)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal NotifySendResult: %v", err)
	}
	if _, err := pluginapi.ParseNotifySendResult(encoded); err != nil {
		t.Fatalf("ParseNotifySendResult(%s): %v", string(encoded), err)
	}
	return out
}

func assertTrackedCorrelation(t *testing.T, p *Plugin, msgID int64, wantTask, wantQuestion, wantReview string, wantRev int64) *InboundRouter {
	t.Helper()
	_, _, router, err := p.requireState()
	if err != nil {
		t.Fatalf("requireState: %v", err)
	}
	router.mu.Lock()
	entry, ok := router.corrMap[msgID]
	router.mu.Unlock()
	if !ok || entry.TaskKey != wantTask || entry.QuestionID != wantQuestion || entry.ReviewID != wantReview || entry.Rev != wantRev {
		t.Fatalf("corrMap[%d] = (%+v, %v), want task=%q q=%q revID=%q rev=%d", msgID, entry, ok, wantTask, wantQuestion, wantReview, wantRev)
	}
	return router
}

func TestNotifyV1A2AcceptanceButtonsAndCorrelation(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 701)
	p := mustTestPlugin(t, srv.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID},
		"redaction_mode": RedactionSummary, "allow_remote_decisions": true,
	})

	params := makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "VRN-1392",
		"VRN-1392 · A2 Приёмка R1", "Все проверки <go test -race> & vet зелёные",
		"https://vernier.example.invalid/reviews/55",
		map[string]string{
			"gate_level": "A2", "review_id": "55", "rev": "120", "chat_type": "private",
			"part": "R1", "checks": "go test -race PASS", "commit_sha": "a1b2c3d",
		},
	)
	params.IdempotencyKey = "a2-55-120"
	params.Event.StateDigest = "rev-120"

	res := mustSendNotifyV1(t, p, params)
	if !res.Delivered || res.MessageID != "701" || res.Provider != notifyProviderID {
		t.Fatalf("A2 result = %+v, want delivered/701/%s", res, notifyProviderID)
	}
	reqs := getReqs()
	if len(reqs) != 1 || reqs[0].ParseMode != ParseModeHTML {
		t.Fatalf("A2 sendMessage = %+v", reqs)
	}
	for _, want := range []string{
		"<b>[VRN] VRN-1392 · decision.blocked · A2</b>",
		"<b>VRN-1392 · A2 Приёмка R1</b>",
		"Все проверки &lt;go test -race&gt; &amp; vet зелёные",
		"• Часть: <code>R1</code>", "• Проверки: go test -race PASS", "• Коммит: <code>a1b2c3d</code>",
	} {
		if !strings.Contains(reqs[0].Text, want) {
			t.Fatalf("A2 HTML missing %q:\n%s", want, reqs[0].Text)
		}
	}
	if reqs[0].ReplyMarkup == nil || len(reqs[0].ReplyMarkup.InlineKeyboard) != 2 {
		t.Fatalf("A2 ReplyMarkup = %+v, want 2 rows", reqs[0].ReplyMarkup)
	}
	if row0 := reqs[0].ReplyMarkup.InlineKeyboard[0]; len(row0) != 2 || row0[0].CallbackData != "vrn:d:55:120:approve" || row0[1].CallbackData != "vrn:d:55:120:return" {
		t.Fatalf("A2 decision buttons = %+v", row0)
	}
	if reqs[0].ReplyMarkup.InlineKeyboard[1][0].URL != "https://vernier.example.invalid/reviews/55" {
		t.Fatalf("A2 deep link row = %+v", reqs[0].ReplyMarkup.InlineKeyboard[1])
	}

	router := assertTrackedCorrelation(t, p, 701, "VRN-1392", "", "55", 120)
	cbEv, err := router.RouteUpdate(t.Context(), makeCallbackUpd(1, 701, "private", "cb-a2", "vrn:d:55:120:approve"))
	if err != nil || cbEv == nil || cbEv.Kind != KindDecisionCallback || cbEv.TaskKey != "VRN-1392" || cbEv.ReviewID != "55" || cbEv.Rev != 120 {
		t.Fatalf("routed A2 callback = (%+v, %v)", cbEv, err)
	}
}

func TestNotifyV1A4ReviewAndMergeButtonsAndCorrelation(t *testing.T) {
	srvRev, getRevReqs := newNotifyCaptureServer(t, nil, 710)
	pRev := mustTestPlugin(t, srvRev.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true,
	})
	resRev := mustSendNotifyV1(t, pRev, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "VRN-1392",
		"VRN-1392 · A4 Финальная приёмка", "Готово к слиянию в main",
		"https://vernier.example.invalid/reviews/88",
		map[string]string{"gate_level": "A4", "review_id": "88", "rev": "205", "chat_type": "private"},
	))
	if !resRev.Delivered || resRev.MessageID != "710" {
		t.Fatalf("A4 review result = %+v", resRev)
	}
	revReqs := getRevReqs()
	if len(revReqs) != 1 || revReqs[0].ReplyMarkup == nil || len(revReqs[0].ReplyMarkup.InlineKeyboard) != 2 {
		t.Fatalf("A4 review sendMessage = %+v", revReqs)
	}
	if row0 := revReqs[0].ReplyMarkup.InlineKeyboard[0]; row0[0].CallbackData != "vrn:d:88:205:approve" || row0[1].CallbackData != "vrn:d:88:205:return" {
		t.Fatalf("A4 review decision buttons = %+v", row0)
	}
	assertTrackedCorrelation(t, pRev, 710, "VRN-1392", "", "88", 205)

	// A4 merge-ready without review_id emits merge button m:<TASK>:<rev>.
	srvMerge, getMergeReqs := newNotifyCaptureServer(t, nil, 711)
	pMerge := mustTestPlugin(t, srvMerge.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true,
	})
	resMerge := mustSendNotifyV1(t, pMerge, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "VRN-1392",
		"VRN-1392 готова к A4-слиянию", "Ветка синхронизирована с main",
		"https://vernier.example.invalid/tasks/VRN-1392",
		map[string]string{"gate_level": "A4", "rev": "206", "chat_type": "private"},
	))
	if !resMerge.Delivered || resMerge.MessageID != "711" {
		t.Fatalf("A4 merge result = %+v", resMerge)
	}
	mergeReqs := getMergeReqs()
	if len(mergeReqs) != 1 || mergeReqs[0].ReplyMarkup == nil || len(mergeReqs[0].ReplyMarkup.InlineKeyboard) != 2 {
		t.Fatalf("A4 merge sendMessage = %+v", mergeReqs)
	}
	if btn := mergeReqs[0].ReplyMarkup.InlineKeyboard[0][0]; btn.CallbackData != "m:VRN-1392:206" {
		t.Fatalf("A4 merge button = %+v, want m:VRN-1392:206", btn)
	}
	assertTrackedCorrelation(t, pMerge, 711, "VRN-1392", "", "", 206)
}

func TestNotifyV1CoordinatorCardEmptyTaskKeyButtonsAndCorrelation(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 850)
	p := mustTestPlugin(t, srv.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID},
		"redaction_mode": RedactionSummary, "allow_remote_decisions": true,
	})

	res := mustSendNotifyV1(t, p, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "",
		"[Карточка #42] Запустить волну из 3 задач", "Независимые задачи готовы к запуску в worktree",
		"https://vernier.example.invalid/cards/42",
		map[string]string{"gate_level": "CARD", "review_id": "card:42", "card_kind": "wave_launch", "chat_type": "private"},
	))
	if !res.Delivered || res.MessageID != "850" || res.Provider != notifyProviderID {
		t.Fatalf("CARD result = %+v", res)
	}
	reqs := getReqs()
	if len(reqs) != 1 || reqs[0].ParseMode != ParseModeHTML {
		t.Fatalf("CARD sendMessage = %+v", reqs)
	}
	if !strings.HasPrefix(reqs[0].Text, "<b>📋 Карточка Координатора #42</b>\n") {
		t.Fatalf("CARD header mismatch:\n%s", reqs[0].Text)
	}
	if strings.Contains(reqs[0].Text, "decision.blocked") || strings.Contains(reqs[0].Text, "[VRN]") || strings.Contains(reqs[0].Text, "<code></code>") {
		t.Fatalf("CARD HTML leaked machine header or empty code tag:\n%s", reqs[0].Text)
	}
	if reqs[0].ReplyMarkup == nil || len(reqs[0].ReplyMarkup.InlineKeyboard) != 2 {
		t.Fatalf("CARD ReplyMarkup = %+v, want 2 rows", reqs[0].ReplyMarkup)
	}
	if row0 := reqs[0].ReplyMarkup.InlineKeyboard[0]; row0[0].CallbackData != "c:42:approve" || row0[1].CallbackData != "c:42:dismiss" {
		t.Fatalf("CARD buttons = %+v", row0)
	}

	router := assertTrackedCorrelation(t, p, 850, "", "", "card:42", 0)
	cbEv, err := router.RouteUpdate(t.Context(), makeCallbackUpd(1, 850, "private", "cb-card-42", "c:42:approve"))
	if err != nil || cbEv == nil || cbEv.Command != "decide_card" || cbEv.ReviewID != "42" || cbEv.Action != "approve" {
		t.Fatalf("routed CARD callback = (%+v, %v)", cbEv, err)
	}

	// Monotonic redaction: plugin metadata_only strips title/summary even when event is summary.
	srvMeta, getMeta := newNotifyCaptureServer(t, nil, 851)
	pMeta := mustTestPlugin(t, srvMeta.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID},
		"redaction_mode": RedactionMetadataOnly, "allow_remote_decisions": false,
	})
	_ = mustSendNotifyV1(t, pMeta, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "", "Секретный заголовок", "Секретное описание",
		"https://vernier.example.invalid/cards/99",
		map[string]string{"gate_level": "CARD", "review_id": "card:99"},
	))
	metaReqs := getMeta()
	if len(metaReqs) != 1 || metaReqs[0].ReplyMarkup != nil || strings.Contains(metaReqs[0].Text, "Секрет") || !strings.Contains(metaReqs[0].Text, "Карточка Координатора #99") {
		t.Fatalf("metadata_only CARD send = %+v", metaReqs)
	}
}

func TestNotifyV1QuestionsProposalsAndCompletion(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 860)
	p := mustTestPlugin(t, srv.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true,
	})

	// 1. A1 Question with options + swipe-reply correlation.
	_ = mustSendNotifyV1(t, p, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "VRN-1392",
		"Выбрать режим доставки?", "Укажите предпочтительный вариант", "",
		map[string]string{
			"gate_level": "A1", "question_id": "77",
			"option_1": "Синхронно", "option_2": "Асинхронно", "recommended_idx": "2", "chat_type": "private",
		},
	))
	router := assertTrackedCorrelation(t, p, 860, "VRN-1392", "77", "", 0)
	evReply, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 900, "private", "Мой ответ", &Message{MessageID: 860}))
	if err != nil || evReply == nil || evReply.Kind != KindReply || evReply.TaskKey != "VRN-1392" || evReply.QuestionID != "77" {
		t.Fatalf("swipe-reply to canonical A1 question = (%+v, %v)", evReply, err)
	}

	// 2. Proposal with proposal_id attribute and rev.
	_ = mustSendNotifyV1(t, p, makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "", "Новое предложение по CLI", "Добавить флаг --compact", "",
		map[string]string{"gate_level": "A2", "proposal_id": "91", "rev": "310", "chat_type": "private"},
	))

	// 3. Completion / shift.summary with digest items -> no buttons.
	compParams := makeV1Event(
		pluginapi.NotifyEventShiftSummary, "VRN-1392", "VRN-1392 влита в main", "", "",
		map[string]string{"event_type": "merge_completed"},
	)
	compParams.Event.DigestItems = []pluginapi.NotifyDigestItem{
		{Kind: pluginapi.NotifyEventBudgetAlert, Priority: pluginapi.NotifyPriorityP2, TaskKey: "VRN-1390", Title: "Сводка бюджета"},
	}
	_ = mustSendNotifyV1(t, p, compParams)

	reqs := getReqs()
	if len(reqs) != 3 {
		t.Fatalf("captured %d requests, want 3", len(reqs))
	}
	if reqs[0].ReplyMarkup == nil || len(reqs[0].ReplyMarkup.InlineKeyboard) != 2 || reqs[0].ReplyMarkup.InlineKeyboard[0][0].CallbackData != "q:77:1" || reqs[0].ReplyMarkup.InlineKeyboard[1][0].CallbackData != "q:77:2" {
		t.Fatalf("A1 question buttons = %+v", reqs[0].ReplyMarkup)
	}
	if reqs[1].ReplyMarkup == nil || reqs[1].ReplyMarkup.InlineKeyboard[0][0].CallbackData != "p:91:310:take" || !strings.HasPrefix(reqs[1].Text, "<b>📥 Предложение #91</b>\n") {
		t.Fatalf("proposal send = %+v", reqs[1])
	}
	if reqs[2].ReplyMarkup != nil || !strings.HasPrefix(reqs[2].Text, "✅ <b>VRN-1392</b> — влита в main") || !strings.Contains(reqs[2].Text, "VRN-1390 — Сводка бюджета") {
		t.Fatalf("completion send = %+v", reqs[2])
	}
}

func TestNotifyV1ControlCasesInvalidParamsAndLegacyCompatibility(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 901)
	p := mustTestPlugin(t, srv.URL, map[string]any{
		"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true,
	})

	invalidInputs := []struct{ name, raw string }{
		{"empty_body", ``},
		{"malformed_json", `{bad`},
		{"empty_object", `{}`},
		{"null_body", `null`},
		{"empty_event", `{"event":{}}`},
		{"null_event", `{"event":null}`},
		{"incomplete_event", `{"event":{"schema_version":"notify.v1"}}`},
		{"bad_schema_version", `{"event":{"schema_version":"notify.v2","kind":"decision.blocked","priority":"P1","redaction_mode":"summary","occurred_at":"2026-12-29T04:30:00Z","title":"x"}}`},
		{"unknown_top_field", `{"event":{"schema_version":"notify.v1","kind":"decision.blocked","priority":"P1","redaction_mode":"summary","occurred_at":"2026-12-29T04:30:00Z","title":"x"},"unexpected":true}`},
		{"adr0048_surveillance", `{"event":{"schema_version":"notify.v1","kind":"decision.blocked","priority":"P1","redaction_mode":"summary","occurred_at":"2026-12-29T04:30:00Z","title":"x","attributes":{"operator_id":"u1"}}}`},
		{"legacy_empty_type", `{"event_type":"   ","task_key":"VRN-1392"}`},
		{"legacy_unknown_field", `{"event_type":"decision.blocked","unknown_legacy":"x"}`},
	}
	for _, tc := range invalidInputs {
		res, err := p.handleNotifySend(t.Context(), json.RawMessage(tc.raw))
		var rpcErr *pluginapi.RPCError
		if err == nil || res != nil || !errors.As(err, &rpcErr) || rpcErr.Code != pluginapi.ErrCodeInvalidParams {
			t.Fatalf("case %s: got (%+v, %v), want ErrCodeInvalidParams", tc.name, res, err)
		}
	}
	if len(getReqs()) != 0 {
		t.Fatalf("invalid inputs must not send Telegram messages, got %d", len(getReqs()))
	}

	// Legacy flat NotifySendPayload remains backward-compatible.
	legacyRaw, _ := json.Marshal(NotifySendPayload{
		NotifyEvent: NotifyEvent{EventType: "decision.blocked", TaskKey: "VRN-1392", GateLevel: "A2", Title: "Legacy A2", ReviewID: "33", Rev: 9},
	})
	legacyRes, err := p.handleNotifySend(t.Context(), legacyRaw)
	if nr, ok := legacyRes.(NotifySendResult); err != nil || !ok || nr.Status != NotifyStatusDelivered || nr.ExternalID != "901" {
		t.Fatalf("legacy handleNotifySend = (%T %+v, %v)", legacyRes, legacyRes, err)
	}

	// Uninitialized plugin returns ErrCodeNotInitialized; Bot API failure returns ErrCodeUnavailable.
	uninit, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	rawValid, _ := json.Marshal(makeV1Event(pluginapi.NotifyEventShiftSummary, "", "Сводка", "", "", nil))
	var rpcErr *pluginapi.RPCError
	if _, err := uninit.handleNotifySend(t.Context(), rawValid); !errors.As(err, &rpcErr) || rpcErr.Code != pluginapi.ErrCodeNotInitialized {
		t.Fatalf("uninitialized err = %v, want ErrCodeNotInitialized", err)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/setMyCommands") {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"chat not found"}`)
	}))
	defer failSrv.Close()
	pFail := mustTestPlugin(t, failSrv.URL, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}})
	if _, err := pFail.handleNotifySend(t.Context(), rawValid); !errors.As(err, &rpcErr) || rpcErr.Code != pluginapi.ErrCodeUnavailable {
		t.Fatalf("Bot API failure err = %v, want ErrCodeUnavailable", err)
	}
}

func TestNotifyV1ServerNDJSONRoundTrip(t *testing.T) {
	srv, getReqs := newNotifyCaptureServer(t, nil, 955)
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

	initLine := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-telegram","config":{"chat_id":"%s","allowed_user_ids":["%s"],"redaction_mode":"summary","allow_remote_decisions":true}}}`, testChatID, testUserID)
	if r := call(initLine); r.Error != nil {
		t.Fatalf("initialize failed: %+v", r.Error)
	}
	paramsBytes, _ := json.Marshal(makeV1Event(
		pluginapi.NotifyEventDecisionBlocked, "VRN-1392", "A2 Приёмка", "Готово к проверке", "",
		map[string]string{"gate_level": "A2", "review_id": "55", "rev": "120", "chat_type": "private"},
	))
	rNotify := call(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"notify/send","params":%s}`, string(paramsBytes)))
	if rNotify.Error != nil {
		t.Fatalf("canonical notify/send failed: %+v", rNotify.Error)
	}
	parsedRes, err := pluginapi.ParseNotifySendResult(rNotify.Result)
	if err != nil || !parsedRes.Delivered || parsedRes.MessageID != "955" || parsedRes.Provider != notifyProviderID {
		t.Fatalf("parsed result = (%+v, %v), raw=%s", parsedRes, err, string(rNotify.Result))
	}
	if rBad := call(`{"jsonrpc":"2.0","id":3,"method":"notify/send","params":{"event":{}}}`); rBad.Error == nil || rBad.Error.Code != pluginapi.ErrCodeInvalidParams {
		t.Fatalf("empty event response = %+v, want ErrCodeInvalidParams", rBad)
	}
	_ = call(`{"jsonrpc":"2.0","id":4,"method":"plugin/shutdown"}`)
	_ = reqW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if reqs := getReqs(); len(reqs) != 1 || reqs[0].ReplyMarkup == nil {
		t.Fatalf("captured NDJSON sendMessage = %+v", reqs)
	}
}

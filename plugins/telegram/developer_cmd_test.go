package telegram

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDefaultBotCommandsIncludesDeveloper(t *testing.T) {
	cmds := DefaultBotCommands()
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		if !botCommandNameRe.MatchString(cmd.Command) || strings.TrimSpace(cmd.Description) == "" {
			t.Fatalf("invalid default bot command: %+v", cmd)
		}
		names = append(names, cmd.Command)
	}
	if !slices.Contains(names, DeveloperCommandName) {
		t.Fatalf("DefaultBotCommands missing %q (got %v)", DeveloperCommandName, names)
	}
	dev := DeveloperBotCommand()
	if dev.Command != DeveloperCommandName || dev.Description != "Режим разработчика и пульт Desk" {
		t.Fatalf("unexpected DeveloperBotCommand: %+v", dev)
	}
}

func TestDeveloperCmdSlashParsing(t *testing.T) {
	router := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
		BotToken:             testBotToken,
	}, nil)

	valid := []struct {
		id      int64
		text    string
		wantAct string
		wantKey string
		wantTxt string
	}{
		{1, "/developer", "", "", ""},
		{2, "/developer@VernierBot", "", "", ""},
		{3, "/developer on", "on", "", "on"},
		{4, "/developer OFF", "off", "", "off"},
		{5, "/developer@VernierBot fleet", "fleet", "", "fleet"},
		{6, "/developer logs", "logs", "", "logs"},
		{7, "/developer logs 2736", "logs", "", "logs 2736"},
		{8, "/developer logs vrn-1348", "logs", "VRN-1348", "logs VRN-1348"},
		{9, "/developer doctor", "doctor", "", "doctor"},
		{10, "/developer git", "git", "", "git"},
		{11, "/developer retry", "retry", "", "retry"},
		{12, "/developer retry disp_42", "retry", "", "retry disp_42"},
		{13, "/developer retry VRN-42", "retry", "VRN-42", "retry VRN-42"},
		{14, "/developer breaker", "breaker", "", "breaker"},
		{15, "/developer prune", "prune", "", "prune"},
		{16, "/developer cleanup", "cleanup", "", "cleanup"},
		{17, "/developer@VernierBot cleanup", "cleanup", "", "cleanup"},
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
		if ev.Kind != KindCommand || ev.Command != DeveloperCommandName || ev.Action != tc.wantAct || ev.TaskKey != tc.wantKey || ev.Text != tc.wantTxt || ev.ChatType != "private" {
			t.Fatalf("RouteUpdate(%q) = %+v, want cmd=%q act=%q key=%q text=%q", tc.text, ev, DeveloperCommandName, tc.wantAct, tc.wantKey, tc.wantTxt)
		}
	}

	invalid := []string{
		"/developer unknown",
		"/developer on extra",
		"/developer off now",
		"/developer fleet all",
		"/developer doctor --fix",
		"/developer git status",
		"/developer breaker reset",
		"/developer prune --force",
		"/developer cleanup --force",
		"/developer cleanup confirm",
		"/developer logs a b",
		"/developer logs ../secret",
		"/developer logs --all",
		"/developer logs VRN-0",
		"/developer retry bad/id",
		"/developer retry ;rm",
		"/developer logs " + strings.Repeat("a", 49),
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
			t.Fatalf("RouteUpdate(%q) must fail closed, got (%+v, %v)", text, ev, err)
		}
	}
}

func TestDeveloperCmdCallbackParsingAndKeyboards(t *testing.T) {
	valid := []struct {
		raw, wantAct, wantTarget string
	}{
		{"dev:toggle", "toggle", ""},
		{"dev:on", "on", ""},
		{"dev:off", "off", ""},
		{"dev:fleet", "fleet", ""},
		{"dev:logs", "logs", ""},
		{"dev:logs:2736", "logs", "2736"},
		{"dev:logs:vrn-1348", "logs", "VRN-1348"},
		{"dev:doctor", "doctor", ""},
		{"dev:git", "git", ""},
		{"dev:retry", "retry", ""},
		{"dev:retry:run_9", "retry", "run_9"},
		{"dev:breaker", "breaker", ""},
		{"dev:prune", "prune", ""},
		{"dev:prune:confirm", "prune:confirm", ""},
		{"dev:prune:cancel", "prune:cancel", ""},
		{"dev:cleanup", "cleanup", ""},
		{"dev:cleanup:confirm", "cleanup:confirm", ""},
		{"dev:cleanup:cancel", "cleanup:cancel", ""},
	}
	for _, tc := range valid {
		act, target, ok := ParseDeveloperCallback(tc.raw)
		if !ok || act != tc.wantAct || target != tc.wantTarget {
			t.Fatalf("ParseDeveloperCallback(%q) = (%q,%q,%v), want (%q,%q,true)", tc.raw, act, target, ok, tc.wantAct, tc.wantTarget)
		}
	}

	invalid := []string{
		"",
		"dev:",
		"dev:unknown",
		"dev:TOGGLE",
		"dev:on:1",
		"dev:off:extra",
		"dev:fleet:1",
		"dev:doctor:fix",
		"dev:git:pull",
		"dev:breaker:trip",
		"dev:prune:force",
		"dev:prune:confirm:extra",
		"dev:cleanup:force",
		"dev:cleanup:confirm:extra",
		"dev:logs:",
		"dev:logs:../etc",
		"dev:logs:--all",
		"dev:logs:VRN-0",
		"dev:logs:a:b",
		"dev:logs:" + strings.Repeat("a", 56), // 65 bytes > 64-byte Telegram limit
		"m:all",
		"w:mode:armed",
	}
	for _, bad := range invalid {
		if act, target, ok := ParseDeveloperCallback(bad); ok {
			t.Fatalf("ParseDeveloperCallback(%q) unexpectedly succeeded: (%q,%q)", bad, act, target)
		}
	}

	for _, enabled := range []bool{false, true} {
		kb := BuildDeveloperPanelKeyboard(enabled)
		if kb == nil || len(kb.InlineKeyboard) != 4 {
			t.Fatalf("unexpected developer panel keyboard (enabled=%v): %+v", enabled, kb)
		}
		for _, row := range kb.InlineKeyboard {
			for _, btn := range row {
				if len(btn.CallbackData) > maxCallbackDataBytes {
					t.Fatalf("button %q exceeds 64 bytes", btn.CallbackData)
				}
				if _, _, ok := ParseDeveloperCallback(btn.CallbackData); !ok {
					t.Fatalf("panel button %q failed ParseDeveloperCallback", btn.CallbackData)
				}
			}
		}
	}

	pruneKB := BuildDeveloperPruneConfirmKeyboard()
	if pruneKB == nil || len(pruneKB.InlineKeyboard) != 1 || len(pruneKB.InlineKeyboard[0]) != 2 {
		t.Fatalf("unexpected prune confirm keyboard: %+v", pruneKB)
	}
	for _, btn := range pruneKB.InlineKeyboard[0] {
		if _, _, ok := ParseDeveloperCallback(btn.CallbackData); !ok {
			t.Fatalf("prune button %q failed ParseDeveloperCallback", btn.CallbackData)
		}
	}

	cleanupKB := BuildDeveloperCleanupConfirmKeyboard()
	if cleanupKB == nil || len(cleanupKB.InlineKeyboard) != 1 || len(cleanupKB.InlineKeyboard[0]) != 2 {
		t.Fatalf("unexpected cleanup confirm keyboard: %+v", cleanupKB)
	}
	for _, btn := range cleanupKB.InlineKeyboard[0] {
		if _, _, ok := ParseDeveloperCallback(btn.CallbackData); !ok {
			t.Fatalf("cleanup button %q failed ParseDeveloperCallback", btn.CallbackData)
		}
	}
}

func TestDeveloperCmdCallbackRouting(t *testing.T) {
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

	evLogs, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-1",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 40, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:logs:vrn-1348",
		},
	})
	if err != nil || evLogs == nil || evLogs.Kind != KindCommand || evLogs.Command != DeveloperCallbackCommandName ||
		evLogs.Action != "logs" || evLogs.Text != "logs VRN-1348" || evLogs.TaskKey != "VRN-1348" ||
		evLogs.CallbackQueryID != "cb-dev-1" || evLogs.CallbackData != "dev:logs:vrn-1348" {
		t.Fatalf("authorized dev:logs callback = (%+v, %v)", evLogs, err)
	}

	evToggle, err := router.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 11,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-2",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 41, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:toggle",
		},
	})
	if err != nil || evToggle == nil || evToggle.Command != DeveloperCallbackCommandName ||
		evToggle.Action != "toggle" || evToggle.Text != "toggle" || evToggle.CallbackData != "dev:toggle" {
		t.Fatalf("authorized dev:toggle callback = (%+v, %v)", evToggle, err)
	}

	// Non-deferred mode clears markup and answers on prune:confirm / prune:cancel.
	immRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	evPruneCancel, err := immRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 12,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-3",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 42, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:prune:cancel",
		},
	})
	if err != nil || evPruneCancel == nil || evPruneCancel.Command != DeveloperCallbackCommandName ||
		evPruneCancel.Action != "prune:cancel" || evPruneCancel.Text != "prune:cancel" || evPruneCancel.CallbackData != "dev:prune:cancel" {
		t.Fatalf("immediate dev:prune:cancel callback = (%+v, %v)", evPruneCancel, err)
	}

	evCleanupCancel, err := immRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 13,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-4",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 43, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:cleanup:cancel",
		},
	})
	if err != nil || evCleanupCancel == nil || evCleanupCancel.Command != DeveloperCallbackCommandName ||
		evCleanupCancel.Action != "cleanup:cancel" || evCleanupCancel.Text != "cleanup:cancel" || evCleanupCancel.CallbackData != "dev:cleanup:cancel" {
		t.Fatalf("immediate dev:cleanup:cancel callback = (%+v, %v)", evCleanupCancel, err)
	}
	evCleanupConfirm, err := immRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 14,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-5",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 44, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:cleanup:confirm",
		},
	})
	if err != nil || evCleanupConfirm == nil || evCleanupConfirm.Command != DeveloperCallbackCommandName ||
		evCleanupConfirm.Action != "cleanup:confirm" || evCleanupConfirm.Text != "cleanup:confirm" || evCleanupConfirm.CallbackData != "dev:cleanup:confirm" {
		t.Fatalf("immediate dev:cleanup:confirm callback = (%+v, %v)", evCleanupConfirm, err)
	}

	answered, cleared := stats()
	if cleared != 3 || len(answered) != 3 {
		t.Fatalf("expected 3 clears and 3 callback answers, got cleared=%d answered=%v", cleared, answered)
	}
}

func TestDeveloperCmdCallbackFailClosedPolicy(t *testing.T) {
	bot, stats := newCallbackMockServer(t)

	// Fail-closed when AllowRemoteDecisions=false.
	disabledRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: false,
		PollTimeoutSeconds:   25,
	}, bot)
	for i, data := range []string{"dev:toggle", "dev:prune:confirm", "dev:cleanup:confirm"} {
		evBlocked, err := disabledRouter.RouteUpdate(context.Background(), TelegramUpdate{
			UpdateID: int64(20 + i),
			CallbackQuery: &CallbackQuery{
				ID:      "cb-dev-off",
				From:    BotUser{ID: 86481605},
				Message: &Message{MessageID: 43, Chat: Chat{ID: 86481605, Type: "private"}},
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
	if evGroup, err := groupRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 30,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-group",
			From:    BotUser{ID: 86481605},
			Message: &Message{MessageID: 44, Chat: Chat{ID: -100123, Type: "supergroup"}},
			Data:    "dev:fleet",
		},
	}); err != nil || evGroup != nil {
		t.Fatalf("group chat must block dev:fleet, got (%+v, %v)", evGroup, err)
	}

	// Fail-closed for unauthorized user.
	privateRouter := NewInboundRouter(PluginConfig{
		ChatID:               "86481605",
		AllowedUserIDs:       []string{"86481605"},
		RedactionMode:        RedactionSummary,
		AllowRemoteDecisions: true,
		PollTimeoutSeconds:   25,
	}, bot)
	if evUnauth, err := privateRouter.RouteUpdate(context.Background(), TelegramUpdate{
		UpdateID: 31,
		CallbackQuery: &CallbackQuery{
			ID:      "cb-dev-unauth",
			From:    BotUser{ID: 999999},
			Message: &Message{MessageID: 45, Chat: Chat{ID: 86481605, Type: "private"}},
			Data:    "dev:doctor",
		},
	}); err != nil || evUnauth != nil {
		t.Fatalf("unauthorized user must be dropped, got (%+v, %v)", evUnauth, err)
	}

	answered, cleared := stats()
	if cleared != 0 || len(answered) != 4 {
		t.Fatalf("expected 0 clears and 4 refusal answers, got cleared=%d answered=%v", cleared, answered)
	}
}

func sampleRichNotifyPayload(devMode string) NotifySendPayload {
	return NotifySendPayload{
		NotifyEvent: NotifyEvent{
			EventType:   "decision.blocked",
			TaskKey:     "VRN-1348",
			GateLevel:   "A2",
			Title:       "Готов результат <R1> & проверки",
			Summary:     "Добавлена команда /developer\nПроверены 1 < 2 сценарии",
			DeepLinkURI: "https://vernier.example.invalid/tasks/VRN-1348",
			ReviewID:    "3731",
			Rev:         13960,
		},
		NotifyDetails: NotifyDetails{
			Part:        "R1",
			Checks:      "✅ go test -race (12/12)",
			CommitSHA:   "c6064563",
			ErrorReason: "warning: <none> & clean",
			Details:     "Результат: все гейты зелёные",
			Attributes: map[string]string{
				"developer_mode": devMode,
				"rev":            "13960",
				"run_id":         "2736",
				"dispatch_id":    "disp-7",
				"tree_sha":       "deadbeef",
			},
		},
	}
}

func TestDeveloperCmdRichNotifyNormalModeAndRedaction(t *testing.T) {
	// Normal mode (developer_mode explicitly false) MUST still show rich details & results.
	payload := sampleRichNotifyPayload("false")
	normalHTML := FormatHTMLNotifyPayload(payload, RedactionSummary)
	for _, want := range []string{
		"<b>[VRN] VRN-1348 · decision.blocked · A2</b>",
		"<b>Готов результат &lt;R1&gt; &amp; проверки</b>",
		"Добавлена команда /developer\nПроверены 1 &lt; 2 сценарии",
		"• Часть: <code>R1</code>",
		"• Проверки: ✅ go test -race (12/12)",
		"• Коммит: <code>c6064563</code>",
		"• Причина: warning: &lt;none&gt; &amp; clean",
		"Результат: все гейты зелёные",
	} {
		if !strings.Contains(normalHTML, want) {
			t.Fatalf("normal mode HTML missing %q:\n%s", want, normalHTML)
		}
	}
	if strings.Contains(normalHTML, "dispatch=disp-7") || strings.Contains(normalHTML, "tree=deadbeef") {
		t.Fatalf("normal mode must not include developer-only tech line:\n%s", normalHTML)
	}

	// Developer mode=true adds compact tech line on top of rich normal-mode details.
	devPayload := sampleRichNotifyPayload("true")
	devHTML := FormatHTMLNotifyPayload(devPayload, RedactionSummary)
	if !strings.Contains(devHTML, "🔧 <code>rev=13960 · run=2736 · dispatch=disp-7 · tree=deadbeef</code>") {
		t.Fatalf("developer_mode=true missing tech line:\n%s", devHTML)
	}

	// metadata_only MUST strictly redact title, summary, details, and tech line.
	metaHTML := FormatHTMLNotifyPayload(devPayload, RedactionMetadataOnly)
	for _, forbidden := range []string{"Готов результат", "Добавлена команда", "Часть:", "Проверки:", "c6064563", "Причина:", "Результат:", "disp-7", "deadbeef"} {
		if strings.Contains(metaHTML, forbidden) {
			t.Fatalf("metadata_only leaked %q:\n%s", forbidden, metaHTML)
		}
	}
}

func TestDeveloperCmdRichNotifyCompletionQuestionAndRPC(t *testing.T) {
	// Completion/merge notification also renders rich details from Attributes in normal mode without duplicating summary lines.
	mergePayload := NotifySendPayload{
		NotifyEvent: NotifyEvent{
			EventType:   "merge_completed",
			TaskKey:     "VRN-1348",
			Title:       "VRN-1348 влита в main",
			Summary:     "Часть: R1\nСлито без конфликтов",
			DeepLinkURI: "https://vernier.example.invalid/tasks/VRN-1348",
		},
		NotifyDetails: NotifyDetails{
			Attributes: map[string]string{
				"part":       "R1",
				"checks":     "✅ arch check & test-guard",
				"commit_sha": "abcdef12",
				"details":    "Часть: R1\nСлито без конфликтов", // exact duplicate of summary -> must be skipped
			},
		},
	}
	mergeHTML := FormatHTMLNotifyPayload(mergePayload, RedactionSummary)
	if strings.Count(mergeHTML, "Часть:") != 1 {
		t.Fatalf("duplicate Часть line in merge HTML:\n%s", mergeHTML)
	}
	if strings.Count(mergeHTML, "Слито без конфликтов") != 1 {
		t.Fatalf("duplicate summary in merge HTML:\n%s", mergeHTML)
	}
	for _, want := range []string{
		"✅ <b>VRN-1348</b> — влита в main",
		"• Проверки: ✅ arch check &amp; test-guard",
		"• Коммит: <code>abcdef12</code>",
	} {
		if !strings.Contains(mergeHTML, want) {
			t.Fatalf("merge HTML missing %q:\n%s", want, mergeHTML)
		}
	}
	if idxCommit, idxLink := strings.Index(mergeHTML, "abcdef12"), strings.Index(mergeHTML, "<a href="); idxCommit < 0 || idxLink < idxCommit {
		t.Fatalf("deep link must appear after details in merge HTML:\n%s", mergeHTML)
	}

	// Question notification with details places extra details cleanly before swipe hint and respects metadata_only.
	qPayload := NotifySendPayload{
		NotifyEvent: NotifyEvent{
			EventType:  "question.asked",
			TaskKey:    "VRN-1348",
			QuestionID: "42",
			Title:      "Выбор формата?",
			Summary:    "Нужен выбор",
			Options:    []string{"Компактный", "Подробный"},
		},
		NotifyDetails: NotifyDetails{Part: "R1", ErrorReason: "нужно уточнение"},
	}
	qHTML := FormatHTMLNotifyPayload(qPayload, RedactionSummary)
	if !strings.Contains(qHTML, "• Часть: <code>R1</code>") || !strings.Contains(qHTML, "• Причина: нужно уточнение") {
		t.Fatalf("question HTML missing rich details:\n%s", qHTML)
	}
	if qMeta := FormatHTMLNotifyPayload(qPayload, RedactionMetadataOnly); strings.Contains(qMeta, "Часть:") || strings.Contains(qMeta, "нужно уточнение") {
		t.Fatalf("question metadata_only leaked details:\n%s", qMeta)
	}

	// End-to-end handleNotifySend RPC accepts structured NotifySendPayload and rejects unknown fields.
	srv, getSends := newNotifyCaptureServer(t, nil, 991)
	p, err := newPluginWithBaseURL(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	initPluginForTest(t, p, map[string]any{"chat_id": testChatID, "allowed_user_ids": []string{testUserID}, "allow_remote_decisions": true})
	rawPayload, _ := json.Marshal(sampleRichNotifyPayload("false"))
	if res, err := p.handleNotifySend(t.Context(), rawPayload); err != nil || res.(NotifySendResult).Status != NotifyStatusDelivered {
		t.Fatalf("handleNotifySend(rich payload) = (%+v, %v)", res, err)
	}
	if _, err := p.handleNotifySend(t.Context(), json.RawMessage(`{"event_type":"decision.blocked","unexpected_field":"boom"}`)); err == nil {
		t.Fatal("handleNotifySend must reject unknown fields fail-closed")
	}
	sends := getSends()
	if len(sends) != 1 || !strings.Contains(sends[0].Text, "• Коммит: <code>c6064563</code>") || !strings.Contains(sends[0].Text, "• Проверки:") {
		t.Fatalf("captured sendMessage missing rich details: %+v", sends)
	}
}

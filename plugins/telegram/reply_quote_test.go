package telegram

import (
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

func TestPrivateNonQuestionSwipeReplyQuoteAndTaskKey(t *testing.T) {
	router := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)
	router.TrackMessage(CorrelationEntry{MessageID: 701, TaskKey: "VRN-1400", ReviewID: "card:12", Rev: 4})

	// 1. Tracked non-question notification (corrMap TaskKey + reply_to_message.text).
	replyTracked := &Message{
		MessageID: 701,
		From:      &BotUser{ID: 999, IsBot: true},
		Text:      "📋 Карточка Координатора #12 · VRN-1400\nПроверить свайп-ответ",
	}
	ev1, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 2001, "private", "Да, берем в работу", replyTracked))
	if err != nil || ev1 == nil {
		t.Fatalf("RouteUpdate(tracked non-question) = (%+v, %v)", ev1, err)
	}
	if ev1.Kind != KindCoordinatorChat || ev1.TaskKey != "VRN-1400" || ev1.ReplyToMessageID != 701 {
		t.Fatalf("unexpected tracked swipe-reply event: %+v", ev1)
	}
	want1 := "[Ответ на сообщение (VRN-1400): 📋 Карточка Координатора #12 · VRN-1400 Проверить свайп-ответ]\nДа, берем в работу"
	if ev1.Text != want1 {
		t.Fatalf("ev1.Text = %q, want %q", ev1.Text, want1)
	}
	chatEv, err := InboundEventToChatEvent(*ev1)
	if err != nil || chatEv.Kind != pluginapi.ChatEventKindMessage || chatEv.TaskKey != "VRN-1400" || chatEv.Text != want1 {
		t.Fatalf("InboundEventToChatEvent(ev1) = (%+v, %v)", chatEv, err)
	}

	// 2. Untracked reply after restart with TaskKey extracted from reply text.
	replyTextTask := &Message{
		MessageID: 702,
		Text:      "Слияние VRN-1405 завершено успешно",
	}
	ev2, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 2002, "private", "Отлично, переходим к следующей", replyTextTask))
	if err != nil || ev2 == nil {
		t.Fatalf("RouteUpdate(untracked text TaskKey) = (%+v, %v)", ev2, err)
	}
	if ev2.Kind != KindCoordinatorChat || ev2.TaskKey != "VRN-1405" || !strings.HasPrefix(ev2.Text, "[Ответ на сообщение (VRN-1405): Слияние VRN-1405 завершено успешно]\nОтлично, переходим к следующей") {
		t.Fatalf("unexpected text-extracted TaskKey event: %+v", ev2)
	}

	// 3. Untracked bot status message without TaskKey still includes sanitized quote.
	replyBotStatus := &Message{
		MessageID: 703,
		From:      &BotUser{ID: 999, IsBot: true},
		Text:      "Смена активна, 2 задачи в работе.",
	}
	ev3, err := router.RouteUpdate(t.Context(), makeUserMsg(3, 2003, "private", "Поставь на паузу через час", replyBotStatus))
	if err != nil || ev3 == nil {
		t.Fatalf("RouteUpdate(bot status) = (%+v, %v)", ev3, err)
	}
	if ev3.Kind != KindCoordinatorChat || ev3.TaskKey != "" || ev3.Text != "[Ответ на сообщение: Смена активна, 2 задачи в работе.]\nПоставь на паузу через час" {
		t.Fatalf("unexpected bot status swipe-reply: %+v", ev3)
	}

	// 4. Custom TaskPrefix extraction.
	appRouter := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
		TaskPrefix:     "app",
	}, nil)
	evApp, err := appRouter.RouteUpdate(t.Context(), makeUserMsg(4, 2004, "private", "Уточни детали", &Message{
		MessageID: 704,
		Text:      "Задача app-77 ожидает проверки",
	}))
	if err != nil || evApp == nil || evApp.Kind != KindCoordinatorChat || evApp.TaskKey != "APP-77" || !strings.Contains(evApp.Text, "(APP-77)") {
		t.Fatalf("custom prefix swipe-reply = (%+v, %v)", evApp, err)
	}
}

func TestReplyQuoteSanitizationTruncationAndCaptionFallback(t *testing.T) {
	router := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)

	longDirty := "VRN-1400\x00\x1b\r\n\t" + strings.Repeat("Я", 260) + "   хвост"
	ev, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 2101, "private", "Принято", &Message{
		MessageID: 710,
		From:      &BotUser{ID: 999, IsBot: true},
		Text:      longDirty,
	}))
	if err != nil || ev == nil || ev.Kind != KindCoordinatorChat || ev.TaskKey != "VRN-1400" {
		t.Fatalf("RouteUpdate(long dirty) = (%+v, %v)", ev, err)
	}
	header, body, ok := strings.Cut(ev.Text, "\n")
	if !ok || body != "Принято" {
		t.Fatalf("expected header + newline + body, got %q", ev.Text)
	}
	if strings.ContainsAny(header, "\x00\x1b\r\t") {
		t.Fatalf("header must be sanitized from control chars: %q", header)
	}
	prefix := "[Ответ на сообщение (VRN-1400): "
	if !strings.HasPrefix(header, prefix) || !strings.HasSuffix(header, "…]") {
		t.Fatalf("unexpected truncated header: %q", header)
	}
	quoted := strings.TrimSuffix(strings.TrimPrefix(header, prefix), "]")
	if !utf8.ValidString(quoted) || utf8.RuneCountInString(quoted) > maxReplyQuoteRunes {
		t.Fatalf("quoted length = %d runes (valid=%v), want <= %d", utf8.RuneCountInString(quoted), utf8.ValidString(quoted), maxReplyQuoteRunes)
	}

	// Caption fallback when reply_to_message.text is empty.
	evCap, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 2102, "private", "Посмотри скрин", &Message{
		MessageID: 711,
		From:      &BotUser{ID: 999, IsBot: true},
		Caption:   "Скриншот для VRN-1401\nс описанием",
	}))
	if err != nil || evCap == nil || evCap.TaskKey != "VRN-1401" || !strings.Contains(evCap.Text, "Скриншот для VRN-1401 с описанием") {
		t.Fatalf("caption fallback swipe-reply = (%+v, %v)", evCap, err)
	}
}

func TestSwipeReplyControlCasesPreservedAndBlocked(t *testing.T) {
	router := NewInboundRouter(PluginConfig{
		ChatID:         testChatID,
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)
	router.TrackMessage(CorrelationEntry{MessageID: 801, TaskKey: "VRN-1400", QuestionID: "q-17"})
	router.TrackMessage(CorrelationEntry{MessageID: 802, TaskKey: "VRN-1400", ReviewID: "305", Rev: 9, AwaitingReturnReason: true})
	router.TrackMessage(CorrelationEntry{MessageID: 803, TaskKey: "VRN-1400", ReviewID: "card:55"})

	// Control 1: A1 question swipe-reply keeps KindReply and untouched user text.
	evQ, err := router.RouteUpdate(t.Context(), makeUserMsg(1, 2201, "private", "Вариант 2", &Message{
		MessageID: 801,
		From:      &BotUser{ID: 999, IsBot: true},
		Text:      "💬 Вопрос #q-17 · VRN-1400\nКакой подход выбрать?",
	}))
	if err != nil || evQ == nil || evQ.Kind != KindReply || evQ.QuestionID != "q-17" || evQ.TaskKey != "VRN-1400" || evQ.Text != "Вариант 2" {
		t.Fatalf("A1 question swipe-reply regression: (%+v, %v)", evQ, err)
	}

	// Control 2: AwaitingReturnReason swipe-reply keeps KindReturnReason and untouched user text.
	evRet, err := router.RouteUpdate(t.Context(), makeUserMsg(2, 2202, "private", "Нужно добавить тест", &Message{
		MessageID: 802,
		From:      &BotUser{ID: 999, IsBot: true},
		Text:      "Ответьте на сообщение с причиной возврата для VRN-1400",
	}))
	if err != nil || evRet == nil || evRet.Kind != KindReturnReason || evRet.ReviewID != "305" || evRet.Rev != 9 || evRet.Text != "Нужно добавить тест" {
		t.Fatalf("AwaitingReturnReason swipe-reply regression: (%+v, %v)", evRet, err)
	}

	// Control 3: Unauthorized user swipe-reply is blocked.
	unauth := TelegramUpdate{
		UpdateID: 3,
		Message: &Message{
			MessageID: 2203,
			From:      &BotUser{ID: 999999},
			Chat:      Chat{ID: 700001, Type: "private"},
			Text:      "Попытка чужого пользователя",
			ReplyToMessage: &Message{
				MessageID: 803,
				From:      &BotUser{ID: 999, IsBot: true},
				Text:      "Карточка VRN-1400",
			},
		},
	}
	if evUnauth, err := router.RouteUpdate(t.Context(), unauth); err != nil || evUnauth != nil {
		t.Fatalf("unauthorized swipe-reply must be blocked, got (%+v, %v)", evUnauth, err)
	}

	// Control 4: Group chat non-question swipe-reply is blocked.
	groupRouter := NewInboundRouter(PluginConfig{
		ChatID:         "-100700001",
		AllowedUserIDs: []string{testUserID},
		RedactionMode:  RedactionSummary,
	}, nil)
	groupRouter.TrackMessage(CorrelationEntry{MessageID: 804, TaskKey: "VRN-1400"})
	groupUpd := TelegramUpdate{
		UpdateID: 4,
		Message: &Message{
			MessageID: 2204,
			From:      &BotUser{ID: 700001},
			Chat:      Chat{ID: -100700001, Type: "supergroup"},
			Text:      "Групповой свайп",
			ReplyToMessage: &Message{
				MessageID: 804,
				From:      &BotUser{ID: 999, IsBot: true},
				Text:      "Уведомление VRN-1400",
			},
		},
	}
	if evGroup, err := groupRouter.RouteUpdate(t.Context(), groupUpd); err != nil || evGroup != nil {
		t.Fatalf("group non-question swipe-reply must be blocked, got (%+v, %v)", evGroup, err)
	}
}

func TestResolveInboundActionDataProposalAndDeveloperRoundTrip(t *testing.T) {
	cases := []struct {
		name     string
		in       InboundEvent
		wantData string
	}{
		{
			name: "proposal_take",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 31, MessageID: 301, CallbackQueryID: "cb-p1",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: "decide_proposal", LetterID: "42", Rev: 3, Action: "take", Text: "take",
			},
			wantData: "p:42:3:take",
		},
		{
			name: "proposal_dismiss",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 32, MessageID: 302, CallbackQueryID: "cb-p2",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: "decide_proposal", LetterID: "99", Rev: 12, Action: "dismiss", Text: "dismiss",
			},
			wantData: "p:99:12:dismiss",
		},
		{
			name: "developer_simple",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 33, MessageID: 303, CallbackQueryID: "cb-d1",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: DeveloperCallbackCommandName, Action: "fleet", Text: "fleet",
			},
			wantData: "dev:fleet",
		},
		{
			name: "developer_confirm",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 34, MessageID: 304, CallbackQueryID: "cb-d2",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: DeveloperCallbackCommandName, Action: "prune:confirm", Text: "prune:confirm",
			},
			wantData: "dev:prune:confirm",
		},
		{
			name: "developer_logs_task_key",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 35, MessageID: 305, CallbackQueryID: "cb-d3",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: DeveloperCallbackCommandName, TaskKey: "VRN-1400", Action: "logs", Text: "logs VRN-1400",
			},
			wantData: "dev:logs:VRN-1400",
		},
		{
			name: "developer_logs_task_key_without_text",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 36, MessageID: 306, CallbackQueryID: "cb-d4",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: DeveloperCallbackCommandName, TaskKey: "VRN-1400", Action: "logs",
			},
			wantData: "dev:logs:VRN-1400",
		},
		{
			name: "developer_retry_run_target",
			in: InboundEvent{
				Kind: KindCommand, UpdateID: 37, MessageID: 307, CallbackQueryID: "cb-d5",
				UserID: testUserID, ChatID: testChatID, ChatType: "private",
				Command: DeveloperCallbackCommandName, Action: "retry", Text: "retry run-42",
			},
			wantData: "dev:retry:run-42",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatEv, err := InboundEventToChatEvent(tc.in)
			if err != nil {
				t.Fatalf("InboundEventToChatEvent: %v", err)
			}
			if chatEv.Kind != pluginapi.ChatEventKindAction || chatEv.ActionData != tc.wantData {
				t.Fatalf("got kind=%q action_data=%q, want action_data=%q", chatEv.Kind, chatEv.ActionData, tc.wantData)
			}
			if strings.HasPrefix(tc.wantData, ProposalCallbackPrefix) {
				if id, rev, act, ok := parseProposalCallback(chatEv.ActionData); !ok || id != tc.in.LetterID || rev != tc.in.Rev || act != tc.in.Action {
					t.Fatalf("parseProposalCallback(%q) = (%q, %d, %q, %v)", chatEv.ActionData, id, rev, act, ok)
				}
			} else {
				if _, _, ok := ParseDeveloperCallback(chatEv.ActionData); !ok {
					t.Fatalf("ParseDeveloperCallback(%q) = false", chatEv.ActionData)
				}
			}
			back, err := ChatEventToInboundEvent(chatEv)
			if err != nil {
				t.Fatalf("ChatEventToInboundEvent: %v", err)
			}
			if back.Kind != KindCommand || back.Command != tc.in.Command || back.Action != tc.wantData {
				t.Fatalf("round-trip back = %+v, want command=%q action=%q", back, tc.in.Command, tc.wantData)
			}
			if tc.in.Command == DeveloperCallbackCommandName {
				if got := resolveInboundActionData(back, ""); got != tc.wantData {
					t.Fatalf("double round-trip resolveInboundActionData = %q, want %q", got, tc.wantData)
				}
			}
		})
	}

	if !hasKnownTelegramCallbackPrefix("p:42:3:take") || !hasKnownTelegramCallbackPrefix("dev:fleet") {
		t.Fatalf("hasKnownTelegramCallbackPrefix must recognize p: and dev:")
	}
}

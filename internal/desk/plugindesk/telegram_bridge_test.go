package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"go.uber.org/goleak"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	DefaultTelegramPluginID = "vrn-plugin-telegram"
	telegramParseModeHTML   = "HTML"
)

var (
	tgBoldAstRe, tgBoldUndRe    = regexp.MustCompile(`\*\*([^\n*]+?)\*\*`), regexp.MustCompile(`(^|[^\w_])__([^\s_\n](?:[^\n_]*[^\s_\n])?)__([^\w_]|$)`)
	tgStrikeRe, tgItalicRe      = regexp.MustCompile(`~~([^\n~]+?)~~`), regexp.MustCompile(`(^|[^\w*])\*([^\s*\n](?:[^\n*]*[^\s*\n])?)\*([^\w*]|$)`)
	tgLinkRe, tgInlineCodeRe    = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`), regexp.MustCompile("`([^`\n]+)`")
	tgDunderRe, tgHTMLTokRe     = regexp.MustCompile(`^[A-Za-z0-9]+$`), regexp.MustCompile(`(?i)</?(?:b|strong|i|em|u|ins|s|strike|del|code|pre|a|blockquote|tg-spoiler)(?:\s[^>]*)?>|&[A-Za-z0-9#]{1,14};|\n|[^<&\n]{1,64}|.`)
	tgErrPrefixRe, tgErrNoRowRe = regexp.MustCompile(`(?i)^(?:telegram bridge|plugins):\s*`), regexp.MustCompile(`(?i)\bno rows in result set\b`)
	tgErrDupRe, tgErrDeadlRe    = regexp.MustCompile(`(?i)(?:plugins:\s*duplicate|\bduplicate\b.*(?:update|decision|ingress)|\bpersisted decision\b)`), regexp.MustCompile(`(?i)(?:context\s+)?deadline exceeded`)
	tgErrCancelRe, tgHeadingRe  = regexp.MustCompile(`(?i)\bcontext canceled\b`), regexp.MustCompile(`^[ \t]*#{1,6} +(.+)$`)
)

// Test-only compat shims retained for untouched sibling *_test.go files.
type (
	fakeTelegramPluginClient struct{}
	fakeTelegramDeskActions  struct {
		mu           sync.Mutex
		prompts      []string
		answers      []fakeAnswerCall
		statusCalls  int
		stoppedTasks []string
		decisions    []fakeDecisionCall
	}
	fakeDecisionCall struct{ reviewID, rev int64; action, reason string }
	fakeAnswerCall   struct{ taskKey, questionID, text string }
)

func syntheticTestSecret() string { return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4" }

func RenderMarkdownToTelegramHTML(md string) string {
	if md = strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n")); md == "" {
		return ""
	}
	var out, code []string
	inCode := false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inCode {
				out, code, inCode = append(out, "<pre><code>"+html.EscapeString(strings.Join(code, "\n"))+"</code></pre>"), nil, false
			} else {
				inCode, code = true, code[:0]
			}
		} else if inCode {
			code = append(code, line)
		} else if m := tgHeadingRe.FindStringSubmatch(line); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			out = append(out, "<b>"+renderTelegramMDInline(strings.TrimSpace(m[1]))+"</b>")
		} else {
			out = append(out, renderTelegramMDInline(line))
		}
	}
	if inCode {
		out = append(out, "<pre><code>"+html.EscapeString(strings.Join(code, "\n"))+"</code></pre>")
	}
	return strings.Join(out, "\n")
}

func renderTelegramMDInline(raw string) string {
	var ph []string
	stash := func(s string) string { ph = append(ph, s); return "\x00TGPH" + strconv.Itoa(len(ph)-1) + "\x00" }
	s := tgInlineCodeRe.ReplaceAllStringFunc(strings.ReplaceAll(raw, "\x00", ""), func(m string) string { return stash("<code>" + html.EscapeString(m[1:len(m)-1]) + "</code>") })
	s = tgLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := tgLinkRe.FindStringSubmatch(m)
		return stash(`<a href="` + html.EscapeString(sub[2]) + `">` + html.EscapeString(sub[1]) + `</a>`)
	})
	s = tgBoldUndRe.ReplaceAllStringFunc(tgBoldAstRe.ReplaceAllString(html.EscapeString(s), "<b>$1</b>"), func(m string) string {
		if sub := tgBoldUndRe.FindStringSubmatch(m); len(sub) == 4 && !tgDunderRe.MatchString(sub[2]) {
			return sub[1] + "<b>" + sub[2] + "</b>" + sub[3]
		}
		return m
	})
	s = tgItalicRe.ReplaceAllString(tgStrikeRe.ReplaceAllString(s, "<s>$1</s>"), "${1}<i>${2}</i>${3}")
	for i := len(ph) - 1; i >= 0; i-- {
		s = strings.ReplaceAll(s, "\x00TGPH"+strconv.Itoa(i)+"\x00", ph[i])
	}
	return s
}

func formatTelegramErrorReply(err error) string {
	msg := chatSanitizeErrLog(err)
	if msg == "" || msg == "error redacted by secret filter" {
		return "⚠️ Не удалось выполнить запрос."
	}
	for _, p := range [][2]any{{tgErrNoRowRe, "запись не найдена или уже обработана"}, {tgErrDupRe, "запрос уже обработан ранее"}, {tgErrDeadlRe, "превышено время ожидания ответа сервиса"}, {tgErrCancelRe, "операция отменена"}} {
		if p[0].(*regexp.Regexp).MatchString(msg) {
			return "⚠️ Ошибка: " + p[1].(string)
		}
	}
	return chatFormatErrorReply(errors.New(strings.TrimSpace(tgErrPrefixRe.ReplaceAllString(msg, ""))))
}

func chunkTelegramMessage(text, parseMode string, limit int) []string {
	if !strings.EqualFold(strings.TrimSpace(parseMode), telegramParseModeHTML) {
		return chatChunkText(text, limit)
	}
	if text = strings.TrimSpace(text); text == "" || limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return map[bool][]string{true: {text}}[text != ""]
	}
	chunks, stack, buf, bufLen, closeLen, hasVis := []string(nil), [][2]string(nil), strings.Builder{}, 0, 0, false
	flush := func() {
		out := buf.String()
		for i := len(stack) - 1; i >= 0; i-- {
			out += "</" + stack[i][0] + ">"
		}
		if p := strings.TrimSpace(out); p != "" {
			chunks = append(chunks, p)
		}
		buf.Reset()
		bufLen, hasVis = 0, false
		for _, t := range stack {
			buf.WriteString(t[1])
			bufLen += utf8.RuneCountInString(t[1])
		}
	}
	for _, raw := range tgHTMLTokRe.FindAllString(text, -1) {
		isTag, tag, isClose := len(raw) >= 3 && raw[0] == '<' && raw[len(raw)-1] == '>', "", false
		if !hasVis && !isTag && strings.TrimSpace(raw) == "" {
			continue
		}
		if isTag {
			in := strings.TrimSpace(raw[1 : len(raw)-1])
			isClose = strings.HasPrefix(in, "/")
			tag, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in, "/"))), " ")
		}
		rLen := utf8.RuneCountInString(raw)
		if bufLen+rLen+closeLen+map[bool]int{true: len(tag) + 3}[isTag && !isClose] > limit && hasVis {
			flush()
		}
		buf.WriteString(raw)
		bufLen += rLen
		if isTag && !isClose {
			stack, closeLen = append(stack, [2]string{tag, raw}), closeLen+len(tag)+3
		} else if isClose {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i][0] == tag {
					stack, closeLen = append(stack[:i], stack[i+1:]...), closeLen-len(tag)-3
					break
				}
			}
		} else if strings.TrimSpace(raw) != "" {
			hasVis = true
		}
	}
	if hasVis {
		flush()
	}
	return chunks
}

type tgMigratedFacade struct {
	fakeDeskChatFacade
	tmu          sync.Mutex
	statusCalls  int
	stoppedTasks []string
}

func (f *tgMigratedFacade) GetShiftStatus(ctx context.Context) (string, error) {
	f.tmu.Lock()
	f.statusCalls++
	f.tmu.Unlock()
	return f.fakeDeskChatFacade.GetShiftStatus(ctx)
}

func (f *tgMigratedFacade) StopTaskRun(_ context.Context, taskKey string) (string, error) {
	f.tmu.Lock()
	f.stoppedTasks = append(f.stoppedTasks, taskKey)
	f.tmu.Unlock()
	return "Остановлен запуск " + taskKey, nil
}

func (f *tgMigratedFacade) DecideReview(_ context.Context, reviewID, rev int64, action, reason string) (string, error) {
	f.mu.Lock()
	f.decisions = append(f.decisions, fmt.Sprintf("%d:%d:%s:%s", reviewID, rev, action, reason))
	f.mu.Unlock()
	return fmt.Sprintf("review #%d -> %s (%s)", reviewID, action, reason), nil
}

func snapshotFakeChatClient(c *fakeChatPluginClient) ([]pluginapi.ChatReplyParams, []pluginapi.NotifySendParams, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.replies), slices.Clone(c.notifications), slices.Clone(c.pollCursors)
}

func newTestTelegramBridge(t *testing.T, client ChatPluginClient, facade DeskChatFacade, policy plugins.IngressPolicy, redaction pluginapi.NotifyRedactionMode) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		PollInterval:  10 * time.Millisecond,
		MaxBackoff:    40 * time.Millisecond,
		Policy:        policy,
		RedactionMode: redaction,
		NotifyBudget:  coordinator.BudgetConfig{BudgetPct: 100},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestTelegramBridgeAuthorizedCommandsAndChat(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{
			{res: pluginapi.ChatPollOnceResult{
				NextCursor: "106",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "101", MessageID: "11", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "102", MessageID: "12", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "task", Text: "Добавь кэш для RAG"},
					{Kind: pluginapi.ChatEventKindMessage, EventID: "103", MessageID: "13", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "Какие задачи блокируют релиз?"},
					{Kind: pluginapi.ChatEventKindReply, EventID: "104", MessageID: "14", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1270", QuestionID: "77", Text: "Берём вариант B"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "105", MessageID: "15", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "stop", TaskKey: "VRN-1270"},
				},
			}},
			{res: pluginapi.ChatPollOnceResult{NextCursor: "106"}},
		},
	}
	facade := &tgMigratedFacade{}
	bridge := newTestTelegramBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 5 {
		t.Fatalf("PollOnce = (%d, %v), want (5, nil)", n, err)
	}
	if _, err := bridge.PollOnce(ctx); err != nil {
		t.Fatalf("second PollOnce: %v", err)
	}
	if facade.statusCalls != 1 {
		t.Fatalf("statusCalls = %d, want 1", facade.statusCalls)
	}
	if !slices.Equal(facade.prompts, []string{"/task Добавь кэш для RAG", "Какие задачи блокируют релиз?"}) {
		t.Fatalf("prompts = %#v", facade.prompts)
	}
	if !slices.Equal(facade.answers, []string{"VRN-1270#77=Берём вариант B"}) {
		t.Fatalf("answers = %#v", facade.answers)
	}
	if !slices.Equal(facade.stoppedTasks, []string{"VRN-1270"}) {
		t.Fatalf("stoppedTasks = %#v", facade.stoppedTasks)
	}
	replies, _, cursors := snapshotFakeChatClient(client)
	if len(replies) != 5 {
		t.Fatalf("replies count = %d, want 5", len(replies))
	}
	if !slices.Equal(cursors, []string{"", "106"}) {
		t.Fatalf("monotonic cursors = %v, want [\"\" 106]", cursors)
	}
	if replies[0].ReplyToMessageID != "11" || !strings.Contains(replies[0].Text, "Смена") {
		t.Fatalf("unexpected status reply: %+v", replies[0])
	}
	if replies[4].ReplyToMessageID != "15" || !strings.Contains(replies[4].Text, "VRN-1270") {
		t.Fatalf("unexpected stop reply: %+v", replies[4])
	}
}

func TestTelegramBridgeDropsUnauthorizedAndSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tok := syntheticTestSecret()
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{
			{res: pluginapi.ChatPollOnceResult{
				NextCursor: "205",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindCommand, EventID: "201", MessageID: "21", UserID: "99999", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
					{Kind: pluginapi.ChatEventKindCommand, EventID: "202", MessageID: "22", UserID: "86481605", ChannelID: "77777", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "task", Text: "Чужой чат"},
					{Kind: pluginapi.ChatEventKindMessage, EventID: "203", MessageID: "23", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "token=" + tok[:4] + "\u200B" + tok[4:]},
				},
			}},
		},
	}
	facade := &tgMigratedFacade{}
	bridge := newTestTelegramBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PollOnce = (%d, %v), want (0, nil)", n, err)
	}
	if facade.statusCalls != 0 || len(facade.prompts) != 0 || len(facade.answers) != 0 || len(facade.decisions) != 0 {
		t.Fatalf("expected 0 desk actions for unauthorized/secret events, got status=%d prompts=%d", facade.statusCalls, len(facade.prompts))
	}
	replies, _, _ := snapshotFakeChatClient(client)
	if len(replies) != 0 {
		t.Fatalf("expected 0 replies for dropped events, got %+v", replies)
	}
}

func TestTelegramBridgeRemoteDecisionsAndReplay(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{
			{res: pluginapi.ChatPollOnceResult{
				NextCursor: "306",
				Events: []pluginapi.ChatInboundEvent{
					{Kind: pluginapi.ChatEventKindDecision, EventID: "301", MessageID: "31", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
					{Kind: pluginapi.ChatEventKindDecision, EventID: "301", MessageID: "31", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
					{Kind: pluginapi.ChatEventKindDecision, EventID: "302", MessageID: "32", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionReturn},
					{Kind: pluginapi.ChatEventKindDecision, EventID: "303", MessageID: "33", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "43", Rev: 9, Decision: pluginapi.ChatDecisionReturn},
					{Kind: pluginapi.ChatEventKindInput, EventID: "304", MessageID: "34", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "43", Rev: 9, Text: "Нужен тест на крайний случай"},
					{Kind: pluginapi.ChatEventKindInput, EventID: "305", MessageID: "35", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "43", Rev: 9, Text: "Повтор"},
				},
			}},
		},
	}
	facade := &tgMigratedFacade{}
	bridge := newTestTelegramBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	wantDecisions := []string{"42:7:approve:", "43:9:return:Нужен тест на крайний случай"}
	if !slices.Equal(facade.decisions, wantDecisions) {
		t.Fatalf("decisions = %+v, want %+v", facade.decisions, wantDecisions)
	}
	replies, _, _ := snapshotFakeChatClient(client)
	if len(replies) != 3 {
		t.Fatalf("replies count = %d, want 3 (%+v)", len(replies), replies)
	}
	if !strings.Contains(replies[0].Text, "review #42 -> approve") ||
		replies[1].AwaitingInputKind != chatAwaitingReturnReason ||
		!strings.Contains(replies[2].Text, "review #43 -> return") {
		t.Fatalf("unexpected decision replies: %+v", replies)
	}
}

func TestTelegramBridgeDecisionSecurityGatesFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name   string
		policy plugins.IngressPolicy
		event  pluginapi.ChatInboundEvent
	}{
		{
			name:   "remote_decisions_disabled",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: false},
			event:  pluginapi.ChatInboundEvent{Kind: pluginapi.ChatEventKindDecision, EventID: "401", MessageID: "41", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "50", Rev: 2, Decision: pluginapi.ChatDecisionApprove},
		},
		{
			name:   "group_chat_explicit",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
			event:  pluginapi.ChatInboundEvent{Kind: pluginapi.ChatEventKindDecision, EventID: "402", MessageID: "42", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopeGroup, ReviewID: "51", Rev: 3, Decision: pluginapi.ChatDecisionApprove},
		},
		{
			name:   "group_chat_negative_id",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "-100123456", AllowRemoteDecisions: true},
			event:  pluginapi.ChatInboundEvent{Kind: pluginapi.ChatEventKindDecision, EventID: "403", MessageID: "43", UserID: "86481605", ChannelID: "-100123456", ChannelScope: pluginapi.ChatChannelScopeGroup, ReviewID: "52", Rev: 4, Decision: pluginapi.ChatDecisionReturn},
		},
		{
			name:   "multi_user_allowlist_blocks_decisions",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true, "111111": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
			event:  pluginapi.ChatInboundEvent{Kind: pluginapi.ChatEventKindInput, EventID: "404", MessageID: "44", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "53", Rev: 5, Text: "reason"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeChatPluginClient{batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{NextCursor: "499", Events: []pluginapi.ChatInboundEvent{tc.event}}}}}
			facade := &fakeDeskChatFacade{}
			bridge := newTestTelegramBridge(t, client, facade, tc.policy, pluginapi.NotifyRedactionSummary)

			n, err := bridge.PollOnce(ctx)
			if err != nil || n != 0 {
				t.Fatalf("PollOnce = (%d, %v), want (0, nil)", n, err)
			}
			if len(facade.decisions) != 0 {
				t.Fatalf("expected 0 DecideReview calls, got %+v", facade.decisions)
			}
			replies, _, _ := snapshotFakeChatClient(client)
			if len(replies) != 0 {
				t.Fatalf("expected 0 replies on blocked decision, got %+v", replies)
			}
		})
	}
}

func TestTelegramBridgeNotifyIFCAndDelivery(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{}
	facade := &fakeDeskChatFacade{}
	bridge := newTestTelegramBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	privateEv := pluginapi.NotifyEvent{
		Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP0,
		TaskKey: "VRN-1279", Title: "Приватная заметка", Summary: "Не должно уйти наружу", DedupeKey: "priv:1",
	}
	if err := bridge.Notify(ctx, privateEv, "private"); err != nil {
		t.Fatalf("Notify private returned error: %v", err)
	}
	_, notifs, _ := snapshotFakeChatClient(client)
	if len(notifs) != 0 {
		t.Fatalf("private notification leaked to plugin: %+v", notifs)
	}
	if st := bridge.NotifyStats(); st.Sent != 0 || st.RejectedInvalid != 0 {
		t.Fatalf("private event leaked into dispatcher stats: %+v", st)
	}

	publicEv := pluginapi.NotifyEvent{
		Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP0,
		TaskKey: "VRN-1279", Title: "Требуется решение по VRN-1279", Summary: "Ожидает приёмки R1", DedupeKey: "pub:1",
	}
	if err := bridge.Notify(ctx, publicEv, "public"); err != nil {
		t.Fatalf("Notify public failed: %v", err)
	}
	_, notifs, _ = snapshotFakeChatClient(client)
	if len(notifs) != 1 || notifs[0].Event.Kind != pluginapi.NotifyEventDecisionBlocked || notifs[0].Event.TaskKey != "VRN-1279" {
		t.Fatalf("unexpected delivered notifications: %+v", notifs)
	}

	secretEv := publicEv
	secretEv.DedupeKey = "pub:secret"
	secretEv.Summary = "token=" + syntheticTestSecret()
	if err := bridge.Notify(ctx, secretEv, "public"); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("expected ErrOutboundSecretBlocked, got %v", err)
	}
	_, notifs, _ = snapshotFakeChatClient(client)
	if len(notifs) != 1 {
		t.Fatalf("secret notification must not be delivered, got %d deliveries", len(notifs))
	}

	metaClient := &fakeChatPluginClient{}
	metaBridge := newTestTelegramBridge(t, metaClient, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionMetadataOnly)
	if err := metaBridge.Notify(ctx, publicEv, "public"); err != nil {
		t.Fatalf("Notify metadata_only failed: %v", err)
	}
	_, metaNotifs, _ := snapshotFakeChatClient(metaClient)
	if len(metaNotifs) != 1 || metaNotifs[0].Event.Title != "" || metaNotifs[0].Event.Summary != "" {
		t.Fatalf("metadata_only failed to strip free text: %+v", metaNotifs)
	}
}

func TestTelegramBridgeStartStopBackoffNoLeak(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	replyCh := make(chan int, 16)
	client := &chatCmdTestClient{
		replyNotify: replyCh,
		fakeChatPluginClient: fakeChatPluginClient{batches: []fakeChatPollBatch{
			{err: errors.New("transient network error")},
			{res: pluginapi.ChatPollOnceResult{NextCursor: "502", Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "501", MessageID: "51", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
			}}},
		}},
	}
	facade := &tgMigratedFacade{}
	bridge := newTestTelegramBridge(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	bridge.Start(ctx)
	bridge.Start(ctx)

	select {
	case <-replyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background poll and reply after transient backoff")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := bridge.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := bridge.Stop(stopCtx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	facade.tmu.Lock()
	gotStatus := facade.statusCalls
	facade.tmu.Unlock()
	if gotStatus != 1 {
		t.Fatalf("background statusCalls = %d, want 1", gotStatus)
	}
	if got := len(client.snapshotReplies()); got != 1 {
		t.Fatalf("background replies = %d, want 1", got)
	}
}

type fakeRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch ptr := out.(type) {
	case *pluginapi.ChatPollOnceResult:
		*ptr = pluginapi.ChatPollOnceResult{NextCursor: "9"}
	case *pluginapi.ChatReplyResult:
		*ptr = pluginapi.ChatReplyResult{MessageID: "88"}
	case *pluginapi.NotifySendResult:
		*ptr = pluginapi.NotifySendResult{Delivered: true, MessageID: "99"}
	}
	return nil
}

func TestTelegramBridgeRegistryAdapter(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rpc := &fakeRPCInvoker{}
	adapter := NewRegistryChatClient(nil, rpc)
	if res, err := adapter.PollOnce(ctx, DefaultTelegramPluginID, pluginapi.ChatPollOnceParams{}); err != nil || res.NextCursor != "9" {
		t.Fatalf("adapter.PollOnce = (%+v, %v)", res, err)
	}
	if res, err := adapter.Reply(ctx, DefaultTelegramPluginID, pluginapi.ChatReplyParams{ChannelID: "86481605", Text: "Готово"}); err != nil || res.MessageID != "88" {
		t.Fatalf("adapter.Reply = (%+v, %v)", res, err)
	}
	if _, err := adapter.Reply(ctx, DefaultTelegramPluginID, pluginapi.ChatReplyParams{ChannelID: "86481605", Text: "leak=" + syntheticTestSecret()}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("adapter.Reply secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if res, err := adapter.SendNotification(ctx, DefaultTelegramPluginID, pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{
			SchemaVersion: pluginapi.NotifySchemaVersion,
			Kind:          pluginapi.NotifyEventDecisionBlocked,
			Priority:      pluginapi.NotifyPriorityP0,
			RedactionMode: pluginapi.NotifyRedactionSummary,
			OccurredAt:    time.Now().UTC(),
			Title:         "Решение",
		},
	}); err != nil || !res.Delivered || res.MessageID != "99" {
		t.Fatalf("adapter.SendNotification = (%+v, %v)", res, err)
	}
	if !slices.Equal(rpc.methods, []string{pluginapi.MethodChatPollOnce, pluginapi.MethodChatReply, pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v", rpc.methods)
	}
	nilAdapter := NewRegistryChatClient(nil, nil)
	if _, err := nilAdapter.PollOnce(ctx, DefaultTelegramPluginID, pluginapi.ChatPollOnceParams{}); err == nil {
		t.Fatal("expected error for nil RPC PollOnce")
	}
	if _, err := NewChatBridge(nil, &fakeDeskChatFacade{}, ChatBridgeConfig{}); err == nil {
		t.Fatal("expected error for nil client in NewChatBridge")
	}
	if _, ok := buildChatBridgeConfig(DefaultTelegramPluginID, map[string]any{"chat_id": "123"}, 0, 0, nil); ok {
		t.Fatal("expected false when allowed_user_ids is missing")
	}
	_ = fmt.Sprintf("verified %s", DefaultTelegramPluginID)
}

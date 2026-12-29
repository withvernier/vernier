package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	chatActionPrefixDecision  = "v:"
	chatActionPrefixCard      = "c:"
	chatActionPrefixQuestion  = "q:"
	chatActionPrefixWave      = "w:"
	chatActionPrefixMerge     = "m:"
	chatActionPrefixReload    = "rel:"
	chatActionPrefixDeveloper = "dev:"

	chatMaxPendingA1Items      = 5
	chatMaxReloadErrTailRunes  = 1600
	chatMaxQuestionOptions     = 8
	chatMaxQuestionOptionRunes = 120
	chatA1ReplyHint            = "↩️ Чтобы ответить на вопрос A1, ответьте на сообщение агента (или напишите: ответ #ID текст)."
)

var (
	// ErrChatActionUnsupported reports that a DeskChatFacade implementation does not support an optional action.
	ErrChatActionUnsupported = errors.New("chat bridge: action unsupported")

	chatErrUnixPathRe = regexp.MustCompile(`/(?:Users|home|var|tmp|etc|private|opt|srv|root|proc|sys|Volumes)/[^\s"'` + "`" + `,:;)\]}]+`)
	chatErrWinPathRe  = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `,:;)\]}]+`)
	chatErrGoFileRe   = regexp.MustCompile(`\b[A-Za-z0-9_./-]+\.go:\d+(?::\d+)?\b`)
	chatErrSQLRe      = regexp.MustCompile(`(?i)(?:ERROR:\s*.*\(SQLSTATE\s+[0-9A-Z]+\)|SQLSTATE\s+[0-9A-Z]+|(?:pgx|pq|sql):\s+[^;\n]+|\b(?:SELECT|INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM)\b.*)`)
	chatErrInternalRe = regexp.MustCompile(`(?i)(?:runtime error:.*|goroutine\s+\d+.*|panic:.*|dial\s+(?:tcp|unix)\s+[^\s:]+(?::\d+)?)`)
)

type (
	// ChatSemanticMessage carries transport-agnostic plain/markdown content and optional ChatButtons.
	ChatSemanticMessage struct {
		Text, AwaitingInputKind string
		Format                  pluginapi.ChatTextFormat
		Buttons                 [][]pluginapi.ChatButton
	}
	ChatPendingItem struct {
		GateLevel, Kind, TaskKey, Part, Title, Summary, QuestionID, Confidentiality string
		ReviewID, Rev                                                               int64
	}
	ChatActionCard struct {
		ID                                                              int64
		Kind, RiskLevel, TaskKey, Part, Title, Summary, Confidentiality string
	}
	ChatWaveState struct {
		Mode                                              string
		MaxParallel, WaveBudget, ActiveRuns, PendingCards int
	}
	ChatMergeItem struct {
		TaskKey, Title, Source, Target, SHA, MergeMode, MergeBlocked string
		Rev                                                          int64
		CanMerge                                                     bool
		Warnings                                                     []string
	}
	ChatMergeList struct {
		Project        string
		Rev            int64
		Ready, Blocked []ChatMergeItem
		Reloadable     bool
	}
	ChatMergeResult struct {
		Project, Target, Mode, CleanupWarning string
		MergedTasks                           []string
		MergedCount                           int
		Rev                                   int64
		Verified, Reloadable                  bool
	}
	ChatReloadTarget struct {
		Project, RepoPath, Branch, ShortSHA, Strategy string
		Configured, InProgress                        bool
		ActiveRuns                                    int
		ActiveRunLines                                []string
	}
	ChatReloadResult       struct{ Project, RepoPath, Branch, ShortSHA, Strategy string }
	ChatReloadNotification struct {
		Project, Branch, ShortSHA, Detail string
		Success                           bool
	}

	// DeskChatFacade is the unified transport-agnostic facade for all Desk interactive chat surfaces (ADR-0067).
	DeskChatFacade interface {
		SendCoordinatorPrompt(ctx context.Context, text string) (string, error)
		SendCoordinatorPromptStream(ctx context.Context, text string, onDelta func(string)) (string, error)
		AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error)
		GetQuestionOptions(ctx context.Context, questionID string) ([]string, error)
		GetShiftStatus(ctx context.Context) (string, error)
		GetCoordinatorMode(ctx context.Context) (string, error)
		SetCoordinatorPaused(ctx context.Context, paused bool) (string, error)
		StopTaskRun(ctx context.Context, taskKey string) (string, error)
		CloseTask(ctx context.Context, taskKey, reason string) (string, error)
		DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error)
		DecideProposal(ctx context.Context, letterID, rev int64, action string) (string, error)
		ListPending(ctx context.Context) ([]ChatPendingItem, error)
		ListPendingCards(ctx context.Context) ([]ChatActionCard, error)
		DecideActionCard(ctx context.Context, cardID int64, decision string) (string, error)
		GetWaveState(ctx context.Context) (ChatWaveState, error)
		UpdateWaveControl(ctx context.Context, action, value string) (ChatWaveState, error)
		ListMerges(ctx context.Context) (ChatMergeList, error)
		ExecuteMergeTask(ctx context.Context, taskKey string, rev int64) (ChatMergeResult, error)
		ExecuteMergeAll(ctx context.Context, rev int64) (ChatMergeResult, error)
		InspectReloadTarget(ctx context.Context) (ChatReloadTarget, error)
		StartProjectReload(ctx context.Context, onFailure func(ChatReloadNotification)) (ChatReloadResult, error)
		ConsumeReloadNotification(ctx context.Context) (*ChatReloadNotification, error)
		RunDeveloperCommand(ctx context.Context, action, target string, redaction pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error)
		ChatStateStore(projectID, pluginID string) (ChatBridgeStateStore, error)
	}

	// UnimplementedDeskChatFacade can be embedded by partial DeskChatFacade implementations or tests.
	UnimplementedDeskChatFacade struct{}
)

var _ DeskChatFacade = UnimplementedDeskChatFacade{}

func (m ChatSemanticMessage) Validate() error {
	return cmp.Or(m.Format.Validate(), pluginapi.ValidateChatButtons(m.Buttons, pluginapi.DefaultMaxChatActionDataBytes))
}
func (UnimplementedDeskChatFacade) SendCoordinatorPrompt(context.Context, string) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) SendCoordinatorPromptStream(context.Context, string, func(string)) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) AnswerQuestion(context.Context, string, string, string) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) GetQuestionOptions(context.Context, string) ([]string, error) {
	return nil, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) GetShiftStatus(context.Context) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) GetCoordinatorMode(context.Context) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) SetCoordinatorPaused(context.Context, bool) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) StopTaskRun(context.Context, string) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) DecideReview(context.Context, int64, int64, string, string) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ListPending(context.Context) ([]ChatPendingItem, error) {
	return nil, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ListPendingCards(context.Context) ([]ChatActionCard, error) {
	return nil, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) DecideActionCard(context.Context, int64, string) (string, error) {
	return "", ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) GetWaveState(context.Context) (ChatWaveState, error) {
	return ChatWaveState{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) UpdateWaveControl(context.Context, string, string) (ChatWaveState, error) {
	return ChatWaveState{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ListMerges(context.Context) (ChatMergeList, error) {
	return ChatMergeList{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ExecuteMergeTask(context.Context, string, int64) (ChatMergeResult, error) {
	return ChatMergeResult{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ExecuteMergeAll(context.Context, int64) (ChatMergeResult, error) {
	return ChatMergeResult{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) InspectReloadTarget(context.Context) (ChatReloadTarget, error) {
	return ChatReloadTarget{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) StartProjectReload(context.Context, func(ChatReloadNotification)) (ChatReloadResult, error) {
	return ChatReloadResult{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ConsumeReloadNotification(context.Context) (*ChatReloadNotification, error) {
	return nil, nil
}
func (UnimplementedDeskChatFacade) RunDeveloperCommand(context.Context, string, string, pluginapi.NotifyRedactionMode) (ChatSemanticMessage, error) {
	return ChatSemanticMessage{}, ErrChatActionUnsupported
}
func (UnimplementedDeskChatFacade) ChatStateStore(string, string) (ChatBridgeStateStore, error) {
	return nil, nil
}

// --- Semantic button builders (pluginapi.ChatButton, <=64B action_data) ---
func chatBtn(label, data string, style pluginapi.ChatButtonStyle) pluginapi.ChatButton {
	return pluginapi.ChatButton{Label: label, ActionData: data, Style: style}
}
func BuildChatDecisionButtons(reviewID string, rev int64) [][]pluginapi.ChatButton {
	rid := strings.TrimSpace(reviewID)
	app, ret := fmt.Sprintf("%s%s:%d:%s", chatActionPrefixDecision, rid, rev, pluginapi.ChatDecisionApprove), fmt.Sprintf("%s%s:%d:%s", chatActionPrefixDecision, rid, rev, pluginapi.ChatDecisionReturn)
	if rid == "" || rev <= 0 || len(app) > pluginapi.DefaultMaxChatActionDataBytes || len(ret) > pluginapi.DefaultMaxChatActionDataBytes {
		return nil
	}
	return [][]pluginapi.ChatButton{{chatBtn("✅ Принять", app, pluginapi.ChatButtonStylePrimary), chatBtn("↩️ Вернуть", ret, pluginapi.ChatButtonStyleDanger)}}
}
func BuildChatActionCardButtons(cardID int64) [][]pluginapi.ChatButton {
	if cardID <= 0 {
		return nil
	}
	return [][]pluginapi.ChatButton{{chatBtn("✅ Принять", fmt.Sprintf("%s%d:approve", chatActionPrefixCard, cardID), pluginapi.ChatButtonStylePrimary), chatBtn("❌ Отклонить", fmt.Sprintf("%s%d:dismiss", chatActionPrefixCard, cardID), pluginapi.ChatButtonStyleDanger)}}
}
func BuildChatQuestionOptionButtons(questionID string, options []string, recommended int) [][]pluginapi.ChatButton {
	qid := strings.TrimSpace(questionID)
	opts, rec := chatSanitizeQuestionOptions(options, recommended)
	if !chatNumericIDRe.MatchString(qid) || len(opts) == 0 {
		return nil
	}
	rows := make([][]pluginapi.ChatButton, 0, len(opts))
	for i, opt := range opts {
		if data := fmt.Sprintf("%s%s:%d", chatActionPrefixQuestion, qid, i+1); len(data) <= pluginapi.DefaultMaxChatActionDataBytes {
			style, label := pluginapi.ChatButtonStyleSecondary, fmt.Sprintf("%d. %s", i+1, chatSanitizeSingleLine(opt, 52))
			if rec == i+1 {
				style, label = pluginapi.ChatButtonStylePrimary, "⭐ "+chatSanitizeSingleLine(opt, 50)
			}
			rows = append(rows, []pluginapi.ChatButton{chatBtn(label, data, style)})
		}
	}
	return rows
}
func BuildChatWaveButtons(st ChatWaveState) [][]pluginapi.ChatButton {
	mode, s := strings.ToLower(strings.TrimSpace(st.Mode)), pluginapi.ChatButtonStyleSecondary
	mb := func(t, l string) pluginapi.ChatButton {
		if mode == t {
			return chatBtn("• "+l, chatActionPrefixWave+"mode:"+t, pluginapi.ChatButtonStylePrimary)
		}
		return chatBtn(l, chatActionPrefixWave+"mode:"+t, s)
	}
	budget := map[bool]string{true: strconv.Itoa(st.WaveBudget), false: "∞"}[st.WaveBudget > 0]
	return [][]pluginapi.ChatButton{
		{mb("armed", "🟢 Armed"), mb("suggest", "🟡 Suggest"), mb("paused", "⏸ Paused")},
		{chatBtn("➖ Параллель", chatActionPrefixWave+"parallel:dec", s), chatBtn("⚡ "+strconv.Itoa(max(st.MaxParallel, 1)), chatActionPrefixWave+"refresh", s), chatBtn("➕ Параллель", chatActionPrefixWave+"parallel:inc", s)},
		{chatBtn("➖ Бюджет", chatActionPrefixWave+"budget:dec", s), chatBtn("🎯 "+budget, chatActionPrefixWave+"budget:unlim", s), chatBtn("➕ Бюджет", chatActionPrefixWave+"budget:inc", s)},
	}
}
func BuildChatMergeButtons(items []ChatMergeItem, defaultRev int64) [][]pluginapi.ChatButton {
	rows, seen := make([][]pluginapi.ChatButton, 0, min(len(items), pluginapi.MaxChatButtonRows-1)+1), map[string]struct{}{}
	for _, it := range items {
		key := strings.ToUpper(strings.TrimSpace(it.TaskKey))
		if !it.CanMerge || len(rows) >= pluginapi.MaxChatButtonRows-1 || !chatTaskKeyRe.MatchString(key) {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		data := chatActionPrefixMerge + key
		if effRev := cmp.Or(it.Rev, defaultRev); effRev > 0 {
			if cand := data + ":" + strconv.FormatInt(effRev, 10); len(cand) <= pluginapi.DefaultMaxChatActionDataBytes {
				data = cand
			}
		}
		if len(data) <= pluginapi.DefaultMaxChatActionDataBytes {
			rows = append(rows, []pluginapi.ChatButton{chatBtn("🔀 Слить "+key, data, pluginapi.ChatButtonStylePrimary)})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return append(rows, []pluginapi.ChatButton{chatBtn(fmt.Sprintf("🔀 Слить все (%d)", len(rows)), chatActionPrefixMerge+"all", pluginapi.ChatButtonStylePrimary)})
}
func BuildChatPostMergeReloadButtons(project string) [][]pluginapi.ChatButton {
	return [][]pluginapi.ChatButton{{chatBtn("🔄 Пересобрать и перезапустить "+chatSanitizeSingleLine(cmp.Or(strings.TrimSpace(project), "проект"), 28), chatActionPrefixReload+"confirm", pluginapi.ChatButtonStylePrimary)}}
}
func BuildChatReloadConfirmButtons() [][]pluginapi.ChatButton {
	return [][]pluginapi.ChatButton{{chatBtn("🔄 Пересобрать и перезапустить", chatActionPrefixReload+"confirm", pluginapi.ChatButtonStylePrimary), chatBtn("❌ Отмена", chatActionPrefixReload+"cancel", pluginapi.ChatButtonStyleDanger)}}
}
func BuildChatDeveloperPanelButtons(enabled bool) [][]pluginapi.ChatButton {
	s, p := pluginapi.ChatButtonStyleSecondary, chatActionPrefixDeveloper
	ts := map[bool]pluginapi.ChatButtonStyle{true: pluginapi.ChatButtonStylePrimary, false: s}[enabled]
	tl := map[bool]string{true: "🛠 Dev mode: ON", false: "🛠 Dev mode: OFF"}[enabled]
	return [][]pluginapi.ChatButton{
		{chatBtn(tl, p+"toggle", ts), chatBtn("🟢 Вкл", p+"on", s), chatBtn("⚪ Выкл", p+"off", s)},
		{chatBtn("🚢 Fleet", p+"fleet", s), chatBtn("📜 Logs", p+"logs", s), chatBtn("🩺 Doctor", p+"doctor", s)},
		{chatBtn("🌿 Git", p+"git", s), chatBtn("⚡ Breaker", p+"breaker", pluginapi.ChatButtonStyleDanger), chatBtn("🔁 Retry", p+"retry", s)},
		{chatBtn("🧹 Prune worktrees", p+"prune", s), chatBtn("🧼 Cleanup", p+"cleanup", s)},
	}
}
func BuildChatDeveloperPruneConfirmButtons() [][]pluginapi.ChatButton {
	return [][]pluginapi.ChatButton{{chatBtn("✅ Подтвердить prune", chatActionPrefixDeveloper+"prune:confirm", pluginapi.ChatButtonStyleDanger), chatBtn("❌ Отмена", chatActionPrefixDeveloper+"prune:cancel", pluginapi.ChatButtonStyleSecondary)}}
}
func BuildChatDeveloperCleanupConfirmButtons() [][]pluginapi.ChatButton {
	return [][]pluginapi.ChatButton{{chatBtn("✅ Подтвердить cleanup", chatActionPrefixDeveloper+"cleanup:confirm", pluginapi.ChatButtonStyleDanger), chatBtn("❌ Отмена", chatActionPrefixDeveloper+"cleanup:cancel", pluginapi.ChatButtonStyleSecondary)}}
}
func FormatChatPendingMarkdown(cards []ChatActionCard, items []ChatPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	var cardLines []string
	for _, c := range cards {
		if c.ID > 0 && !chatIsConfidentialityPrivate(c.Confidentiality) {
			line := fmt.Sprintf("• **Карточка #%d**", c.ID)
			if ref := chatFormatTaskRef(c.TaskKey, c.Part); ref != "" {
				line += " · " + mdCode(ref)
			}
			if redaction != pluginapi.NotifyRedactionMetadataOnly {
				if t := chatSanitizeSingleLine(cmp.Or(c.Title, c.Summary), 120); t != "" {
					line += " — " + t
				}
			}
			cardLines = append(cardLines, line)
		}
	}
	a4, a3, a2, a1, totalA1 := chatPartitionPublicPending(items, chatMaxPendingA1Items)
	total := len(cardLines) + len(a4) + len(a3) + len(a2) + totalA1
	if total == 0 {
		return "Очередь решений пуста."
	}
	sec := []string{fmt.Sprintf("**Ожидают решения (%d)**", total)}
	if len(cardLines) > 0 {
		sec = append(sec, "**⚡ Карточки Координатора**\n"+strings.Join(cardLines, "\n"))
	}
	for _, g := range []struct {
		t string
		v []ChatPendingItem
	}{{"🚨 Блокеры (A3)", a3}, {"🔀 Слияния (A4)", a4}, {"📋 Приёмка (A2)", a2}} {
		if len(g.v) > 0 {
			sec = append(sec, formatChatPendingSectionMD(g.t, g.v, redaction))
		}
	}
	if len(a1) > 0 {
		hdr := map[bool]string{true: fmt.Sprintf("💬 Вопросы (A1, показаны %d из %d)", len(a1), totalA1), false: "💬 Вопросы (A1)"}[totalA1 > len(a1)]
		sec = append(sec, formatChatPendingSectionMD(hdr, a1, redaction), chatA1ReplyHint)
	}
	return strings.Join(sec, "\n\n")
}
func FormatChatWaveMarkdown(st ChatWaveState) string {
	budget := map[bool]string{true: strconv.Itoa(st.WaveBudget), false: "без лимита (∞)"}[st.WaveBudget > 0]
	lines := []string{
		"**🌊 Управление волной Vernier**",
		"• Режим: " + mdCode(cmp.Or(strings.ToLower(strings.TrimSpace(st.Mode)), "unknown")),
		fmt.Sprintf("• Параллельность (%s): **%d** · Бюджет (%s): **%s**", mdCode("max_parallel"), max(st.MaxParallel, 1), mdCode("wave_budget"), budget),
	}
	if st.ActiveRuns > 0 || st.PendingCards > 0 {
		lines = append(lines, fmt.Sprintf("• Активных запусков: **%d** · Карточек: **%d**", st.ActiveRuns, st.PendingCards))
	}
	return strings.Join(lines, "\n")
}
func FormatChatMergeListMarkdown(list ChatMergeList, redaction pluginapi.NotifyRedactionMode) string {
	if len(list.Ready) == 0 && len(list.Blocked) == 0 {
		return "Нет задач, ожидающих A4-слияния."
	}
	proj := chatSanitizeSingleLine(list.Project, 64)
	sec := []string{map[bool]string{true: fmt.Sprintf("**🔀 A4-слияния (%s · rev %d)**", proj, list.Rev), false: "**🔀 A4-слияния**"}[proj != ""]}
	for _, g := range []struct {
		t string
		v []ChatMergeItem
	}{{fmt.Sprintf("✅ Готовы к слиянию (%d)", len(list.Ready)), list.Ready}, {fmt.Sprintf("⛔ Заблокированы (%d)", len(list.Blocked)), list.Blocked}} {
		if len(g.v) > 0 {
			lines := []string{"**" + g.t + "**"}
			for _, it := range g.v {
				lines = append(lines, formatChatMergeItemMD(it, redaction))
			}
			sec = append(sec, strings.Join(lines, "\n"))
		}
	}
	return strings.Join(sec, "\n\n")
}
func FormatChatMergeSuccessMarkdown(res ChatMergeResult, batch bool) string {
	lines := []string{map[bool]string{true: fmt.Sprintf("✅ **Пакетное A4-слияние выполнено (%d)**", max(res.MergedCount, len(res.MergedTasks))), false: "✅ **A4-слияние выполнено**"}[batch]}
	if len(res.MergedTasks) > 0 {
		parts := make([]string, len(res.MergedTasks))
		for i, k := range res.MergedTasks {
			parts[i] = mdCode(k)
		}
		lines = append(lines, "• Задачи: "+strings.Join(parts, ", "))
	}
	if t := chatSanitizeSingleLine(res.Target, 64); t != "" {
		lines = append(lines, "• Целевая ветка: "+mdCode(t))
	}
	if res.Mode != "" {
		lines = append(lines, fmt.Sprintf("• Режим: %s · verified=%v · rev %d", mdCode(res.Mode), res.Verified, res.Rev))
	}
	if w := chatSanitizeSingleLine(res.CleanupWarning, 180); w != "" {
		lines = append(lines, "⚠️ "+w)
	}
	return strings.Join(lines, "\n")
}
func FormatChatReloadConfirmMarkdown(t ChatReloadTarget) string {
	strat := map[bool]string{true: ".vernier/policy.yaml reload_command", false: "macos/sync-app.sh --detached-swap"}[t.Strategy == "policy_command"]
	lines := []string{"**🔄 Подтверждение пересборки и перезапуска**", mdCode(fmt.Sprintf("%s · %s · %s@%s", cmp.Or(chatSanitizeSingleLine(t.Project, 64), "project"), chatSanitizeSingleLine(t.RepoPath, 180), cmp.Or(chatSanitizeSingleLine(t.Branch, 64), "main"), cmp.Or(chatSanitizeSingleLine(t.ShortSHA, 16), "HEAD"))), "• Способ: " + mdCode(strat)}
	if t.ActiveRuns > 0 {
		lines = append(lines, fmt.Sprintf("\n⚠️ **Внимание: активных запусков: %d** (перезапуск прервёт Desk!)", t.ActiveRuns))
		for _, rl := range t.ActiveRunLines {
			lines = append(lines, "• "+chatSanitizeSingleLine(rl, 120))
		}
	}
	return strings.Join(lines, "\n")
}
func FormatChatReloadNotificationMarkdown(n ChatReloadNotification) string {
	proj, ref := cmp.Or(chatSanitizeSingleLine(n.Project, 64), "Vernier"), mdCode(cmp.Or(chatSanitizeSingleLine(n.Branch, 64), "main")+"@"+cmp.Or(chatSanitizeSingleLine(n.ShortSHA, 16), "HEAD"))
	if n.Success {
		return fmt.Sprintf("✅ **%s** перезапущен (%s)", proj, ref)
	}
	detail := strings.TrimSpace(n.Detail)
	if r := []rune(detail); len(r) > chatMaxReloadErrTailRunes {
		detail = string(r[len(r)-chatMaxReloadErrTailRunes:])
	}
	hdr := fmt.Sprintf("❌ Ошибка пересборки **%s** (%s)", proj, ref)
	return map[bool]string{true: hdr, false: hdr + "\n```\n" + strings.ReplaceAll(detail, "```", "'''") + "\n```"}[detail == ""]
}
func FormatChatDeveloperPanelMarkdown(enabled, remoteAllowed bool) string {
	lines := []string{"**🛠 Пульт разработчика Desk**", "• Режим разработчика: " + map[bool]string{true: "🟢 **ON** (расширенные техполя + инженерный контекст)", false: "⚪ **OFF** (обычный режим)"}[enabled], "• Команды: " + mdCode("/developer on|off|fleet|logs|doctor|git|breaker|retry|prune")}
	if !remoteAllowed {
		lines = append(lines, "*Управляющие действия требуют allow_remote_decisions=true и личный чат.*")
	}
	return strings.Join(lines, "\n")
}

// --- Internal semantic helpers & sanitizers ---

func formatChatPendingSectionMD(title string, items []ChatPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	lines := make([]string, 1, len(items)+1)
	lines[0] = "**" + title + "**"
	for _, it := range items {
		line := "• " + mdCode(cmp.Or(chatFormatTaskRef(it.TaskKey, it.Part), "Vernier"))
		if it.ReviewID > 0 {
			line += fmt.Sprintf(" · review #%d", it.ReviewID)
		} else if q := chatSanitizeSingleLine(it.QuestionID, 32); q != "" {
			line += " · #" + q
		}
		if redaction != pluginapi.NotifyRedactionMetadataOnly {
			if t := chatSanitizeSingleLine(cmp.Or(it.Title, it.Summary), 120); t != "" {
				line += " — " + t
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
func formatChatMergeItemMD(it ChatMergeItem, redaction pluginapi.NotifyRedactionMode) string {
	line := "• " + mdCode(cmp.Or(chatSanitizeSingleLine(it.TaskKey, 32), chatSanitizeSingleLine(it.Source, 48), "merge"))
	if target := chatSanitizeSingleLine(it.Target, 48); target != "" {
		line += " → " + mdCode(target)
	}
	if it.CanMerge && it.MergeMode != "" {
		line += " (" + chatSanitizeSingleLine(it.MergeMode, 32) + ")"
	}
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		if t := chatSanitizeSingleLine(it.Title, 100); t != "" {
			line += " — " + t
		}
	}
	if !it.CanMerge {
		if r := chatSanitizeSingleLine(cmp.Or(it.MergeBlocked, strings.Join(it.Warnings, "; ")), 140); r != "" {
			line += " · " + r
		}
	}
	return line
}
func mdCode(raw string) string {
	return "`" + strings.ReplaceAll(chatSanitizeSingleLine(raw, 200), "`", "'") + "`"
}
func chatFormatTaskRef(taskKey, part string) string {
	ref, p := chatSanitizeSingleLine(taskKey, 64), chatSanitizeSingleLine(part, 32)
	return map[bool]string{true: ref + " " + p, false: cmp.Or(ref, p)}[ref != "" && p != ""]
}
func chatIsConfidentialityPrivate(raw string) bool {
	clean, _ := security.StripIngressUnicode(raw)
	vis := strings.TrimSpace(clean)
	return vis != "" && !strings.EqualFold(vis, string(plugins.NotifyVisibilityPublic))
}
func chatPartitionPublicPending(items []ChatPendingItem, maxA1 int) (a4, a3, a2, a1 []ChatPendingItem, totalA1 int) {
	maxA1 = cmp.Or(max(maxA1, 0), chatMaxPendingA1Items)
	for _, it := range items {
		if chatIsConfidentialityPrivate(it.Confidentiality) {
			continue
		}
		switch cmp.Or(strings.ToUpper(strings.TrimSpace(it.GateLevel)), "A2") {
		case "A4":
			a4 = append(a4, it)
		case "A3":
			a3 = append(a3, it)
		case "A1":
			a1 = append(a1, it)
		default:
			a2 = append(a2, it)
		}
	}
	totalA1 = len(a1)
	slices.SortStableFunc(a1, func(a, b ChatPendingItem) int {
		idA, _ := strconv.ParseInt(strings.TrimSpace(a.QuestionID), 10, 64)
		idB, _ := strconv.ParseInt(strings.TrimSpace(b.QuestionID), 10, 64)
		return cmp.Compare(idB, idA)
	})
	return a4, a3, a2, a1[:min(len(a1), maxA1)], totalA1
}
func chatSanitizeQuestionOptions(raw []string, recommended int) ([]string, int) {
	opts, mappedRec := make([]string, 0, min(len(raw), chatMaxQuestionOptions)), 0
	for i, item := range raw {
		if clean := chatSanitizeSingleLine(item, chatMaxQuestionOptionRunes); clean != "" && len(opts) < chatMaxQuestionOptions {
			opts = append(opts, clean)
			if recommended == i+1 {
				mappedRec = len(opts)
			}
		}
	}
	return opts, mappedRec
}
func chatSanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r == 0 || !utf8.ValidRune(r) || (unicode.IsControl(r) && !unicode.IsSpace(r)) {
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	out := strings.TrimSpace(b.String())
	if maxRunes > 0 && utf8.RuneCountInString(out) > maxRunes {
		return strings.TrimSpace(string([]rune(out)[:maxRunes-1])) + "…"
	}
	return out
}
func chatSanitizeErrLog(err error) string {
	if err == nil {
		return ""
	}
	if msg := cmp.Or(chatSanitizeSingleLine(err.Error(), chatMaxErrorRunes), "unknown error"); plugins.CheckOutboundCommentSafe(msg) == nil {
		return msg
	}
	return "error redacted by secret filter"
}
func chatFormatErrorReply(err error) string {
	msg := chatSanitizeErrLog(err)
	if msg == "" || msg == "error redacted by secret filter" {
		return "⚠️ Не удалось выполнить запрос."
	}
	msg = chatErrGoFileRe.ReplaceAllString(chatErrWinPathRe.ReplaceAllString(chatErrUnixPathRe.ReplaceAllString(msg, "<path>"), "<path>"), "<src>")
	if chatErrSQLRe.MatchString(msg) {
		return "⚠️ Ошибка: внутренняя ошибка базы данных"
	}
	if chatErrInternalRe.MatchString(msg) {
		return "⚠️ Ошибка: внутренняя ошибка сервиса"
	}
	return "⚠️ Ошибка: " + chatSanitizeSingleLine(msg, chatMaxErrorRunes)
}
func chatChunkText(text string, limit int) []string {
	if text = strings.TrimSpace(text); text == "" {
		return nil
	}
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	runes, chunks := []rune(text), make([]string, 0, (len(text)/limit)+1)
	for len(runes) > 0 {
		for len(runes) > 0 && unicode.IsSpace(runes[0]) {
			runes = runes[1:]
		}
		if len(runes) <= limit {
			if len(runes) > 0 {
				chunks = append(chunks, strings.TrimSpace(string(runes)))
			}
			return chunks
		}
		cut := limit
		for i := limit - 1; i >= limit/2; i-- {
			if runes[i] == '\n' || unicode.IsSpace(runes[i]) {
				cut = i
				break
			}
		}
		if part := strings.TrimSpace(string(runes[:cut])); part != "" {
			chunks = append(chunks, part)
		}
		runes = runes[cut:]
	}
	return chunks
}

var chatTaskKeyRe, chatNumericIDRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[1-9][0-9]*$`), regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

func chatNormalizeTaskKey(raw string) (string, bool) {
	if key := strings.ToUpper(strings.TrimSpace(raw)); chatTaskKeyRe.MatchString(key) {
		return key, true
	}
	return "", false
}
func NormalizeWatchTaskKey(raw string) (string, bool) { return chatNormalizeTaskKey(raw) }

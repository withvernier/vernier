package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramMergeCommand     = "merge"
	telegramReloadCommand    = "reload"
	telegramMergeActionCmd   = "merge_action"
	telegramReloadActionCmd  = "reload_action"
	telegramMergePrefix      = "m:"
	telegramReloadPrefix     = "rel:"
	maxTelegramCallbackBytes = 64
	maxReloadErrorTailRunes  = 1600
)

var telegramMergeTaskKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[1-9][0-9]*$`)

// TelegramMergeItem describes one pending A4 merge candidate (ready or blocked).
type TelegramMergeItem struct {
	TaskKey      string   `json:"task_key"`
	Title        string   `json:"title,omitempty"`
	Source       string   `json:"source,omitempty"`
	Target       string   `json:"target,omitempty"`
	SHA          string   `json:"sha,omitempty"`
	Rev          int64    `json:"rev,omitempty"`
	CanMerge     bool     `json:"can_merge"`
	MergeMode    string   `json:"merge_mode,omitempty"`
	MergeBlocked string   `json:"merge_blocked,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// TelegramMergeList captures ready and blocked A4 merge candidates for the active project.
type TelegramMergeList struct {
	Project    string              `json:"project"`
	Rev        int64               `json:"rev"`
	Ready      []TelegramMergeItem `json:"ready"`
	Blocked    []TelegramMergeItem `json:"blocked"`
	Reloadable bool                `json:"reloadable"`
}

// TelegramMergeResult captures the outcome of a single or batch A4 merge.
type TelegramMergeResult struct {
	Project        string   `json:"project"`
	Target         string   `json:"target"`
	MergedTasks    []string `json:"merged_tasks"`
	MergedCount    int      `json:"merged_count"`
	Mode           string   `json:"mode,omitempty"`
	Verified       bool     `json:"verified"`
	Rev            int64    `json:"rev,omitempty"`
	CleanupWarning string   `json:"cleanup_warning,omitempty"`
	Reloadable     bool     `json:"reloadable"`
}

// TelegramReloadTarget describes the strict active project reload plan shown before confirmation.
type TelegramReloadTarget struct {
	Project        string   `json:"project"`
	RepoPath       string   `json:"repo_path"`
	Branch         string   `json:"branch"`
	ShortSHA       string   `json:"short_sha"`
	Strategy       string   `json:"strategy"`
	Configured     bool     `json:"configured"`
	InProgress     bool     `json:"in_progress"`
	ActiveRuns     int      `json:"active_runs"`
	ActiveRunLines []string `json:"active_run_lines,omitempty"`
}

// TelegramReloadResult captures the launch outcome of a strict-project reload.
type TelegramReloadResult struct {
	Project  string `json:"project"`
	RepoPath string `json:"repo_path"`
	Branch   string `json:"branch"`
	ShortSHA string `json:"short_sha"`
	Strategy string `json:"strategy"`
}

// TelegramReloadNotification represents a post-reload notification (restart success or build failure tail).
type TelegramReloadNotification struct {
	Project  string `json:"project"`
	Branch   string `json:"branch"`
	ShortSHA string `json:"short_sha"`
	Success  bool   `json:"success"`
	Detail   string `json:"detail,omitempty"`
}

// TelegramMergeReloadActions is an optional extension of TelegramDeskActions
// providing A4 remote merge (/merge) and strict-project dogfood reload (/reload).
type TelegramMergeReloadActions interface {
	ListMerges(ctx context.Context) (TelegramMergeList, error)
	ExecuteMergeTask(ctx context.Context, taskKey string, rev int64) (TelegramMergeResult, error)
	ExecuteMergeAll(ctx context.Context, rev int64) (TelegramMergeResult, error)
	InspectReloadTarget(ctx context.Context) (TelegramReloadTarget, error)
	StartProjectReload(ctx context.Context, onFailure func(TelegramReloadNotification)) (TelegramReloadResult, error)
	ConsumeReloadNotification(ctx context.Context) (*TelegramReloadNotification, error)
}

func (b *TelegramBridge) requireMergeReloadRemoteGate(chatType string) error {
	if !b.policy.AllowRemoteDecisions {
		return errors.New("удалённые решения отключены в настройках Vernier")
	}
	if len(b.policy.AllowedUsers) != 1 {
		return errors.New("удалённые решения разрешены только при одном доверенном пользователе")
	}
	if strings.ToLower(strings.TrimSpace(chatType)) != "private" {
		return errors.New("команда доступна только в личном чате с ботом")
	}
	return nil
}

func (b *TelegramBridge) canShowRemoteMergeButtons(chatType string) bool {
	return b.requireMergeReloadRemoteGate(chatType) == nil
}

// BuildMergeInlineKeyboard builds inline A4 merge buttons matching plugins/telegram callback wire format.
func BuildMergeInlineKeyboard(items []TelegramMergeItem, defaultRev int64) *TelegramInlineKeyboardMarkup {
	rows := make([][]TelegramInlineButton, 0, len(items)+1)
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !item.CanMerge {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(item.TaskKey))
		if !telegramMergeTaskKeyRe.MatchString(key) {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		effRev := item.Rev
		if effRev <= 0 {
			effRev = defaultRev
		}
		cbData := telegramMergePrefix + key
		if effRev > 0 {
			candidate := cbData + ":" + strconv.FormatInt(effRev, 10)
			if len(candidate) <= maxTelegramCallbackBytes {
				cbData = candidate
			}
		}
		if len(cbData) > maxTelegramCallbackBytes {
			continue
		}
		rows = append(rows, []TelegramInlineButton{{Text: "🔀 Слить " + key, CallbackData: cbData}})
	}
	if len(rows) == 0 {
		return nil
	}
	rows = append(rows, []TelegramInlineButton{{
		Text:         fmt.Sprintf("🔀 Слить все (%d)", len(rows)),
		CallbackData: telegramMergePrefix + "all",
	}})
	return &TelegramInlineKeyboardMarkup{InlineKeyboard: rows}
}

// BuildPostMergeReloadKeyboard builds the 1-tap dogfood reload button attached after a successful A4 merge.
func BuildPostMergeReloadKeyboard(project string) *TelegramInlineKeyboardMarkup {
	label := sanitizeSingleLineText(cmp.Or(strings.TrimSpace(project), "проект"), 32)
	return &TelegramInlineKeyboardMarkup{
		InlineKeyboard: [][]TelegramInlineButton{
			{{Text: "🔄 Пересобрать и перезапустить " + label, CallbackData: telegramReloadPrefix + "confirm"}},
		},
	}
}

// BuildReloadConfirmInlineKeyboard builds Confirm/Cancel inline buttons for /reload.
func BuildReloadConfirmInlineKeyboard() *TelegramInlineKeyboardMarkup {
	return &TelegramInlineKeyboardMarkup{
		InlineKeyboard: [][]TelegramInlineButton{
			{
				{Text: "🔄 Пересобрать и перезапустить", CallbackData: telegramReloadPrefix + "confirm"},
				{Text: "❌ Отмена", CallbackData: telegramReloadPrefix + "cancel"},
			},
		},
	}
}

func (b *TelegramBridge) attachPendingMergeKeyboard(ctx context.Context, a4 []TelegramPendingItem) {
	if len(a4) == 0 {
		return
	}
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	chatType := cmp.Or(strings.ToLower(strings.TrimSpace(ev.ChatType)), map[bool]string{true: "group", false: "private"}[strings.HasPrefix(strings.TrimSpace(ev.ChatID), "-")])
	if !b.canShowRemoteMergeButtons(chatType) {
		return
	}
	list, err := mrActions.ListMerges(ctx)
	if err != nil || len(list.Ready) == 0 {
		return
	}
	if kb := BuildMergeInlineKeyboard(list.Ready, list.Rev); kb != nil {
		if dst, ok := ctx.Value(telegramReplyMarkupCtxKey{}).(*telegramReplyMarkupState); ok && dst != nil {
			dst.markup = kb
		}
	}
}

func (b *TelegramBridge) handleMergeCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return errors.New("удалённое A4-слияние недоступно")
	}
	arg := strings.TrimSpace(cmp.Or(cmd.TaskKey, cmd.Text))
	if arg == "" {
		list, err := mrActions.ListMerges(ctx)
		if err != nil {
			return err
		}
		var markup any
		if b.canShowRemoteMergeButtons(cmd.ChatType) && len(list.Ready) > 0 {
			markup = BuildMergeInlineKeyboard(list.Ready, list.Rev)
		}
		setTelegramReplyFull(ctx, formatMergeListHTML(list, b.redactionMode), telegramParseModeHTML, false, markup)
		return nil
	}
	if err := b.requireMergeReloadRemoteGate(cmd.ChatType); err != nil {
		return err
	}
	if strings.EqualFold(arg, "all") {
		res, err := mrActions.ExecuteMergeAll(ctx, cmd.Rev)
		if err != nil {
			return err
		}
		b.setMergeSuccessReply(ctx, res, true)
		return nil
	}
	key := strings.ToUpper(arg)
	if !telegramMergeTaskKeyRe.MatchString(key) {
		return errors.New("укажите ключ задачи (например, /merge VRN-123) или /merge all")
	}
	res, err := mrActions.ExecuteMergeTask(ctx, key, cmd.Rev)
	if err != nil {
		return err
	}
	b.setMergeSuccessReply(ctx, res, false)
	return nil
}

func (b *TelegramBridge) handleMergeActionCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if err := b.requireMergeReloadRemoteGate(cmd.ChatType); err != nil {
		return err
	}
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return errors.New("удалённое A4-слияние недоступно")
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	action := strings.ToLower(strings.TrimSpace(ev.Action))
	if action == "all" || strings.EqualFold(strings.TrimSpace(cmd.Text), "all") {
		res, err := mrActions.ExecuteMergeAll(ctx, cmd.Rev)
		if err != nil {
			return err
		}
		b.setMergeSuccessReply(ctx, res, true)
		return nil
	}
	key := strings.ToUpper(strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey, cmd.Text)))
	if !telegramMergeTaskKeyRe.MatchString(key) {
		return errors.New("некорректный ключ задачи для слияния")
	}
	res, err := mrActions.ExecuteMergeTask(ctx, key, cmp.Or(cmd.Rev, ev.Rev))
	if err != nil {
		return err
	}
	b.setMergeSuccessReply(ctx, res, false)
	return nil
}

func (b *TelegramBridge) setMergeSuccessReply(ctx context.Context, res TelegramMergeResult, batch bool) {
	var markup any
	if res.Reloadable {
		markup = BuildPostMergeReloadKeyboard(res.Project)
	}
	setTelegramReplyFull(ctx, formatMergeSuccessHTML(res, batch), telegramParseModeHTML, false, markup)
}

func (b *TelegramBridge) handleReloadCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if err := b.requireMergeReloadRemoteGate(cmd.ChatType); err != nil {
		return err
	}
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return errors.New("пересборка и перезапуск проекта недоступны")
	}
	target, err := mrActions.InspectReloadTarget(ctx)
	if err != nil {
		return err
	}
	if !target.Configured {
		proj := cmp.Or(strings.TrimSpace(target.Project), "текущего проекта")
		setTelegramReplyState(ctx, fmt.Sprintf("Для %s не настроен скрипт пересборки (нет macos/sync-app.sh и не задана reload_command в .vernier/policy.yaml).", proj), "", false)
		return nil
	}
	if target.InProgress {
		setTelegramReplyState(ctx, fmt.Sprintf("⏳ Пересборка и перезапуск %s уже выполняется.", cmp.Or(strings.TrimSpace(target.Project), "проекта")), "", false)
		return nil
	}
	setTelegramReplyFull(ctx, formatReloadConfirmHTML(target), telegramParseModeHTML, false, BuildReloadConfirmInlineKeyboard())
	return nil
}

func (b *TelegramBridge) handleReloadActionCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if err := b.requireMergeReloadRemoteGate(cmd.ChatType); err != nil {
		return err
	}
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return errors.New("пересборка и перезапуск проекта недоступны")
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	action := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Action, cmd.Text)))
	switch action {
	case "cancel":
		setTelegramReplyState(ctx, "Перезапуск отменён.", "", false)
		return nil
	case "confirm":
		target, err := mrActions.InspectReloadTarget(ctx)
		if err != nil {
			return err
		}
		if !target.Configured {
			return fmt.Errorf("для %s не настроен скрипт пересборки (нет macos/sync-app.sh и reload_command в .vernier/policy.yaml)", cmp.Or(strings.TrimSpace(target.Project), "проекта"))
		}
		if target.InProgress {
			return fmt.Errorf("пересборка и перезапуск %s уже выполняется", cmp.Or(strings.TrimSpace(target.Project), "проекта"))
		}
		proj := cmp.Or(strings.TrimSpace(target.Project), "проекта")
		b.sendReplyTracked(ctx, ev, fmt.Sprintf("🔄 Запускаю пересборку и перезапуск %s…", proj), "", false, nil)
		if _, err := mrActions.StartProjectReload(ctx, func(notif TelegramReloadNotification) {
			b.deliverAsyncReloadNotification(notif)
		}); err != nil {
			return err
		}
		return nil
	default:
		return errors.New("некорректное действие перезапуска")
	}
}

func (b *TelegramBridge) startReloadNotificationCheck(lifeCtx context.Context) {
	mrActions, ok := b.actions.(TelegramMergeReloadActions)
	if !ok {
		return
	}
	b.promptWG.Add(1)
	go func() {
		defer b.promptWG.Done()
		checkCtx, cancel := context.WithTimeout(lifeCtx, 10*time.Second)
		defer cancel()
		notif, err := mrActions.ConsumeReloadNotification(checkCtx)
		if err != nil || notif == nil || lifeCtx.Err() != nil {
			return
		}
		b.sendReloadNotification(checkCtx, *notif)
	}()
}

func (b *TelegramBridge) deliverAsyncReloadNotification(notif TelegramReloadNotification) {
	b.mu.Lock()
	baseCtx := b.lifeCtx
	b.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 10*time.Second)
	defer cancel()
	b.sendReloadNotification(ctx, notif)
}

func (b *TelegramBridge) sendReloadNotification(ctx context.Context, notif TelegramReloadNotification) {
	text := formatReloadNotificationHTML(notif)
	if err := plugins.CheckOutboundCommentSafe(text); err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: reload notification blocked by secret filter: %v", err))
		text = telegramSecretBlockedMsg
		_, _ = b.client.Reply(ctx, b.pluginID, TelegramReplyParams{Text: text, DisableWebPagePreview: true})
		return
	}
	if _, err := b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
		Text:                  text,
		ParseMode:             telegramParseModeHTML,
		DisableWebPagePreview: true,
	}); err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: reload notification delivery failed: %v", sanitizeTelegramErrorForLog(err)))
	}
}

func formatMergeListHTML(list TelegramMergeList, redaction pluginapi.NotifyRedactionMode) string {
	if len(list.Ready) == 0 && len(list.Blocked) == 0 {
		return "Нет задач, ожидающих A4-слияния."
	}
	header := "<b>🔀 A4-слияния</b>"
	if proj := sanitizeSingleLineText(list.Project, 64); proj != "" {
		header = fmt.Sprintf("<b>🔀 A4-слияния (%s · rev %d)</b>", html.EscapeString(proj), list.Rev)
	}
	sections := []string{header}
	if len(list.Ready) > 0 {
		lines := make([]string, 0, len(list.Ready)+1)
		lines = append(lines, fmt.Sprintf("<b>✅ Готовы к слиянию (%d)</b>", len(list.Ready)))
		for _, it := range list.Ready {
			lines = append(lines, formatMergeItemLineHTML(it, redaction))
		}
		sections = append(sections, strings.Join(lines, "\n"))
	}
	if len(list.Blocked) > 0 {
		lines := make([]string, 0, len(list.Blocked)+1)
		lines = append(lines, fmt.Sprintf("<b>⛔ Заблокированы (%d)</b>", len(list.Blocked)))
		for _, it := range list.Blocked {
			lines = append(lines, formatMergeItemLineHTML(it, redaction))
		}
		sections = append(sections, strings.Join(lines, "\n"))
	}
	return strings.Join(sections, "\n\n")
}

func formatMergeItemLineHTML(it TelegramMergeItem, redaction pluginapi.NotifyRedactionMode) string {
	key := cmp.Or(sanitizeSingleLineText(it.TaskKey, 32), sanitizeSingleLineText(it.Source, 48), "merge")
	var b strings.Builder
	fmt.Fprintf(&b, "• <code>%s</code>", html.EscapeString(key))
	if target := sanitizeSingleLineText(it.Target, 48); target != "" {
		fmt.Fprintf(&b, " → <code>%s</code>", html.EscapeString(target))
	}
	if it.CanMerge && it.MergeMode != "" {
		fmt.Fprintf(&b, " (%s)", html.EscapeString(it.MergeMode))
	}
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		if title := sanitizeSingleLineText(it.Title, 100); title != "" {
			fmt.Fprintf(&b, " — %s", html.EscapeString(title))
		}
	}
	if !it.CanMerge {
		reason := sanitizeSingleLineText(cmp.Or(it.MergeBlocked, strings.Join(it.Warnings, "; ")), 140)
		if reason != "" {
			fmt.Fprintf(&b, " · %s", html.EscapeString(reason))
		}
	}
	return b.String()
}

func formatMergeSuccessHTML(res TelegramMergeResult, batch bool) string {
	heading := "✅ <b>A4-слияние выполнено</b>"
	if batch {
		heading = fmt.Sprintf("✅ <b>Пакетное A4-слияние выполнено (%d)</b>", max(res.MergedCount, len(res.MergedTasks)))
	}
	lines := []string{heading}
	if len(res.MergedTasks) > 0 {
		escaped := make([]string, 0, len(res.MergedTasks))
		for _, k := range res.MergedTasks {
			escaped = append(escaped, "<code>"+html.EscapeString(k)+"</code>")
		}
		lines = append(lines, "• Задачи: "+strings.Join(escaped, ", "))
	}
	if target := sanitizeSingleLineText(res.Target, 64); target != "" {
		lines = append(lines, fmt.Sprintf("• Целевая ветка: <code>%s</code>", html.EscapeString(target)))
	}
	if res.Mode != "" {
		lines = append(lines, fmt.Sprintf("• Режим: <code>%s</code> · verified=%v · rev %d", html.EscapeString(res.Mode), res.Verified, res.Rev))
	}
	if warn := sanitizeSingleLineText(res.CleanupWarning, 180); warn != "" {
		lines = append(lines, "⚠️ "+html.EscapeString(warn))
	}
	return strings.Join(lines, "\n")
}

func formatReloadConfirmHTML(target TelegramReloadTarget) string {
	proj := cmp.Or(sanitizeSingleLineText(target.Project, 64), "project")
	repoPath := sanitizeSingleLineText(target.RepoPath, 180)
	branch := cmp.Or(sanitizeSingleLineText(target.Branch, 64), "main")
	sha := cmp.Or(sanitizeSingleLineText(target.ShortSHA, 16), "HEAD")
	strategyLabel := "macos/sync-app.sh --detached-swap"
	if target.Strategy == "policy_command" {
		strategyLabel = ".vernier/policy.yaml reload_command"
	}
	lines := []string{
		"<b>🔄 Подтверждение пересборки и перезапуска</b>",
		fmt.Sprintf("<code>%s · %s · %s@%s</code>", html.EscapeString(proj), html.EscapeString(repoPath), html.EscapeString(branch), html.EscapeString(sha)),
		fmt.Sprintf("• Способ: <code>%s</code>", html.EscapeString(strategyLabel)),
	}
	if target.ActiveRuns > 0 {
		lines = append(lines, fmt.Sprintf("\n⚠️ <b>Внимание: активных запусков: %d</b> (перезапуск прервёт Desk!)", target.ActiveRuns))
		for _, rl := range target.ActiveRunLines {
			lines = append(lines, "• "+html.EscapeString(sanitizeSingleLineText(rl, 120)))
		}
	}
	return strings.Join(lines, "\n")
}

func formatReloadNotificationHTML(notif TelegramReloadNotification) string {
	proj := cmp.Or(sanitizeSingleLineText(notif.Project, 64), "Vernier")
	branch := cmp.Or(sanitizeSingleLineText(notif.Branch, 64), "main")
	sha := cmp.Or(sanitizeSingleLineText(notif.ShortSHA, 16), "HEAD")
	if notif.Success {
		return fmt.Sprintf("✅ <b>%s</b> перезапущен (<code>%s@%s</code>)", html.EscapeString(proj), html.EscapeString(branch), html.EscapeString(sha))
	}
	detail := strings.TrimSpace(notif.Detail)
	if runes := []rune(detail); len(runes) > maxReloadErrorTailRunes {
		detail = string(runes[len(runes)-maxReloadErrorTailRunes:])
	}
	header := fmt.Sprintf("❌ Ошибка пересборки <b>%s</b> (<code>%s@%s</code>)", html.EscapeString(proj), html.EscapeString(branch), html.EscapeString(sha))
	if detail == "" {
		return header
	}
	return header + "\n<pre><code>" + html.EscapeString(detail) + "</code></pre>"
}

package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"maps"
	"regexp"
	"strconv"
	"strings"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramDeveloperCommand      = "developer"
	telegramDeveloperActionCmd    = "developer_action"
	telegramDeveloperPrefix       = "dev:"
	telegramDeveloperPromptPrefix = "[Режим разработчика / Developer Mode: отвечай технически точно — указывай точные пути файлов, SHA коммитов, диагностику SQL/логов, первопричины и конкретные технические шаги без менеджерского упрощения.]\n\n"
	defaultDeveloperLogTailLines  = 40
	maxDeveloperLogRunes          = 2400
	maxDeveloperListItems         = 10
)

var developerTargetIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)

type (
	// telegramNotifySendPayload matches plugins/telegram NotifySendPayload (flat NotifyEvent + NotifyDetails).
	telegramNotifySendPayload struct {
		telegramFlatNotifyEvent
		Part        string            `json:"part,omitempty"`
		Checks      string            `json:"checks,omitempty"`
		CommitSHA   string            `json:"commit_sha,omitempty"`
		ErrorReason string            `json:"error_reason,omitempty"`
		Details     string            `json:"details,omitempty"`
		Attributes  map[string]string `json:"attributes,omitempty"`
	}
	TelegramDeveloperDispatchItem struct {
		ID                                                        int64
		TaskKey, PartKey, Status, ProfileID, Branch, ErrorMessage string
	}
	TelegramDeveloperFleetReport struct {
		Mode, PauseReason                                            string
		MaxParallel, RunningCount, QueuedCount, WaveBudget, WaveUsed int
		PausedByBreaker                                              bool
		Active, Queued, RecentFailed                                 []TelegramDeveloperDispatchItem
	}
	TelegramDeveloperLogsReport struct {
		DispatchID                               int64
		TaskKey, PartKey, Status, LogPath, Lines string
	}
	TelegramDeveloperPluginHealth struct {
		ID, State string
		Enabled   bool
	}
	TelegramDeveloperDoctorReport struct {
		Project, PostgresDetail, DiskPath, CoordinatorMode, BreakerReason string
		DeskHealthy, PostgresOK, BreakerOpen, PausedByBreaker             bool
		DiskFreeMB                                                        int64
		DiskFreePct                                                       float64
		ActiveRuns                                                        int
		Plugins                                                           []TelegramDeveloperPluginHealth
	}
	TelegramDeveloperCommit    struct{ ShortSHA, Subject, Age string }
	TelegramDeveloperGitReport struct {
		Project, ActiveBranch, TargetBranch, HeadSHA string
		Clean                                        bool
		DirtyFiles                                   int
		Commits                                      []TelegramDeveloperCommit
	}
	TelegramDeveloperBreakerReport struct {
		Mode, PreviousReason      string
		WasPaused, WasBreakerOpen bool
	}
	TelegramDeveloperRetryReport struct {
		Retried []TelegramDeveloperDispatchItem
		Skipped []string
	}
	TelegramDeveloperWorktreeItem struct{ Path, Branch, Reason, Age string }
	TelegramDeveloperPruneAudit   struct {
		Project, TargetBranch       string
		SafeToPrune, NeedsAttention []TelegramDeveloperWorktreeItem
		ActiveCount                 int
	}
	TelegramDeveloperPruneResult struct {
		Project                     string
		Pruned                      []TelegramDeveloperWorktreeItem
		Errors                      []string
		NeedsAttention, ActiveCount int
	}
	// TelegramDeveloperActions provides Desk engineering console diagnostics and safe recovery actions.
	TelegramDeveloperActions interface {
		GetDeveloperFleet(ctx context.Context) (TelegramDeveloperFleetReport, error)
		GetDeveloperLogs(ctx context.Context, target string, tailLines int) (TelegramDeveloperLogsReport, error)
		GetDeveloperDoctor(ctx context.Context) (TelegramDeveloperDoctorReport, error)
		GetDeveloperGit(ctx context.Context) (TelegramDeveloperGitReport, error)
		ResetCoordinatorBreaker(ctx context.Context) (TelegramDeveloperBreakerReport, error)
		RetryDeveloperDispatches(ctx context.Context, target string) (TelegramDeveloperRetryReport, error)
		AuditDeveloperWorktrees(ctx context.Context) (TelegramDeveloperPruneAudit, error)
		PruneDeveloperWorktrees(ctx context.Context) (TelegramDeveloperPruneResult, error)
	}
)

func (b *TelegramBridge) initStateAndDeveloperMode(store TelegramStateStore) {
	b.initStateWire(store)
	b.loadDeveloperModeFromStore(context.Background())
}
func (b *TelegramBridge) ensureStateAndDeveloperModeLoaded(ctx context.Context) {
	b.ensureStateLoaded(ctx)
	b.mu.Lock()
	loaded := b.devLoaded
	b.mu.Unlock()
	if !loaded {
		b.loadDeveloperModeFromStore(ctx)
	}
}
func (b *TelegramBridge) loadDeveloperModeFromStore(ctx context.Context) {
	if b == nil {
		return
	}
	if b.stateWire == nil || b.stateWire.store == nil {
		b.mu.Lock()
		b.devLoaded = true
		b.mu.Unlock()
		return
	}
	loadCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), telegramStatePersistTimeout)
	defer cancel()
	st, err := b.stateWire.store.Load(loadCtx)
	if err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: failed to load developer_mode: %v", sanitizeTelegramErrorForLog(err)))
		return
	}
	b.mu.Lock()
	b.developerMode, b.devLoaded = st.DeveloperMode, true
	b.mu.Unlock()
}
func (b *TelegramBridge) DeveloperMode() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.developerMode
}
func (b *TelegramBridge) SetDeveloperMode(ctx context.Context, enabled bool) error {
	if b == nil {
		return errors.New("telegram bridge: nil bridge")
	}
	b.mu.Lock()
	b.developerMode, b.devLoaded = enabled, true
	b.mu.Unlock()
	if b.stateWire == nil || b.stateWire.store == nil {
		return nil
	}
	pCtx, cancel := context.WithTimeout(context.WithoutCancel(cmp.Or(ctx, context.Background())), telegramStatePersistTimeout)
	defer cancel()
	if devStore, ok := b.stateWire.store.(TelegramDeveloperModeStore); ok {
		return devStore.SetDeveloperMode(pCtx, enabled)
	}
	st, err := b.stateWire.store.Load(pCtx)
	if err != nil {
		return err
	}
	st.DeveloperMode = enabled
	_, err = b.stateWire.store.Save(pCtx, st)
	return err
}
func (b *TelegramBridge) applyDeveloperPromptContext(text string) string {
	if trimmed := strings.TrimSpace(text); trimmed != "" && b.DeveloperMode() && !strings.HasPrefix(trimmed, telegramDeveloperPromptPrefix) {
		return telegramDeveloperPromptPrefix + trimmed
	}
	return text
}
func (b *TelegramBridge) prepareNotifyEventForTelegram(ev pluginapi.NotifyEvent, confidentiality string) pluginapi.NotifyEvent {
	if isConfidentialityPrivate(confidentiality) || !b.DeveloperMode() ||
		b.redactionMode == pluginapi.NotifyRedactionMetadataOnly || ev.RedactionMode == pluginapi.NotifyRedactionMetadataOnly {
		return ev
	}
	attrs := make(map[string]string, len(ev.Attributes)+1)
	maps.Copy(attrs, ev.Attributes)
	if _, exists := attrs["developer_mode"]; exists || len(attrs) < pluginapi.MaxNotifyAttributes {
		attrs["developer_mode"] = "true"
	}
	ev.Attributes = attrs
	return ev
}

func buildTelegramNotifySendPayload(ev pluginapi.NotifyEvent) telegramNotifySendPayload {
	out := telegramNotifySendPayload{telegramFlatNotifyEvent: buildTelegramFlatNotifyEvent(ev)}
	if ev.RedactionMode == pluginapi.NotifyRedactionMetadataOnly || len(ev.Attributes) == 0 {
		return out
	}
	attrs := ev.Attributes
	out.Part = sanitizeDeveloperLine(lookupNotifyDetailAttr(attrs, "part", "part_key"), 64)
	out.Checks = sanitizeDeveloperLine(lookupNotifyDetailAttr(attrs, "checks", "checks_status", "test_status"), 180)
	out.CommitSHA = sanitizeDeveloperLine(lookupNotifyDetailAttr(attrs, "commit_sha", "sha", "head_sha"), 64)
	out.ErrorReason = sanitizeDeveloperMultiline(lookupNotifyDetailAttr(attrs, "error_reason", "reason", "error", "diagnostics"), 400)
	out.Details = sanitizeDeveloperMultiline(lookupNotifyDetailAttr(attrs, "details", "result", "result_summary"), 600)
	if !isDeveloperModeAttr(attrs) {
		return out
	}
	devAttrs, revVal := map[string]string{"developer_mode": "true"}, lookupNotifyDetailAttr(attrs, "rev")
	if revVal == "" && strings.HasPrefix(strings.TrimSpace(ev.StateDigest), "rev-") {
		if n := strings.TrimPrefix(strings.TrimSpace(ev.StateDigest), "rev-"); n != "" {
			if _, err := strconv.ParseInt(n, 10, 64); err == nil {
				revVal = n
			}
		}
	}
	for _, pair := range [][2]string{
		{"rev", revVal}, {"run_id", lookupNotifyDetailAttr(attrs, "run_id")},
		{"dispatch_id", lookupNotifyDetailAttr(attrs, "dispatch_id")}, {"tree_sha", lookupNotifyDetailAttr(attrs, "tree_sha")},
		{"error_code", lookupNotifyDetailAttr(attrs, "error_code")},
	} {
		if clean := sanitizeDeveloperLine(pair[1], 96); clean != "" {
			devAttrs[pair[0]] = clean
		}
	}
	if code := devAttrs["error_code"]; code != "" {
		if out.ErrorReason == "" {
			out.ErrorReason = "code=" + code
		} else if !strings.Contains(out.ErrorReason, code) {
			out.ErrorReason += " (" + code + ")"
		}
	}
	out.Attributes = devAttrs
	return out
}

func isDeveloperModeAttr(attrs map[string]string) bool {
	v := strings.ToLower(strings.TrimSpace(lookupNotifyDetailAttr(attrs, "developer_mode", "dev_mode")))
	return v == "true" || v == "1" || v == "on"
}
func lookupNotifyDetailAttr(attrs map[string]string, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(attrs[key]); v != "" {
			return v
		}
	}
	for _, key := range keys {
		for k, v := range attrs {
			if strings.EqualFold(strings.TrimSpace(k), key) && strings.TrimSpace(v) != "" {
				return v
			}
		}
	}
	return ""
}

// BuildDeveloperPanelKeyboard builds inline Desk engineer panel buttons matching R1 dev:* callbacks.
func BuildDeveloperPanelKeyboard(enabled bool) *TelegramInlineKeyboardMarkup {
	toggle := map[bool]string{true: "🛠 Dev mode: ON", false: "🛠 Dev mode: OFF"}[enabled]
	return &TelegramInlineKeyboardMarkup{InlineKeyboard: [][]TelegramInlineButton{
		{{Text: toggle, CallbackData: telegramDeveloperPrefix + "toggle"}, {Text: "🟢 Вкл", CallbackData: telegramDeveloperPrefix + "on"}, {Text: "⚪ Выкл", CallbackData: telegramDeveloperPrefix + "off"}},
		{{Text: "🚢 Fleet", CallbackData: telegramDeveloperPrefix + "fleet"}, {Text: "📜 Logs", CallbackData: telegramDeveloperPrefix + "logs"}, {Text: "🩺 Doctor", CallbackData: telegramDeveloperPrefix + "doctor"}},
		{{Text: "🌿 Git", CallbackData: telegramDeveloperPrefix + "git"}, {Text: "⚡ Breaker", CallbackData: telegramDeveloperPrefix + "breaker"}, {Text: "🔁 Retry", CallbackData: telegramDeveloperPrefix + "retry"}},
		{{Text: "🧹 Prune worktrees", CallbackData: telegramDeveloperPrefix + "prune"}},
	}}
}

// BuildDeveloperPruneConfirmKeyboard builds Confirm/Cancel inline buttons for worktree prune.
func BuildDeveloperPruneConfirmKeyboard() *TelegramInlineKeyboardMarkup {
	return &TelegramInlineKeyboardMarkup{InlineKeyboard: [][]TelegramInlineButton{{
		{Text: "✅ Подтвердить prune", CallbackData: telegramDeveloperPrefix + "prune:confirm"},
		{Text: "❌ Отмена", CallbackData: telegramDeveloperPrefix + "prune:cancel"},
	}}}
}

func parseDeveloperSubcommand(ev TelegramInboundEvent, cmd pluginapi.IngressCommand) (action, target string, err error) {
	rawAction, rawText := strings.ToLower(strings.TrimSpace(ev.Action)), strings.TrimSpace(cmp.Or(ev.Text, cmd.Text))
	if rawAction == "" && strings.HasPrefix(strings.TrimSpace(ev.CallbackData), telegramDeveloperPrefix) {
		parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(ev.CallbackData), telegramDeveloperPrefix), ":", 2)
		rawAction = strings.ToLower(strings.TrimSpace(parts[0]))
		if len(parts) == 2 && rawAction == "prune" && (parts[1] == "confirm" || parts[1] == "cancel") {
			rawAction = "prune:" + parts[1]
		} else if len(parts) == 2 {
			target = strings.TrimSpace(parts[1])
		}
	}
	if fields := strings.Fields(rawText); len(fields) > 0 {
		if rawAction == "" {
			if len(fields) > 2 {
				return "", "", errors.New("используйте: /developer [on|off|fleet|logs [id]|doctor|git|breaker|retry [id]|prune]")
			}
			rawAction = strings.ToLower(fields[0])
			if len(fields) == 2 {
				target = strings.TrimSpace(fields[1])
			}
		} else if target == "" && len(fields) == 2 && strings.EqualFold(fields[0], rawAction) {
			target = strings.TrimSpace(fields[1])
		} else if target == "" && len(fields) == 1 && !strings.EqualFold(fields[0], rawAction) {
			target = strings.TrimSpace(fields[0])
		}
	}
	target = cmp.Or(target, strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey)))
	if target != "" && (strings.HasPrefix(target, "-") || strings.Contains(target, "..") || !developerTargetIDRe.MatchString(target)) {
		return "", "", errors.New("некорректный идентификатор для команды /developer")
	}
	return rawAction, target, nil
}

func (b *TelegramBridge) handleDeveloperCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	return b.routeDeveloperEvent(ctx, cmd, false)
}
func (b *TelegramBridge) handleDeveloperActionCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	return b.routeDeveloperEvent(ctx, cmd, true)
}

func (b *TelegramBridge) routeDeveloperEvent(ctx context.Context, cmd pluginapi.IngressCommand, isCallback bool) error {
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	action, target, err := parseDeveloperSubcommand(ev, cmd)
	if err != nil {
		return err
	}
	switch action {
	case "":
		b.replyDeveloperPanel(ctx, cmd.ChatType, false, ev)
	case "on", "off", "toggle":
		if err := b.SetDeveloperMode(ctx, map[string]bool{"on": true, "off": false, "toggle": !b.DeveloperMode()}[action]); err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: persist developer_mode failed: %v", sanitizeTelegramErrorForLog(err)))
		}
		b.replyDeveloperPanel(ctx, cmd.ChatType, isCallback, ev)
	case "prune:cancel":
		setTelegramReplyState(ctx, "Очистка worktree отменена.", "", false)
	case "fleet", "logs", "doctor", "git", "prune":
		return b.execDeveloperConsoleAction(ctx, cmd, action, target)
	case "breaker", "retry", "prune:confirm":
		if err := b.requireMergeReloadRemoteGate(cmd.ChatType); err != nil {
			return err
		}
		return b.execDeveloperConsoleAction(ctx, cmd, action, target)
	default:
		return errors.New("неизвестная подкоманда /developer (доступны: on, off, fleet, logs, doctor, git, breaker, retry, prune)")
	}
	return nil
}

func (b *TelegramBridge) replyDeveloperPanel(ctx context.Context, chatType string, tryEdit bool, ev TelegramInboundEvent) {
	enabled, remote := b.DeveloperMode(), b.canShowRemoteMergeButtons(chatType)
	text := formatDeveloperPanelHTML(enabled, remote)
	var kb *TelegramInlineKeyboardMarkup
	var markup any
	if remote {
		kb = BuildDeveloperPanelKeyboard(enabled)
		markup = kb
	}
	if tryEdit && ev.MessageID > 0 {
		if editClient, ok := b.client.(TelegramEditMessageClient); ok {
			if _, err := editClient.EditMessage(ctx, b.pluginID, TelegramEditMessageParams{
				MessageID: ev.MessageID, Text: text, ParseMode: telegramParseModeHTML, ReplyMarkup: kb, DisableWebPagePreview: true,
			}); err == nil {
				return
			}
		}
	}
	setTelegramReplyFull(ctx, text, telegramParseModeHTML, false, markup)
}

func (b *TelegramBridge) execDeveloperConsoleAction(ctx context.Context, cmd pluginapi.IngressCommand, action, target string) error {
	dev, ok := b.actions.(TelegramDeveloperActions)
	if !ok {
		return errors.New("инженерный пульт Desk недоступен")
	}
	var (
		text   string
		markup any
		err    error
	)
	switch action {
	case "fleet":
		r, e := dev.GetDeveloperFleet(ctx)
		text, err = formatDeveloperFleetHTML(r, b.redactionMode), e
	case "logs":
		r, e := dev.GetDeveloperLogs(ctx, target, defaultDeveloperLogTailLines)
		text, err = formatDeveloperLogsHTML(r, b.redactionMode), e
	case "doctor":
		r, e := dev.GetDeveloperDoctor(ctx)
		text, err = formatDeveloperDoctorHTML(r, b.redactionMode), e
	case "git":
		r, e := dev.GetDeveloperGit(ctx)
		text, err = formatDeveloperGitHTML(r, b.redactionMode), e
	case "prune":
		a, e := dev.AuditDeveloperWorktrees(ctx)
		text, err = formatDeveloperPruneAuditHTML(a, b.redactionMode), e
		if e == nil && len(a.SafeToPrune) > 0 && b.canShowRemoteMergeButtons(cmd.ChatType) {
			markup = BuildDeveloperPruneConfirmKeyboard()
		}
	case "breaker":
		r, e := dev.ResetCoordinatorBreaker(ctx)
		text, err = formatDeveloperBreakerHTML(r), e
	case "retry":
		r, e := dev.RetryDeveloperDispatches(ctx, target)
		text, err = formatDeveloperRetryHTML(r), e
	case "prune:confirm":
		r, e := dev.PruneDeveloperWorktrees(ctx)
		text, err = formatDeveloperPruneResultHTML(r), e
	}
	if err != nil {
		return err
	}
	setTelegramReplyFull(ctx, text, telegramParseModeHTML, false, markup)
	return nil
}

func formatDeveloperPanelHTML(enabled, remoteAllowed bool) string {
	status := map[bool]string{true: "🟢 <b>ON</b> (доп. техполя rev/run/dispatch/tree + инженерный контекст Шефа)", false: "⚪ <b>OFF</b> (обычный режим с полными подробностями уведомлений)"}[enabled]
	lines := []string{"<b>🛠 Пульт разработчика Desk</b>", "• Режим разработчика: " + status, "• Команды: <code>/developer on|off|fleet|logs|doctor|git|breaker|retry|prune</code>"}
	if !remoteAllowed {
		lines = append(lines, "<i>Управляющие действия (breaker, retry, prune) требуют allow_remote_decisions=true и личный чат.</i>")
	}
	return strings.Join(lines, "\n")
}

func formatDeveloperDispatchBullet(it TelegramDeveloperDispatchItem, showErr bool, mode pluginapi.NotifyRedactionMode) string {
	ref := cmp.Or(formatPendingTaskRef(it.TaskKey, it.PartKey), fmt.Sprintf("dispatch #%d", it.ID))
	line := fmt.Sprintf("• <code>#%d</code> <code>%s</code> [%s]", it.ID, html.EscapeString(ref), escDev(it.Status, 24))
	if p := escDev(it.ProfileID, 32); p != "" {
		line += " · " + p
	}
	if showErr && mode != pluginapi.NotifyRedactionMetadataOnly {
		if e := escDev(it.ErrorMessage, 110); e != "" {
			line += " — " + e
		}
	}
	return line
}

func formatDeveloperFleetHTML(rep TelegramDeveloperFleetReport, mode pluginapi.NotifyRedactionMode) string {
	wave := map[bool]string{true: fmt.Sprintf("%d/%d", rep.WaveUsed, rep.WaveBudget), false: strconv.Itoa(rep.WaveUsed) + "/∞"}[rep.WaveBudget > 0]
	lines := []string{
		"<b>🚢 Fleet Desk</b>",
		fmt.Sprintf("• Режим: <code>%s</code> · Слоты: <b>%d/%d</b> · В очереди: <b>%d</b> · Wave: <code>%s</code>",
			escDev(cmp.Or(rep.Mode, "unknown"), 32), rep.RunningCount, max(rep.MaxParallel, 1), rep.QueuedCount, html.EscapeString(wave)),
	}
	if rep.PausedByBreaker {
		msg := "⚠️ <b>Breaker paused</b>"
		if mode != pluginapi.NotifyRedactionMetadataOnly && strings.TrimSpace(rep.PauseReason) != "" {
			msg += ": " + escDev(rep.PauseReason, 120)
		}
		lines = append(lines, msg)
	}
	for _, g := range []struct {
		t string
		v []TelegramDeveloperDispatchItem
		e bool
	}{{"Активные", rep.Active, false}, {"В очереди", rep.Queued, false}, {"Недавние ошибки", rep.RecentFailed, true}} {
		if len(g.v) > 0 {
			lines = append(lines, "\n<b>"+g.t+"</b>")
			for i := range min(len(g.v), maxDeveloperListItems) {
				lines = append(lines, formatDeveloperDispatchBullet(g.v[i], g.e, mode))
			}
		}
	}
	if len(rep.Active)+len(rep.Queued)+len(rep.RecentFailed) == 0 {
		lines = append(lines, "• Активных, ожидающих и упавших запусков нет.")
	}
	return strings.Join(lines, "\n")
}

func formatDeveloperLogsHTML(rep TelegramDeveloperLogsReport, mode pluginapi.NotifyRedactionMode) string {
	ref := cmp.Or(formatPendingTaskRef(rep.TaskKey, rep.PartKey), fmt.Sprintf("dispatch #%d", rep.DispatchID))
	header := fmt.Sprintf("<b>📜 Логи <code>#%d</code> (%s · %s)</b>", rep.DispatchID, html.EscapeString(ref), escDev(cmp.Or(rep.Status, "unknown"), 24))
	if mode == pluginapi.NotifyRedactionMetadataOnly {
		return header + "\n<i>Содержимое логов скрыто в режиме redaction_mode=metadata_only.</i>"
	}
	if body := sanitizeDeveloperMultiline(rep.Lines, maxDeveloperLogRunes); body != "" {
		return header + "\n<pre><code>" + html.EscapeString(body) + "</code></pre>"
	}
	return header + "\n<i>Логи пусты.</i>"
}

func formatDeveloperDoctorHTML(rep TelegramDeveloperDoctorReport, mode pluginapi.NotifyRedactionMode) string {
	mark := map[bool]string{true: "✅", false: "❌"}
	pgLine := "• PostgreSQL: " + mark[rep.PostgresOK]
	if !rep.PostgresOK && mode != pluginapi.NotifyRedactionMetadataOnly && strings.TrimSpace(rep.PostgresDetail) != "" {
		pgLine += " (" + escDev(rep.PostgresDetail, 120) + ")"
	}
	bLine := fmt.Sprintf("• Координатор: <code>%s</code> · Breaker: <code>%s</code> · Активных runs: <b>%d</b>",
		escDev(cmp.Or(rep.CoordinatorMode, "unknown"), 24), map[bool]string{true: "OPEN/PAUSED", false: "closed"}[rep.BreakerOpen || rep.PausedByBreaker], rep.ActiveRuns)
	if (rep.BreakerOpen || rep.PausedByBreaker) && mode != pluginapi.NotifyRedactionMetadataOnly && strings.TrimSpace(rep.BreakerReason) != "" {
		bLine += " (" + escDev(rep.BreakerReason, 100) + ")"
	}
	lines := []string{
		fmt.Sprintf("<b>🩺 Desk Doctor (%s)</b>", escDev(cmp.Or(rep.Project, "project"), 64)),
		"• Desk: " + mark[rep.DeskHealthy], pgLine,
		fmt.Sprintf("• Диск: <b>%d MB</b> свободно (<b>%.1f%%</b>)", rep.DiskFreeMB, rep.DiskFreePct), bLine,
	}
	if len(rep.Plugins) == 0 {
		return strings.Join(append(lines, "• Плагины: нет зарегистрированных"), "\n")
	}
	parts := make([]string, 0, len(rep.Plugins))
	for _, p := range rep.Plugins {
		parts = append(parts, fmt.Sprintf("%s=%s", sanitizeDeveloperLine(p.ID, 48), sanitizeDeveloperLine(cmp.Or(p.State, "unknown"), 24)))
	}
	return strings.Join(append(lines, "• Плагины: <code>"+html.EscapeString(strings.Join(parts, ", "))+"</code>"), "\n")
}

func formatDeveloperGitHTML(rep TelegramDeveloperGitReport, mode pluginapi.NotifyRedactionMode) string {
	lines := []string{
		fmt.Sprintf("<b>🌿 Git (%s)</b>", escDev(cmp.Or(rep.Project, "project"), 64)),
		fmt.Sprintf("• Активная ветка: <code>%s</code> · Целевая: <code>%s</code>", escDev(cmp.Or(rep.ActiveBranch, "main"), 64), escDev(cmp.Or(rep.TargetBranch, "main"), 64)),
		"• Рабочее дерево: " + map[bool]string{true: "✅ clean", false: fmt.Sprintf("⚠️ dirty (%d)", rep.DirtyFiles)}[rep.Clean],
	}
	if len(rep.Commits) > 0 {
		lines = append(lines, "\n<b>Последние коммиты</b>")
		for _, c := range rep.Commits {
			if mode == pluginapi.NotifyRedactionMetadataOnly {
				lines = append(lines, "• <code>"+escDev(c.ShortSHA, 16)+"</code>")
				continue
			}
			line := fmt.Sprintf("• <code>%s</code> %s", escDev(c.ShortSHA, 16), escDev(c.Subject, 96))
			if age := escDev(c.Age, 32); age != "" {
				line += " <i>(" + age + ")</i>"
			}
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func formatDeveloperBreakerHTML(rep TelegramDeveloperBreakerReport) string {
	lines := []string{"<b>⚡ Coordinator Breaker сброшен</b>", fmt.Sprintf("• Текущий режим: <code>%s</code>", escDev(cmp.Or(rep.Mode, "suggest"), 24))}
	if (rep.WasPaused || rep.WasBreakerOpen) && strings.TrimSpace(rep.PreviousReason) != "" {
		lines = append(lines, "• Предыдущая причина: "+escDev(rep.PreviousReason, 120))
	} else if !rep.WasPaused && !rep.WasBreakerOpen {
		lines = append(lines, "• Breaker уже был закрыт.")
	}
	return strings.Join(lines, "\n")
}
func formatDeveloperRetryHTML(rep TelegramDeveloperRetryReport) string {
	if len(rep.Retried) == 0 {
		if len(rep.Skipped) > 0 {
			return "⚠️ Не удалось перезапустить: " + escDev(strings.Join(rep.Skipped, "; "), 300)
		}
		return "Нет упавших или зависших запусков (failed/stalled) для повтора."
	}
	lines := []string{fmt.Sprintf("<b>🔁 Перезапущено: %d</b>", len(rep.Retried))}
	for _, it := range rep.Retried {
		lines = append(lines, formatDeveloperDispatchBullet(it, false, pluginapi.NotifyRedactionSummary))
	}
	for _, sk := range rep.Skipped {
		lines = append(lines, "⚠️ "+escDev(sk, 140))
	}
	return strings.Join(lines, "\n")
}
func formatDeveloperPruneAuditHTML(audit TelegramDeveloperPruneAudit, mode pluginapi.NotifyRedactionMode) string {
	lines := []string{
		fmt.Sprintf("<b>🧹 Аудит worktree (%s · %s)</b>", escDev(cmp.Or(audit.Project, "project"), 64), escDev(cmp.Or(audit.TargetBranch, "main"), 64)),
		fmt.Sprintf("• Готовы к удалению: <b>%d</b> · Требуют внимания: <b>%d</b> · Активные (защищены): <b>%d</b>", len(audit.SafeToPrune), len(audit.NeedsAttention), audit.ActiveCount),
	}
	for i := range min(len(audit.SafeToPrune), maxDeveloperListItems) {
		it, name := audit.SafeToPrune[i], escDev(audit.SafeToPrune[i].Path, 80)
		if mode == pluginapi.NotifyRedactionMetadataOnly {
			name = fmt.Sprintf("worktree #%d", i+1)
		}
		lines = append(lines, fmt.Sprintf("• <code>%s</code> (%s)", name, escDev(cmp.Or(it.Reason, "stale"), 32)))
	}
	tail := "\nПодтвердите удаление кнопкой ниже (активные worktree защищены и не затрагиваются)."
	if len(audit.SafeToPrune) == 0 {
		tail = "\n✅ Устаревших неиспользуемых worktree для удаления не найдено."
	}
	return strings.Join(append(lines, tail), "\n")
}
func formatDeveloperPruneResultHTML(res TelegramDeveloperPruneResult) string {
	lines := []string{
		fmt.Sprintf("<b>🧹 Очистка worktree завершена (%s)</b>", escDev(cmp.Or(res.Project, "project"), 64)),
		fmt.Sprintf("• Удалено: <b>%d</b> · Ошибок: <b>%d</b> · Защищено активных: <b>%d</b>", len(res.Pruned), len(res.Errors), res.ActiveCount),
	}
	for i := range min(len(res.Pruned), maxDeveloperListItems) {
		lines = append(lines, "• <code>"+escDev(res.Pruned[i].Path, 80)+"</code>")
	}
	for i := range min(len(res.Errors), 5) {
		lines = append(lines, "⚠️ "+escDev(res.Errors[i], 140))
	}
	return strings.Join(lines, "\n")
}

func escDev(raw string, maxRunes int) string {
	return html.EscapeString(sanitizeDeveloperLine(raw, maxRunes))
}
func sanitizeDeveloperLine(raw string, maxRunes int) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	return sanitizeSingleLineText(clean, maxRunes)
}
func sanitizeDeveloperMultiline(raw string, maxRunes int) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	clean = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(clean))
	if maxRunes > 0 {
		if runes := []rune(clean); len(runes) > maxRunes {
			clean = string(runes[len(runes)-maxRunes:])
		}
	}
	return strings.TrimSpace(clean)
}

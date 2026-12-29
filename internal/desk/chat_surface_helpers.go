package desk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/gitcheck"
	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	defaultVernierAppBundleDst = "/Applications/Vernier.app"
	maxReloadPolicyBytes       = 256 << 10
	maxReloadOutputBytes       = 16 << 10
	maxReloadTailLines         = 16
	maxReloadActiveRunsShown   = 8

	developerFleetScanLimit   = 40
	developerFailedShownLimit = 6
	developerRetryBatchLimit  = 5
	developerGitCommitLimit   = 5
	developerGitCmdTimeout    = 3 * time.Second
	developerDBPingTimeout    = 2 * time.Second
)

var (
	developerWorktreeStaleAfter = 1 * time.Hour

	chatReloadStarterMu sync.Mutex
	chatReloadStarter   reloadCommandStarter
)

type (
	projectReloadSpec struct {
		Strategy, ScriptPath, Command string
	}
	policyReloadYAML struct {
		ReloadCommand string `yaml:"reload_command"`
	}
	reloadCommandStarter func(repoPath string, spec projectReloadSpec, env []string, output io.Writer) (func() error, error)
	boundedTailBuffer    struct {
		mu  sync.Mutex
		max int
		buf bytes.Buffer
	}
	stateSnapshotForMerge struct {
		Rev   int64 `json:"rev"`
		Tasks []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
		} `json:"tasks"`
	}
	supervisorBreakerController interface {
		IsBreakerOpen() bool
		ResetBreaker()
	}
	supervisorDiskCleanupController interface {
		RunDiskCleanup(ctx context.Context, req coordination.CoordinatorCleanupRequest) (coordination.CoordinatorCleanupResponse, error)
	}
	watchedTaskEventMeta struct {
		kind        pluginapi.NotifyEventKind
		eventType   string
		level       string
		title       string
		autoUnwatch bool
	}
)

func startDetachedReloadProcess(repoPath string, spec projectReloadSpec, env []string, out io.Writer) (func() error, error) {
	chatReloadStarterMu.Lock()
	custom := chatReloadStarter
	chatReloadStarterMu.Unlock()
	if custom != nil {
		return custom(repoPath, spec, env, out)
	}
	var cmd *exec.Cmd
	switch spec.Strategy {
	case "sync_app":
		cmd = exec.Command("bash", spec.ScriptPath, "--detached-swap")
	case "policy_command":
		cmd = exec.Command("sh", "-c", spec.Command)
	default:
		return nil, errors.New("неизвестный способ перезапуска проекта")
	}
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = repoPath, env, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("не удалось запустить пересборку: %w", err)
	}
	return cmd.Wait, nil
}

func (b *boundedTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = b.buf.Write(p)
	if b.max > 0 && b.buf.Len() > b.max {
		b.buf.Next(b.buf.Len() - b.max)
	}
	return len(p), nil
}

func (b *boundedTailBuffer) TailLines(maxLines int) string {
	b.mu.Lock()
	raw := strings.ReplaceAll(b.buf.String(), "\r\n", "\n")
	b.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func projectDisplayName(projectKey string, repo gitcheck.Repository) string {
	if base := strings.TrimSpace(filepath.Base(filepath.Clean(repo.Path))); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return cmp.Or(strings.TrimSpace(projectKey), "project")
}

func isIntegrationPlanReady(p gitcheck.Integration) bool {
	return p.CanMerge && len(p.Warnings) == 0 && strings.TrimSpace(p.MergeBlocked) == "" &&
		len(p.Conflicts) == 0 && strings.TrimSpace(p.Source) != "" && strings.TrimSpace(p.SHA) != ""
}

func integrationBlockedReason(p gitcheck.Integration) string {
	if reason := strings.TrimSpace(p.MergeBlocked); reason != "" {
		return reason
	}
	if len(p.Conflicts) > 0 {
		return "конфликты: " + strings.Join(p.Conflicts, ", ")
	}
	return cmp.Or(strings.Join(p.Warnings, "; "), "слияние заблокировано проверками A4")
}

func primaryTaskKeyForPlan(p gitcheck.Integration) string {
	for _, t := range p.Tasks {
		if key := strings.ToUpper(strings.TrimSpace(t)); key != "" {
			return key
		}
	}
	return strings.TrimSpace(p.Source)
}

func planMatchesTaskKey(p gitcheck.Integration, taskKey string) bool {
	want := strings.ToUpper(strings.TrimSpace(taskKey))
	return slices.ContainsFunc(p.Tasks, func(t string) bool { return strings.EqualFold(strings.TrimSpace(t), want) })
}

func selectReadyPlansForBatch(plans []gitcheck.Integration, preferredTarget string) ([]gitcheck.Integration, int) {
	var allReady []gitcheck.Integration
	blocked := 0
	for _, p := range plans {
		if isIntegrationPlanReady(p) {
			allReady = append(allReady, p)
		} else {
			blocked++
		}
	}
	if len(allReady) <= 1 {
		return allReady, blocked
	}
	pickByTarget := func(target string) []gitcheck.Integration {
		var out []gitcheck.Integration
		for _, p := range allReady {
			if strings.TrimSpace(p.Target) == target {
				out = append(out, p)
			}
		}
		return out
	}
	if matching := pickByTarget(strings.TrimSpace(preferredTarget)); len(matching) > 0 {
		return matching, blocked
	}
	return pickByTarget(strings.TrimSpace(allReady[0].Target)), blocked
}

func collectBatchMergedTasks(resp integration.MergeBatchResponse) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, it := range resp.MergedItems {
		for _, k := range it.Tasks {
			if k = strings.ToUpper(strings.TrimSpace(k)); k != "" {
				if _, dup := seen[k]; !dup {
					seen[k] = struct{}{}
					out = append(out, k)
				}
			}
		}
	}
	return out
}

func resolveProjectReloadSpec(repoPath string) (projectReloadSpec, bool) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoPath))
	if cleanRoot == "" || cleanRoot == "." {
		return projectReloadSpec{}, false
	}
	syncScript := filepath.Join(cleanRoot, "macos", "sync-app.sh")
	if info, err := os.Lstat(syncScript); err == nil && info.Mode().IsRegular() {
		return projectReloadSpec{Strategy: "sync_app", ScriptPath: syncScript}, true
	}
	if cmd := readTrustedPolicyReloadCommand(filepath.Join(cleanRoot, ".vernier", "policy.yaml")); cmd != "" {
		return projectReloadSpec{Strategy: "policy_command", Command: cmd}, true
	}
	return projectReloadSpec{}, false
}

func readTrustedPolicyReloadCommand(policyPath string) string {
	info, err := os.Lstat(policyPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxReloadPolicyBytes {
		return ""
	}
	raw, err := os.ReadFile(policyPath)
	if err != nil {
		return ""
	}
	var doc policyReloadYAML
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var extra any
	if dec.Decode(&doc) != nil || !errors.Is(dec.Decode(&extra), io.EOF) {
		return ""
	}
	cmd := strings.TrimSpace(doc.ReloadCommand)
	if cmd == "" || strings.ContainsAny(cmd, "\x00\r\n") {
		return ""
	}
	return cmd
}

func buildChatReloadEnv(baseEnv []string, deskPID int) []string {
	envMap, order := make(map[string]string, len(baseEnv)+4), make([]string, 0, len(baseEnv)+4)
	set := func(k, v string) {
		if _, exists := envMap[k]; !exists {
			order = append(order, k)
		}
		envMap[k] = v
	}
	for _, entry := range baseEnv {
		if k, v, ok := strings.Cut(entry, "="); ok {
			set(k, v)
		}
	}
	home := strings.TrimSpace(envMap["HOME"])
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	parts := []string{
		filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".local", "bin"), filepath.Join(home, "go", "bin"),
		"/opt/homebrew/opt/postgresql@17/bin", "/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin",
		"/usr/bin", "/bin", "/usr/sbin", "/sbin",
	}
	if existing := strings.TrimSpace(envMap["PATH"]); existing != "" {
		parts = append(parts, existing)
	}
	set("PATH", strings.Join(parts, ":"))
	set("VERNIER_WAIT_DESK_PID", strconv.Itoa(deskPID))
	if strings.TrimSpace(envMap["VERNIER_APP_DST"]) == "" {
		set("VERNIER_APP_DST", defaultVernierAppBundleDst)
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func readRepoGitHead(ctx context.Context, repoPath, fallbackBranch string) (string, string) {
	gitCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), 3*time.Second)
	defer cancel()
	branch, sha := strings.TrimSpace(fallbackBranch), "HEAD"
	if out, err := exec.CommandContext(gitCtx, "git", "-C", repoPath, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		branch = cmp.Or(strings.TrimSpace(string(out)), branch)
	}
	if out, err := exec.CommandContext(gitCtx, "git", "-C", repoPath, "rev-parse", "--short", "HEAD").Output(); err == nil {
		sha = cmp.Or(strings.TrimSpace(string(out)), sha)
	}
	return cmp.Or(branch, "main"), sha
}

func isRetryableDispatchStatus(status string) bool {
	return slices.Contains([]string{
		coordinator.DispatchFailed, coordinator.DispatchStopped, coordinator.DispatchStalled, coordinator.DispatchSkipped,
	}, strings.ToLower(strings.TrimSpace(status)))
}

func scrubDeveloperLogSecrets(ctx context.Context, raw string) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(clean), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if hasSecret, _, err := security.HasSecrets(ctx, line); err != nil || hasSecret {
			lines[i] = "[REDACTED: secret filtered]"
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func statFreeDiskSpace(path string) (freeMB int64, freePct float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return 0, 0, false
	}
	freeBytes, totalBytes := st.Bavail*uint64(st.Bsize), st.Blocks*uint64(st.Bsize)
	if totalBytes > 0 {
		freePct = (float64(freeBytes) * 100.0) / float64(totalBytes)
	}
	return int64(freeBytes / (1024 * 1024)), freePct, true
}

func classifyWatchedTaskEvent(rawKind string) (watchedTaskEventMeta, bool) {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "submit", "pair_finish":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.submit", level: NotifyLevelA2, title: "Сдана на ревью",
		}, true
	case "approve", "decision", "decide":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.approved", level: NotifyLevelA1, title: "Решение принято",
		}, true
	case "return":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.returned", level: NotifyLevelA2, title: "Возвращена на доработку",
		}, true
	case "critical", "fail", "failed", "error", "run_failed", "check_failed":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.failed", level: NotifyLevelA3, title: "Сбой / критичный блокер",
		}, true
	case "merge", "merge_completed", "merged":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "merge_completed", level: NotifyLevelA1, title: "Слита в целевую ветку",
		}, true
	case "close", "closed", "cancel", "cancelled", "superseded", "done":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.closed", level: NotifyLevelA1, title: "Задача закрыта", autoUnwatch: true,
		}, true
	case "stop", "pair_abort":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.stopped", level: NotifyLevelA1, title: "Запуск остановлен",
		}, true
	default:
		return watchedTaskEventMeta{}, false
	}
}

func buildWatchedTaskNotifyPayload(taskKey string, ev coordination.StreamEvent, meta watchedTaskEventMeta) plugindesk.DeskNotifyPayload {
	var bodyParts []string
	bodyParts = append(bodyParts, fmt.Sprintf("Событие: %s", strings.TrimSpace(ev.Kind)))
	if part := strings.TrimSpace(ev.Part); part != "" {
		bodyParts = append(bodyParts, "Часть: "+part)
	}
	if reason := strings.TrimSpace(ev.Reason); reason != "" {
		bodyParts = append(bodyParts, reason)
	}
	if meta.autoUnwatch {
		bodyParts = append(bodyParts, "Подписка снята автоматически.")
	}
	return plugindesk.DeskNotifyPayload{
		Kind:      meta.kind,
		EventType: meta.eventType,
		Level:     meta.level,
		Action:    strings.ToLower(strings.TrimSpace(ev.Kind)),
		TaskKey:   taskKey,
		Title:     fmt.Sprintf("🔔 %s: %s", taskKey, meta.title),
		Body:      strings.Join(bodyParts, " · "),
		ReviewID:  ev.Request,
		Rev:       ev.Rev,
		Private:   false,
	}
}

func wakeChiefForWatchedTask(a *App, taskKey string, ev coordination.StreamEvent) {
	if a == nil || a.db == nil {
		return
	}
	chief := a.coordination().ChiefEngine()
	if chief == nil {
		return
	}
	coalescer := chief.Coalescer()
	if coalescer == nil {
		return
	}
	coalescer.Push(coordinator.CoalescerEvent{
		Kind:        "watch_task_event",
		EntityKey:   taskKey,
		Rev:         ev.Rev,
		Task:        taskKey,
		Request:     ev.Request,
		Letter:      ev.Letter,
		Instruction: fmt.Sprintf("Отслеживаемая задача %s: событие %s (rev %d)", taskKey, strings.TrimSpace(ev.Kind), ev.Rev),
		Severity:    "high",
		Private:     false,
	})
}

const maxChatCardLogErrRunes = 240

func deliverChatActionCard(ctx context.Context, mgr *plugindesk.ChatBridgeManager, c coordination.CoordinatorActionCardView) {
	if mgr == nil {
		return
	}
	err := mgr.NotifyActionCardAll(ctx, plugindesk.ChatActionCard{
		ID:              c.ID,
		Kind:            c.Kind,
		RiskLevel:       c.RiskLevel,
		TaskKey:         c.TaskKey,
		Part:            c.PartKey,
		Title:           c.Title,
		Summary:         c.Summary,
		Confidentiality: c.Confidentiality,
	}, "live")
	if err != nil {
		slog.Warn("chat surface: action card delivery failed",
			"card_id", c.ID,
			"kind", sanitizeChatLogField(c.Kind, 64),
			"task_key", sanitizeChatLogField(c.TaskKey, 64),
			"error", sanitizeChatDeliveryErr(ctx, err),
		)
	}
}

func sanitizeChatLogField(raw string, maxRunes int) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	clean = strings.Join(strings.Fields(clean), " ")
	if maxRunes > 0 && utf8.RuneCountInString(clean) > maxRunes {
		return string([]rune(clean)[:maxRunes-1]) + "…"
	}
	return clean
}

func sanitizeChatDeliveryErr(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	clean := sanitizeChatLogField(err.Error(), maxChatCardLogErrRunes)
	if clean == "" {
		return "delivery error"
	}
	if hasSecret, _, sErr := security.HasSecrets(ctx, clean); sErr != nil || hasSecret {
		return "[REDACTED: secret filtered]"
	}
	return clean
}

func writeChatReloadMarker(path string, m chatReloadMarker) error {
	data, err := json.Marshal(m)
	if err = cmp.Or(err, os.MkdirAll(filepath.Dir(path), 0o700)); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func devCleanupMD(ctx context.Context, a *App, dryRun bool) (plugindesk.ChatSemanticMessage, error) {
	if a == nil {
		return plugindesk.ChatSemanticMessage{}, errors.New("desk недоступен")
	}
	eng := a.coordination().CoordinatorEngine()
	if eng == nil {
		return plugindesk.ChatSemanticMessage{}, errors.New("супервизор очистки диска недоступен")
	}
	sup, ok := eng.ResolveSupervisor().(supervisorDiskCleanupController)
	if !ok || sup == nil {
		eng.EnsureDefaultSupervisor()
		sup, ok = eng.ResolveSupervisor().(supervisorDiskCleanupController)
	}
	if !ok || sup == nil {
		return plugindesk.ChatSemanticMessage{}, errors.New("супервизор очистки диска недоступен")
	}
	resp, err := sup.RunDiskCleanup(ctx, coordination.CoordinatorCleanupRequest{DryRun: dryRun})
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	return formatDeveloperCleanupMD(resp, dryRun), nil
}

func formatDeveloperCleanupMD(resp coordination.CoordinatorCleanupResponse, dryRun bool) plugindesk.ChatSemanticMessage {
	var lines []string
	if dryRun {
		lines = append(lines, "**🧼 Превью очистки диска (dry-run)**")
		lines = append(lines, fmt.Sprintf("• Свободно: **%d MiB** (порог: **%d MiB**) · Потенциал: **~%.1f MiB** · Защищено активных: **%d**",
			resp.DiskFreeBeforeMB, resp.ThresholdMB, resp.FreedMB, resp.ActiveRunsProtected))
	} else {
		lines = append(lines, "🧼 **Очистка диска завершена**")
		lines = append(lines, fmt.Sprintf("• Освобождено: **%.1f MiB** · Свободно: **%d → %d MiB** · Защищено активных: **%d**",
			resp.FreedMB, resp.DiskFreeBeforeMB, resp.DiskFreeAfterMB, resp.ActiveRunsProtected))
	}
	if resp.IdleSlotsDrained > 0 || len(resp.OrphanWorktrees) > 0 {
		lines = append(lines, fmt.Sprintf("• Idle-слоты: **%d** · Осиротевшие worktree: **%d**", resp.IdleSlotsDrained, len(resp.OrphanWorktrees)))
	}
	shown, hasWork := 0, resp.FreedBytes > 0 || resp.IdleSlotsDrained > 0 || len(resp.OrphanWorktrees) > 0
	for _, it := range resp.Items {
		if it.FreedBytes <= 0 && len(it.Targets) == 0 && strings.TrimSpace(it.Error) == "" {
			continue
		}
		if it.FreedBytes > 0 || len(it.Targets) > 0 {
			hasWork = true
		}
		if shown >= 8 {
			continue
		}
		shown++
		if errTxt := sanitizeChatLogField(it.Error, 80); errTxt != "" {
			lines = append(lines, fmt.Sprintf("• `%s`: ошибка (%s)", sanitizeChatLogField(it.Name, 40), errTxt))
		} else {
			lines = append(lines, fmt.Sprintf("• `%s`: **%.1f MiB** (%d шт.)", sanitizeChatLogField(it.Name, 40), it.FreedMB, len(it.Targets)))
		}
	}
	if len(resp.Errors) > 0 {
		lines = append(lines, fmt.Sprintf("• Ошибок: **%d**", len(resp.Errors)))
	}
	if dryRun && !hasWork {
		lines = append(lines, "• Кандидатов на очистку не найдено.")
		return chatMD(strings.Join(lines, "\n"))
	}
	if dryRun {
		return chatMD(strings.Join(lines, "\n"), plugindesk.BuildChatDeveloperCleanupConfirmButtons()...)
	}
	return chatMD(strings.Join(lines, "\n"))
}

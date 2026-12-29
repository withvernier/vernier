package desk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

const (
	telegramReloadMarkerFilename = "telegram-reload-marker.json"
	defaultVernierAppBundleDst   = "/Applications/Vernier.app"
	maxReloadPolicyBytes         = 256 << 10
	maxReloadOutputBytes         = 16 << 10
	maxReloadTailLines           = 16
	maxReloadActiveRunsShown     = 8
)

var _ plugindesk.TelegramMergeReloadActions = appTelegramActions{}

type (
	projectReloadSpec struct {
		Strategy, ScriptPath, Command string
	}
	policyReloadYAML struct {
		ReloadCommand string `yaml:"reload_command"`
	}
	telegramReloadMarker struct {
		Project   string `json:"project"`
		RepoPath  string `json:"repo_path"`
		Branch    string `json:"branch"`
		ShortSHA  string `json:"short_sha"`
		PID       int    `json:"pid"`
		StartedAt int64  `json:"started_at"`
		Status    string `json:"status"`
		Detail    string `json:"detail,omitempty"`
	}
	reloadCommandStarter  func(repoPath string, spec projectReloadSpec, env []string, output io.Writer) (func() error, error)
	telegramReloadManager struct {
		mu         sync.Mutex
		inProgress map[string]bool
		starter    reloadCommandStarter
		wg         sync.WaitGroup
	}
	boundedTailBuffer struct {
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
)

var defaultTelegramReloadManager = &telegramReloadManager{inProgress: map[string]bool{}}

func (m *telegramReloadManager) isInProgress(repoPath string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inProgress[filepath.Clean(repoPath)]
}
func (m *telegramReloadManager) tryAcquire(repoPath string) bool {
	key := filepath.Clean(repoPath)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inProgress == nil {
		m.inProgress = map[string]bool{}
	}
	if m.inProgress[key] {
		return false
	}
	m.inProgress[key] = true
	return true
}
func (m *telegramReloadManager) release(repoPath string) {
	m.mu.Lock()
	delete(m.inProgress, filepath.Clean(repoPath))
	m.mu.Unlock()
}
func (m *telegramReloadManager) startCommand(repoPath string, spec projectReloadSpec, env []string, out io.Writer) (func() error, error) {
	m.mu.Lock()
	fn := m.starter
	m.mu.Unlock()
	if fn != nil {
		return fn(repoPath, spec, env, out)
	}
	return startDetachedReloadProcess(repoPath, spec, env, out)
}

func startDetachedReloadProcess(repoPath string, spec projectReloadSpec, env []string, out io.Writer) (func() error, error) {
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
func (a appTelegramActions) activeProjectRepo() (string, gitcheck.Repository, error) {
	if a.app == nil || a.app.db == nil {
		return "", gitcheck.Repository{}, errors.New("desk недоступен")
	}
	proj := strings.TrimSpace(a.app.project)
	if proj == "" {
		return "", gitcheck.Repository{}, errors.New("нет активного проекта")
	}
	repo, ok := a.app.repos[proj]
	if !ok || strings.TrimSpace(repo.Path) == "" || strings.EqualFold(strings.TrimSpace(repo.Key), "demo") {
		return "", gitcheck.Repository{}, errors.New("репозиторий активного проекта не подключён")
	}
	return proj, repo, nil
}
func projectDisplayName(projectKey string, repo gitcheck.Repository) string {
	if base := strings.TrimSpace(filepath.Base(filepath.Clean(repo.Path))); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return cmp.Or(strings.TrimSpace(projectKey), "project")
}
func (a appTelegramActions) readLiveMergePlans(ctx context.Context) (string, gitcheck.Repository, int64, []gitcheck.Integration, map[string]string, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return "", gitcheck.Repository{}, 0, nil, nil, err
	}
	var rawState json.RawMessage
	if err := a.app.db.QueryRow(ctx, stateQuery).Scan(&rawState); err != nil {
		return "", gitcheck.Repository{}, 0, nil, nil, err
	}
	rev, err := dbgen.New(a.app.db).GetDeskRev(ctx)
	if err != nil {
		return "", gitcheck.Repository{}, 0, nil, nil, err
	}
	var snap stateSnapshotForMerge
	_ = json.Unmarshal(rawState, &snap)
	titles := make(map[string]string, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if t.Number > 0 {
			titles[fmt.Sprintf("VRN-%d", t.Number)] = strings.TrimSpace(t.Title)
		}
	}
	return proj, repo, max(rev, snap.Rev), a.app.mergeService().Integrations(ctx, rawState), titles, nil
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

// ListMerges returns live ready and blocked A4 merge candidates for the active Desk project.
func (a appTelegramActions) ListMerges(ctx context.Context) (plugindesk.TelegramMergeList, error) {
	proj, repo, rev, plans, titles, err := a.readLiveMergePlans(runtime.TelegramOperatorContext(ctx))
	if err != nil {
		return plugindesk.TelegramMergeList{}, err
	}
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	out := plugindesk.TelegramMergeList{Project: projectDisplayName(proj, repo), Rev: rev, Reloadable: reloadable}
	for _, p := range plans {
		taskKey, ready := primaryTaskKeyForPlan(p), isIntegrationPlanReady(p)
		item := plugindesk.TelegramMergeItem{
			TaskKey: taskKey, Title: titles[taskKey], Source: strings.TrimSpace(p.Source), Target: cmp.Or(strings.TrimSpace(p.Target), repo.Branch),
			SHA: strings.TrimSpace(p.SHA), Rev: rev, CanMerge: ready, MergeMode: strings.TrimSpace(p.MergeMode), Warnings: slices.Clone(p.Warnings),
		}
		if ready {
			out.Ready = append(out.Ready, item)
		} else {
			item.MergeBlocked = integrationBlockedReason(p)
			out.Blocked = append(out.Blocked, item)
		}
	}
	return out, nil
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

// ExecuteMergeTask runs Desk's real A4 single-branch merge engine with confirm_l4=true.
func (a appTelegramActions) ExecuteMergeTask(ctx context.Context, taskKey string, _ int64) (plugindesk.TelegramMergeResult, error) {
	opCtx := runtime.TelegramOperatorContext(ctx)
	proj, repo, rev, plans, _, err := a.readLiveMergePlans(opCtx)
	if err != nil {
		return plugindesk.TelegramMergeResult{}, err
	}
	key := strings.ToUpper(strings.TrimSpace(taskKey))
	idx := slices.IndexFunc(plans, func(p gitcheck.Integration) bool { return planMatchesTaskKey(p, key) })
	if idx < 0 {
		return plugindesk.TelegramMergeResult{}, fmt.Errorf("задача %s не найдена в очереди A4-слияния", key)
	}
	matched := plans[idx]
	if !isIntegrationPlanReady(matched) {
		return plugindesk.TelegramMergeResult{}, fmt.Errorf("слияние %s заблокировано: %s", key, integrationBlockedReason(matched))
	}
	target := cmp.Or(strings.TrimSpace(matched.Target), repo.Branch)
	resp, err := a.app.mergeService().MergeFromMail(opCtx, integration.MergeRequest{
		Rev: rev, Repo: proj, Source: matched.Source, Target: target,
		SHA: matched.SHA, TargetHead: matched.TargetHead, SyncHead: matched.SyncHead,
		UpdateCheckout: matched.UpdateCheckout, Confirm: true,
	})
	if err != nil {
		return plugindesk.TelegramMergeResult{}, err
	}
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	tasks := slices.Clone(matched.Tasks)
	if len(tasks) == 0 {
		tasks = []string{key}
	}
	return plugindesk.TelegramMergeResult{
		Project: projectDisplayName(proj, repo), Target: target, MergedTasks: tasks, MergedCount: len(tasks),
		Mode: resp.Mode, Verified: resp.Verified, Rev: resp.Rev, CleanupWarning: resp.CleanupWarning, Reloadable: reloadable,
	}, nil
}

// ExecuteMergeAll runs Desk's real A4 single/batch merge engine for all ready branches on the target branch.
func (a appTelegramActions) ExecuteMergeAll(ctx context.Context, _ int64) (plugindesk.TelegramMergeResult, error) {
	opCtx := runtime.TelegramOperatorContext(ctx)
	proj, repo, rev, plans, _, err := a.readLiveMergePlans(opCtx)
	if err != nil {
		return plugindesk.TelegramMergeResult{}, err
	}
	preferredTarget := cmp.Or(strings.TrimSpace(branchesFor(a.app).ActiveBranch()), repo.Branch)
	ready, blockedCount := selectReadyPlansForBatch(plans, preferredTarget)
	if len(ready) == 0 {
		if blockedCount > 0 {
			return plugindesk.TelegramMergeResult{}, fmt.Errorf("нет готовых к слиянию задач (заблокировано: %d)", blockedCount)
		}
		return plugindesk.TelegramMergeResult{}, errors.New("нет задач, ожидающих A4-слияния")
	}
	if len(ready) == 1 {
		return a.ExecuteMergeTask(ctx, primaryTaskKeyForPlan(ready[0]), rev)
	}
	target := cmp.Or(strings.TrimSpace(ready[0].Target), preferredTarget)
	sources, seenSrc := make([]string, 0, min(len(ready), 24)), make(map[string]struct{}, len(ready))
	for _, p := range ready {
		if len(sources) >= 24 {
			break
		}
		if _, dup := seenSrc[p.Source]; !dup {
			seenSrc[p.Source] = struct{}{}
			sources = append(sources, p.Source)
		}
	}
	resp, err := a.app.mergeService().MergeBatchFromMail(opCtx, integration.MergeBatchRequest{
		Rev: rev, Repo: proj, Target: target, TargetHead: ready[0].TargetHead,
		Sources: sources, UpdateCheckout: ready[0].UpdateCheckout, Confirm: true,
	})
	if err != nil {
		return plugindesk.TelegramMergeResult{}, err
	}
	mergedTasks := collectBatchMergedTasks(resp)
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	return plugindesk.TelegramMergeResult{
		Project: projectDisplayName(proj, repo), Target: cmp.Or(strings.TrimSpace(resp.Target), target),
		MergedTasks: mergedTasks, MergedCount: max(resp.MergedCount, len(mergedTasks)),
		Mode: resp.Mode, Verified: resp.Verified, Rev: resp.Rev, Reloadable: reloadable,
	}, nil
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

// InspectReloadTarget resolves reload metadata STRICTLY from the active Desk project repo.
func (a appTelegramActions) InspectReloadTarget(ctx context.Context) (plugindesk.TelegramReloadTarget, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return plugindesk.TelegramReloadTarget{}, err
	}
	repoPath := filepath.Clean(repo.Path)
	spec, configured := resolveProjectReloadSpec(repoPath)
	branch, shortSHA := readRepoGitHead(ctx, repoPath, repo.Branch)
	runs, _ := dbgen.New(a.app.db).DayListActiveRuns(ctx)
	runLines := make([]string, 0, min(len(runs), maxReloadActiveRunsShown)+1)
	for i := range min(len(runs), maxReloadActiveRunsShown) {
		runLines = append(runLines, fmt.Sprintf("VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	if len(runs) > maxReloadActiveRunsShown {
		runLines = append(runLines, fmt.Sprintf("…и ещё %d", len(runs)-maxReloadActiveRunsShown))
	}
	return plugindesk.TelegramReloadTarget{
		Project: projectDisplayName(proj, repo), RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA,
		Strategy: spec.Strategy, Configured: configured, InProgress: defaultTelegramReloadManager.isInProgress(repoPath),
		ActiveRuns: len(runs), ActiveRunLines: runLines,
	}, nil
}

// StartProjectReload launches a single-flight detached reload strictly for the active project repo.
func (a appTelegramActions) StartProjectReload(ctx context.Context, onFailure func(plugindesk.TelegramReloadNotification)) (plugindesk.TelegramReloadResult, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return plugindesk.TelegramReloadResult{}, err
	}
	repoPath, projName := filepath.Clean(repo.Path), projectDisplayName(proj, repo)
	spec, configured := resolveProjectReloadSpec(repoPath)
	if !configured {
		return plugindesk.TelegramReloadResult{}, fmt.Errorf("для проекта %s не настроен скрипт пересборки (нет macos/sync-app.sh и reload_command в .vernier/policy.yaml)", projName)
	}
	if !defaultTelegramReloadManager.tryAcquire(repoPath) {
		return plugindesk.TelegramReloadResult{}, fmt.Errorf("пересборка и перезапуск проекта %s уже выполняется", projName)
	}
	branch, shortSHA := readRepoGitHead(ctx, repoPath, repo.Branch)
	markerPath := a.reloadMarkerPath()
	marker := telegramReloadMarker{
		Project: projName, RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA,
		PID: os.Getpid(), StartedAt: time.Now().UTC().Unix(), Status: "pending",
	}
	if err := writeReloadMarkerAtomic(markerPath, marker); err != nil {
		defaultTelegramReloadManager.release(repoPath)
		return plugindesk.TelegramReloadResult{}, fmt.Errorf("не удалось записать маркер перезапуска: %w", err)
	}
	outBuf := &boundedTailBuffer{max: maxReloadOutputBytes}
	waitFn, err := defaultTelegramReloadManager.startCommand(repoPath, spec, buildTelegramReloadEnv(os.Environ(), os.Getpid()), outBuf)
	if err != nil {
		_ = os.Remove(markerPath)
		defaultTelegramReloadManager.release(repoPath)
		return plugindesk.TelegramReloadResult{}, err
	}
	defaultTelegramReloadManager.wg.Add(1)
	go func() {
		defer defaultTelegramReloadManager.wg.Done()
		defer defaultTelegramReloadManager.release(repoPath)
		if waitErr := waitFn(); waitErr != nil {
			tail := cmp.Or(outBuf.TailLines(maxReloadTailLines), waitErr.Error())
			if onFailure != nil {
				_ = os.Remove(markerPath)
				onFailure(plugindesk.TelegramReloadNotification{Project: projName, Branch: branch, ShortSHA: shortSHA, Success: false, Detail: tail})
				return
			}
			marker.Status, marker.Detail = "failed", tail
			_ = writeReloadMarkerAtomic(markerPath, marker)
		}
	}()
	return plugindesk.TelegramReloadResult{Project: projName, RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA, Strategy: spec.Strategy}, nil
}

// ConsumeReloadNotification reads and clears a post-restart (or persisted failure) reload marker for the active project.
func (a appTelegramActions) ConsumeReloadNotification(ctx context.Context) (*plugindesk.TelegramReloadNotification, error) {
	proj, repo, err := a.activeProjectRepo()
	if err != nil {
		return nil, nil
	}
	markerPath := a.reloadMarkerPath()
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var marker telegramReloadMarker
	if json.Unmarshal(raw, &marker) != nil {
		_ = os.Remove(markerPath)
		return nil, nil
	}
	repoPath := filepath.Clean(repo.Path)
	if strings.TrimSpace(marker.RepoPath) != "" && filepath.Clean(marker.RepoPath) != repoPath {
		return nil, nil
	}
	if marker.Status == "pending" && marker.PID == os.Getpid() {
		return nil, nil
	}
	_ = os.Remove(markerPath)
	branch, shortSHA := readRepoGitHead(ctx, repoPath, cmp.Or(marker.Branch, repo.Branch))
	return &plugindesk.TelegramReloadNotification{
		Project: cmp.Or(strings.TrimSpace(marker.Project), projectDisplayName(proj, repo)),
		Branch:  cmp.Or(branch, marker.Branch), ShortSHA: cmp.Or(shortSHA, marker.ShortSHA),
		Success: marker.Status != "failed", Detail: strings.TrimSpace(marker.Detail),
	}, nil
}
func (a appTelegramActions) reloadMarkerPath() string {
	dir := ""
	if a.app != nil {
		dir = strings.TrimSpace(a.app.authRoot)
	}
	return filepath.Join(filepath.Clean(cmp.Or(dir, os.TempDir())), telegramReloadMarkerFilename)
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
func buildTelegramReloadEnv(baseEnv []string, deskPID int) []string {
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
func writeReloadMarkerAtomic(path string, marker telegramReloadMarker) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tg-reload-marker-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := cmp.Or(tmp.Chmod(0o600), func() error { _, e := tmp.Write(data); return e }(), tmp.Close()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

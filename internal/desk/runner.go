package desk

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

const runnerMaxPromptRunes = 4000

// deskRunnerManager binds the process manager to Desk-specific command hooks.
type deskRunnerManager struct {
	processes     *deskruntime.Manager
	mu            sync.Mutex
	grace         time.Duration
	lookPath      func(string) (string, error)
	resolvePreset func(preset, prompt string) (string, []string, error)
	beforeStopRun func(attempt int)
}

func newDeskRunnerManager() *deskRunnerManager {
	return &deskRunnerManager{processes: deskruntime.NewManager()}
}

func (a *App) runnerManager() *deskRunnerManager {
	a.runnerMu.Lock()
	defer a.runnerMu.Unlock()
	if a.runners == nil {
		a.runners = newDeskRunnerManager()
	}
	return a.runners
}

func (a *App) shutdownRunners(ctx context.Context) {
	a.runnerMu.Lock()
	if a.runners == nil {
		mgr := newDeskRunnerManager()
		mgr.processes.Shutdown(ctx)
		a.runners = mgr
		a.runnerMu.Unlock()
		return
	}
	mgr := a.runners
	a.runnerMu.Unlock()
	mgr.processes.Shutdown(ctx)
}

func (m *deskRunnerManager) listPresets() []RunnerPresetInfo {
	m.mu.Lock()
	presets := deskruntime.Presets{LookPath: m.lookPath}
	m.mu.Unlock()
	return presets.List()
}

func (m *deskRunnerManager) resolveCommand(presetID, prompt string) (string, []string, error) {
	m.mu.Lock()
	presets := deskruntime.Presets{LookPath: m.lookPath, ResolveOverride: m.resolvePreset}
	m.mu.Unlock()
	return presets.Command(presetID, prompt)
}

func (m *deskRunnerManager) list(taskFilter, partFilter string) RunnersListResponse {
	runners := m.processes.List(taskFilter, partFilter)
	return RunnersListResponse{Presets: m.listPresets(), Runners: runners}
}

func (a *App) launchRunner(ctx context.Context, host string, req RunnerLaunchRequest) (RunnerSession, error) {
	if a.project == "" {
		return RunnerSession{}, problem("Запуск CLI-агентов доступен только для подключённого рабочего проекта")
	}
	if _, ok := a.repos[a.project]; !ok {
		return RunnerSession{}, problem("Репозиторий рабочего проекта не подключен")
	}
	preset := strings.ToLower(strings.TrimSpace(req.Preset))
	part := strings.ToUpper(strings.TrimSpace(req.Part))
	if !planning.IsPart(part) {
		return RunnerSession{}, problem("Укажите корректную часть плана (например, R1 или R2)")
	}
	taskID, taskKey, err := a.resolveRunnerTask(ctx, req.Task)
	if err != nil {
		return RunnerSession{}, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	if len([]rune(prompt)) > runnerMaxPromptRunes {
		return RunnerSession{}, problem("Инструкция для агента превышает 4000 символов")
	}
	if prompt != "" {
		if err := checkNoSecrets(ctx, prompt); err != nil {
			return RunnerSession{}, err
		}
	}
	holderRaw := strings.TrimSpace(req.Holder)
	if holderRaw == "" {
		holderRaw = fmt.Sprintf("desk-%s-%s", preset, strings.ToLower(part))
	}
	holder, err := parseHolder(holderRaw, true)
	if err != nil {
		return RunnerSession{}, err
	}

	mgr := a.runnerManager()
	if mgr.processes.Closed() {
		return RunnerSession{}, problem("Сервер Desk завершает работу; запуск CLI-агентов недоступен.")
	}
	if _, _, err := mgr.resolveCommand(preset, "preflight"); err != nil {
		return RunnerSession{}, err
	}
	q := dbgen.New(a.db)
	cand, err := q.RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{TaskID: taskID, Part: part})
	if errors.Is(err, pgx.ErrNoRows) {
		return RunnerSession{}, problem("Для выбранной части нет утверждённого плана для запуска")
	}
	if err != nil {
		return RunnerSession{}, err
	}
	repo, ok := a.repoForBranch(cand.Repo, cand.TargetBranch)
	if !ok || cand.Repo != a.project {
		return RunnerSession{}, problem("Репозиторий рабочего проекта не подключен")
	}

	wtPath, branch, baseSHA, err := createRunnerWorktree(ctx, repo, taskKey, part, preset)
	if err != nil {
		return RunnerSession{}, err
	}
	rev := req.Rev
	if rev <= 0 {
		if rev, err = q.GetDeskRev(ctx); err != nil {
			cleanupRunnerWorktree(repo.Path, wtPath, branch)
			return RunnerSession{}, err
		}
	}
	startRes, err := a.change(ctx, Command{
		Action: "start", Rev: rev, Task: taskID, Part: part,
		Holder: holder, Root: wtPath, Branch: branch, SHA: baseSHA,
	})
	if err != nil {
		cleanupRunnerWorktree(repo.Path, wtPath, branch)
		return RunnerSession{}, err
	}
	if prompt == "" {
		prompt = fmt.Sprintf(
			"Выполни часть %s задачи %s в выделенном worktree %s (ветка %s, run=%d). Прочитай vrn agent context %s --part %s и сдай результат через vrn agent submit.",
			part, taskKey, wtPath, branch, startRes.Run, taskKey, part,
		)
	}
	mgr.mu.Lock()
	presets := deskruntime.Presets{LookPath: mgr.lookPath, ResolveOverride: mgr.resolvePreset}
	grace := mgr.grace
	mgr.mu.Unlock()
	session, err := mgr.processes.Start(deskruntime.StartSpec{
		ID:     fmt.Sprintf("run-%d-%s", startRes.Run, runnerShortSuffix()),
		Preset: preset, TaskID: taskID, TaskKey: taskKey, Part: part,
		RunID: startRes.Run, Holder: holder, Branch: branch, Worktree: wtPath, BaseSHA: baseSHA,
		Host: host, DefaultPort: defaultListenPort, Prompt: prompt, Presets: presets, Grace: grace,
	}, func(runCtx context.Context, stopped bool) {
		if !stopped {
			a.stopRunnerWorkRunWithContext(runCtx, mgr, taskID, startRes.Run, holder)
		}
		a.publishEvent(StreamEvent{Kind: "runner", Task: taskID, Private: true})
	})
	if err != nil {
		a.stopRunnerWorkRunBestEffort(taskID, startRes.Run, holder)
		cleanupRunnerWorktree(repo.Path, wtPath, branch)
	}
	return session, err
}

func (a *App) stopRunner(ctx context.Context, runnerID string) (RunnerSession, error) {
	mgr := a.runnerManager()
	snap, err := mgr.processes.Stop(ctx, runnerID)
	if err != nil {
		return RunnerSession{}, err
	}
	a.stopRunnerWorkRunWithContext(ctx, mgr, snap.TaskID, snap.RunID, snap.Holder)
	return snap, nil
}

func (a *App) stopRunnerWorkRunBestEffort(taskID string, runID int64, holder string) {
	a.stopRunnerWorkRunWithContext(context.Background(), a.runnerManager(), taskID, runID, holder)
}

func (a *App) stopRunnerWorkRunWithContext(parent context.Context, mgr *deskRunnerManager, taskID string, runID int64, holder string) {
	if a.db == nil || taskID == "" || runID <= 0 {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	sCtx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if sCtx.Err() != nil {
			return
		}
		rev, err := dbgen.New(a.db).GetDeskRev(sCtx)
		if err != nil {
			return
		}
		if mgr != nil {
			mgr.mu.Lock()
			hook := mgr.beforeStopRun
			mgr.mu.Unlock()
			if hook != nil {
				hook(attempt)
			}
		}
		_, err = a.change(sCtx, Command{Action: "stop", Rev: rev, Task: taskID, Run: runID, Holder: holder})
		if err == nil || !errors.Is(err, stale) {
			return
		}
	}
}

func runnerShortSuffix() string { return deskruntime.RunnerShortSuffix() }
func runnerGitEnv() []string    { return deskruntime.RunnerGitEnv() }
func (a *App) resolveRunnerTask(ctx context.Context, rawTask string) (taskID, taskKey string, err error) {
	q := dbgen.New(a.db)
	trimmed := strings.TrimSpace(rawTask)
	if trimmed == "" {
		return "", "", problem("Укажите задачу (task)")
	}
	if deskkit.IsUUID(trimmed) {
		numPtr, numErr := q.PairGetTaskNumber(ctx, trimmed)
		if errors.Is(numErr, pgx.ErrNoRows) {
			return "", "", problem("Задача не найдена")
		}
		if numErr != nil {
			return "", "", numErr
		}
		return trimmed, fmt.Sprintf("VRN-%d", runTaskNumber(numPtr)), nil
	}
	upper := strings.ToUpper(trimmed)
	if !planning.IsTask(upper) {
		return "", "", problem("Некорректный идентификатор задачи (ожидается VRN-N или UUID)")
	}
	num, convErr := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if convErr != nil || num <= 0 {
		return "", "", problem("Некорректный номер задачи")
	}
	n32 := int32(num)
	row, rowErr := q.WorkGetTaskForCloseByNumber(ctx, &n32)
	if errors.Is(rowErr, pgx.ErrNoRows) {
		return "", "", problem("Задача не найдена")
	}
	if rowErr != nil {
		return "", "", rowErr
	}
	return row.ID, fmt.Sprintf("VRN-%d", num), nil
}

func createRunnerWorktree(ctx context.Context, repo gitcheck.Repository, taskKey, part, preset string) (string, string, string, error) {
	return deskruntime.CreateRunnerWorktree(ctx, repo, taskKey, part, preset)
}
func pathsTouchWebUI(paths []string) bool { return deskruntime.PathsTouchWebUI(paths) }
func provisionWorktreeNodeModules(ctx context.Context, repoPath, wtPath string) {
	deskruntime.ProvisionWorktreeNodeModules(ctx, repoPath, wtPath)
}
func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}

// RunnerPresetInfo preserves the Desk API for available runner presets.
type RunnerPresetInfo = deskruntime.RunnerPresetInfo

// RunnerSession is the public snapshot of a Desk-launched process.
type RunnerSession = deskruntime.RunnerSession

type RunnersListResponse = deskruntime.RunnersListResponse
type RunnerLaunchRequest = deskruntime.RunnerLaunchRequest

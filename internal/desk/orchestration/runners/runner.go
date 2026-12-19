// Package runners coordinates CLI process lifetimes with revision-checked work runs.
package runners

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

const runnerMaxPromptRunes = 4000

type Service struct {
	*Manager
	DB             *pgxpool.Pool
	Project        string
	Repos          map[string]gitcheck.Repository
	DefaultPort    string
	RepoForBranch  func(string, string) (gitcheck.Repository, bool)
	Change         func(context.Context, action.Command) (int64, error)
	CheckNoSecrets func(context.Context, ...string) error
	PublishEvent   func(deskkit.StreamEvent)
}

// Manager belongs to one application. Shutdown initializes the process manager
// even when there have been no launches, so later launches remain disabled.
type Manager struct {
	once      sync.Once
	processes *deskruntime.Manager
	mu        sync.Mutex
	config    Options
}

type Options struct {
	Grace         time.Duration
	LookPath      func(string) (string, error)
	ResolvePreset func(preset, prompt string) (string, []string, error)
	BeforeStopRun func(attempt int)
}

func (m *Manager) Configure(update func(*Options)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	update(&m.config)
}

func (m *Manager) processManager() *deskruntime.Manager {
	m.once.Do(func() { m.processes = deskruntime.NewManager() })
	return m.processes
}

func (m *Manager) Shutdown(ctx context.Context) {
	m.processManager().Shutdown(ctx)
}

func (m *Manager) listPresets() []RunnerPresetInfo {
	m.mu.Lock()
	presets := deskruntime.Presets{LookPath: m.config.LookPath}
	m.mu.Unlock()
	return presets.List()
}

func (m *Manager) ResolveCommand(presetID, prompt string) (string, []string, error) {
	m.mu.Lock()
	presets := deskruntime.Presets{LookPath: m.config.LookPath, ResolveOverride: m.config.ResolvePreset}
	m.mu.Unlock()
	return presets.Command(presetID, prompt)
}

func (m *Manager) List(taskFilter, partFilter string) RunnersListResponse {
	runners := m.processManager().List(taskFilter, partFilter)
	return RunnersListResponse{Presets: m.listPresets(), Runners: runners}
}

func (a *Service) Launch(ctx context.Context, host string, req RunnerLaunchRequest) (RunnerSession, error) {
	if a.Project == "" {
		return RunnerSession{}, deskkit.Problem("Запуск CLI-агентов доступен только для подключённого рабочего проекта")
	}
	if _, ok := a.Repos[a.Project]; !ok {
		return RunnerSession{}, deskkit.Problem("Репозиторий рабочего проекта не подключен")
	}
	preset := strings.ToLower(strings.TrimSpace(req.Preset))
	part := strings.ToUpper(strings.TrimSpace(req.Part))
	if !planning.IsPart(part) {
		return RunnerSession{}, deskkit.Problem("Укажите корректную часть плана (например, R1 или R2)")
	}
	taskID, taskKey, err := a.ResolveRunnerTask(ctx, req.Task)
	if err != nil {
		return RunnerSession{}, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	if len([]rune(prompt)) > runnerMaxPromptRunes {
		return RunnerSession{}, deskkit.Problem("Инструкция для агента превышает 4000 символов")
	}
	if prompt != "" {
		if err := a.CheckNoSecrets(ctx, prompt); err != nil {
			return RunnerSession{}, err
		}
	}
	holderRaw := strings.TrimSpace(req.Holder)
	if holderRaw == "" {
		holderRaw = fmt.Sprintf("desk-%s-%s", preset, strings.ToLower(part))
	}
	holder, err := deskkit.ParseHolder(holderRaw, true)
	if err != nil {
		return RunnerSession{}, err
	}

	mgr := a.Manager
	if mgr.processManager().Closed() {
		return RunnerSession{}, deskkit.Problem("Сервер Desk завершает работу; запуск CLI-агентов недоступен.")
	}
	if _, _, err := mgr.ResolveCommand(preset, "preflight"); err != nil {
		return RunnerSession{}, err
	}
	q := dbgen.New(a.DB)
	cand, err := q.RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{TaskID: taskID, Part: part})
	if errors.Is(err, pgx.ErrNoRows) {
		return RunnerSession{}, deskkit.Problem("Для выбранной части нет утверждённого плана для запуска")
	}
	if err != nil {
		return RunnerSession{}, err
	}
	repo, ok := a.RepoForBranch(cand.Repo, cand.TargetBranch)
	if !ok || cand.Repo != a.Project {
		return RunnerSession{}, deskkit.Problem("Репозиторий рабочего проекта не подключен")
	}

	wtPath, branch, baseSHA, err := deskruntime.CreateRunnerWorktree(ctx, repo, taskKey, part, preset)
	if err != nil {
		return RunnerSession{}, err
	}
	rev := req.Rev
	if rev <= 0 {
		if rev, err = q.GetDeskRev(ctx); err != nil {
			deskruntime.CleanupRunnerWorktree(repo.Path, wtPath, branch)
			return RunnerSession{}, err
		}
	}
	runID, err := a.Change(ctx, action.Command{
		Action: "start", Rev: rev, Task: taskID, Part: part,
		Holder: holder, Root: wtPath, Branch: branch, SHA: baseSHA,
	})
	if err != nil {
		deskruntime.CleanupRunnerWorktree(repo.Path, wtPath, branch)
		return RunnerSession{}, err
	}
	if prompt == "" {
		prompt = fmt.Sprintf(
			"Выполни часть %s задачи %s в выделенном worktree %s (ветка %s, run=%d). Прочитай vrn agent context %s --part %s и сдай результат через vrn agent submit.",
			part, taskKey, wtPath, branch, runID, taskKey, part,
		)
	}
	mgr.mu.Lock()
	presets := deskruntime.Presets{LookPath: mgr.config.LookPath, ResolveOverride: mgr.config.ResolvePreset}
	grace := mgr.config.Grace
	mgr.mu.Unlock()
	session, err := mgr.processManager().Start(deskruntime.StartSpec{
		ID:     fmt.Sprintf("run-%d-%s", runID, deskruntime.RunnerShortSuffix()),
		Preset: preset, TaskID: taskID, TaskKey: taskKey, Part: part,
		RunID: runID, Holder: holder, Branch: branch, Worktree: wtPath, BaseSHA: baseSHA,
		Host: host, DefaultPort: a.DefaultPort, Prompt: prompt, Presets: presets, Grace: grace,
	}, func(runCtx context.Context, stopped bool) {
		if !stopped {
			a.stopRunnerWorkRunWithContext(runCtx, mgr, taskID, runID, holder)
		}
		a.PublishEvent(deskkit.StreamEvent{Kind: "runner", Task: taskID, Private: true})
	})
	if err != nil {
		a.StopRunnerWorkRunBestEffort(taskID, runID, holder)
		deskruntime.CleanupRunnerWorktree(repo.Path, wtPath, branch)
	}
	return session, err
}

func (a *Service) Stop(ctx context.Context, runnerID string) (RunnerSession, error) {
	mgr := a.Manager
	snap, err := mgr.processManager().Stop(ctx, runnerID)
	if err != nil {
		return RunnerSession{}, err
	}
	a.stopRunnerWorkRunWithContext(ctx, mgr, snap.TaskID, snap.RunID, snap.Holder)
	return snap, nil
}

func (a *Service) StopRunnerWorkRunBestEffort(taskID string, runID int64, holder string) {
	a.stopRunnerWorkRunWithContext(context.Background(), a.Manager, taskID, runID, holder)
}

func (a *Service) stopRunnerWorkRunWithContext(parent context.Context, mgr *Manager, taskID string, runID int64, holder string) {
	if a.DB == nil || taskID == "" || runID <= 0 {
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
		rev, err := dbgen.New(a.DB).GetDeskRev(sCtx)
		if err != nil {
			return
		}
		if mgr != nil {
			mgr.mu.Lock()
			hook := mgr.config.BeforeStopRun
			mgr.mu.Unlock()
			if hook != nil {
				hook(attempt)
			}
		}
		_, err = a.Change(sCtx, action.Command{Action: "stop", Rev: rev, Task: taskID, Run: runID, Holder: holder})
		if err == nil || !errors.Is(err, deskkit.Stale) {
			return
		}
	}
}

func (a *Service) ResolveRunnerTask(ctx context.Context, rawTask string) (taskID, taskKey string, err error) {
	q := dbgen.New(a.DB)
	trimmed := strings.TrimSpace(rawTask)
	if trimmed == "" {
		return "", "", deskkit.Problem("Укажите задачу (task)")
	}
	if deskkit.IsUUID(trimmed) {
		numPtr, numErr := q.PairGetTaskNumber(ctx, trimmed)
		if errors.Is(numErr, pgx.ErrNoRows) {
			return "", "", deskkit.Problem("Задача не найдена")
		}
		if numErr != nil {
			return "", "", numErr
		}
		return trimmed, fmt.Sprintf("VRN-%d", deskkit.RunTaskNumber(numPtr)), nil
	}
	upper := strings.ToUpper(trimmed)
	if !planning.IsTask(upper) {
		return "", "", deskkit.Problem("Некорректный идентификатор задачи (ожидается VRN-N или UUID)")
	}
	num, convErr := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if convErr != nil || num <= 0 {
		return "", "", deskkit.Problem("Некорректный номер задачи")
	}
	n32 := int32(num)
	row, rowErr := q.WorkGetTaskForCloseByNumber(ctx, &n32)
	if errors.Is(rowErr, pgx.ErrNoRows) {
		return "", "", deskkit.Problem("Задача не найдена")
	}
	if rowErr != nil {
		return "", "", rowErr
	}
	return row.ID, fmt.Sprintf("VRN-%d", num), nil
}

// RunnerPresetInfo preserves the Desk API for available runner presets.
type RunnerPresetInfo = deskruntime.RunnerPresetInfo

// RunnerSession is the public snapshot of a Desk-launched process.
type RunnerSession = deskruntime.RunnerSession

type RunnersListResponse = deskruntime.RunnersListResponse
type RunnerLaunchRequest = deskruntime.RunnerLaunchRequest

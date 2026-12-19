package desk

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	deskruntime "vernier/internal/desk/runtime"
)

const (
	runnerStatusRunning = "running"
	runnerStatusExited  = "exited"
	runnerStatusStopped = "stopped"
	runnerStatusFailed  = "failed"

	runnerDefaultGrace        = 2 * time.Second
	runnerMaxPromptRunes      = 4000
	runnerMaxFinishedSessions = 64
)

var errRunnerNotFound = errors.New("запуск runner не найден")

type runnerProcess struct {
	mu            sync.Mutex
	session       RunnerSession
	logBuf        *deskruntime.LogBuffer
	cmd           *exec.Cmd
	cancel        context.CancelFunc
	pgid          int
	stopRequested bool
	done          chan struct{}
}

func (rp *runnerProcess) snapshot() RunnerSession {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	snap := rp.session
	if snap.ExitCode != nil {
		v := *snap.ExitCode
		snap.ExitCode = &v
	}
	if snap.EndedAt != nil {
		t := *snap.EndedAt
		snap.EndedAt = &t
	}
	snap.LogTail = rp.logBuf.Tail(deskruntime.DefaultTailLines)
	return snap
}

func (rp *runnerProcess) stop(ctx context.Context, grace time.Duration) {
	rp.mu.Lock()
	if rp.session.Status != runnerStatusRunning {
		rp.mu.Unlock()
		return
	}
	rp.stopRequested = true
	pgid := rp.pgid
	cancel := rp.cancel
	done := rp.done
	rp.mu.Unlock()

	if grace <= 0 {
		grace = runnerDefaultGrace
	}
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		if cancel != nil {
			cancel()
		}
		return
	case <-timer.C:
	case <-ctx.Done():
	}
	rp.mu.Lock()
	pgid = rp.pgid
	rp.mu.Unlock()
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if cancel != nil {
		cancel()
	}
	killWait := time.NewTimer(2 * time.Second)
	defer killWait.Stop()
	select {
	case <-done:
	case <-killWait.C:
	}
}

func (rp *runnerProcess) isFinished() bool {
	rp.mu.Lock()
	finished := rp.session.Status != runnerStatusRunning
	rp.mu.Unlock()
	return finished
}

type deskRunnerManager struct {
	mu            sync.Mutex
	closed        bool
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	sessions      map[string]*runnerProcess
	order         []string
	grace         time.Duration
	maxFinished   int
	lookPath      func(string) (string, error)
	resolvePreset func(preset, prompt string) (string, []string, error)
	beforeStopRun func(attempt int)
}

func newDeskRunnerManager() *deskRunnerManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &deskRunnerManager{
		ctx:         ctx,
		cancel:      cancel,
		sessions:    map[string]*runnerProcess{},
		grace:       runnerDefaultGrace,
		maxFinished: runnerMaxFinishedSessions,
		lookPath:    exec.LookPath,
	}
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
		mgr.closed = true
		mgr.cancel()
		a.runners = mgr
		a.runnerMu.Unlock()
		return
	}
	mgr := a.runners
	a.runnerMu.Unlock()
	mgr.shutdownAll(ctx)
}

func (m *deskRunnerManager) isClosed() bool {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	return closed
}

func (m *deskRunnerManager) trimFinishedLocked() {
	limit := m.maxFinished
	if limit <= 0 {
		limit = runnerMaxFinishedSessions
	}
	finished := 0
	for _, id := range m.order {
		if rp, ok := m.sessions[id]; ok && rp.isFinished() {
			finished++
		}
	}
	if finished <= limit {
		return
	}
	toDrop := finished - limit
	kept := make([]string, 0, len(m.order)-toDrop)
	for _, id := range m.order {
		rp, ok := m.sessions[id]
		if !ok {
			continue
		}
		if toDrop > 0 && rp.isFinished() {
			delete(m.sessions, id)
			toDrop--
			continue
		}
		kept = append(kept, id)
	}
	m.order = kept
}

func (m *deskRunnerManager) shutdownAll(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	m.closed = true
	procs := make([]*runnerProcess, 0, len(m.sessions))
	for _, rp := range m.sessions {
		procs = append(procs, rp)
	}
	grace := m.grace
	cancel := m.cancel
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, rp := range procs {
		wg.Add(1)
		go func(p *runnerProcess) {
			defer wg.Done()
			p.stop(ctx, grace)
		}(rp)
	}
	wg.Wait()
	if cancel != nil {
		cancel()
	}
	waitDone := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-ctx.Done():
	}
}

func (m *deskRunnerManager) listPresets() []RunnerPresetInfo {
	m.mu.Lock()
	look := m.lookPath
	m.mu.Unlock()
	if look == nil {
		look = exec.LookPath
	}
	out := make([]RunnerPresetInfo, 0, len(allowedRunnerPresets))
	for _, spec := range allowedRunnerPresets {
		_, err := look(spec.Binary)
		out = append(out, RunnerPresetInfo{
			ID:        spec.ID,
			Label:     spec.Label,
			Binary:    spec.Binary,
			Available: err == nil,
		})
	}
	return out
}

func (m *deskRunnerManager) resolveCommand(presetID, prompt string) (string, []string, error) {
	id := strings.ToLower(strings.TrimSpace(presetID))
	var spec *runnerPresetSpec
	for i := range allowedRunnerPresets {
		if allowedRunnerPresets[i].ID == id {
			spec = &allowedRunnerPresets[i]
			break
		}
	}
	if spec == nil {
		return "", nil, problem("Неизвестный пресет CLI-агента (разрешены только: agy, codex, claude)")
	}
	m.mu.Lock()
	customResolve := m.resolvePreset
	look := m.lookPath
	m.mu.Unlock()
	if customResolve != nil {
		return customResolve(spec.ID, prompt)
	}
	if look == nil {
		look = exec.LookPath
	}
	binPath, err := look(spec.Binary)
	if err != nil {
		return "", nil, problem(fmt.Sprintf("CLI-агент %s (%s) не найден в PATH", spec.ID, spec.Binary))
	}
	return binPath, spec.BuildArgs(prompt), nil
}

func (m *deskRunnerManager) list(taskFilter, partFilter string) RunnersListResponse {
	taskFilter = strings.TrimSpace(taskFilter)
	partFilter = strings.ToUpper(strings.TrimSpace(partFilter))

	m.mu.Lock()
	ordered := make([]*runnerProcess, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if rp, ok := m.sessions[m.order[i]]; ok {
			ordered = append(ordered, rp)
		}
	}
	m.mu.Unlock()

	runners := make([]RunnerSession, 0, len(ordered))
	for _, rp := range ordered {
		snap := rp.snapshot()
		if taskFilter != "" && !strings.EqualFold(snap.TaskID, taskFilter) && !strings.EqualFold(snap.TaskKey, taskFilter) {
			continue
		}
		if partFilter != "" && !strings.EqualFold(snap.Part, partFilter) {
			continue
		}
		runners = append(runners, snap)
	}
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
	if !depPartPattern.MatchString(part) {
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
	if mgr.isClosed() {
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
	binPath, args, err := mgr.resolveCommand(preset, prompt)
	if err != nil {
		a.stopRunnerWorkRunBestEffort(taskID, startRes.Run, holder)
		cleanupRunnerWorktree(repo.Path, wtPath, branch)
		return RunnerSession{}, err
	}
	return a.startRunnerProcess(mgr, runnerStartSpec{
		preset: preset, taskID: taskID, taskKey: taskKey, part: part,
		runID: startRes.Run, holder: holder, branch: branch, wtPath: wtPath,
		baseSHA: baseSHA, repoDir: repo.Path, host: host,
		binPath: binPath, args: args,
	})
}

type runnerStartSpec struct {
	preset, taskID, taskKey, part string
	runID                         int64
	holder, branch, wtPath        string
	baseSHA, repoDir, host        string
	binPath                       string
	args                          []string
}

func (a *App) startRunnerProcess(mgr *deskRunnerManager, spec runnerStartSpec) (RunnerSession, error) {
	mgr.mu.Lock()
	closed := mgr.closed
	grace := mgr.grace
	mgr.mu.Unlock()
	if closed {
		a.stopRunnerWorkRunBestEffort(spec.taskID, spec.runID, spec.holder)
		cleanupRunnerWorktree(spec.repoDir, spec.wtPath, spec.branch)
		return RunnerSession{}, problem("Сервер Desk завершает работу; запуск CLI-агентов недоступен.")
	}
	if grace <= 0 {
		grace = runnerDefaultGrace
	}

	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, spec.binPath, spec.args...)
	cmd.Dir = spec.wtPath
	cmd.Env = deskruntime.RunnerEnv(spec.taskKey, spec.part, spec.runID, spec.holder, spec.host, defaultListenPort)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
		}
		return nil
	}
	cmd.WaitDelay = grace

	logBuf := deskruntime.NewLogBuffer(deskruntime.DefaultLogBytes)
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	if err := cmd.Start(); err != nil {
		cancel()
		a.stopRunnerWorkRunBestEffort(spec.taskID, spec.runID, spec.holder)
		cleanupRunnerWorktree(spec.repoDir, spec.wtPath, spec.branch)
		return RunnerSession{}, problem("Не удалось запустить процесс CLI-агента: " + err.Error())
	}

	id := fmt.Sprintf("run-%d-%s", spec.runID, runnerShortSuffix())
	rp := &runnerProcess{
		session: RunnerSession{
			ID: id, Preset: spec.preset, TaskID: spec.taskID, TaskKey: spec.taskKey,
			Part: spec.part, RunID: spec.runID, Holder: spec.holder, Branch: spec.branch,
			Worktree: spec.wtPath, BaseSHA: spec.baseSHA, Status: runnerStatusRunning,
			PID: cmd.Process.Pid, StartedAt: time.Now().UTC(),
		},
		logBuf: logBuf, cmd: cmd, cancel: cancel, pgid: cmd.Process.Pid, done: make(chan struct{}),
	}

	mgr.mu.Lock()
	if mgr.closed {
		mgr.mu.Unlock()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		cancel()
		a.stopRunnerWorkRunBestEffort(spec.taskID, spec.runID, spec.holder)
		cleanupRunnerWorktree(spec.repoDir, spec.wtPath, spec.branch)
		return RunnerSession{}, problem("Сервер Desk завершает работу; запуск CLI-агента отменён.")
	}
	mgr.sessions[id] = rp
	mgr.order = append(mgr.order, id)
	mgr.trimFinishedLocked()
	mgr.wg.Add(1)
	mgr.mu.Unlock()

	go a.waitRunnerProcess(mgr, rp)
	return rp.snapshot(), nil
}

func (a *App) waitRunnerProcess(mgr *deskRunnerManager, rp *runnerProcess) {
	defer mgr.wg.Done()
	err := rp.cmd.Wait()
	now := time.Now().UTC()

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	rp.mu.Lock()
	wasStopped := rp.stopRequested
	taskID := rp.session.TaskID
	runID := rp.session.RunID
	holder := rp.session.Holder
	cancel := rp.cancel
	rp.pgid = 0
	rp.session.ExitCode = &exitCode
	rp.session.EndedAt = &now
	switch {
	case wasStopped:
		rp.session.Status = runnerStatusStopped
	case err == nil:
		rp.session.Status = runnerStatusExited
	default:
		rp.session.Status = runnerStatusFailed
		rp.session.Error = err.Error()
	}
	rp.mu.Unlock()

	close(rp.done)
	if cancel != nil {
		cancel()
	}
	mgr.mu.Lock()
	mgr.trimFinishedLocked()
	mgrCtx := mgr.ctx
	mgr.mu.Unlock()

	if !wasStopped {
		a.stopRunnerWorkRunWithContext(mgrCtx, mgr, taskID, runID, holder)
	}
	a.publishEvent(StreamEvent{Kind: "runner", Task: taskID, Private: true})
}

func (a *App) stopRunner(ctx context.Context, runnerID string) (RunnerSession, error) {
	mgr := a.runnerManager()
	mgr.mu.Lock()
	rp, ok := mgr.sessions[strings.TrimSpace(runnerID)]
	grace := mgr.grace
	mgr.mu.Unlock()
	if !ok {
		return RunnerSession{}, errRunnerNotFound
	}
	rp.stop(ctx, grace)
	snap := rp.snapshot()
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

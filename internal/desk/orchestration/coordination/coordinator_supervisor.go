package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/locale"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

const (
	coordActivityTouchThrottle = 2 * time.Second
	coordDBOpTimeout           = 5 * time.Second
	defaultMaxAutoCompactions  = 1
)

// CoordinatorSupervisorOption configures DeskCoordinatorSupervisor behavior.
type CoordinatorSupervisorOption func(*DeskCoordinatorSupervisor)

// WithSupervisorPort sets the local Desk HTTP port passed to child agents via VRN_PORT.
func WithSupervisorPort(port string) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if t := strings.TrimSpace(port); t != "" {
			s.port = t
		}
	}
}

// WithSupervisorLogDir overrides the directory where dispatch log files are stored.
func WithSupervisorLogDir(dir string) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) { s.logDir = strings.TrimSpace(dir) }
}

// WithSupervisorStopGrace overrides the SIGTERM->SIGKILL grace duration for process group shutdown.
func WithSupervisorStopGrace(grace time.Duration) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if grace > 0 {
			s.stopGrace = grace
		}
	}
}

// WithSupervisorTimeouts overrides watchdog idle_timeout and max_runtime.
func WithSupervisorTimeouts(idleTimeout, maxDuration time.Duration) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) { s.overrideIdle, s.overrideMax = idleTimeout, maxDuration }
}

// WithSupervisorBreaker overrides circuit breaker failure threshold and window.
func WithSupervisorBreaker(limit int, window time.Duration) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if limit > 0 {
			s.breakerLimit = limit
		}
		if window > 0 {
			s.breakerWindow = window
		}
	}
}

// WithSupervisorMaxAutoCompactions overrides the per-dispatch auto-compaction budget.
func WithSupervisorMaxAutoCompactions(limit int) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		s.maxAutoCompactions = max(limit, 0)
		s.maxAutoCompactionsSet = true
	}
}

// WithSupervisorRotConfig overrides deterministic Context Rot thresholds for supervised workers.
func WithSupervisorRotConfig(cfg coordinator.RotConfig) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) { s.rotConfig = cfg }
}

// DeskCoordinatorSupervisor manages real CLI agent processes, worktrees, logs, watchdogs, and circuit breaker.
type DeskCoordinatorSupervisor struct {
	app                                  *Services
	port, logDir                         string
	stopGrace, overrideIdle, overrideMax time.Duration
	fastFailWindow                       time.Duration
	breakerLimit                         int
	breakerWindow                        time.Duration
	maxAutoCompactions                   int
	maxAutoCompactionsSet                bool
	rotConfig                            coordinator.RotConfig
	mu                                   sync.Mutex
	active                               map[int64]*ActiveDispatch
	logs                                 *coord.LogStore
	telemetry                            *supervisorTelemetryRegistry
	rag                                  *supervisorRAGState
	breaker                              *coordinator.FailFastBreaker
	pausedByBreaker                      atomic.Bool
	operatorLocale                       atomic.Pointer[string]
}

type runnerWorktreeRuntime struct{}

func (runnerWorktreeRuntime) GitEnv() []string    { return deskruntime.RunnerGitEnv() }
func (runnerWorktreeRuntime) ShortSuffix() string { return deskruntime.RunnerShortSuffix() }
func (runnerWorktreeRuntime) Cleanup(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}

func CoordinatorWorktrees() coord.Worktrees {
	return coord.Worktrees{Runtime: runnerWorktreeRuntime{}}
}

// NewDeskCoordinatorSupervisor creates a concrete CoordinatorSupervisor backed by project services and PostgreSQL.
func NewDeskCoordinatorSupervisor(app *Services, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	return newDeskCoordinatorSupervisor(app, app.CoordinatorEngine().ExecutionConfig(), opts...)
}

func newDeskCoordinatorSupervisor(app *Services, coordCfg coordinator.CoordinatorConfig, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	s := &DeskCoordinatorSupervisor{app: app, port: "8791", stopGrace: coordinator.DefaultStopGrace, maxAutoCompactions: defaultMaxAutoCompactions, active: make(map[int64]*ActiveDispatch)}
	if app.AuthRoot != "" {
		s.logDir = filepath.Join(app.AuthRoot, "coordinator-logs")
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.logs = coord.NewLogStore(s.logDir, coordCfg.LogMaxBytes, func(id int64) { s.publishCoordinatorEvent("coordinator_log", id) }, func(size int) coord.LogBuffer { return deskruntime.NewLogBuffer(size) })
	bCfg := coordinator.BreakerConfigFromCoordinator(coordCfg, s.handleBreakerTrip)
	if s.breakerLimit > 0 {
		bCfg.Limit = s.breakerLimit
	}
	if s.breakerWindow > 0 {
		bCfg.Window, bCfg.Cooldown = s.breakerWindow, s.breakerWindow
	}
	s.breaker = coordinator.NewFailFastBreaker(bCfg)
	return s
}

// AttachCoordinatorSupervisor constructs and attaches a concrete DeskCoordinatorSupervisor to the current project.
func (a *Services) AttachCoordinatorSupervisor(opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	sup := NewDeskCoordinatorSupervisor(a, opts...)
	a.SetCoordinatorSupervisor(sup)
	return sup
}

// ResetBreaker resets the fail-fast circuit breaker back to Closed state.
func (s *DeskCoordinatorSupervisor) ResetBreaker() {
	if s == nil {
		return
	}
	s.pausedByBreaker.Store(false)
	if s.breaker != nil {
		s.breaker.Reset()
	}
}

func (s *DeskCoordinatorSupervisor) CheckOrSyncBreaker(ctx context.Context, q *dbgen.Queries) error {
	const pausedMsg = "координатор поставлен на паузу circuit breaker после серии сбоев"
	if settings, err := q.CoordinatorGetSettings(ctx); err == nil {
		if settings.PausedByBreaker {
			s.pausedByBreaker.Store(true)
			return errors.New(pausedMsg)
		}
		if s.breaker.IsOpen() || s.pausedByBreaker.Load() {
			s.breaker.Reset()
			s.pausedByBreaker.Store(false)
		}
		return nil
	}
	if s.breaker.IsOpen() || s.pausedByBreaker.Load() {
		return errors.New(pausedMsg)
	}
	return nil
}

func (s *DeskCoordinatorSupervisor) withDB(fn func(context.Context, *dbgen.Queries)) {
	if s.app == nil || s.app.DB == nil {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	fn(dbCtx, dbgen.New(s.app.DB))
}

func (s *DeskCoordinatorSupervisor) recordLaunchBreakerFailure(err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	s.breaker.RecordFailure(err)
}

// StartDispatch starts a supervised planning or implementation agent.
func (s *DeskCoordinatorSupervisor) StartDispatch(ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile) error {
	launch, err := s.PrepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		return err
	}
	if coordinator.IsPlanDispatch(d.PartKey) {
		return s.launchPlanDispatch(s.withOperatorLocale(ctx), launch)
	}
	d = launch.spec.dispatch
	baseRef := coord.ResolveDispatchBaseRef(d, launch.repo.Branch)
	wtPath, branch, baseSHA, err := CoordinatorWorktrees().Create(ctx, launch.repo, d.TaskKey, d.PartKey, d.ProfileID, baseRef)
	if err != nil {
		// Worktree Git diagnostics can lose the context error. Filesystem errors retain their cause.
		var pathErr *os.PathError
		if ctx.Err() == nil || errors.As(err, &pathErr) {
			s.recordLaunchBreakerFailure(err)
		}
		return err
	}
	if expectedSHA := strings.TrimSpace(d.StackBaseSHA); expectedSHA != "" && baseSHA != expectedSHA {
		deskruntime.CleanupRunnerWorktreeContext(ctx, launch.repo.Path, wtPath, branch)
		err = fmt.Errorf("фактическая база worktree (%.7s) не совпадает с подтверждённой принятой основой (%.7s)", baseSHA, expectedSHA)
		s.recordLaunchBreakerFailure(err)
		return err
	}
	if deskruntime.PathsTouchWebUI(d.Paths) {
		deskruntime.ProvisionWorktreeNodeModules(ctx, launch.repo.Path, wtPath)
	}
	launch.SetWorktree(wtPath, branch, baseSHA, false)
	launch.spec.baseRef = baseRef
	return s.RegisterAndLaunchDispatch(ctx, launch, nil, func(workRunID int64, holder string) (string, error) {
		return s.BuildPrompt(ctx, launch.q, d, launch.spec.taskID, workRunID, holder, wtPath, branch, baseRef)
	})
}

// WithSupervisorFastFailWindow overrides the runtime threshold for treating a
// non-zero CLI exit without commits or working tree edits as a fast failure
// whose empty coord/* worktree and branch are cleaned up automatically.
func WithSupervisorFastFailWindow(window time.Duration) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if window > 0 {
			s.fastFailWindow = window
		}
	}
}

func (s *DeskCoordinatorSupervisor) maxAutoCompactionLimit() int {
	if s == nil {
		return defaultMaxAutoCompactions
	}
	if !s.maxAutoCompactionsSet && s.maxAutoCompactions <= 0 {
		return defaultMaxAutoCompactions
	}
	return max(s.maxAutoCompactions, 0)
}

func (s *DeskCoordinatorSupervisor) fastFailCleanupWindow() time.Duration {
	if s != nil && s.fastFailWindow > 0 {
		return s.fastFailWindow
	}
	return coord.DefaultFastFailCleanupWindow
}

// ResumeDispatch continues a failed/stopped/stalled dispatch in its preserved worktree and branch.
func (s *DeskCoordinatorSupervisor) ResumeDispatch(
	ctx context.Context, d, prev CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string,
) error {
	launch, err := s.PrepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		return err
	}
	wtPath, headSHA, gitStatus, err := CoordinatorWorktrees().ValidateResume(ctx, launch.repo, d.WorktreePath, d.Branch)
	if err != nil {
		return err
	}
	d = launch.spec.dispatch
	baseRef := coord.ResolveDispatchBaseRef(d, launch.repo.Branch)
	if d.StackBaseSHA != "" && !launch.repo.Contains(ctx, d.StackBaseSHA, headSHA) {
		return errors.New("рабочее дерево не содержит принятую базу запуска")
	}
	sessionID := strings.TrimSpace(d.ProviderSessionID)
	if launch.Isolated() {
		// Containers have no persistent provider sessions. Resume from the worktree only.
		sessionID = ""
	}
	hasNativeSession := sessionID != "" && coordinator.SupportsNativeResume(profile)
	launch.SetWorktree(wtPath, d.Branch, headSHA, true)
	launch.spec.baseRef = baseRef
	launch.spec.resumeSessionID = sessionID
	var resumeMeta *resumeFallbackMeta
	if sessionID != "" {
		resumeMeta = &resumeFallbackMeta{
			dispatch: d, prev: prev, profile: profile, binPath: launch.BinaryPath(),
			operatorNote: operatorNote, resumeSessionID: sessionID,
		}
	}
	return s.RegisterAndLaunchDispatch(ctx, launch, resumeMeta, func(workRunID int64, holder string) (string, error) {
		return s.BuildResumePrompt(ctx, launch.q, d, prev, launch.spec.taskID, workRunID, holder, wtPath, d.Branch, baseRef, gitStatus, operatorNote, hasNativeSession)
	})
}

type preparedDispatchLaunch struct {
	repo gitcheck.Repository
	q    *dbgen.Queries
	spec managedDispatchSpec
}

func (s *DeskCoordinatorSupervisor) PrepareDispatchLaunch(ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile) (preparedDispatchLaunch, error) {
	var zero preparedDispatchLaunch
	if s.app == nil || s.app.DB == nil {
		return zero, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(s.app.DB)
	if err := s.CheckOrSyncBreaker(ctx, q); err != nil {
		return zero, err
	}
	repo, err := s.ResolveDispatchRepo(d.Repo)
	if err != nil {
		return zero, err
	}
	if d.StackBasePart != "" && d.StackBaseSHA != "" {
		snap, loadErr := s.app.CoordinatorEngine().LoadScheduleSnapshot(ctx)
		if loadErr != nil {
			return zero, loadErr
		}
		task, part, ok := findRetryTaskPart(snap, dbgen.CoordinatorDispatch{TaskKey: d.TaskKey, PartKey: d.PartKey})
		if !ok || task.Plan != d.PlanVersion || task.Repo != repo.Key {
			return zero, deskkit.Stale
		}
		sb := schedule.StackBaseForPart(ctx, snap, task, part)
		if sb == nil {
			return zero, deskkit.Stale
		}
		if err = coord.CheckLaunchStack(ctx, repo, &d, sb); err != nil {
			return zero, err
		}
	}
	taskID, err := s.resolveDispatchTaskID(ctx, d)
	if err != nil {
		return zero, err
	}
	iso, err := coordinator.LoadIsolation(s.app.CoordinatorEngine().ResolvedConfigDir(), s.app.Project, d.ProfileID)
	if err != nil {
		return zero, err
	}
	binary := profile.Binary
	if iso != nil {
		binary = "docker"
	}
	binPath, err := s.resolveBinary(binary)
	if err != nil {
		s.recordLaunchBreakerFailure(err)
		return zero, err
	}
	return preparedDispatchLaunch{
		repo: repo, q: q,
		spec: managedDispatchSpec{
			isolation: iso, dispatch: d, profile: profile, taskID: taskID, binPath: binPath, repoPath: repo.Path,
			allowedPaths: slices.Clone(d.Paths),
		},
	}, nil
}

func (s *DeskCoordinatorSupervisor) RegisterAndLaunchDispatch(
	ctx context.Context, launch preparedDispatchLaunch, resumeMeta *resumeFallbackMeta,
	buildPrompt func(workRunID int64, holder string) (string, error),
) error {
	spec := launch.spec
	if coordinator.IsPlanDispatch(spec.dispatch.PartKey) {
		return errors.New("planning dispatches cannot register an implementation run")
	}
	cleanupWorktree := func() {
		if !spec.resumed {
			deskruntime.CleanupRunnerWorktree(spec.repoPath, spec.wtPath, spec.branch)
		}
	}
	holder, err := deskkit.ParseHolder(spec.dispatch.Holder, true)
	if err != nil {
		cleanupWorktree()
		return err
	}
	spec.holder = holder
	spec.workRunID, err = s.StartWorkRun(ctx, launch.q, spec.dispatch, spec.taskID, spec.holder, spec.wtPath, spec.branch, spec.baseSHA)
	if err != nil {
		cleanupWorktree()
		if !errors.Is(err, deskkit.Stale) && !coord.IsStartWorkRunPathConflict(err) {
			s.recordLaunchBreakerFailure(err)
		}
		return err
	}
	spec.allowedPaths = resolveDispatchAllowedPaths(ctx, launch.q, spec.dispatch, spec.taskID, spec.workRunID)
	rollback := func() {
		s.app.StopRunnerWorkRunBestEffort(spec.taskID, spec.workRunID, spec.holder)
		cleanupWorktree()
	}

	spec.prompt, err = buildPrompt(spec.workRunID, spec.holder)
	if err != nil {
		rollback()
		return err
	}
	if err := s.launchDispatchProcess(ctx, launch.q, spec, resumeMeta); err != nil {
		rollback()
		return err
	}
	return nil
}

func (s *DeskCoordinatorSupervisor) ResolveDispatchRepo(repoKey string) (gitcheck.Repository, error) {
	key := strings.TrimSpace(repoKey)
	if key == "" {
		key = s.app.Project
	}
	if key != "" && key == s.app.Project {
		if repo, ok := s.app.ActiveRepo(); ok {
			return repo, nil
		}
	}
	repo, ok := s.app.Repos[key]
	if !ok {
		return gitcheck.Repository{}, fmt.Errorf("репозиторий %q не подключён", key)
	}
	return repo, nil
}

func (s *DeskCoordinatorSupervisor) resolveDispatchTaskID(ctx context.Context, d CoordinatorDispatch) (string, error) {
	if deskkit.IsUUID(strings.TrimSpace(d.TaskID)) {
		return strings.TrimSpace(d.TaskID), nil
	}
	taskID, _, err := s.app.ResolveRunnerTask(ctx, d.TaskKey)
	return taskID, err
}

func (s *DeskCoordinatorSupervisor) resolveBinary(binary string) (string, error) {
	coord := s.app.CoordinatorEngine()
	coord.mu.RLock()
	look := coord.lookPath
	coord.mu.RUnlock()
	if look == nil {
		look = exec.LookPath
	}
	resolved, err := look(binary)
	if err != nil {
		return "", fmt.Errorf("бинарный файл CLI-агента %q не найден в PATH", binary)
	}
	return resolved, nil
}

func (s *DeskCoordinatorSupervisor) StartWorkRun(
	ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch, taskID, holder, wtPath, branch, baseSHA string,
) (int64, error) {
	if d.PlanVersion <= 0 {
		return 0, deskkit.Stale
	}
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return 0, err
	}
	res, err := s.app.Change(ctx, Command{
		Action: "start", Rev: rev, Task: taskID, Part: d.PartKey, Plan: int(d.PlanVersion),
		Holder: holder, Root: wtPath, Branch: branch, SHA: baseSHA,
	})
	if err != nil {
		return 0, err
	}
	return res.Run, nil
}

func (s *DeskCoordinatorSupervisor) BuildPrompt(
	ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef string,
) (string, error) {
	in := coord.BuildEnrichedPromptInput(ctx, s.promptState(ctx), q, d, taskID, workRunID, holder, wtPath, branch, baseRef, s.ragRetriever())
	in.Locale = locale.FromContext(s.withOperatorLocale(ctx))
	in.WaveConventionBlock = s.workerPinnedBrief(ctx, in.WaveConventionBlock)
	return coordinator.BuildDispatchPromptWithRedactions(in, s.app.OperatorToken(), s.app.ConnectorToken())
}

func (s *DeskCoordinatorSupervisor) promptState(ctx context.Context) json.RawMessage {
	if s == nil || s.app == nil || s.app.DB == nil {
		return nil
	}
	var state json.RawMessage
	if err := s.app.DB.QueryRow(ctx, s.app.StateQuery).Scan(&state); err != nil {
		return nil
	}
	return state
}

func (s *DeskCoordinatorSupervisor) BuildResumePrompt(
	ctx context.Context, q *dbgen.Queries, d, prev CoordinatorDispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef, gitStatus, operatorNote string, hasProviderSession bool,
) (string, error) {
	in := coord.BuildEnrichedPromptInput(ctx, s.promptState(ctx), q, d, taskID, workRunID, holder, wtPath, branch, baseRef, s.ragRetriever())
	in.Locale = locale.FromContext(s.withOperatorLocale(ctx))
	in.WaveConventionBlock = s.workerPinnedBrief(ctx, in.WaveConventionBlock)
	secrets := []string{s.app.OperatorToken(), s.app.ConnectorToken()}
	prompt, err := coordinator.BuildResumePromptWithRedactions(coordinator.ResumePromptInput{
		PromptInput:          in,
		HasProviderSession:   hasProviderSession,
		PreviousStatus:       prev.Status,
		PreviousError:        prev.ErrorMessage,
		InterruptedByRestart: prev.InterruptedByRestart,
		GitStatusSummary:     gitStatus,
		OperatorNote:         operatorNote,
	}, secrets...)
	if err == nil && hasProviderSession {
		prompt = prependNativeResumeBrief(in.WaveConventionBlock, prompt, secrets)
	}
	return prompt, err
}
func (s *DeskCoordinatorSupervisor) Port() string { return s.port }
func (launch *preparedDispatchLaunch) SetWorktree(path, branch, sha string, resumed bool) {
	launch.spec.wtPath, launch.spec.branch, launch.spec.baseSHA, launch.spec.resumed = path, branch, sha, resumed
}
func (launch preparedDispatchLaunch) Isolated() bool     { return launch.spec.isolation != nil }
func (launch preparedDispatchLaunch) BinaryPath() string { return launch.spec.binPath }

func resolveDispatchAllowedPaths(ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch, taskID string, workRunID int64) []string {
	if len(d.Paths) > 0 {
		return slices.Clone(d.Paths)
	}
	if q == nil || workRunID <= 0 || strings.TrimSpace(taskID) == "" || strings.TrimSpace(d.PartKey) == "" {
		return nil
	}
	row, err := q.RunGetActiveBinding(ctx, dbgen.RunGetActiveBindingParams{
		ID: workRunID, TaskID: taskID, Part: d.PartKey,
	})
	if err != nil || len(row.Paths) == 0 {
		return nil
	}
	var paths []string
	if err := json.Unmarshal(row.Paths, &paths); err != nil || len(paths) == 0 {
		return nil
	}
	return paths
}

func formatThrashingAbortMessage(dec coordinator.RotDecision) string {
	code := firstNonEmptyString(dec.Code, "context_rot")
	if adv := strings.TrimSpace(dec.Advice); adv != "" {
		return fmt.Sprintf("thrashing_abort:%s (%s)", code, adv)
	}
	return "thrashing_abort:" + code
}

func (s *DeskCoordinatorSupervisor) handleDispatchRotDecision(ad *ActiveDispatch, ledger *coordinator.RunLedgerAccumulator, dec coordinator.RotDecision) {
	if s == nil || ad == nil || coordinator.IsPlanDispatch(ad.partKey) {
		return
	}
	ad.rotMu.Lock()
	if ad.stopRequested.Load() || ad.maxTimedOut.Load() || ad.rotActionInFlight || ad.rotAborted || ad.compactPending || ad.ledger != ledger {
		ad.rotMu.Unlock()
		return
	}
	ad.rotActionInFlight = true
	limit := s.maxAutoCompactionLimit()
	if dec.Level == coordinator.RotLevelCompact && ad.compactions < limit && ad.launchMeta != nil {
		ad.compactPending = true
		ad.compactDecision = dec
		ad.compactSnapshot = ledger.Snapshot()
		proc := ad.currentProc()
		ad.rotMu.Unlock()
		if ad.logStream != nil {
			ad.logStream.Append(coordinator.StreamStderr, fmt.Sprintf("context rot detected (%s); triggering auto-compaction (%d/%d)", firstNonEmptyString(dec.Code, "context_rot"), ad.compactions+1, limit))
		}
		if proc != nil {
			go func() { _ = proc.Stop(context.Background(), s.stopGrace) }()
		}
		return
	}
	ad.rotAborted = true
	ad.rotAbortDecision = dec
	if ad.telemetry != nil {
		ad.telemetry.rotAborted.Store(true)
		ad.telemetry.rotAbortCode.Store(firstNonEmptyString(dec.Code, "context_rot"))
	}
	proc := ad.currentProc()
	ad.rotMu.Unlock()
	if ad.logStream != nil {
		ad.logStream.Append(coordinator.StreamStderr, fmt.Sprintf("thrashing abort (%s); stopping process group", firstNonEmptyString(dec.Code, "context_rot")))
	}
	if proc != nil {
		go func() { _ = proc.Stop(context.Background(), s.stopGrace) }()
	}
}

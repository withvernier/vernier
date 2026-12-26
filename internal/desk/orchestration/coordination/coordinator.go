package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

const (
	coordinatorListLimit     = 64
	coordinatorRefreshWindow = 10 * time.Second
)

var errDispatchNotFound = coord.ErrDispatchNotFound

// coordinatorServices owns one lazy instance of each engine per project. Detach
// under mu and release it before cancellation, callbacks or waiting for workers.
type coordinatorServices struct {
	closing     bool
	mu          sync.Mutex
	coordinator *Engine
	chief       *ChiefEngine
	intake      *IntakeEngine
}

// CoordinatorDispatch is the API projection of a coordinator_dispatch row.
type CoordinatorDispatch = coordinator.Dispatch

type CoordinatorManualRun = coord.CoordinatorManualRun

// CoordinatorSupervisor executes and monitors approved dispatches.
type CoordinatorSupervisor = coord.Supervisor

type CoordinatorStatusResponse = coord.CoordinatorStatusResponse

type Engine struct {
	app        *Services
	mu         sync.RWMutex
	refreshMu  sync.Mutex
	configDir  string
	coordCfg   coordinator.CoordinatorConfig
	runnersCfg coordinator.RunnersConfig
	configErr  string
	lookPath   func(string) (string, error)
	supervisor CoordinatorSupervisor
	lastReport schedule.Report
	started    bool
	stopped    bool
	cancel     context.CancelFunc
	watcher       *coordinator.ConfigWatcher
	wg            sync.WaitGroup
	riverMu       sync.Mutex
	riverQueue    *pgops.RiverQueue
	attentionWake chan struct{}
}

func (a *Services) CoordinatorEngine() *Engine {
	services := &a.coordinatorServices
	services.mu.Lock()
	defer services.mu.Unlock()
	if services.coordinator != nil {
		return services.coordinator
	}
	c := &Engine{
		app: a, stopped: services.closing, coordCfg: coordinator.DefaultCoordinatorConfig(),
		runnersCfg: coordinator.DefaultRunnersConfig(), lookPath: exec.LookPath, attentionWake: make(chan struct{}, 1),
		lastReport: schedule.Report{Compatible: []schedule.Part{}, Waiting: []schedule.Waiting{}, Active: []schedule.Active{}},
	}
	services.coordinator = c
	return c
}

// SetCoordinatorSupervisor attaches the CLI agent supervisor (implemented by VRN-347).
func (a *Services) SetCoordinatorSupervisor(s CoordinatorSupervisor) {
	c := a.CoordinatorEngine()
	c.mu.Lock()
	c.supervisor = s
	c.mu.Unlock()
}

// SetCoordinatorConfigDir overrides the directory for coordinator.yaml and runners.yaml.
func (a *Services) SetCoordinatorConfigDir(dir string) {
	c := a.CoordinatorEngine()
	c.mu.Lock()
	c.configDir = strings.TrimSpace(dir)
	c.mu.Unlock()
	c.LoadConfigsFromDisk()
}

// SetCoordinatorLookPath overrides binary lookup for deterministic testing.
func (a *Services) SetCoordinatorLookPath(fn func(string) (string, error)) {
	c := a.CoordinatorEngine()
	c.mu.Lock()
	c.lookPath = fn
	c.mu.Unlock()
}

func (c *Engine) ResolvedConfigDir() string {
	c.mu.RLock()
	dir := c.configDir
	c.mu.RUnlock()
	if dir != "" {
		return dir
	}
	if envDir := strings.TrimSpace(os.Getenv("VRN_COORDINATOR_CONFIG_DIR")); envDir != "" {
		return envDir
	}
	if def, err := coordinator.DefaultConfigDir(); err == nil {
		return def
	}
	return c.app.AuthRoot
}

func (c *Engine) loadOptions() coordinator.LoadOptions {
	dir := c.ResolvedConfigDir()
	projCfg := ""
	if c.app.AuthRoot != "" && c.app.AuthRoot != dir {
		projCfg = filepath.Join(c.app.AuthRoot, coordinator.CoordinatorConfigFilename)
	}
	return coordinator.LoadOptions{ConfigDir: dir, ProjectKey: c.app.Project, ProjectConfigPath: projCfg}
}

func (c *Engine) LoadConfigsFromDisk() {
	opts := c.loadOptions()
	coordCfg, err1 := coordinator.LoadCoordinatorConfig(opts)
	runnersCfg, err2 := coordinator.LoadRunnersConfig(opts)
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []string
	if err1 != nil {
		errs = append(errs, err1.Error())
	} else {
		c.coordCfg = coordCfg
	}
	if err2 != nil {
		errs = append(errs, err2.Error())
	} else {
		c.runnersCfg = runnersCfg
	}
	c.configErr = strings.Join(errs, "; ")
}

func (c *Engine) Start() {
	c.mu.Lock()
	if c.started || c.stopped {
		c.mu.Unlock()
		return
	}
	c.started = true
	parent := c.app.WarmupCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	// Register workers before Stop can observe a started engine and wait.
	c.wg.Add(3)
	c.mu.Unlock()

	go func() {
		defer c.wg.Done()
		c.runAttentionRiver(ctx)
	}()
	c.LoadConfigsFromDisk()
	c.EnsureDefaultSupervisor()
	c.reconcileOrphanedDispatches(ctx)
	c.recoverOnStartup(ctx)
	if w, err := coordinator.NewConfigWatcher(c.loadOptions(), func(cc coordinator.CoordinatorConfig, rc coordinator.RunnersConfig) {
		c.mu.Lock()
		c.coordCfg, c.runnersCfg, c.configErr = cc, rc, ""
		c.mu.Unlock()
	}, func(err error) {
		c.mu.Lock()
		c.configErr = err.Error()
		c.mu.Unlock()
	}); err == nil {
		c.mu.Lock()
		c.watcher = w
		c.mu.Unlock()
	} else {
		pgops.LogNonFatalErr("coordinator.config_watcher_start", err)
	}

	evCh := make(chan StreamEvent, 32)
	broker := c.app.Subscribe
	go func() {
		defer c.wg.Done()
		defer close(evCh)
		pgops.LogNonFatalErr("coordinator.sse_subscribe", broker(ctx, sse.Subscription{
			Client: &CoordinatorSSEAdapter{Events: evCh},
			Topics: []string{c.app.OperatorTopic},
		}), context.Canceled, sse.ErrProviderClosed)
	}()
	go func() {
		defer c.wg.Done()
		c.runEventLoop(ctx, evCh)
		c.cleanupOnExit()
	}()
}

func (c *Engine) EnsureDefaultSupervisor() {
	if c.ResolveSupervisor() != nil {
		return
	}
	sup := newDeskCoordinatorSupervisor(c.app, c.ExecutionConfig(), WithSupervisorPort(c.app.ListenPort()))
	c.mu.Lock()
	if c.supervisor == nil {
		c.supervisor = sup
	}
	c.mu.Unlock()
}

func (c *Engine) cleanupOnExit() {
	c.mu.Lock()
	w, sup := c.watcher, c.supervisor
	c.watcher = nil
	c.mu.Unlock()
	if w != nil {
		pgops.LogNonFatalErr("coordinator.config_watcher_close", w.Close())
	}
	if stopper, ok := sup.(interface{ StopAll(context.Context) }); ok {
		shutCtx, cancel := context.WithTimeout(context.Background(), coordinatorRefreshWindow)
		stopper.StopAll(shutCtx)
		cancel()
	}
}

// StopCoordinator terminates the background SSE listener, config watcher, and supervised process groups.
func (a *Services) StopCoordinator() {
	services := &a.coordinatorServices
	services.mu.Lock()
	c := services.coordinator
	services.coordinator = nil
	services.mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	c.stopped = true
	cancel, w, started := c.cancel, c.watcher, c.started
	c.watcher = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if w != nil {
		pgops.LogNonFatalErr("coordinator.config_watcher_close", w.Close())
	}
	c.wg.Wait()
	if !started {
		c.cleanupOnExit()
	}
}

type CoordinatorSSEAdapter struct{ Events chan<- StreamEvent }

func (a *CoordinatorSSEAdapter) Send(m *sse.Message) error {
	if m == nil || m.Type.String() != "update" {
		return nil
	}
	var dataLines []string
	for line := range strings.SplitSeq(m.String(), "\n") {
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			dataLines = append(dataLines, payload)
		}
	}
	if len(dataLines) == 0 {
		return nil
	}
	var ev StreamEvent
	if err := json.Unmarshal([]byte(strings.Join(dataLines, "\n")), &ev); err != nil {
		pgops.LogNonFatalErr("coordinator.sse_unmarshal", err)
		return nil
	}
	select {
	case a.Events <- ev:
	default:
	}
	return nil
}

func (a *CoordinatorSSEAdapter) Flush() error { return nil }

func shouldCoordinatorReact(kind string) bool {
	return slices.Contains([]string{"decision", "git", "pair_finish", "pair_abort", "mail", "revision"}, kind)
}

func (c *Engine) runEventLoop(ctx context.Context, evCh <-chan StreamEvent) {
	runFleetRefreshLoop(ctx, evCh, c.Refresh)
}

func drainReactEvents(evCh <-chan StreamEvent, initial StreamEvent) StreamEvent {
	latest := initial
	for {
		select {
		case next, ok := <-evCh:
			if !ok {
				return latest
			}
			if shouldCoordinatorReact(next.Kind) {
				latest = next
			}
		default:
			return latest
		}
	}
}

// RefreshCoordinator synchronously re-evaluates the MWIS schedule and updates coordinator_dispatch.
func (a *Services) RefreshCoordinator(ctx context.Context, triggerKind string, triggerRev int64) (CoordinatorStatusResponse, error) {
	return a.CoordinatorEngine().Refresh(ctx, triggerKind, triggerRev)
}

func (c *Engine) Refresh(ctx context.Context, triggerKind string, _ int64) (CoordinatorStatusResponse, error) {
	c.signalAttentionRiver()
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if c.app.DB == nil {
		return CoordinatorStatusResponse{}, errors.New("база данных не инициализирована")
	}
	if triggerKind == fleetReconcileTrigger {
		ok, err := canReconcileFleet(ctx, dbgen.New(c.app.DB))
		if err != nil || !ok {
			return CoordinatorStatusResponse{}, err
		}
	}
	snap, report, err := c.BuildScheduleSnapshot(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}

	q := dbgen.New(c.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	taskByKey := make(map[string]schedule.Task, len(snap.Tasks))
	for _, t := range snap.Tasks {
		taskByKey[t.Key()] = t
	}
	compatible, err := collectDispatchCandidates(ctx, q, report.Compatible, snap.Tasks, taskByKey, c.app.Project)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	compatible, err = withoutReservedDispatches(ctx, q, snap, compatible)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	keepKeys := make([]string, 0, len(compatible))
	for _, p := range compatible {
		keepKeys = append(keepKeys, p.Task+":"+p.Part)
	}
	if err := q.CoordinatorDeleteStalePending(ctx, keepKeys); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	changed, err := c.Dispatcher().SyncCompatible(ctx, q, settings, compatible, taskByKey, triggerKind, snap.Rev)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	if changed {
		c.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator", Private: true})
	}
	return c.status(ctx, report.Active, true)
}

func (c *Engine) Status(ctx context.Context) (CoordinatorStatusResponse, error) {
	return c.status(ctx, nil, false)
}

func (c *Engine) status(ctx context.Context, preloadedActive []schedule.Active, usePreloaded bool) (CoordinatorStatusResponse, error) {
	q := dbgen.New(c.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	rows, err := q.CoordinatorListDispatches(ctx, coordinatorListLimit)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.status.get_desk_rev", revErr)
	c.mu.RLock()
	runnersCfg, lookPath, cfgErr := c.runnersCfg, c.lookPath, c.configErr
	waiting := slices.Clone(c.lastReport.Waiting)
	var fallbackActive []schedule.Active
	if !usePreloaded {
		fallbackActive = slices.Clone(c.lastReport.Active)
	}
	c.mu.RUnlock()
	if waiting == nil {
		waiting = []schedule.Waiting{}
	}
	reportActive := preloadedActive
	if !usePreloaded {
		reportActive = c.liveActiveRuns(ctx, fallbackActive)
	}
	if settings.DefaultProfile != "" {
		runnersCfg.DefaultProfile = settings.DefaultProfile
	}
	projectDir := ""
	if r, ok := c.app.Repos[c.app.Project]; ok {
		projectDir = r.Path
	}
	dispatches := make([]CoordinatorDispatch, 0, len(rows))
	var activeCount, readyCount, stalledCount int
	for _, r := range rows {
		d := MapDispatchRow(r)
		dispatches = append(dispatches, d)
		switch d.Status {
		case coordinator.DispatchPendingConfirm:
			readyCount++
		case coordinator.DispatchQueued, coordinator.DispatchRunning:
			activeCount++
		case coordinator.DispatchStalled:
			activeCount++
			stalledCount++
		}
	}
	manualRuns := BuildCoordinatorManualRuns(dispatches, reportActive)
	return CoordinatorStatusResponse{
		Mode: settings.Mode, MaxParallel: int(settings.MaxParallel), WaveBudget: int(settings.WaveBudget),
		WaveUsed: int(settings.WaveUsed), DefaultProfile: settings.DefaultProfile,
		PauseReason: settings.PauseReason, PausedByBreaker: settings.PausedByBreaker,
		Rev: rev, ActiveCount: activeCount, ReadyCount: readyCount, StalledCount: stalledCount,
		TotalActiveRuns: activeCount + len(manualRuns),
		Dispatches:      dispatches, ManualRuns: manualRuns, Waiting: waiting,
		Runners: coordinator.DetectRunners(runnersCfg, lookPath, projectDir), ConfigError: cfgErr,
	}, nil
}

func (c *Engine) liveActiveRuns(ctx context.Context, fallback []schedule.Active) []schedule.Active {
	if c.app == nil || c.app.DB == nil {
		return fallback
	}
	var rawState json.RawMessage
	if err := c.app.DB.QueryRow(ctx, c.app.StateQuery).Scan(&rawState); err != nil {
		pgops.LogNonFatalErr("coordinator.status.read_state", err)
		return fallback
	}
	snap, err := schedule.DecodeSnapshotWithPrefix(rawState, nil, effectiveTaskPrefix(c.app))
	if err != nil {
		pgops.LogNonFatalErr("coordinator.status.decode_state", err)
		return fallback
	}
	active, _, _, _ := schedule.CollectActiveRuns(snap.Tasks)
	c.mu.Lock()
	c.lastReport.Active = active
	c.mu.Unlock()
	return active
}

func BuildCoordinatorManualRuns(dispatches []CoordinatorDispatch, reportActive []schedule.Active) []CoordinatorManualRun {
	seenKey := make(map[string]bool, len(dispatches))
	seenRunID := make(map[int64]bool, len(dispatches))
	for _, d := range dispatches {
		switch d.Status {
		case coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
			seenKey[d.TaskKey+":"+d.PartKey] = true
			if d.WorkRunID > 0 {
				seenRunID[d.WorkRunID] = true
			}
		}
	}
	manual := make([]CoordinatorManualRun, 0, len(reportActive))
	for _, r := range reportActive {
		key := r.Task + ":" + r.Part
		if seenKey[key] || (r.Run > 0 && seenRunID[r.Run]) {
			continue
		}
		manual = append(manual, CoordinatorManualRun{
			RunID:   r.Run,
			TaskKey: r.Task,
			PartKey: r.Part,
			Title:   r.Title,
			Holder:  r.Holder,
			Branch:  r.Branch,
		})
		seenKey[key] = true
		if r.Run > 0 {
			seenRunID[r.Run] = true
		}
	}
	return manual
}

func (c *Engine) ResolveSupervisor() CoordinatorSupervisor {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.supervisor
}

// Snapshot the selected runners and supervisor together. Retry limits are
// read at the time of each check, so a config reload takes effect promptly.
func (c *Engine) Dispatcher() coord.Dispatcher {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return coord.Dispatcher{
		Runners:    c.runnersCfg,
		Supervisor: c.supervisor,
		Runtime:    engineDispatchRuntime{engine: c, lookPath: c.lookPath},
	}
}

func MapDispatchRow(row dbgen.CoordinatorDispatch) CoordinatorDispatch {
	return coord.MapDispatchRow(row, pgops.LogNonFatalErr)
}

func (c *Engine) ExecutionConfig() coordinator.CoordinatorConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.coordCfg
}

func (c *Engine) applyTaskPriorities(snap *schedule.Snapshot) {
	coord.ApplyPriorities(snap, c.ExecutionConfig().TaskPriorities)
}

func (c *Engine) AnnotateTaskPriorities(raw json.RawMessage) (json.RawMessage, error) {
	return coord.AnnotatePriorities(raw, c.ExecutionConfig().TaskPriorities)
}

func SynchronousIntakeJobBudget(operationTimeout time.Duration) time.Duration {
	return max(longRunningWriteTimeout, coord.IntakeJobBudget(operationTimeout))
}

func (c *Engine) SetConfig(cfg coordinator.CoordinatorConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coordCfg = cfg
}

func (c *Engine) SetRunnerProfile(id string, profile coordinator.RunnerProfile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	profiles := maps.Clone(c.runnersCfg.Profiles)
	if profiles == nil {
		profiles = make(map[string]coordinator.RunnerProfile)
	}
	profiles[id] = profile
	c.runnersCfg.Profiles = profiles
}
func (c *Engine) Stopped() bool { c.mu.RLock(); defer c.mu.RUnlock(); return c.stopped }

// CachedScheduleWaiting returns a shallow copy of the last computed waiting entries.
func (c *Engine) CachedScheduleWaiting() []schedule.Waiting {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Clone(c.lastReport.Waiting)
}

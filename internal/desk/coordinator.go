package desk

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const (
	coordinatorListLimit     = 64
	coordinatorRefreshWindow = 10 * time.Second
)

var (
	errDispatchNotFound = errors.New("запуск координатора не найден")
	appCoordinators     sync.Map // map[*App]*deskCoordinator
)

// CoordinatorDispatch is the API projection of a coordinator_dispatch row.
type CoordinatorDispatch = coordinator.Dispatch

// CoordinatorManualRun represents an active work_run started outside the coordinator.
type CoordinatorManualRun struct {
	RunID     int64      `json:"run_id"`
	TaskKey   string     `json:"task_key"`
	PartKey   string     `json:"part_key,omitempty"`
	Title     string     `json:"title,omitempty"`
	Holder    string     `json:"holder,omitempty"`
	Branch    string     `json:"branch,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// CoordinatorSupervisor executes and monitors approved dispatches (implemented in VRN-347).
type CoordinatorSupervisor interface {
	StartDispatch(ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile) error
	StopDispatch(ctx context.Context, dispatchID int64) error
	ReadLogTail(dispatchID int64, maxLines int) (string, error)
}

// CoordinatorStatusResponse is returned by GET /api/coordinator/status.
type CoordinatorStatusResponse struct {
	Mode            string                       `json:"mode"`
	MaxParallel     int                          `json:"max_parallel"`
	WaveBudget      int                          `json:"wave_budget"`
	WaveUsed        int                          `json:"wave_used"`
	DefaultProfile  string                       `json:"default_profile,omitempty"`
	PauseReason     string                       `json:"pause_reason,omitempty"`
	PausedByBreaker bool                         `json:"paused_by_breaker"`
	Rev             int64                        `json:"rev"`
	ActiveCount     int                          `json:"active_count"`
	ReadyCount      int                          `json:"ready_count"`
	StalledCount    int                          `json:"stalled_count"`
	TotalActiveRuns int                          `json:"total_active_runs"`
	Dispatches      []CoordinatorDispatch        `json:"dispatches"`
	ManualRuns      []CoordinatorManualRun       `json:"manual_runs"`
	Waiting         []schedule.Waiting           `json:"waiting"`
	Runners         []coordinator.DetectedRunner `json:"runners"`
	ConfigError     string                       `json:"config_error,omitempty"`
}

type deskCoordinator struct {
	app        *App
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
	cancel     context.CancelFunc
	watcher    *coordinator.ConfigWatcher
	wg         sync.WaitGroup
}

func (a *App) coordinatorEngine() *deskCoordinator {
	if v, ok := appCoordinators.Load(a); ok {
		return v.(*deskCoordinator)
	}
	c := &deskCoordinator{
		app: a, coordCfg: coordinator.DefaultCoordinatorConfig(),
		runnersCfg: coordinator.DefaultRunnersConfig(), lookPath: exec.LookPath,
		lastReport: schedule.Report{Compatible: []schedule.Part{}, Waiting: []schedule.Waiting{}, Active: []schedule.Active{}},
	}
	actual, _ := appCoordinators.LoadOrStore(a, c)
	return actual.(*deskCoordinator)
}

// SetCoordinatorSupervisor attaches the CLI agent supervisor (implemented by VRN-347).
func (a *App) SetCoordinatorSupervisor(s CoordinatorSupervisor) {
	c := a.coordinatorEngine()
	c.mu.Lock()
	c.supervisor = s
	c.mu.Unlock()
}

// SetCoordinatorConfigDir overrides the directory for coordinator.yaml and runners.yaml.
func (a *App) SetCoordinatorConfigDir(dir string) {
	c := a.coordinatorEngine()
	c.mu.Lock()
	c.configDir = strings.TrimSpace(dir)
	c.mu.Unlock()
	c.loadConfigsFromDisk()
}

// SetCoordinatorLookPath overrides binary lookup for deterministic testing.
func (a *App) SetCoordinatorLookPath(fn func(string) (string, error)) {
	c := a.coordinatorEngine()
	c.mu.Lock()
	c.lookPath = fn
	c.mu.Unlock()
}

func (c *deskCoordinator) resolvedConfigDir() string {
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
	return c.app.authRoot
}

func (c *deskCoordinator) loadOptions() coordinator.LoadOptions {
	dir := c.resolvedConfigDir()
	projCfg := ""
	if c.app.authRoot != "" && c.app.authRoot != dir {
		projCfg = filepath.Join(c.app.authRoot, coordinator.CoordinatorConfigFilename)
	}
	return coordinator.LoadOptions{ConfigDir: dir, ProjectKey: c.app.project, ProjectConfigPath: projCfg}
}

func (c *deskCoordinator) loadConfigsFromDisk() {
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

func (c *deskCoordinator) start() {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	parent := c.app.warmupCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	c.mu.Unlock()

	c.loadConfigsFromDisk()
	c.ensureDefaultSupervisor()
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
		logNonFatalErr("coordinator.config_watcher_start", err)
	}

	evCh := make(chan StreamEvent, 32)
	broker := c.app.ensureBroker()
	c.wg.Add(2)
	go func() {
		defer c.wg.Done()
		defer close(evCh)
		logNonFatalErr("coordinator.sse_subscribe", broker.joe.Subscribe(ctx, sse.Subscription{
			Client: &coordinatorSSEAdapter{ch: evCh},
			Topics: []string{sseTopicOperator},
		}), context.Canceled, sse.ErrProviderClosed)
	}()
	go func() {
		defer c.wg.Done()
		c.runEventLoop(ctx, evCh)
		c.cleanupOnExit()
	}()
}

func (c *deskCoordinator) ensureDefaultSupervisor() {
	if c.resolveSupervisor() != nil {
		return
	}
	sup := NewDeskCoordinatorSupervisor(c.app, WithSupervisorPort(c.app.ListenPort()))
	c.mu.Lock()
	if c.supervisor == nil {
		c.supervisor = sup
	}
	c.mu.Unlock()
}

func (c *deskCoordinator) cleanupOnExit() {
	c.mu.Lock()
	w, sup := c.watcher, c.supervisor
	c.watcher = nil
	c.mu.Unlock()
	if w != nil {
		logNonFatalErr("coordinator.config_watcher_close", w.Close())
	}
	if stopper, ok := sup.(interface{ StopAll(context.Context) }); ok {
		shutCtx, cancel := context.WithTimeout(context.Background(), coordinatorRefreshWindow)
		stopper.StopAll(shutCtx)
		cancel()
	}
}

// StopCoordinator terminates the background SSE listener, config watcher, and supervised process groups.
func (a *App) StopCoordinator() {
	v, ok := appCoordinators.LoadAndDelete(a)
	if !ok {
		return
	}
	c := v.(*deskCoordinator)
	c.mu.Lock()
	cancel, w, started := c.cancel, c.watcher, c.started
	c.watcher = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if w != nil {
		logNonFatalErr("coordinator.config_watcher_close", w.Close())
	}
	c.wg.Wait()
	if !started {
		c.cleanupOnExit()
	}
}

type coordinatorSSEAdapter struct{ ch chan<- StreamEvent }

func (a *coordinatorSSEAdapter) Send(m *sse.Message) error {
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
		logNonFatalErr("coordinator.sse_unmarshal", err)
		return nil
	}
	select {
	case a.ch <- ev:
	default:
	}
	return nil
}

func (a *coordinatorSSEAdapter) Flush() error { return nil }

func shouldCoordinatorReact(kind string) bool {
	return slices.Contains([]string{"decision", "git", "pair_finish", "pair_abort", "mail", "revision"}, kind)
}

func (c *deskCoordinator) runEventLoop(ctx context.Context, evCh <-chan StreamEvent) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-evCh:
			if !ok {
				return
			}
			if !shouldCoordinatorReact(ev.Kind) {
				continue
			}
			latest := drainReactEvents(evCh, ev)
			rCtx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
			_, err := c.Refresh(rCtx, latest.Kind, latest.Rev)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("coordinator refresh error (%s rev=%d): %v", latest.Kind, latest.Rev, err)
			}
		}
	}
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
func (a *App) RefreshCoordinator(ctx context.Context, triggerKind string, triggerRev int64) (CoordinatorStatusResponse, error) {
	return a.coordinatorEngine().Refresh(ctx, triggerKind, triggerRev)
}

func (c *deskCoordinator) Refresh(ctx context.Context, triggerKind string, _ int64) (CoordinatorStatusResponse, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if c.app.db == nil {
		return CoordinatorStatusResponse{}, errors.New("база данных не инициализирована")
	}
	snap, report, err := c.buildScheduleSnapshot(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}

	q := dbgen.New(c.app.db)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	keepKeys := make([]string, 0, len(report.Compatible))
	for _, p := range report.Compatible {
		keepKeys = append(keepKeys, p.Task+":"+p.Part)
	}
	if err := q.CoordinatorDeleteStalePending(ctx, keepKeys); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	taskByKey := make(map[string]schedule.Task, len(snap.Tasks))
	for _, t := range snap.Tasks {
		taskByKey[t.Key()] = t
	}
	changed, err := c.syncCompatibleDispatches(ctx, q, settings, report.Compatible, taskByKey, triggerKind, snap.Rev)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	if changed {
		c.app.publishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator", Private: true})
	}
	return c.Status(ctx)
}

func (c *deskCoordinator) Status(ctx context.Context) (CoordinatorStatusResponse, error) {
	q := dbgen.New(c.app.db)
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
	logNonFatalErr("coordinator.status.get_desk_rev", revErr)
	c.mu.RLock()
	runnersCfg, lookPath, cfgErr := c.runnersCfg, c.lookPath, c.configErr
	waiting := slices.Clone(c.lastReport.Waiting)
	fallbackActive := slices.Clone(c.lastReport.Active)
	c.mu.RUnlock()
	if waiting == nil {
		waiting = []schedule.Waiting{}
	}
	reportActive := c.liveActiveRuns(ctx, fallbackActive)
	if settings.DefaultProfile != "" {
		runnersCfg.DefaultProfile = settings.DefaultProfile
	}
	projectDir := ""
	if r, ok := c.app.repos[c.app.project]; ok {
		projectDir = r.Path
	}
	dispatches := make([]CoordinatorDispatch, 0, len(rows))
	var activeCount, readyCount, stalledCount int
	for _, r := range rows {
		d := mapDispatchRow(r)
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
	manualRuns := buildCoordinatorManualRuns(dispatches, reportActive)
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

func (c *deskCoordinator) liveActiveRuns(ctx context.Context, fallback []schedule.Active) []schedule.Active {
	if c.app == nil || c.app.db == nil {
		return fallback
	}
	var rawState json.RawMessage
	if err := c.app.db.QueryRow(ctx, stateQuery).Scan(&rawState); err != nil {
		logNonFatalErr("coordinator.status.read_state", err)
		return fallback
	}
	snap, err := schedule.DecodeSnapshot(rawState, nil)
	if err != nil {
		logNonFatalErr("coordinator.status.decode_state", err)
		return fallback
	}
	active, _, _, _ := schedule.CollectActiveRuns(snap.Tasks)
	c.mu.Lock()
	c.lastReport.Active = active
	c.mu.Unlock()
	return active
}

func buildCoordinatorManualRuns(dispatches []CoordinatorDispatch, reportActive []schedule.Active) []CoordinatorManualRun {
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

func (c *deskCoordinator) resolveSupervisor() CoordinatorSupervisor {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.supervisor
}

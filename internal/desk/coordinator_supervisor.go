package desk

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

const (
	coordActivityTouchThrottle = 2 * time.Second
	coordDBOpTimeout           = 5 * time.Second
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

// DeskCoordinatorSupervisor manages real CLI agent processes, worktrees, logs, watchdogs, and circuit breaker.
type DeskCoordinatorSupervisor struct {
	app                                  *App
	port, logDir                         string
	stopGrace, overrideIdle, overrideMax time.Duration
	fastFailWindow                       time.Duration
	breakerLimit                         int
	breakerWindow                        time.Duration
	mu                                   sync.Mutex
	active                               map[int64]*activeDispatch
	logs                                 *coordinatorLogStore
	telemetry                            *supervisorTelemetryRegistry
	breaker                              *coordinator.FailFastBreaker
	pausedByBreaker                      atomic.Bool
}

// NewDeskCoordinatorSupervisor creates a concrete CoordinatorSupervisor backed by App and PostgreSQL.
func NewDeskCoordinatorSupervisor(app *App, opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
	coord := app.coordinatorEngine()
	coord.mu.RLock()
	coordCfg := coord.coordCfg
	coord.mu.RUnlock()

	s := &DeskCoordinatorSupervisor{app: app, port: "8791", stopGrace: coordinator.DefaultStopGrace, active: make(map[int64]*activeDispatch)}
	if app.authRoot != "" {
		s.logDir = filepath.Join(app.authRoot, "coordinator-logs")
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.logs = newCoordinatorLogStore(s.logDir, coordCfg.LogMaxBytes, func(id int64) { s.publishCoordinatorEvent("coordinator_log", id) })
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

// AttachCoordinatorSupervisor constructs and attaches a concrete DeskCoordinatorSupervisor to App.
func (a *App) AttachCoordinatorSupervisor(opts ...CoordinatorSupervisorOption) *DeskCoordinatorSupervisor {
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

func (s *DeskCoordinatorSupervisor) checkOrSyncBreaker(ctx context.Context, q *dbgen.Queries) error {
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
	if s.app == nil || s.app.db == nil {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	fn(dbCtx, dbgen.New(s.app.db))
}

// StartDispatch prepares an isolated worktree and starts a supervised agent.
func (s *DeskCoordinatorSupervisor) StartDispatch(ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile) error {
	launch, err := s.prepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		return err
	}
	baseRef := resolveDispatchBaseRef(d, launch.repo.Branch)
	wtPath, branch, baseSHA, err := createCoordinatorWorktree(ctx, launch.repo, d.TaskKey, d.PartKey, d.ProfileID, baseRef)
	if err != nil {
		s.breaker.RecordFailure(err)
		return err
	}
	if pathsTouchWebUI(d.Paths) {
		provisionWorktreeNodeModules(ctx, launch.repo.Path, wtPath)
	}
	launch.spec.wtPath, launch.spec.branch, launch.spec.baseSHA = wtPath, branch, baseSHA
	return s.registerAndLaunchDispatch(ctx, launch, nil, func(workRunID int64, holder string) (string, error) {
		return s.buildPrompt(ctx, launch.q, d, launch.spec.taskID, workRunID, holder, wtPath, branch, baseRef)
	})
}

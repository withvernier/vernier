package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/sony/gobreaker/v2"

	"vernier/pkg/pluginapi"
)

// DaemonState represents the lifecycle state of a supervised long-lived plugin daemon.
type DaemonState string

const (
	DaemonStateStopped      DaemonState = "stopped"
	DaemonStateStarting     DaemonState = "starting"
	DaemonStateReady        DaemonState = "ready"
	DaemonStateDegradedOpen DaemonState = "degraded_open"

	defaultDaemonHealthInterval    = 15 * time.Second
	defaultDaemonHealthTimeout     = 5 * time.Second
	defaultDaemonMaxHealthFailures = 3
	defaultDaemonMinBackoff        = 1 * time.Second
	defaultDaemonMaxBackoff        = 60 * time.Second
	defaultDaemonHealthyReset      = 30 * time.Second
	defaultDaemonBreakerThreshold  = 5
	defaultDaemonBreakerInterval   = 2 * time.Minute
	defaultDaemonBreakerCooldown   = 60 * time.Second
	defaultDaemonBreakerName       = "plugin-daemon"
)

var (
	// ErrDaemonStopped indicates the daemon is not running or has been stopped.
	ErrDaemonStopped = errors.New("plugins: daemon stopped")
	// ErrDaemonUnavailable indicates the daemon currently has no healthy active worker.
	ErrDaemonUnavailable = errors.New("plugins: daemon worker unavailable")
	// ErrCircuitOpen indicates the daemon circuit breaker is open (degraded_open).
	ErrCircuitOpen = errors.New("plugins: daemon circuit breaker open")
)

// DaemonConfig configures supervision, health probing, backoff, and circuit breaking.
type DaemonConfig struct {
	HealthInterval               time.Duration
	HealthTimeout                time.Duration
	MaxConsecutiveHealthFailures int
	MinBackoff                   time.Duration
	MaxBackoff                   time.Duration
	HealthyResetAfter            time.Duration
	BreakerName                  string
	BreakerFailureThreshold      uint32
	BreakerInterval              time.Duration
	BreakerCooldown              time.Duration
	ShutdownGrace                time.Duration
	Spawn                        func(ctx context.Context) (*managedWorker, error)
	OnStateChange                func(state DaemonState, reason string)
}

// Daemon supervises a long-lived plugin worker with periodic Health probes,
// exponential jitter backoff restarts, and a sony/gobreaker/v2 circuit breaker.
type Daemon struct {
	cfg DaemonConfig
	cb  *gobreaker.CircuitBreaker[struct{}]

	mu          sync.Mutex
	started     bool
	stopped     bool
	state       DaemonState
	lastErr     string
	worker      *managedWorker
	lastSandbox SandboxMode
	lifeCtx     context.Context
	lifeCancel  context.CancelFunc
	done        chan struct{}
	firstDone   chan struct{}
	firstOnce   sync.Once
	restartCh   chan struct{}
}

// NewDaemon creates a Daemon in DaemonStateStopped without launching any process.
func NewDaemon(cfg DaemonConfig) (*Daemon, error) {
	if cfg.Spawn == nil {
		return nil, errors.New("plugins daemon: Spawn callback is required")
	}
	cfg.HealthInterval = cmp.Or(max(cfg.HealthInterval, 0), defaultDaemonHealthInterval)
	cfg.HealthTimeout = cmp.Or(max(cfg.HealthTimeout, 0), defaultDaemonHealthTimeout)
	cfg.MaxConsecutiveHealthFailures = cmp.Or(max(cfg.MaxConsecutiveHealthFailures, 0), defaultDaemonMaxHealthFailures)
	cfg.MinBackoff = cmp.Or(max(cfg.MinBackoff, 0), defaultDaemonMinBackoff)
	cfg.MaxBackoff = max(cmp.Or(max(cfg.MaxBackoff, 0), defaultDaemonMaxBackoff), cfg.MinBackoff)
	cfg.HealthyResetAfter = cmp.Or(max(cfg.HealthyResetAfter, 0), defaultDaemonHealthyReset)
	cfg.BreakerName = cmp.Or(strings.TrimSpace(cfg.BreakerName), defaultDaemonBreakerName)
	cfg.BreakerFailureThreshold = cmp.Or(cfg.BreakerFailureThreshold, uint32(defaultDaemonBreakerThreshold))
	cfg.BreakerInterval = cmp.Or(max(cfg.BreakerInterval, 0), defaultDaemonBreakerInterval)
	cfg.BreakerCooldown = cmp.Or(max(cfg.BreakerCooldown, 0), defaultDaemonBreakerCooldown)
	cfg.ShutdownGrace = cmp.Or(max(cfg.ShutdownGrace, 0), DefaultShutdownGrace)

	d := &Daemon{cfg: cfg, state: DaemonStateStopped, restartCh: make(chan struct{}, 1)}
	threshold := cfg.BreakerFailureThreshold
	d.cb = gobreaker.NewCircuitBreaker[struct{}](gobreaker.Settings{
		Name:        cfg.BreakerName,
		MaxRequests: 1,
		Interval:    cfg.BreakerInterval,
		Timeout:     cfg.BreakerCooldown,
		ReadyToTrip: func(counts gobreaker.Counts) bool { return counts.ConsecutiveFailures >= threshold },
		OnStateChange: func(_ string, _ gobreaker.State, to gobreaker.State) {
			switch to {
			case gobreaker.StateOpen:
				d.setState(DaemonStateDegradedOpen, "circuit breaker tripped open")
			case gobreaker.StateClosed:
				if d.currentWorker() != nil {
					d.setState(DaemonStateReady, "circuit breaker recovered")
				}
			}
		},
	})
	return d, nil
}

// Start launches the supervision goroutine idempotently and waits for the first
// spawn attempt to finish (or ctx cancellation).
func (d *Daemon) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return ErrDaemonStopped
	}
	if !d.started {
		d.started = true
		d.lifeCtx, d.lifeCancel = context.WithCancel(context.Background())
		d.done = make(chan struct{})
		d.firstDone = make(chan struct{})
		go d.superviseLoop()
	}
	firstDone := d.firstDone
	d.mu.Unlock()

	select {
	case <-firstDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Call routes a JSON-RPC invocation through the circuit breaker to the active worker.
func (d *Daemon) Call(ctx context.Context, method string, params any, out any) error {
	return d.WithWorker(ctx, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, method, params, out)
	})
}

// WithWorker executes fn against the active daemon worker through the circuit breaker.
func (d *Daemon) WithWorker(ctx context.Context, fn func(ctx context.Context, w *managedWorker) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.checkRunning(); err != nil {
		return err
	}
	_, err := d.cb.Execute(func() (struct{}, error) {
		w := d.currentWorker()
		if w == nil || w.exited() {
			return struct{}{}, ErrDaemonUnavailable
		}
		callErr := fn(ctx, w)
		if callErr != nil {
			d.setLastError(callErr)
			if w.exited() || errors.Is(callErr, ErrTransportClosed) || errors.Is(callErr, ErrProtocol) {
				d.triggerRestart()
			}
			return struct{}{}, callErr
		}
		return struct{}{}, nil
	})
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		return fmt.Errorf("%w: %w", ErrCircuitOpen, err)
	}
	return err
}

// Stop cleanly terminates the supervision goroutine and any running worker process group.
func (d *Daemon) Stop(ctx context.Context) error {
	d.mu.Lock()
	d.stopped = true
	cancel, done, started := d.lifeCancel, d.done, d.started
	d.mu.Unlock()

	if !started {
		d.setState(DaemonStateStopped, "stopped")
		return nil
	}
	if cancel != nil {
		cancel()
	}
	if ctx == nil || ctx.Done() == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		<-done
		return ctx.Err()
	}
}

// State returns the current DaemonState.
func (d *Daemon) State() DaemonState { d.mu.Lock(); defer d.mu.Unlock(); return d.state }

// BreakerState returns the underlying gobreaker state.
func (d *Daemon) BreakerState() gobreaker.State { return d.cb.State() }

// ActivePID returns the PID of the currently supervised worker, or 0 if none.
func (d *Daemon) ActivePID() int {
	if w := d.currentWorker(); w != nil && !w.exited() {
		return w.pid()
	}
	return 0
}

// SandboxMode returns the active or last observed OS sandbox mode.
func (d *Daemon) SandboxMode() SandboxMode {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.worker != nil {
		return d.worker.sandboxMode()
	}
	return d.lastSandbox
}

// LastError returns the most recent daemon error message.
func (d *Daemon) LastError() string { d.mu.Lock(); defer d.mu.Unlock(); return d.lastErr }

func (d *Daemon) superviseLoop() {
	defer close(d.done)
	defer d.markFirstDone()
	defer d.setState(DaemonStateStopped, "daemon stopped")

	backoff := d.cfg.MinBackoff
	for d.lifeCtx.Err() == nil {
		if d.cb.State() != gobreaker.StateOpen {
			d.setState(DaemonStateStarting, "spawning daemon worker")
		}
		w, err := d.spawnOnce()
		d.markFirstDone()
		if err != nil {
			if d.lifeCtx.Err() != nil {
				return
			}
			d.recordFailure(err)
			if !d.sleepBackoff(backoff) {
				return
			}
			backoff = min(backoff*2, d.cfg.MaxBackoff)
			continue
		}

		startedAt := time.Now()
		d.setWorker(w)
		if d.cb.State() != gobreaker.StateOpen {
			d.setState(DaemonStateReady, "daemon worker ready")
		}
		crashed, errReason := d.monitorWorker(w, startedAt, &backoff)
		d.clearWorker(w)
		_ = w.shutdown(context.Background(), d.cfg.ShutdownGrace)

		if d.lifeCtx.Err() != nil {
			return
		}
		if crashed {
			d.recordFailure(errReason)
		}
		if time.Since(startedAt) >= d.cfg.HealthyResetAfter {
			backoff = d.cfg.MinBackoff
		}
		if !d.sleepBackoff(backoff) {
			return
		}
		backoff = min(backoff*2, d.cfg.MaxBackoff)
	}
}

func (d *Daemon) spawnOnce() (*managedWorker, error) {
	w, err := d.cfg.Spawn(d.lifeCtx)
	if err != nil {
		return nil, err
	}
	if w == nil || w.client == nil {
		if w != nil {
			_ = w.shutdown(context.Background(), d.cfg.ShutdownGrace)
		}
		return nil, errors.New("plugins daemon: Spawn returned nil worker")
	}
	return w, nil
}

func (d *Daemon) monitorWorker(w *managedWorker, startedAt time.Time, backoff *time.Duration) (bool, error) {
	ticker := time.NewTicker(d.cfg.HealthInterval)
	defer ticker.Stop()

	var procDone <-chan struct{}
	if w.proc != nil {
		procDone = w.proc.Done()
	}
	consecutiveFailures := 0
	for {
		select {
		case <-d.lifeCtx.Done():
			return false, nil
		case <-d.restartCh:
			return false, nil
		case <-w.client.Done():
			return true, errors.New("plugins daemon: worker transport closed unexpectedly")
		case <-procDone:
			return true, fmt.Errorf("plugins daemon: worker process exited: %v", w.proc.WaitErr())
		case <-ticker.C:
			if err := d.probeHealth(w); err != nil {
				consecutiveFailures++
				d.recordFailure(err)
				if consecutiveFailures >= d.cfg.MaxConsecutiveHealthFailures {
					return false, err
				}
				continue
			}
			consecutiveFailures = 0
			if time.Since(startedAt) >= d.cfg.HealthyResetAfter {
				*backoff = d.cfg.MinBackoff
			}
		}
	}
}

func (d *Daemon) probeHealth(w *managedWorker) error {
	hCtx, cancel := context.WithTimeout(d.lifeCtx, d.cfg.HealthTimeout)
	defer cancel()

	runProbe := func() error {
		res, err := w.client.Health(hCtx)
		if err != nil {
			return fmt.Errorf("health rpc failed: %w", err)
		}
		if res.Status == pluginapi.HealthStatusUnhealthy {
			return fmt.Errorf("health status unhealthy: %s", strings.TrimSpace(res.Message))
		}
		return nil
	}
	if d.cb.State() == gobreaker.StateHalfOpen {
		_, err := d.cb.Execute(func() (struct{}, error) { return struct{}{}, runProbe() })
		return err
	}
	return runProbe()
}

func (d *Daemon) recordFailure(err error) {
	if err == nil {
		err = ErrDaemonUnavailable
	}
	d.setLastError(err)
	_, _ = d.cb.Execute(func() (struct{}, error) { return struct{}{}, err })
}

func (d *Daemon) sleepBackoff(base time.Duration) bool {
	timer := time.NewTimer(jitteredBackoff(base, d.cfg.MinBackoff, d.cfg.MaxBackoff))
	defer timer.Stop()
	select {
	case <-d.lifeCtx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func jitteredBackoff(base, minB, maxB time.Duration) time.Duration {
	d := max(minB, min(base, maxB))
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

func (d *Daemon) checkRunning() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped || !d.started {
		return ErrDaemonStopped
	}
	return nil
}

func (d *Daemon) currentWorker() *managedWorker { d.mu.Lock(); defer d.mu.Unlock(); return d.worker }
func (d *Daemon) setWorker(w *managedWorker) {
	d.mu.Lock()
	d.worker = w
	if w != nil {
		d.lastSandbox = w.sandboxMode()
	}
	d.mu.Unlock()
}
func (d *Daemon) clearWorker(w *managedWorker) {
	d.mu.Lock()
	if d.worker == w {
		d.worker = nil
	}
	d.mu.Unlock()
}
func (d *Daemon) setLastError(err error) {
	d.mu.Lock()
	d.lastErr = ""
	if err != nil {
		d.lastErr = strings.TrimSpace(err.Error())
	}
	d.mu.Unlock()
}
func (d *Daemon) setState(next DaemonState, reason string) {
	d.mu.Lock()
	changed, cb := d.state != next, d.cfg.OnStateChange
	d.state = next
	d.mu.Unlock()
	if changed && cb != nil {
		cb(next, reason)
	}
}
func (d *Daemon) markFirstDone() {
	d.firstOnce.Do(func() {
		if d.firstDone != nil {
			close(d.firstDone)
		}
	})
}
func (d *Daemon) triggerRestart() {
	select {
	case d.restartCh <- struct{}{}:
	default:
	}
}

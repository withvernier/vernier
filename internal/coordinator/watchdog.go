package coordinator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sony/gobreaker/v2"
)

const (
	minWatchdogTick = 10 * time.Millisecond
	maxWatchdogTick = 1 * time.Second
)

// ResolveTimeouts resolves effective idle_timeout and max_runtime for a profile over coordinator defaults.
func ResolveTimeouts(coordCfg CoordinatorConfig, profile RunnerProfile) (idleTimeout, maxDuration time.Duration) {
	idleRaw := firstNonEmpty(profile.IdleTimeout, coordCfg.IdleTimeout, DefaultIdleTimeout)
	maxRaw := firstNonEmpty(profile.MaxRuntime, coordCfg.MaxRuntime, DefaultMaxRuntime)

	idleTimeout, err := time.ParseDuration(idleRaw)
	if err != nil || idleTimeout <= 0 {
		idleTimeout = 5 * time.Minute
	}
	maxDuration, err = time.ParseDuration(maxRaw)
	if err != nil || maxDuration <= 0 {
		maxDuration = 45 * time.Minute
	}
	return idleTimeout, maxDuration
}

// WatchdogConfig configures idle-output detection and hard wall-clock duration limits for one run.
type WatchdogConfig struct {
	IdleTimeout   time.Duration
	MaxDuration   time.Duration
	CheckInterval time.Duration
	Now           func() time.Time
	OnStalled     func(idleFor time.Duration)
	OnResumed     func()
	OnMaxDuration func(elapsed time.Duration)
}

// RunWatchdog monitors a running dispatch for output stalls and max active runtime
// using monotonic elapsed ticks resilient to NTP jumps and macOS lid sleep.
type RunWatchdog struct {
	cfg       WatchdogConfig
	startedAt time.Time

	elapsedNs        atomic.Int64
	lastActivityNs   atomic.Int64
	lastActivityWall atomic.Int64
	stalled          atomic.Bool
	maxFired         atomic.Bool

	mu         sync.Mutex
	lastTickAt time.Time
	cancel     context.CancelFunc
	done       chan struct{}
	started    bool
}

// NewRunWatchdog creates a new idle and max-duration watchdog initialized at current time.
func NewRunWatchdog(cfg WatchdogConfig) *RunWatchdog {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	now := cfg.Now()
	w := &RunWatchdog{
		cfg:        cfg,
		startedAt:  now,
		lastTickAt: now,
	}
	w.lastActivityWall.Store(now.UTC().UnixNano())
	return w
}

// Start launches the watchdog polling loop until Stop or ctx cancellation.
func (w *RunWatchdog) Start(ctx context.Context) {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.done = make(chan struct{})
	w.started = true
	w.mu.Unlock()

	tick := w.resolveTick()
	go w.loop(runCtx, tick)
}

func (w *RunWatchdog) resolveTick() time.Duration {
	if w.cfg.CheckInterval > 0 {
		return w.cfg.CheckInterval
	}
	ref := w.cfg.IdleTimeout
	if ref <= 0 || (w.cfg.MaxDuration > 0 && w.cfg.MaxDuration < ref) {
		ref = w.cfg.MaxDuration
	}
	if ref <= 0 {
		return maxWatchdogTick
	}
	tick := ref / 4
	if tick < minWatchdogTick {
		return minWatchdogTick
	}
	if tick > maxWatchdogTick {
		return maxWatchdogTick
	}
	return tick
}

func (w *RunWatchdog) loop(ctx context.Context, tick time.Duration) {
	defer close(w.done)
	w.mu.Lock()
	w.lastTickAt = w.cfg.Now()
	w.mu.Unlock()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.evaluateTick(tick)
		}
	}
}

func (w *RunWatchdog) evaluateTick(tick time.Duration) {
	now := w.cfg.Now()
	w.mu.Lock()
	dt := now.Sub(w.lastTickAt)
	w.lastTickAt = now
	w.mu.Unlock()

	// Clamp abnormal wall-clock jumps (NTP step or macOS lid sleep) to one tick.
	if tick > 0 && (dt <= 0 || dt > 2*tick) {
		dt = tick
	} else if dt < 0 {
		dt = 0
	}
	elapsed := time.Duration(w.elapsedNs.Add(int64(dt)))
	if w.cfg.MaxDuration > 0 {
		if elapsed >= w.cfg.MaxDuration && w.maxFired.CompareAndSwap(false, true) {
			if w.cfg.OnMaxDuration != nil {
				w.cfg.OnMaxDuration(elapsed)
			}
			return
		}
	}
	if w.cfg.IdleTimeout > 0 {
		idleFor := elapsed - time.Duration(w.lastActivityNs.Load())
		if idleFor >= w.cfg.IdleTimeout && w.stalled.CompareAndSwap(false, true) {
			if w.cfg.OnStalled != nil {
				w.cfg.OnStalled(idleFor)
			}
		}
	}
}

// Heartbeat records fresh output activity and clears any stalled state.
func (w *RunWatchdog) Heartbeat() {
	if w == nil {
		return
	}
	w.lastActivityNs.Store(w.elapsedNs.Load())
	w.lastActivityWall.Store(w.cfg.Now().UTC().UnixNano())
	if w.stalled.CompareAndSwap(true, false) {
		if w.cfg.OnResumed != nil {
			w.cfg.OnResumed()
		}
	}
}

// Elapsed returns the accumulated monotonic active runtime observed by the watchdog.
func (w *RunWatchdog) Elapsed() time.Duration {
	if w == nil {
		return 0
	}
	return time.Duration(w.elapsedNs.Load())
}

// IsStalled reports whether the run is currently marked stalled due to idle timeout.
func (w *RunWatchdog) IsStalled() bool {
	return w != nil && w.stalled.Load()
}

// MaxDurationExceeded reports whether the hard duration limit fired.
func (w *RunWatchdog) MaxDurationExceeded() bool {
	return w != nil && w.maxFired.Load()
}

// LastActivity returns the timestamp of the latest recorded output heartbeat.
func (w *RunWatchdog) LastActivity() time.Time {
	return time.Unix(0, w.lastActivityWall.Load()).UTC()
}

// Stop terminates the watchdog loop and waits for it to exit cleanly.
func (w *RunWatchdog) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// BreakerConfig configures the fail-fast circuit breaker powered by sony/gobreaker/v2.
type BreakerConfig struct {
	Name     string
	Limit    int
	Window   time.Duration
	Cooldown time.Duration
	OnTrip   func(reason string)
}

// FailFastBreaker wraps gobreaker/v2 to auto-pause the coordinator after rapid dispatch failures.
type FailFastBreaker struct {
	mu      sync.Mutex
	cfg     BreakerConfig
	cb      *gobreaker.CircuitBreaker[struct{}]
	lastErr string
}

// NewFailFastBreaker constructs a circuit breaker that trips after Limit rapid failures in Window.
func NewFailFastBreaker(cfg BreakerConfig) *FailFastBreaker {
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "coordinator-fail-fast"
	}
	if cfg.Limit <= 0 {
		cfg.Limit = DefaultFailFastLimit
	}
	if cfg.Window <= 0 {
		cfg.Window = 2 * time.Minute
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = cfg.Window
	}
	b := &FailFastBreaker{cfg: cfg}
	b.cb = b.newInnerBreaker()
	return b
}

func (b *FailFastBreaker) newInnerBreaker() *gobreaker.CircuitBreaker[struct{}] {
	limit := uint32(b.cfg.Limit)
	return gobreaker.NewCircuitBreaker[struct{}](gobreaker.Settings{
		Name:        b.cfg.Name,
		MaxRequests: 1,
		Interval:    b.cfg.Window,
		Timeout:     b.cfg.Cooldown,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= limit
		},
		OnStateChange: func(_ string, _ gobreaker.State, to gobreaker.State) {
			if to == gobreaker.StateOpen && b.cfg.OnTrip != nil {
				b.mu.Lock()
				lastErr := b.lastErr
				b.mu.Unlock()
				reason := fmt.Sprintf(
					"Автопауза circuit breaker: %d быстрых сбоев подряд за %s",
					b.cfg.Limit, b.cfg.Window,
				)
				if lastErr != "" {
					reason += " (" + truncateSummary(lastErr) + ")"
				}
				b.cfg.OnTrip(reason)
			}
		},
	})
}

// RecordSuccess reports a healthy dispatch completion, resetting consecutive failure counts.
func (b *FailFastBreaker) RecordSuccess() {
	if b == nil {
		return
	}
	b.mu.Lock()
	cb := b.cb
	b.mu.Unlock()
	_, _ = cb.Execute(func() (struct{}, error) {
		return struct{}{}, nil
	})
}

// RecordFailure reports a dispatch failure and returns true when the breaker is open/tripped.
func (b *FailFastBreaker) RecordFailure(err error) bool {
	if b == nil {
		return false
	}
	if err == nil {
		err = errors.New("dispatch failed")
	}
	b.mu.Lock()
	b.lastErr = strings.TrimSpace(err.Error())
	cb := b.cb
	b.mu.Unlock()

	_, _ = cb.Execute(func() (struct{}, error) {
		return struct{}{}, err
	})
	return cb.State() == gobreaker.StateOpen
}

// State returns the underlying gobreaker state (Closed, HalfOpen, or Open).
func (b *FailFastBreaker) State() gobreaker.State {
	if b == nil {
		return gobreaker.StateClosed
	}
	b.mu.Lock()
	cb := b.cb
	b.mu.Unlock()
	return cb.State()
}

// IsOpen reports whether the circuit breaker is currently open and blocking dispatches.
func (b *FailFastBreaker) IsOpen() bool {
	return b.State() == gobreaker.StateOpen
}

// Reset recreates the inner gobreaker instance in Closed state (e.g. after operator unpause).
func (b *FailFastBreaker) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.lastErr = ""
	b.cb = b.newInnerBreaker()
	b.mu.Unlock()
}

// BreakerConfigFromCoordinator builds BreakerConfig from CoordinatorConfig settings.
func BreakerConfigFromCoordinator(cfg CoordinatorConfig, onTrip func(reason string)) BreakerConfig {
	limit := cfg.FailFastLimit
	if limit <= 0 {
		limit = DefaultFailFastLimit
	}
	window, err := time.ParseDuration(firstNonEmpty(cfg.FailFastWindow, DefaultFailFastWindow))
	if err != nil || window <= 0 {
		window = 2 * time.Minute
	}
	return BreakerConfig{
		Limit:    limit,
		Window:   window,
		Cooldown: window,
		OnTrip:   onTrip,
	}
}

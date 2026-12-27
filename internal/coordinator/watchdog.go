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

// FailureClass categorizes dispatch errors for FailFastBreaker per ADR-0066.
type FailureClass string

const (
	// FailureClassTransient marks recoverable transport/rate-limit errors (HTTP 504/429, timeouts)
	// handled via bounded exponential backoff with automatic recovery instead of hard breaker trip.
	FailureClassTransient FailureClass = "transient"
	// FailureClassDependency marks scheduling/path/dependency blockers that must not count against the breaker.
	FailureClassDependency FailureClass = "dependency"
	// FailureClassCode marks deterministic worker/code execution failures that trip fail-fast pause.
	FailureClassCode FailureClass = "code"

	defaultTransientBaseBackoff = 5 * time.Second
	defaultTransientMaxBackoff  = 60 * time.Second
)

// ClassifyBreakerFailure classifies a dispatch failure into transient, dependency, or code.
func ClassifyBreakerFailure(err error) FailureClass {
	if err == nil {
		return FailureClassCode
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return FailureClassTransient
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	for _, depMarker := range []string{
		"path_conflict", "schedule_path_conflict", "dependency_due",
		"unmet_dependencies", "пересечение с", "занят активным запуском",
		"нет приёмки коммита", "blocked_by", "дождитесь окончания запуска",
	} {
		if strings.Contains(msg, depMarker) {
			return FailureClassDependency
		}
	}
	for _, transientMarker := range []string{
		"http 504", "status 504", "504 gateway", "gateway timeout",
		"http 429", "status 429", "too many requests", "rate limit", "rate_limit",
		"http 502", "http 503", "service unavailable", "bad gateway",
		"временная ошибка", "connection refused", "connection reset",
		"i/o timeout", "context deadline exceeded", "eof", "try again later",
	} {
		if strings.Contains(msg, transientMarker) {
			return FailureClassTransient
		}
	}
	return FailureClassCode
}

// BreakerSnapshot captures classified failure telemetry for FailFastBreaker.
type BreakerSnapshot struct {
	State           gobreaker.State `json:"state"`
	LastClass       FailureClass    `json:"last_class,omitempty"`
	LastError       string          `json:"last_error,omitempty"`
	TransientStreak int             `json:"transient_streak,omitempty"`
	BackoffUntil    time.Time       `json:"backoff_until,omitempty"`
	DependencySkips int             `json:"dependency_skips,omitempty"`
}

// BreakerConfig configures the fail-fast circuit breaker powered by sony/gobreaker/v2.
type BreakerConfig struct {
	Name                 string
	Limit                int
	Window               time.Duration
	Cooldown             time.Duration
	TransientBaseBackoff time.Duration
	TransientMaxBackoff  time.Duration
	Now                  func() time.Time
	OnTrip               func(reason string)
	OnRecover            func(reason string)
}

// FailFastBreaker wraps gobreaker/v2 with ADR-0066 classified error handling:
// transient 504/429 errors trigger bounded backoff with auto-recovery, dependency
// blockers are ignored, and rapid code failures trip hard fail-fast pause.
type FailFastBreaker struct {
	mu              sync.Mutex
	cfg             BreakerConfig
	cb              *gobreaker.CircuitBreaker[struct{}]
	lastErr         string
	lastClass       FailureClass
	transientStreak int
	backoffUntil    time.Time
	dependencySkips int
}

// NewFailFastBreaker constructs a circuit breaker that trips after Limit rapid code failures in Window.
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
	if cfg.TransientBaseBackoff <= 0 {
		cfg.TransientBaseBackoff = defaultTransientBaseBackoff
	}
	if cfg.TransientMaxBackoff < cfg.TransientBaseBackoff {
		cfg.TransientMaxBackoff = max(defaultTransientMaxBackoff, cfg.TransientBaseBackoff)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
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
		OnStateChange: func(_ string, from gobreaker.State, to gobreaker.State) {
			if to == gobreaker.StateOpen && b.cfg.OnTrip != nil {
				b.mu.Lock()
				lastErr := b.lastErr
				b.mu.Unlock()
				reason := fmt.Sprintf(
					"Автопауза circuit breaker: %d быстрых сбоев кода подряд за %s",
					b.cfg.Limit, b.cfg.Window,
				)
				if lastErr != "" {
					reason += " (" + truncateSummary(lastErr) + ")"
				}
				b.cfg.OnTrip(reason)
				return
			}
			if from != gobreaker.StateClosed && to == gobreaker.StateClosed && b.cfg.OnRecover != nil {
				b.cfg.OnRecover("circuit breaker автоматически восстановлен после успешной пробы")
			}
		},
	})
}

// RecordSuccess reports a healthy dispatch completion, resetting code failure counts
// and clearing any active transient backoff.
func (b *FailFastBreaker) RecordSuccess() {
	if b == nil {
		return
	}
	b.mu.Lock()
	cb := b.cb
	wasInBackoff := b.transientStreak > 0 || !b.backoffUntil.IsZero()
	b.transientStreak = 0
	b.backoffUntil = time.Time{}
	onRecover := b.cfg.OnRecover
	b.mu.Unlock()

	_, _ = cb.Execute(func() (struct{}, error) {
		return struct{}{}, nil
	})
	if wasInBackoff && onRecover != nil {
		onRecover("временный backoff circuit breaker снят после успешного запуска")
	}
}

// RecordClassifiedFailure classifies err and applies ADR-0066 policy:
// - dependency: skipped (tripped=false, backoff=0),
// - transient: bounded exponential backoff (tripped=false, backoff>0),
// - code: counted in gobreaker (tripped=true when Limit consecutive code failures hit).
func (b *FailFastBreaker) RecordClassifiedFailure(err error) (FailureClass, bool, time.Duration) {
	if b == nil {
		return FailureClassCode, false, 0
	}
	if err == nil {
		err = errors.New("dispatch failed")
	}
	class := ClassifyBreakerFailure(err)
	msg := strings.TrimSpace(err.Error())

	b.mu.Lock()
	b.lastClass = class
	b.lastErr = msg
	switch class {
	case FailureClassDependency:
		b.dependencySkips++
		b.mu.Unlock()
		return class, false, 0
	case FailureClassTransient:
		b.transientStreak++
		delay := b.computeTransientBackoffLocked(b.transientStreak)
		b.backoffUntil = b.cfg.Now().Add(delay)
		b.mu.Unlock()
		return class, false, delay
	default:
		cb := b.cb
		b.mu.Unlock()
		_, _ = cb.Execute(func() (struct{}, error) {
			return struct{}{}, err
		})
		return class, cb.State() == gobreaker.StateOpen, 0
	}
}

func (b *FailFastBreaker) computeTransientBackoffLocked(streak int) time.Duration {
	delay := b.cfg.TransientBaseBackoff
	for i := 1; i < streak && delay < b.cfg.TransientMaxBackoff; i++ {
		if delay > b.cfg.TransientMaxBackoff/2 {
			return b.cfg.TransientMaxBackoff
		}
		delay *= 2
	}
	return min(delay, b.cfg.TransientMaxBackoff)
}

// RecordFailure reports a dispatch failure and returns true when the breaker is open/tripped.
func (b *FailFastBreaker) RecordFailure(err error) bool {
	_, tripped, _ := b.RecordClassifiedFailure(err)
	return tripped
}

// RetryAfter returns the remaining transient backoff duration, or 0 if ready to dispatch.
func (b *FailFastBreaker) RetryAfter() time.Duration {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	if b.backoffUntil.IsZero() {
		b.mu.Unlock()
		return 0
	}
	remaining := b.backoffUntil.Sub(b.cfg.Now())
	if remaining > 0 {
		b.mu.Unlock()
		return remaining
	}
	b.backoffUntil = time.Time{}
	onRecover := b.cfg.OnRecover
	b.mu.Unlock()
	if onRecover != nil {
		onRecover("временный backoff circuit breaker истёк, авто-восстановление запусков")
	}
	return 0
}

// InTransientBackoff reports whether transient 504/429 backoff is currently active.
func (b *FailFastBreaker) InTransientBackoff() bool {
	return b.RetryAfter() > 0
}

// CanDispatch reports whether the breaker allows starting a new dispatch right now.
func (b *FailFastBreaker) CanDispatch() (bool, string) {
	if b == nil {
		return true, ""
	}
	if b.IsOpen() {
		return false, "circuit breaker открыт после серии сбоев кода"
	}
	if wait := b.RetryAfter(); wait > 0 {
		return false, fmt.Sprintf("временный backoff после сетевой/429/504 ошибки (%s)", wait.Round(time.Second))
	}
	return true, ""
}

// Snapshot returns a point-in-time diagnostic view of FailFastBreaker state.
func (b *FailFastBreaker) Snapshot() BreakerSnapshot {
	if b == nil {
		return BreakerSnapshot{State: gobreaker.StateClosed}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return BreakerSnapshot{
		State:           b.cb.State(),
		LastClass:       b.lastClass,
		LastError:       b.lastErr,
		TransientStreak: b.transientStreak,
		BackoffUntil:    b.backoffUntil,
		DependencySkips: b.dependencySkips,
	}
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
	b.lastClass = ""
	b.transientStreak = 0
	b.backoffUntil = time.Time{}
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

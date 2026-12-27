package coordinator

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sony/gobreaker/v2"
)

func TestRunWatchdogMarksStalledAndResumesOnHeartbeat(t *testing.T) {
	t.Parallel()
	stalledCh := make(chan time.Duration, 1)
	resumedCh := make(chan struct{}, 1)

	wd := NewRunWatchdog(WatchdogConfig{
		IdleTimeout:   60 * time.Millisecond,
		CheckInterval: 15 * time.Millisecond,
		OnStalled: func(d time.Duration) {
			stalledCh <- d
		},
		OnResumed: func() {
			resumedCh <- struct{}{}
		},
	})
	wd.Start(t.Context())
	defer wd.Stop()

	select {
	case <-stalledCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected watchdog to fire OnStalled after idle_timeout")
	}
	if !wd.IsStalled() {
		t.Fatal("expected wd.IsStalled() == true")
	}

	wd.Heartbeat()
	select {
	case <-resumedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected OnResumed after Heartbeat")
	}
	if wd.IsStalled() {
		t.Fatal("expected wd.IsStalled() == false after Heartbeat")
	}
}

func TestRunWatchdogEnforcesHardMaxDuration(t *testing.T) {
	t.Parallel()
	var maxFired atomic.Bool
	doneCh := make(chan time.Duration, 1)

	wd := NewRunWatchdog(WatchdogConfig{
		IdleTimeout:   5 * time.Second,
		MaxDuration:   70 * time.Millisecond,
		CheckInterval: 15 * time.Millisecond,
		OnMaxDuration: func(elapsed time.Duration) {
			maxFired.Store(true)
			doneCh <- elapsed
		},
	})
	wd.Start(t.Context())
	defer wd.Stop()

	// Continuous heartbeats must NOT suppress hard wall-clock MaxDuration.
	stopBeat := make(chan struct{})
	go func() {
		tk := time.NewTicker(15 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopBeat:
				return
			case <-tk.C:
				wd.Heartbeat()
			}
		}
	}()
	defer close(stopBeat)

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected OnMaxDuration to fire despite heartbeats")
	}
	if !maxFired.Load() || !wd.MaxDurationExceeded() {
		t.Fatal("expected MaxDurationExceeded() == true")
	}
}

func TestFailFastBreakerTripsAfterTwoRapidFailures(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var tripReasons []string

	b := NewFailFastBreaker(BreakerConfig{
		Limit:    2,
		Window:   2 * time.Minute,
		Cooldown: 2 * time.Minute,
		OnTrip: func(reason string) {
			mu.Lock()
			tripReasons = append(tripReasons, reason)
			mu.Unlock()
		},
	})

	if b.RecordFailure(errors.New("exit 1")) {
		t.Fatal("breaker must not trip on first failure")
	}
	if b.State() != gobreaker.StateClosed {
		t.Fatalf("expected StateClosed after 1 failure, got %v", b.State())
	}

	if !b.RecordFailure(errors.New("exit 2")) {
		t.Fatal("expected breaker to trip on 2nd rapid failure")
	}
	if !b.IsOpen() || b.State() != gobreaker.StateOpen {
		t.Fatalf("expected StateOpen after 2 failures, got %v", b.State())
	}

	mu.Lock()
	trips := len(tripReasons)
	mu.Unlock()
	if trips != 1 {
		t.Fatalf("expected OnTrip called once, got %d (%v)", trips, tripReasons)
	}

	b.Reset()
	if b.IsOpen() {
		t.Fatal("expected breaker closed after Reset")
	}
	b.RecordFailure(errors.New("transient"))
	b.RecordSuccess()
	if b.RecordFailure(errors.New("after success")) {
		t.Fatal("expected failure count reset after success")
	}
}

func TestRunWatchdogMonotonicTicksResilientToLidSleepAndClockJump(t *testing.T) {
	t.Parallel()
	var clockMu sync.Mutex
	cur := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		cur = cur.Add(d)
		clockMu.Unlock()
	}

	var stalledCount, maxCount atomic.Int32
	wd := NewRunWatchdog(WatchdogConfig{
		IdleTimeout:   100 * time.Millisecond,
		MaxDuration:   250 * time.Millisecond,
		CheckInterval: 25 * time.Millisecond,
		Now:           nowFn,
		OnStalled:     func(time.Duration) { stalledCount.Add(1) },
		OnMaxDuration: func(time.Duration) { maxCount.Add(1) },
	})

	// Normal tick (25ms).
	advance(25 * time.Millisecond)
	wd.evaluateTick(25 * time.Millisecond)
	if wd.IsStalled() || wd.MaxDurationExceeded() {
		t.Fatalf("unexpected trigger after 25ms: elapsed=%s", wd.Elapsed())
	}

	// Simulate macOS lid sleep (+4 hours wall-clock jump in one tick).
	advance(4 * time.Hour)
	wd.evaluateTick(25 * time.Millisecond)
	if wd.IsStalled() || wd.MaxDurationExceeded() {
		t.Fatalf("lid sleep jump must not trigger idle/max timeout, elapsed=%s", wd.Elapsed())
	}
	if wd.Elapsed() != 50*time.Millisecond {
		t.Fatalf("expected elapsed clamped to 50ms after lid sleep tick, got %s", wd.Elapsed())
	}

	// Simulate backward NTP step (-2 hours).
	advance(-2 * time.Hour)
	wd.evaluateTick(25 * time.Millisecond)
	if wd.Elapsed() != 75*time.Millisecond || wd.IsStalled() {
		t.Fatalf("backward NTP step must advance by one monotonic tick to 75ms, got %s stalled=%v", wd.Elapsed(), wd.IsStalled())
	}

	// Next tick reaches 100ms -> OnStalled fires once.
	advance(25 * time.Millisecond)
	wd.evaluateTick(25 * time.Millisecond)
	if !wd.IsStalled() || stalledCount.Load() != 1 {
		t.Fatalf("expected OnStalled at 100ms elapsed, got stalled=%v count=%d", wd.IsStalled(), stalledCount.Load())
	}

	// Heartbeat clears stalled and records monotonic offset.
	wd.Heartbeat()
	if wd.IsStalled() {
		t.Fatal("expected Heartbeat to clear stalled state")
	}

	// 6 more normal ticks (150ms -> total 250ms) fire OnMaxDuration.
	for range 6 {
		advance(25 * time.Millisecond)
		wd.evaluateTick(25 * time.Millisecond)
	}
	if !wd.MaxDurationExceeded() || maxCount.Load() != 1 {
		t.Fatalf("expected OnMaxDuration at 250ms, elapsed=%s count=%d", wd.Elapsed(), maxCount.Load())
	}
}

func TestFailFastBreakerClassifiedErrorsBackoffAndRecovery(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	var trips []string
	var recoveries []string

	b := NewFailFastBreaker(BreakerConfig{
		Limit:                2,
		Window:               2 * time.Minute,
		Cooldown:             2 * time.Minute,
		TransientBaseBackoff: 5 * time.Second,
		TransientMaxBackoff:  20 * time.Second,
		Now:                  func() time.Time { return now },
		OnTrip:               func(reason string) { trips = append(trips, reason) },
		OnRecover:            func(reason string) { recoveries = append(recoveries, reason) },
	})

	// 1. Dependency / path-conflict blockers must never trip or trigger backoff.
	for _, depErr := range []error{
		errors.New("R2: пересечение с VRN-1307 R3 (schedule_path_conflict)"),
		errors.New("unmet_dependencies: VRN-1308:R3"),
		errors.New("общий файл internal/desk/http.go занят активным запуском VRN-1307 R1"),
	} {
		cls, tripped, backoff := b.RecordClassifiedFailure(depErr)
		if cls != FailureClassDependency || tripped || backoff != 0 {
			t.Fatalf("dependency err %q -> (%q, tripped=%v, backoff=%s), want (dependency, false, 0)", depErr, cls, tripped, backoff)
		}
	}
	if b.IsOpen() || b.InTransientBackoff() || len(trips) != 0 {
		t.Fatalf("dependency blockers must keep breaker healthy: open=%v backoff=%v trips=%v", b.IsOpen(), b.InTransientBackoff(), trips)
	}
	if snap := b.Snapshot(); snap.DependencySkips != 3 {
		t.Fatalf("DependencySkips = %d, want 3", snap.DependencySkips)
	}

	// 2. Transient HTTP 504/429 errors apply bounded exponential backoff without hard tripping.
	cls1, tripped1, d1 := b.RecordClassifiedFailure(errors.New("vrn: временная ошибка Vernier: HTTP 504"))
	cls2, tripped2, d2 := b.RecordClassifiedFailure(errors.New("HTTP 429 Too Many Requests"))
	cls3, tripped3, d3 := b.RecordClassifiedFailure(errors.New("context deadline exceeded"))
	if cls1 != FailureClassTransient || cls2 != FailureClassTransient || cls3 != FailureClassTransient {
		t.Fatalf("expected transient classes, got %q %q %q", cls1, cls2, cls3)
	}
	if tripped1 || tripped2 || tripped3 || b.IsOpen() || len(trips) != 0 {
		t.Fatalf("transient errors must not hard-trip breaker: trips=%v", trips)
	}
	if d1 != 5*time.Second || d2 != 10*time.Second || d3 != 20*time.Second {
		t.Fatalf("unexpected exponential backoff sequence: %s, %s, %s", d1, d2, d3)
	}
	if allowed, reason := b.CanDispatch(); allowed || reason == "" {
		t.Fatalf("CanDispatch during transient backoff = (%v, %q), want (false, reason)", allowed, reason)
	}

	// 3. Auto-recovery once backoff window elapses.
	now = now.Add(21 * time.Second)
	if allowed, reason := b.CanDispatch(); !allowed || reason != "" {
		t.Fatalf("expected auto-recovery after backoff expiry, got (%v, %q)", allowed, reason)
	}
	if len(recoveries) != 1 {
		t.Fatalf("expected 1 auto-recovery callback, got %d (%v)", len(recoveries), recoveries)
	}
	b.RecordSuccess()
	if snap := b.Snapshot(); snap.TransientStreak != 0 {
		t.Fatalf("expected TransientStreak reset after RecordSuccess, got %d", snap.TransientStreak)
	}

	// 4. Genuine rapid code failures still trip hard fail-fast pause after Limit.
	if cls, tripped, _ := b.RecordClassifiedFailure(errors.New("exit status 1: build failed")); cls != FailureClassCode || tripped {
		t.Fatalf("first code failure = (%q, %v), want (code, false)", cls, tripped)
	}
	if cls, tripped, _ := b.RecordClassifiedFailure(errors.New("exit status 2: panic")); cls != FailureClassCode || !tripped {
		t.Fatalf("second code failure = (%q, %v), want (code, true)", cls, tripped)
	}
	if !b.IsOpen() || len(trips) != 1 {
		t.Fatalf("expected hard trip after 2 code failures: open=%v trips=%v", b.IsOpen(), trips)
	}
}

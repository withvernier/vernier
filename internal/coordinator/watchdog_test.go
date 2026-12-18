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
	case <-time.After(1 * time.Second):
		t.Fatal("expected watchdog to fire OnStalled after idle_timeout")
	}
	if !wd.IsStalled() {
		t.Fatal("expected wd.IsStalled() == true")
	}

	wd.Heartbeat()
	select {
	case <-resumedCh:
	case <-time.After(500 * time.Millisecond):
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
	case <-time.After(1 * time.Second):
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

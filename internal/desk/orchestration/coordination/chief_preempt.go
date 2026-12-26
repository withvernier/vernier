package coordination

import (
	"context"
	"errors"
	"sync"
	"time"

	"vernier/internal/coordinator"
)

const chiefRetryDBGrace = 15 * time.Second

// chiefTurnPreempt cancels an in-flight background auto-turn whenever an
// interactive operator Wake arrives, so operator messages do not wait behind
// background SSE batches on turnMu.
type chiefTurnPreempt struct {
	mu                 sync.Mutex
	bgCancel           context.CancelFunc
	interactiveWaiting int
}

// beginBackground registers a cancellable context for a background auto-turn.
// It returns ok=false if an interactive operator turn is already waiting.
func (p *chiefTurnPreempt) beginBackground(parent context.Context) (context.Context, func(), bool) {
	p.mu.Lock()
	if p.interactiveWaiting > 0 {
		p.mu.Unlock()
		return nil, func() {}, false
	}
	bgCtx, cancel := context.WithCancel(parent)
	p.bgCancel = cancel
	p.mu.Unlock()
	var once sync.Once
	finish := func() {
		once.Do(func() {
			p.mu.Lock()
			p.bgCancel = nil
			p.mu.Unlock()
			cancel()
		})
	}
	return bgCtx, finish, true
}

// preemptForInteractive cancels any active background auto-turn and marks an
// interactive turn as waiting for turnMu. The returned release func must be
// called once turnMu is acquired.
func (p *chiefTurnPreempt) preemptForInteractive() (func(), bool) {
	p.mu.Lock()
	p.interactiveWaiting++
	cancel := p.bgCancel
	p.mu.Unlock()
	preempted := false
	if cancel != nil {
		cancel()
		preempted = true
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			if p.interactiveWaiting > 0 {
				p.interactiveWaiting--
			}
			p.mu.Unlock()
		})
	}
	return release, preempted
}

// freshRetryContext detaches from an expired or nearly-expired parent deadline
// while preserving context values (such as locale) and propagating explicit
// parent cancellation (context.Canceled).
func freshRetryContext(parent context.Context, turnTimeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if turnTimeout <= 0 {
		turnTimeout = coordinator.DefaultChiefTurnTimeout
	}
	retryCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), turnTimeout+chiefRetryDBGrace)
	stop := context.AfterFunc(parent, func() {
		if errors.Is(parent.Err(), context.Canceled) {
			cancel()
		}
	})
	var once sync.Once
	return retryCtx, func() {
		once.Do(func() {
			stop()
			cancel()
		})
	}
}

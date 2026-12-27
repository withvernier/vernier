package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/pkg/pluginapi"
)

type gatedNotifySender struct {
	mu      sync.Mutex
	sent    []pluginapi.NotifySendParams
	failErr error
	started chan struct{}
	release chan struct{}
}

func (s *gatedNotifySender) SendNotification(_ context.Context, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	s.mu.Lock()
	started, release := s.started, s.release
	s.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		<-release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return pluginapi.NotifySendResult{}, s.failErr
	}
	s.sent = append(s.sent, params)
	return pluginapi.NotifySendResult{
		Delivered: true,
		MessageID: fmt.Sprintf("msg-%d", len(s.sent)),
		Provider:  "gated",
	}, nil
}

func (s *gatedNotifySender) Sent() []pluginapi.NotifySendParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

func (s *gatedNotifySender) ClearGateAndError() {
	s.mu.Lock()
	s.started = nil
	s.release = nil
	s.failErr = nil
	s.mu.Unlock()
}

type dispatchOutcome struct {
	res NotifyDispatchResult
	err error
}

func testActionCardEvent(prio pluginapi.NotifyPriority, dedupeKey, digest string) pluginapi.NotifyEvent {
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      prio,
		RiskLevel:     pluginapi.NotifyRiskHigh,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		ProjectID:     "proj-1",
		TaskKey:       "VRN-1357",
		DedupeKey:     dedupeKey,
		StateDigest:   digest,
		Title:         "Action Card #53",
		Summary:       "Requires operator confirmation.",
	}
}

func TestNotifyDispatcherConcurrentDedupe(t *testing.T) {
	t.Run("concurrent_p1_action_card", func(t *testing.T) {
		runConcurrentActionCardDedupeCase(t, pluginapi.NotifyPriorityP1, true)
	})
	t.Run("concurrent_p0_action_card", func(t *testing.T) {
		runConcurrentActionCardDedupeCase(t, pluginapi.NotifyPriorityP0, false)
	})
	t.Run("send_failure_releases_inflight_for_retry", runSendFailureReleasesInFlightCase)
	t.Run("distinct_keys_deliver_concurrently", runDistinctKeysConcurrentCase)
}

func runConcurrentActionCardDedupeCase(t *testing.T, prio pluginapi.NotifyPriority, checkPostCooldown bool) {
	t.Helper()
	clk := newFakeNotifyClock(time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC))
	sender := &gatedNotifySender{started: make(chan struct{}, 1), release: make(chan struct{})}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender:       sender,
		BudgetConfig: coordinator.BudgetConfig{BudgetPct: 50, Window: time.Hour, DedupeCooldown: time.Minute, Now: clk.Now},
		Now:          clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}
	d.RecordProcessedEvents(100)

	env := NotifyEnvelope{Event: testActionCardEvent(prio, "card:53:live", ""), Visibility: NotifyVisibilityPublic}
	firstDone := make(chan dispatchOutcome, 1)
	go func() {
		res, err := d.Dispatch(context.Background(), env)
		firstDone <- dispatchOutcome{res: res, err: err}
	}()

	<-sender.started

	// Second goroutine arrives while first is still inside SendNotification.
	secondRes, secondErr := d.Dispatch(context.Background(), env)
	if secondErr != nil || secondRes.Status != NotifyStatusSuppressedCooldown || secondRes.BudgetDecision.Reason != "dedupe_in_flight" {
		t.Fatalf("concurrent duplicate (%s) = (%+v, %v), want suppressed_cooldown/dedupe_in_flight", prio, secondRes, secondErr)
	}

	close(sender.release)
	first := <-firstDone
	if first.err != nil || first.res.Status != NotifyStatusSent {
		t.Fatalf("first dispatch (%s) = (%+v, %v), want sent", prio, first.res, first.err)
	}
	if got := len(sender.Sent()); got != 1 {
		t.Fatalf("sender.Sent() len = %d, want 1", got)
	}
	if st := d.Stats(); st.Sent != 1 || st.SuppressedCooldown != 1 {
		t.Fatalf("Stats = %+v, want Sent=1 SuppressedCooldown=1", st)
	}

	// Sequential duplicate within cooldown is also suppressed (including P0).
	sender.ClearGateAndError()
	seqRes, seqErr := d.Dispatch(context.Background(), env)
	if seqErr != nil || seqRes.Status != NotifyStatusSuppressedCooldown || seqRes.BudgetDecision.Reason != "dedupe_cooldown" {
		t.Fatalf("sequential duplicate (%s) = (%+v, %v), want suppressed_cooldown/dedupe_cooldown", prio, seqRes, seqErr)
	}
	if got := len(sender.Sent()); got != 1 {
		t.Fatalf("sender.Sent() after sequential dup len = %d, want 1", got)
	}

	if checkPostCooldown {
		clk.Advance(time.Minute)
		afterRes, afterErr := d.Dispatch(context.Background(), env)
		if afterErr != nil || afterRes.Status != NotifyStatusSent {
			t.Fatalf("post-cooldown dispatch = (%+v, %v), want sent", afterRes, afterErr)
		}
		if got := len(sender.Sent()); got != 2 {
			t.Fatalf("sender.Sent() after cooldown len = %d, want 2", got)
		}
	}
}

func runSendFailureReleasesInFlightCase(t *testing.T) {
	clk := newFakeNotifyClock(time.Date(2026, 12, 27, 19, 20, 0, 0, time.UTC))
	sender := &gatedNotifySender{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		failErr: errors.New("telegram webhook 502"),
	}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender:       sender,
		BudgetConfig: coordinator.BudgetConfig{BudgetPct: 50, Window: time.Hour, DedupeCooldown: time.Minute, Now: clk.Now},
		Now:          clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}

	env := NotifyEnvelope{Event: testActionCardEvent(pluginapi.NotifyPriorityP1, "card:54:live", ""), Visibility: NotifyVisibilityPublic}
	firstDone := make(chan dispatchOutcome, 1)
	go func() {
		res, err := d.Dispatch(context.Background(), env)
		firstDone <- dispatchOutcome{res: res, err: err}
	}()

	<-sender.started

	dupRes, dupErr := d.Dispatch(context.Background(), env)
	if dupErr != nil || dupRes.Status != NotifyStatusSuppressedCooldown {
		t.Fatalf("in-flight duplicate during failing send = (%+v, %v), want suppressed_cooldown", dupRes, dupErr)
	}

	close(sender.release)
	first := <-firstDone
	if first.err == nil || first.res.Status != NotifyStatusFailed {
		t.Fatalf("failing send = (%+v, %v), want failed with error", first.res, first.err)
	}

	// Failure must NOT populate cooldown: immediate retry delivers cleanly.
	sender.ClearGateAndError()
	retryRes, retryErr := d.Dispatch(context.Background(), env)
	if retryErr != nil || retryRes.Status != NotifyStatusSent {
		t.Fatalf("retry after failure = (%+v, %v), want sent", retryRes, retryErr)
	}
	if got := len(sender.Sent()); got != 1 {
		t.Fatalf("sender.Sent() after retry len = %d, want 1", got)
	}
}

func runDistinctKeysConcurrentCase(t *testing.T) {
	clk := newFakeNotifyClock(time.Date(2026, 12, 27, 19, 30, 0, 0, time.UTC))
	sender := &recordingNotifySender{}
	d, err := NewNotifyDispatcher(NotifyDispatcherConfig{
		Sender:       sender,
		BudgetConfig: coordinator.BudgetConfig{BudgetPct: 50, Window: time.Hour, DedupeCooldown: time.Minute, Now: clk.Now},
		Now:          clk.Now,
	})
	if err != nil {
		t.Fatalf("NewNotifyDispatcher: %v", err)
	}
	d.RecordProcessedEvents(100)

	var wg sync.WaitGroup
	for _, key := range []string{"card:60:live", "card:61:live", "card:62:live"} {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			env := NotifyEnvelope{Event: testActionCardEvent(pluginapi.NotifyPriorityP1, k, ""), Visibility: NotifyVisibilityPublic}
			res, err := d.Dispatch(context.Background(), env)
			if err != nil || res.Status != NotifyStatusSent {
				t.Errorf("key %s dispatch = (%+v, %v), want sent", k, res, err)
			}
		}(key)
	}
	wg.Wait()
	if got := len(sender.Sent()); got != 3 {
		t.Fatalf("distinct keys sent = %d, want 3", got)
	}
}

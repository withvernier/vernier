package coordinator

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestClassifyEventPriority(t *testing.T) {
	cases := []struct {
		kind string
		want EventPriority
	}{
		{"operator_message", PriorityP0},
		{"taint", PriorityP0},
		{"breaker_tripped", PriorityP0},
		{"  TAINT ", PriorityP0},
		{"critical", PriorityP1},
		{"dispatch_stalled", PriorityP1},
		{"dispatch_failed", PriorityP1},
		{"decision", PriorityP2},
		{"intake_ready", PriorityP2},
		{"oob_git", PriorityP2},
		{"pair_finish", PriorityP2},
		{"pair_abort", PriorityP2},
		{"mail", PriorityP3},
		{"git", PriorityP3},
		{"coordinator", PriorityP3},
		{"revision", PriorityP3},
		{"unknown_bg_event", PriorityP3},
	}
	for _, tc := range cases {
		if got := ClassifyEventPriority(tc.kind); got != tc.want {
			t.Errorf("ClassifyEventPriority(%q) = %s, want %s", tc.kind, got, tc.want)
		}
	}
}

func TestEventCoalescerStormDeduplicationAndP0ImmediateFlush(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	c := NewEventCoalescer(CoalescerConfig{
		CoalesceWindow: 3000 * time.Millisecond,
		MaxWait:        15000 * time.Millisecond,
		Now:            clk.Now,
	})

	// 10 mail/git events for the same task within 1500ms.
	for i := 1; i <= 5; i++ {
		if imm := c.Push(CoalescerEvent{Kind: "mail", Task: "VRN-372", Rev: int64(i), StateDigest: "digest-2"}); imm {
			t.Fatalf("mail event %d must not trigger immediate flush", i)
		}
		clk.Advance(150 * time.Millisecond)
		if imm := c.Push(CoalescerEvent{Kind: "git", Task: "VRN-372", Rev: int64(10 + i), StateDigest: "digest-2"}); imm {
			t.Fatalf("git event %d must not trigger immediate flush", i)
		}
		clk.Advance(150 * time.Millisecond)
	}
	if _, ok := c.FlushDue(t.Context()); ok {
		t.Fatal("batch must still be debouncing before window expires")
	}

	// P0 taint immediately closes the window (0ms wait) and includes deduplicated storm.
	if imm := c.Push(CoalescerEvent{Kind: "taint", Task: "VRN-372", Rev: 20, StateDigest: "digest-taint"}); !imm {
		t.Fatal("P0 taint event must trigger immediate flush")
	}
	dl, has := c.NextDeadline()
	if !has || !dl.Equal(clk.Now()) {
		t.Fatalf("expected P0 deadline=%v (0ms), got (%v, %v)", clk.Now(), dl, has)
	}

	batch, ok := c.FlushDue(t.Context())
	if !ok {
		t.Fatal("expected immediate flush for P0 batch")
	}
	if batch.Priority != PriorityP0 {
		t.Fatalf("batch.Priority = %s, want P0", batch.Priority)
	}
	if batch.RawEventCount != 11 {
		t.Fatalf("batch.RawEventCount = %d, want 11", batch.RawEventCount)
	}
	if batch.TriggerRev != 20 {
		t.Fatalf("batch.TriggerRev = %d, want 20", batch.TriggerRev)
	}
	if len(batch.Events) != 3 {
		t.Fatalf("expected 3 deduplicated events (taint, mail, git), got %d: %+v", len(batch.Events), batch.Events)
	}
	if batch.Events[0].Kind != "taint" || batch.Events[0].CollapsedCount != 1 {
		t.Fatalf("first event must be P0 taint, got %+v", batch.Events[0])
	}
	counts := map[string]int{}
	revs := map[string]int64{}
	for _, ev := range batch.Events {
		counts[ev.Kind] = ev.CollapsedCount
		revs[ev.Kind] = ev.Rev
	}
	if counts["mail"] != 5 || revs["mail"] != 5 || counts["git"] != 5 || revs["git"] != 15 {
		t.Fatalf("unexpected collapsed counts=%v revs=%v", counts, revs)
	}
	st := c.Stats()
	if st.EventsCollapsed != 8 || st.BatchesFlushed != 1 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestEventCoalescerAdaptiveDebounceP1TightenAndMaxWaitCap(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC))
	c := NewEventCoalescer(CoalescerConfig{
		CoalesceWindow: 3000 * time.Millisecond,
		P1Window:       1000 * time.Millisecond,
		MaxWait:        7000 * time.Millisecond,
		Now:            clk.Now,
	})

	t0 := clk.Now()
	c.Push(CoalescerEvent{Kind: "decision", Task: "VRN-1", Rev: 1})
	dl1, _ := c.NextDeadline()
	if got := dl1.Sub(t0); got != 3000*time.Millisecond {
		t.Fatalf("initial P2 window = %v, want 3s", got)
	}

	// Extending debounce on continuous P2 bursts must cap at MaxWait (7s from t0).
	for step := 1; step <= 4; step++ {
		clk.Advance(1500 * time.Millisecond)
		c.Push(CoalescerEvent{Kind: "oob_git", Task: "VRN-1", Rev: int64(step + 1)})
	}
	dlCap, _ := c.NextDeadline()
	if !dlCap.Equal(t0.Add(7000 * time.Millisecond)) {
		t.Fatalf("deadline = %v, want hard MaxWait cap %v", dlCap, t0.Add(7000*time.Millisecond))
	}
	clk.Advance(1000 * time.Millisecond) // now at t0 + 7s
	if _, ok := c.FlushDue(t.Context()); !ok {
		t.Fatal("batch must flush at MaxWait cap")
	}

	// P1 arriving during a pending P2 window must tighten deadline to <= 1000ms.
	t1 := clk.Now()
	c.Push(CoalescerEvent{Kind: "intake_ready", EntityKey: "job-1", Rev: 10})
	clk.Advance(500 * time.Millisecond)
	c.Push(CoalescerEvent{Kind: "dispatch_stalled", EntityKey: "disp-9", Rev: 11})
	dlP1, _ := c.NextDeadline()
	wantP1 := t1.Add(1500 * time.Millisecond)
	if !dlP1.Equal(wantP1) {
		t.Fatalf("P1 tightened deadline = %v, want %v", dlP1, wantP1)
	}
	clk.Advance(999 * time.Millisecond)
	if _, ok := c.FlushDue(t.Context()); ok {
		t.Fatal("P1 batch must not flush before P1Window elapses")
	}
	clk.Advance(1 * time.Millisecond)
	batch, ok := c.FlushDue(t.Context())
	if !ok || batch.Priority != PriorityP1 {
		t.Fatalf("expected P1 batch flush, got ok=%v prio=%s", ok, batch.Priority)
	}
}

func TestEventCoalescerStateDigestQuietGuard(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC))
	liveDigest := "sha256:state-v1"
	c := NewEventCoalescer(CoalescerConfig{
		CoalesceWindow: 1000 * time.Millisecond,
		Now:            clk.Now,
		StateDigestFunc: func(_ context.Context) (string, error) {
			return liveDigest, nil
		},
	})
	c.SetLastProcessedDigest("sha256:state-v1")

	// Background P3 event with identical state_digest must be suppressed by quiet guard.
	c.Push(CoalescerEvent{Kind: "git", Task: "VRN-372", Rev: 1})
	clk.Advance(1000 * time.Millisecond)
	if _, ok := c.FlushDue(t.Context()); ok {
		t.Fatal("P3 event with unchanged state_digest must be suppressed")
	}
	if st := c.Stats(); st.SuppressedQuiet != 1 || st.BatchesFlushed != 0 {
		t.Fatalf("expected SuppressedQuiet=1 BatchesFlushed=0, got %+v", st)
	}

	// Direct operator_message must bypass quiet guard even with unchanged state_digest.
	c.Push(CoalescerEvent{Kind: "operator_message", Instruction: "Проверь очередь", Rev: 2})
	batch, ok := c.FlushDue(t.Context())
	if !ok || !batch.HasOperatorMsg || batch.Priority != PriorityP0 {
		t.Fatalf("operator_message must bypass quiet guard, got ok=%v batch=%+v", ok, batch)
	}

	// Changing state_digest allows P3 flush and updates baseline on RecordTurnCompleted.
	liveDigest = "sha256:state-v2"
	c.Push(CoalescerEvent{Kind: "mail", Task: "VRN-372", Rev: 3})
	clk.Advance(1000 * time.Millisecond)
	batch2, ok := c.FlushDue(t.Context())
	if !ok || batch2.StateDigest != "sha256:state-v2" {
		t.Fatalf("expected flush on changed state_digest, got ok=%v digest=%q", ok, batch2.StateDigest)
	}
	c.RecordTurnCompleted(batch2.StateDigest, []string{"card:1"})

	// Subsequent P3 with state-v2 is again suppressed.
	c.Push(CoalescerEvent{Kind: "revision", Rev: 4})
	clk.Advance(1000 * time.Millisecond)
	if _, ok := c.FlushDue(t.Context()); ok {
		t.Fatal("expected quiet suppression after RecordTurnCompleted updated lastProcessedDigest")
	}
}

func TestEventCoalescerSelfTriggerProtectionAndDedupeCooldown(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC))
	c := NewEventCoalescer(CoalescerConfig{
		CoalesceWindow: 1000 * time.Millisecond,
		DedupeCooldown: 30 * time.Second,
		Now:            clk.Now,
	})

	// Self-triggered Chief events must be ignored completely.
	for _, ev := range []CoalescerEvent{
		{Kind: "coordinator_turn", Rev: 1},
		{Kind: "coordinator_card", Rev: 2},
		{Kind: "decision", SelfTriggered: true, Rev: 3},
	} {
		if imm := c.Push(ev); imm {
			t.Fatalf("self-trigger event %+v must return immediate=false", ev)
		}
	}
	if _, has := c.NextDeadline(); has {
		t.Fatal("self-trigger events must not schedule any pending batch")
	}
	if got := c.Stats().DroppedSelfTrigger; got != 3 {
		t.Fatalf("DroppedSelfTrigger = %d, want 3", got)
	}

	// First P2 event with dedupe_key flushes normally.
	c.Push(CoalescerEvent{Kind: "oob_git", EntityKey: "main", DedupeKey: "oob:abc", StateDigest: "d1", Rev: 10})
	clk.Advance(1000 * time.Millisecond)
	if _, ok := c.FlushDue(t.Context()); !ok {
		t.Fatal("first oob_git event must flush")
	}

	// Repeated identical dedupe_key + digest within 30s cooldown is suppressed.
	clk.Advance(5 * time.Second)
	c.Push(CoalescerEvent{Kind: "oob_git", EntityKey: "main", DedupeKey: "oob:abc", StateDigest: "d1", Rev: 11})
	if _, has := c.NextDeadline(); has {
		t.Fatal("repeated P2 dedupe_key inside cooldown must be suppressed")
	}
	if got := c.Stats().SuppressedCooldown; got != 1 {
		t.Fatalf("SuppressedCooldown = %d, want 1", got)
	}

	// P0 bypasses cooldown even with same dedupe_key.
	if imm := c.Push(CoalescerEvent{Kind: "breaker_tripped", DedupeKey: "oob:abc", StateDigest: "d1", Rev: 12}); !imm {
		t.Fatal("P0 breaker_tripped must bypass cooldown and flush immediately")
	}
	if _, ok := c.FlushDue(t.Context()); !ok {
		t.Fatal("expected P0 flush bypassing cooldown")
	}

	// After cooldown expires, same P2 dedupe_key is accepted again.
	clk.Advance(31 * time.Second)
	c.Push(CoalescerEvent{Kind: "oob_git", EntityKey: "main", DedupeKey: "oob:abc", StateDigest: "d1", Rev: 13})
	clk.Advance(1000 * time.Millisecond)
	if _, ok := c.FlushDue(t.Context()); !ok {
		t.Fatal("expected P2 event to be accepted after cooldown expiry")
	}
}

func TestInterventionBudgetRatioDeferralCooldownAndWindowPruning(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 16, 0, 0, 0, time.UTC))
	b := NewInterventionBudget(BudgetConfig{
		BudgetPct:      15,
		Window:         10 * time.Minute,
		DedupeCooldown: 60 * time.Second,
		Now:            clk.Now,
	})

	// 10 events, 2 cards => 20% > 15% budget exceeded.
	b.RecordProcessedEvents(10)
	b.RecordCardPublished("dispatch:VRN-1:R1", "d1")
	b.RecordCardPublished("dispatch:VRN-2:R1", "d2")

	snap := b.Snapshot()
	if !snap.Exceeded || snap.ProcessedEvents != 10 || snap.CardsCreated != 2 || snap.EscalationPct != 20.0 {
		t.Fatalf("unexpected budget snapshot: %+v", snap)
	}

	// Low-risk P2 card is deferred into digest while budget is exceeded.
	dec := b.EvaluateCard(CardCandidate{
		Kind: "dispatch_batch", DedupeKey: "dispatch:VRN-3:R1", StateDigest: "d3",
		Priority: PriorityP2, RiskLevel: RiskLow, Title: "Low-risk P2",
	})
	if dec.Action != BudgetActionDeferDigest {
		t.Fatalf("low-risk P2 over budget got %+v, want defer_digest", dec)
	}

	// High-risk P2 and P1 cards are still allowed over low-risk budget gate.
	decHigh := b.EvaluateCard(CardCandidate{
		Kind: "escalation_l3", DedupeKey: "esc:VRN-4", StateDigest: "d4",
		Priority: PriorityP2, RiskLevel: RiskHigh,
	})
	if decHigh.Action != BudgetActionAllow {
		t.Fatalf("high-risk card got %+v, want allow", decHigh)
	}
	decP1 := b.EvaluateCard(CardCandidate{
		Kind: "recovery_action", DedupeKey: "rec:VRN-5", StateDigest: "d5",
		Priority: PriorityP1, RiskLevel: RiskLow,
	})
	if decP1.Action != BudgetActionAllow {
		t.Fatalf("P1 card got %+v, want allow", decP1)
	}

	// Same dedupe_key within cooldown is suppressed for non-P0, bypassed for P0.
	decCD := b.EvaluateCard(CardCandidate{
		Kind: "dispatch_batch", DedupeKey: "dispatch:VRN-1:R1", StateDigest: "d1",
		Priority: PriorityP1, RiskLevel: RiskMedium,
	})
	if decCD.Action != BudgetActionSuppressCooldown {
		t.Fatalf("duplicate dedupe_key in cooldown got %+v, want suppress_cooldown", decCD)
	}
	decP0 := b.EvaluateCard(CardCandidate{
		Kind: "escalation_l3", DedupeKey: "dispatch:VRN-1:R1", StateDigest: "d1",
		Priority: PriorityP0, RiskLevel: RiskLow,
	})
	if decP0.Action != BudgetActionAllow || decP0.Reason != "p0_bypass" {
		t.Fatalf("P0 card must bypass cooldown and budget, got %+v", decP0)
	}

	// Deferred digest can be drained cleanly.
	deferred := b.DrainDeferredDigest()
	if len(deferred) != 1 || deferred[0].DedupeKey != "dispatch:VRN-3:R1" {
		t.Fatalf("unexpected deferred digest: %+v", deferred)
	}
	if len(b.DrainDeferredDigest()) != 0 {
		t.Fatal("second DrainDeferredDigest must be empty")
	}

	// Advancing past sliding window prunes old samples and restores budget.
	clk.Advance(11 * time.Minute)
	b.RecordProcessedEvents(20)
	snapAfter := b.Snapshot()
	if snapAfter.Exceeded || snapAfter.CardsCreated != 0 || snapAfter.ProcessedEvents != 20 {
		t.Fatalf("expected pruned window to reset exceeded state, got %+v", snapAfter)
	}
}

func TestEventCoalescerAsyncStartStopAndRace(t *testing.T) {
	defer goleak.VerifyNone(t)
	var (
		got      CoalescedBatch
		elapsed  time.Duration
		timedOut bool
	)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		batches := make(chan CoalescedBatch, 8)
		c := NewEventCoalescer(CoalescerConfig{
			CoalesceWindow: 500 * time.Millisecond,
			P1Window:       50 * time.Millisecond,
			MaxWait:        2 * time.Second,
			OnBatch: func(_ context.Context, b CoalescedBatch) {
				batches <- b
			},
		})
		c.Start(ctx)
		defer c.Stop()

		// Concurrent pushes + Stats reads to exercise -race detector.
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				c.Push(CoalescerEvent{Kind: "mail", Task: "VRN-372", Rev: int64(idx + 1), StateDigest: "async-d1"})
				_ = c.Stats()
			}(i)
		}
		wg.Wait()
		synctest.Wait()

		// P0 wakes the async loop immediately without waiting 500ms.
		start := time.Now()
		c.Push(CoalescerEvent{Kind: "operator_message", Instruction: "wake", Rev: 99, StateDigest: "async-d1"})
		synctest.Wait()
		select {
		case got = <-batches:
			elapsed = time.Since(start)
		case <-time.After(2 * time.Second):
			timedOut = true
		}
	})
	if timedOut {
		t.Fatal("timed out waiting for async P0 batch")
	}
	if got.Priority != PriorityP0 || !got.HasOperatorMsg || got.TriggerRev != 99 {
		t.Fatalf("unexpected async P0 batch: %+v", got)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("P0 async flush took %v, expected immediate (<400ms)", elapsed)
	}
}

func TestEventCoalescerAsyncTimersDeterministicSynctest(t *testing.T) {
	defer goleak.VerifyNone(t)
	var (
		earlyP2, earlyMaxWait, earlyP1 bool
		gotP2, gotMaxWait, gotP1       bool
		p2Batch, maxWaitBatch, p1Batch CoalescedBatch
	)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		batches := make(chan CoalescedBatch, 8)
		c := NewEventCoalescer(CoalescerConfig{
			CoalesceWindow: time.Second,
			P1Window:       200 * time.Millisecond,
			MaxWait:        2500 * time.Millisecond,
			OnBatch: func(_ context.Context, b CoalescedBatch) {
				batches <- b
			},
		})
		c.Start(ctx)
		defer c.Stop()

		// 1. P2 event waits full CoalesceWindow before flushing.
		c.Push(CoalescerEvent{Kind: "decision", Task: "VRN-450", Rev: 1})
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		select {
		case <-batches:
			earlyP2 = true
		default:
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case p2Batch = <-batches:
			gotP2 = true
		default:
		}

		// 2. Continuous P2 burst caps deterministically at MaxWait (2500ms).
		c.Push(CoalescerEvent{Kind: "oob_git", Task: "VRN-450", Rev: 10})
		for step := 1; step <= 3; step++ {
			time.Sleep(600 * time.Millisecond)
			c.Push(CoalescerEvent{Kind: "oob_git", Task: "VRN-450", Rev: int64(10 + step)})
		}
		time.Sleep(699 * time.Millisecond) // 2499ms total
		synctest.Wait()
		select {
		case <-batches:
			earlyMaxWait = true
		default:
		}
		time.Sleep(time.Millisecond) // 2500ms total
		synctest.Wait()
		select {
		case maxWaitBatch = <-batches:
			gotMaxWait = true
		default:
		}

		// 3. P1 arriving during pending P2 tightens timer to P1Window (200ms).
		c.Push(CoalescerEvent{Kind: "intake_ready", EntityKey: "job-1", Rev: 20})
		time.Sleep(100 * time.Millisecond)
		c.Push(CoalescerEvent{Kind: "dispatch_stalled", EntityKey: "disp-1", Rev: 21})
		time.Sleep(199 * time.Millisecond)
		synctest.Wait()
		select {
		case <-batches:
			earlyP1 = true
		default:
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case p1Batch = <-batches:
			gotP1 = true
		default:
		}
	})
	if earlyP2 || !gotP2 || p2Batch.Priority != PriorityP2 || p2Batch.TriggerRev != 1 {
		t.Fatalf("unexpected P2 debounce result: early=%v got=%v batch=%+v", earlyP2, gotP2, p2Batch)
	}
	if earlyMaxWait || !gotMaxWait || maxWaitBatch.RawEventCount != 4 || maxWaitBatch.TriggerRev != 13 {
		t.Fatalf("unexpected MaxWait cap result: early=%v got=%v batch=%+v", earlyMaxWait, gotMaxWait, maxWaitBatch)
	}
	if earlyP1 || !gotP1 || p1Batch.Priority != PriorityP1 || p1Batch.TriggerRev != 21 {
		t.Fatalf("unexpected P1 tighten result: early=%v got=%v batch=%+v", earlyP1, gotP1, p1Batch)
	}
}

func TestCoalescerAppliesSavedWindowToNextBatch(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	c := NewEventCoalescer(CoalescerConfig{Now: func() time.Time { return now }})
	checkDeadline := func(wait time.Duration) {
		t.Helper()
		deadline, exists := c.NextDeadline()
		if !exists || !deadline.Equal(now.Add(wait)) {
			t.Fatalf("deadline=%v exists=%t, want %v", deadline, exists, now.Add(wait))
		}
	}
	c.SetCoalesceWindow(500 * time.Millisecond)
	c.Push(CoalescerEvent{Kind: "decision"})
	checkDeadline(500 * time.Millisecond)
	c.SetCoalesceWindow(10 * time.Second)
	checkDeadline(500 * time.Millisecond)
	if _, ok := c.ForceFlush(t.Context()); !ok {
		t.Fatal("expected pending batch")
	}
	c.Push(CoalescerEvent{Kind: "decision"})
	checkDeadline(10 * time.Second)
	c.Push(CoalescerEvent{Kind: "critical"})
	checkDeadline(time.Second)
	if !c.Push(CoalescerEvent{Kind: "operator_message"}) {
		t.Fatal("P0 did not request immediate flush")
	}
	checkDeadline(0)
	if batch, ok := c.FlushDue(t.Context()); !ok || batch.Priority != PriorityP0 {
		t.Fatalf("expected immediate P0 batch, got %+v (%t)", batch, ok)
	}
}

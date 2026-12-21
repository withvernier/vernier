package coord

import (
	"testing"
	"time"
)

func TestComputeOperatorOversightEmptyAndInvalid(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)

	empty := ComputeOperatorOversight(nil, now)
	if empty.DecisionsTotal != 0 || empty.ApprovedCount != 0 || empty.InterventionsCount != 0 ||
		empty.CleanStreak != 0 || empty.FastApprovalsCount != 0 || empty.FastStreakMax != 0 ||
		empty.InterventionRate != 0 || empty.MedianReviewSec != 0 ||
		empty.RubberStampRisk != HedwigRubberStampLow || empty.CooldownRecommended {
		t.Fatalf("empty summary = %+v, want zeroed low-risk", empty)
	}

	invalid := ComputeOperatorOversight([]OversightDecision{
		{CreatedAt: now.Add(-10 * time.Second), Verdict: "approve"},
		{CreatedAt: now.Add(-10 * time.Second), DecidedAt: now, Verdict: "   "},
	}, now)
	if invalid.DecisionsTotal != 0 || invalid.RubberStampRisk != HedwigRubberStampLow || invalid.CooldownRecommended {
		t.Fatalf("invalid decisions summary = %+v, want zeroed low-risk", invalid)
	}
}

func TestComputeOperatorOversightFastApproveThresholdsAndStreaks(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)
	mk := func(offsetSec int, dur time.Duration, verdict string) OversightDecision {
		c := base.Add(time.Duration(offsetSec) * time.Second)
		return OversightDecision{CreatedAt: c, DecidedAt: c.Add(dur), Verdict: verdict}
	}

	t.Run("exact_15s_is_not_fast", func(t *testing.T) {
		decisions := []OversightDecision{
			mk(0, 15*time.Second, "approve"),
			mk(30, 15*time.Second, "approved"),
			mk(60, 15*time.Second, "accepted"),
		}
		got := ComputeOperatorOversight(decisions, base.Add(2*time.Minute))
		if got.FastApprovalsCount != 0 || got.FastStreakMax != 0 || got.MedianReviewSec != 15 {
			t.Fatalf("15s boundary = %+v, want 0 fast / streak 0 / median 15", got)
		}
		if got.RubberStampRisk != HedwigRubberStampLow || got.CooldownRecommended {
			t.Fatalf("3 decisions at 15s = (%q, %v), want (low, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("three_fast_approvals_trigger_elevated", func(t *testing.T) {
		decisions := []OversightDecision{
			mk(0, 14900*time.Millisecond, "approve"),
			mk(30, 10*time.Second, "accept"),
			mk(60, 8*time.Second, "merged"),
		}
		got := ComputeOperatorOversight(decisions, base.Add(2*time.Minute))
		if got.DecisionsTotal != 3 || got.ApprovedCount != 3 || got.CleanStreak != 3 ||
			got.FastApprovalsCount != 3 || got.FastStreakMax != 3 {
			t.Fatalf("three fast counts = %+v", got)
		}
		if got.MedianReviewSec != 10 {
			t.Fatalf("median = %v, want 10", got.MedianReviewSec)
		}
		if got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("five_fast_approvals_trigger_high_and_cooldown", func(t *testing.T) {
		decisions := make([]OversightDecision, 0, 5)
		for i := range 5 {
			decisions = append(decisions, mk(i*20, 6*time.Second, "approve"))
		}
		got := ComputeOperatorOversight(decisions, base.Add(3*time.Minute))
		if got.FastStreakMax != 5 || got.FastApprovalsCount != 5 || got.CleanStreak != 5 {
			t.Fatalf("five fast counts = %+v", got)
		}
		if got.RubberStampRisk != HedwigRubberStampHigh || !got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (high, true)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("intervention_resets_clean_and_fast_streaks", func(t *testing.T) {
		decisions := []OversightDecision{
			mk(0, 8*time.Second, "approve"),
			mk(20, 9*time.Second, "approve"),
			mk(40, 10*time.Second, "approve"),
			mk(80, 40*time.Second, "changes_requested"),
			mk(150, 11*time.Second, "approve"),
			mk(180, 12*time.Second, "approve"),
		}
		got := ComputeOperatorOversight(decisions, base.Add(5*time.Minute))
		if got.DecisionsTotal != 6 || got.ApprovedCount != 5 || got.InterventionsCount != 1 ||
			got.CleanStreak != 2 || got.FastApprovalsCount != 5 || got.FastStreakMax != 3 {
			t.Fatalf("mixed streak = %+v", got)
		}
		if got.InterventionRate != 0.1667 {
			t.Fatalf("intervention_rate = %v, want 0.1667", got.InterventionRate)
		}
		if got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})
}

func TestComputeOperatorOversightUnmeasuredApproveAndDurationClamping(t *testing.T) {
	base := time.Date(2026, 4, 20, 10, 0, 0, 0, time.UTC)

	t.Run("unmeasured_first_approve_counts_toward_streak", func(t *testing.T) {
		// Unmeasured first approval followed by 2 fast approvals (<15s) -> streak reaches 3 (elevated).
		decisions := []OversightDecision{
			{DecidedAt: base, Verdict: "approve"},
			{DecidedAt: base.Add(5 * time.Second), Verdict: "approve"},
			{DecidedAt: base.Add(10 * time.Second), Verdict: "approve"},
		}
		got := ComputeOperatorOversight(decisions, base.Add(time.Minute))
		if got.FastStreakMax != 3 || got.FastApprovalsCount != 2 || got.MedianReviewSec != 5 {
			t.Fatalf("unmeasured streak = %+v, want streak=3 fastCount=2 median=5", got)
		}
		if got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
			t.Fatalf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
		}
	})

	t.Run("unmeasured_then_four_fast_reaches_high", func(t *testing.T) {
		decisions := []OversightDecision{
			{DecidedAt: base, Verdict: "approve"},
			{DecidedAt: base.Add(4 * time.Second), Verdict: "approve"},
			{DecidedAt: base.Add(8 * time.Second), Verdict: "approve"},
			{DecidedAt: base.Add(12 * time.Second), Verdict: "approve"},
			{DecidedAt: base.Add(16 * time.Second), Verdict: "approve"},
		}
		got := ComputeOperatorOversight(decisions, base.Add(time.Minute))
		if got.FastStreakMax != 5 || got.RubberStampRisk != HedwigRubberStampHigh || !got.CooldownRecommended {
			t.Fatalf("unmeasured 5-streak = %+v, want streak=5 high cooldown=true", got)
		}
	})

	t.Run("inter_shift_gap_excluded_from_median_and_created_clamped_to_prev_decided", func(t *testing.T) {
		// Out-of-order input also tests deterministic sorting.
		decisions := []OversightDecision{
			{CreatedAt: base.Add(2 * time.Hour), DecidedAt: base.Add(2*time.Hour + 10*time.Second), Verdict: "approve"},
			{DecidedAt: base, Verdict: "approve"},
			{DecidedAt: base.Add(2 * time.Hour), Verdict: "approve"},
			{CreatedAt: base.Add(2 * time.Hour), DecidedAt: base.Add(2*time.Hour + 20*time.Second), Verdict: "approve"},
		}
		got := ComputeOperatorOversight(decisions, base.Add(3*time.Hour))
		// Durations: idx0 none; idx1 7200s (>3600 excluded); idx2 10s; idx3 clamped from prevDecided (2h+10s) -> 10s.
		if got.MedianReviewSec != 10 {
			t.Fatalf("median = %v, want 10 (clamped and >3600s excluded)", got.MedianReviewSec)
		}
	})
}

func TestComputeOperatorOversightVolumeMedianThresholds(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)
	build := func(n int, durSec int, returns int) []OversightDecision {
		out := make([]OversightDecision, 0, n)
		for i := range n {
			c := base.Add(time.Duration(i*60) * time.Second)
			verdict := "approve"
			if i < returns {
				verdict = "return"
			}
			out = append(out, OversightDecision{
				CreatedAt: c,
				DecidedAt: c.Add(time.Duration(durSec) * time.Second),
				Verdict:   verdict,
			})
		}
		return out
	}

	// 4 decisions with 24s median (< 25s) -> elevated.
	if got := ComputeOperatorOversight(build(4, 24, 1), base.Add(10*time.Minute)); got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
		t.Fatalf("4 decisions at 24s = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
	}
	// 4 decisions with 25s median (== 25s) -> low.
	if got := ComputeOperatorOversight(build(4, 25, 0), base.Add(10*time.Minute)); got.RubberStampRisk != HedwigRubberStampLow {
		t.Fatalf("4 decisions at 25s = %q, want low", got.RubberStampRisk)
	}
	// 8 decisions, 0 returns, 19s median (< 20s) -> high + cooldown.
	if got := ComputeOperatorOversight(build(8, 19, 0), base.Add(10*time.Minute)); got.RubberStampRisk != HedwigRubberStampHigh || !got.CooldownRecommended {
		t.Fatalf("8 decisions 0 returns 19s = (%q, %v), want (high, true)", got.RubberStampRisk, got.CooldownRecommended)
	}
	// 8 decisions, 1 return, 19s median -> elevated (not high because intervention > 0).
	if got := ComputeOperatorOversight(build(8, 19, 1), base.Add(10*time.Minute)); got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
		t.Fatalf("8 decisions 1 return 19s = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
	}
	// 8 decisions, 0 returns, 20s median (== 20s) -> elevated (< 25s, not < 20s).
	if got := ComputeOperatorOversight(build(8, 20, 0), base.Add(10*time.Minute)); got.RubberStampRisk != HedwigRubberStampElevated || got.CooldownRecommended {
		t.Fatalf("8 decisions 0 returns 20s = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
	}
}

func TestComputeOperatorOversightContinuousSessionCooldown(t *testing.T) {
	base := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	makeSession := func(count int, gapAt6 time.Duration) []OversightDecision {
		out := make([]OversightDecision, 0, count)
		cursor := base
		for i := range count {
			if gapAt6 > 0 && i == 6 {
				cursor = cursor.Add(gapAt6)
			}
			c := cursor
			d := cursor.Add(45 * time.Second)
			verdict := "approve"
			if i%4 == 0 {
				verdict = "return"
			}
			out = append(out, OversightDecision{CreatedAt: c, DecidedAt: d, Verdict: verdict})
			cursor = d.Add(2 * time.Minute)
		}
		return out
	}

	cont := makeSession(12, 0)
	// Zero windowEnd defaults to last DecidedAt.
	gotCont := ComputeOperatorOversight(cont, time.Time{})
	if gotCont.RubberStampRisk != HedwigRubberStampLow || !gotCont.CooldownRecommended {
		t.Fatalf("12 continuous decisions = (%q, %v), want (low, true)", gotCont.RubberStampRisk, gotCont.CooldownRecommended)
	}

	// Pause of 5m breaks continuous run.
	withPause := makeSession(12, 5*time.Minute)
	gotPause := ComputeOperatorOversight(withPause, withPause[len(withPause)-1].DecidedAt.Add(time.Minute))
	if gotPause.CooldownRecommended {
		t.Fatalf("12 decisions with 5m break must not trigger cooldown: %+v", gotPause)
	}

	// 11 continuous decisions are below threshold (12).
	shortRun := makeSession(11, 0)
	gotShort := ComputeOperatorOversight(shortRun, shortRun[len(shortRun)-1].DecidedAt.Add(time.Minute))
	if gotShort.CooldownRecommended {
		t.Fatalf("11 continuous decisions must not trigger cooldown: %+v", gotShort)
	}
}

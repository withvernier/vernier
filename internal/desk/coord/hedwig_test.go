package coord

import (
	"slices"
	"strings"
	"testing"
)

func TestEvaluateHedwigCalibrationPromoteAndCeiling(t *testing.T) {
	cases := []struct {
		name      string
		cur       string
		wantLevel string
		wantDir   string
	}{
		{"a0_to_a1", ControlLevelA0, ControlLevelA1, HedwigDirectionPromote},
		{"a1_to_a2", ControlLevelA1, ControlLevelA2, HedwigDirectionPromote},
		{"a2_to_a3", ControlLevelA2, ControlLevelA3, HedwigDirectionPromote},
		{"a3_to_a4", ControlLevelA3, ControlLevelA4, HedwigDirectionPromote},
		{"a4_ceiling", ControlLevelA4, ControlLevelA4, HedwigDirectionHold},
		{"legacy_semi_auto", AutonomyModeSemiAuto, ControlLevelA3, HedwigDirectionPromote},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			advice := EvaluateHedwigCalibration(HedwigSignals{
				CurrentLevel:    tc.cur,
				RecentDecisions: 10,
				CleanStreak:     8,
			})
			if advice.SuggestedLevel != tc.wantLevel || advice.Direction != tc.wantDir {
				t.Fatalf("got level=%q dir=%q, want level=%q dir=%q (%+v)",
					advice.SuggestedLevel, advice.Direction, tc.wantLevel, tc.wantDir, advice)
			}
			if advice.ReasonCode != HedwigReasonCleanStreakReady {
				t.Fatalf("reason_code = %q, want %q", advice.ReasonCode, HedwigReasonCleanStreakReady)
			}
			if strings.TrimSpace(advice.Reason) == "" {
				t.Fatalf("expected non-empty Reason")
			}
		})
	}
}

func TestEvaluateHedwigCalibrationDemoteAndFloor(t *testing.T) {
	cases := []struct {
		name      string
		sig       HedwigSignals
		wantLevel string
		wantDir   string
		wantCode  string
	}{
		{
			name: "eval_failure_demotes_one_step",
			sig: HedwigSignals{
				CurrentLevel: ControlLevelA3,
				EvalFailures: 1,
				CleanStreak:  12,
			},
			wantLevel: ControlLevelA2,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonEvalOrGuard,
		},
		{
			name: "test_guard_finding_demotes_one_step",
			sig: HedwigSignals{
				CurrentLevel:      ControlLevelA2,
				TestGuardFindings: 1,
			},
			wantLevel: ControlLevelA1,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonEvalOrGuard,
		},
		{
			name: "eval_failure_at_a0_hits_floor",
			sig: HedwigSignals{
				CurrentLevel: ControlLevelA0,
				EvalFailures: 2,
			},
			wantLevel: ControlLevelA0,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonEvalOrGuard,
		},
		{
			name: "spec_conflict_spike_demotes",
			sig: HedwigSignals{
				CurrentLevel:      ControlLevelA4,
				SpecTestConflicts: 2,
			},
			wantLevel: ControlLevelA3,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonSpecConflictSpike,
		},
		{
			name: "high_return_rate_at_threshold",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA2,
				RecentDecisions: 20,
				RecentReturns:   7,
			},
			wantLevel: ControlLevelA1,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonHighReturnRate,
		},
		{
			name: "high_return_rate_four_decisions",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA1,
				RecentDecisions: 4,
				RecentReturns:   2,
			},
			wantLevel: ControlLevelA0,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonHighReturnRate,
		},
		{
			name: "unknown_level_fails_closed_to_a0",
			sig: HedwigSignals{
				CurrentLevel: "unknown",
				EvalFailures: 1,
			},
			wantLevel: ControlLevelA0,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonEvalOrGuard,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			advice := EvaluateHedwigCalibration(tc.sig)
			if advice.SuggestedLevel != tc.wantLevel || advice.Direction != tc.wantDir || advice.ReasonCode != tc.wantCode {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q): %+v",
					advice.SuggestedLevel, advice.Direction, advice.ReasonCode,
					tc.wantLevel, tc.wantDir, tc.wantCode, advice)
			}
		})
	}
}

type hedwigCalibCase struct {
	name      string
	sig       HedwigSignals
	wantLevel string
	wantDir   string
	wantCode  string
}

func runHedwigCalibCases(t *testing.T, cases []hedwigCalibCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			advice := EvaluateHedwigCalibration(tc.sig)
			if advice.SuggestedLevel != tc.wantLevel ||
				advice.Direction != tc.wantDir ||
				advice.ReasonCode != tc.wantCode {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q): %+v",
					advice.SuggestedLevel, advice.Direction, advice.ReasonCode,
					tc.wantLevel, tc.wantDir, tc.wantCode, advice)
			}
		})
	}
}

func TestEvaluateHedwigCalibrationHoldBoundaries(t *testing.T) {
	runHedwigCalibCases(t, []hedwigCalibCase{
		{
			name: "short_streak_holds_balanced",
			sig: HedwigSignals{
				CurrentLevel: ControlLevelA1,
				CleanStreak:  7,
			},
			wantLevel: ControlLevelA1,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonBalanced,
		},
		{
			name: "few_decisions_with_returns_holds_balanced",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA2,
				RecentDecisions: 3,
				RecentReturns:   2,
			},
			wantLevel: ControlLevelA2,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonBalanced,
		},
		{
			name: "single_spec_conflict_blocks_promote",
			sig: HedwigSignals{
				CurrentLevel:      ControlLevelA2,
				CleanStreak:       12,
				SpecTestConflicts: 1,
			},
			wantLevel: ControlLevelA2,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonBalanced,
		},
	})
}

func TestEvaluateAgentReliabilityGuard(t *testing.T) {
	cleanSig := HedwigSignals{RecentDecisions: 8, CleanStreak: 8}

	t.Run("clean_signals_do_not_block", func(t *testing.T) {
		for _, risk := range []string{"low", "medium", "high", "all"} {
			chk := EvaluateAgentReliabilityGuard(cleanSig, risk)
			if chk.BlockAutoDelegation || len(chk.Reasons) != 0 || chk.Reason != "" {
				t.Fatalf("expected clean signals not to block for risk=%q, got %+v", risk, chk)
			}
		}
	})

	t.Run("low_risk_not_blocked_even_under_agent_incidents", func(t *testing.T) {
		sig := HedwigSignals{EvalFailures: 1, TestGuardFindings: 1, SpecTestConflicts: 1}
		chk := EvaluateAgentReliabilityGuard(sig, "low")
		if chk.BlockAutoDelegation || len(chk.Reasons) != 0 {
			t.Fatalf("low-risk decision must not be blocked: %+v", chk)
		}
	})

	incidentCases := []struct {
		name       string
		sig        HedwigSignals
		risk       string
		wantReason string
	}{
		{
			name:       "eval_failures_block_high_risk",
			sig:        HedwigSignals{EvalFailures: 1},
			risk:       "high",
			wantReason: "eval_failures",
		},
		{
			name:       "test_guard_findings_block_medium_risk",
			sig:        HedwigSignals{TestGuardFindings: 2},
			risk:       "medium",
			wantReason: "test_guard_findings",
		},
		{
			name:       "spec_test_conflicts_block_high_risk",
			sig:        HedwigSignals{SpecTestConflicts: 1},
			risk:       "high",
			wantReason: "spec_test_conflicts",
		},
		{
			name:       "high_return_rate_blocks_high_risk",
			sig:        HedwigSignals{RecentDecisions: 4, RecentReturns: 2},
			risk:       "high",
			wantReason: HedwigReasonHighReturnRate,
		},
		{
			name:       "unknown_empty_risk_fails_closed",
			sig:        HedwigSignals{EvalFailures: 1},
			risk:       "",
			wantReason: "eval_failures",
		},
	}

	for _, tc := range incidentCases {
		t.Run(tc.name, func(t *testing.T) {
			chk := EvaluateAgentReliabilityGuard(tc.sig, tc.risk)
			if !chk.BlockAutoDelegation || !slices.Contains(chk.Reasons, tc.wantReason) || chk.Reason == "" {
				t.Fatalf("expected block with reason %q, got %+v", tc.wantReason, chk)
			}
		})
	}

	t.Run("return_rate_below_threshold_or_sample_size_does_not_block", func(t *testing.T) {
		for _, sig := range []HedwigSignals{
			{RecentDecisions: 3, RecentReturns: 2},
			{RecentDecisions: 10, RecentReturns: 3},
		} {
			chk := EvaluateAgentReliabilityGuard(sig, "high")
			if chk.BlockAutoDelegation {
				t.Fatalf("expected no block for %+v, got %+v", sig, chk)
			}
		}
	})
}

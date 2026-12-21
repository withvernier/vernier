package coord

import (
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
				RubberStampRisk: HedwigRubberStampLow,
				MedianReviewSec: 45,
			})
			if advice.SuggestedLevel != tc.wantLevel || advice.Direction != tc.wantDir {
				t.Fatalf("got level=%q dir=%q, want level=%q dir=%q (%+v)",
					advice.SuggestedLevel, advice.Direction, tc.wantLevel, tc.wantDir, advice)
			}
			if advice.ReasonCode != HedwigReasonCleanStreakReady {
				t.Fatalf("reason_code = %q, want %q", advice.ReasonCode, HedwigReasonCleanStreakReady)
			}
			if advice.AntiRubberStampActive {
				t.Fatalf("expected AntiRubberStampActive=false, got true")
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
				CurrentLevel:    ControlLevelA3,
				EvalFailures:    1,
				CleanStreak:     12,
				RubberStampRisk: HedwigRubberStampLow,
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
				RubberStampRisk:   HedwigRubberStampLow,
			},
			wantLevel: ControlLevelA1,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonEvalOrGuard,
		},
		{
			name: "eval_failure_at_a0_hits_floor",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA0,
				EvalFailures:    2,
				RubberStampRisk: HedwigRubberStampLow,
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
				RubberStampRisk:   HedwigRubberStampLow,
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
				RubberStampRisk: HedwigRubberStampLow,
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
				RubberStampRisk: HedwigRubberStampLow,
			},
			wantLevel: ControlLevelA0,
			wantDir:   HedwigDirectionDemote,
			wantCode:  HedwigReasonHighReturnRate,
		},
		{
			name: "unknown_level_fails_closed_to_a0",
			sig: HedwigSignals{
				CurrentLevel:    "unknown",
				EvalFailures:    1,
				RubberStampRisk: HedwigRubberStampLow,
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
	name       string
	sig        HedwigSignals
	wantLevel  string
	wantDir    string
	wantCode   string
	wantActive bool
}

func runHedwigCalibCases(t *testing.T, cases []hedwigCalibCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			advice := EvaluateHedwigCalibration(tc.sig)
			if advice.SuggestedLevel != tc.wantLevel ||
				advice.Direction != tc.wantDir ||
				advice.ReasonCode != tc.wantCode ||
				advice.AntiRubberStampActive != tc.wantActive {
				t.Fatalf("got (%q, %q, %q, active=%v), want (%q, %q, %q, active=%v): %+v",
					advice.SuggestedLevel, advice.Direction, advice.ReasonCode, advice.AntiRubberStampActive,
					tc.wantLevel, tc.wantDir, tc.wantCode, tc.wantActive, advice)
			}
		})
	}
}

func TestEvaluateHedwigCalibrationRubberStampBrake(t *testing.T) {
	runHedwigCalibCases(t, []hedwigCalibCase{
		{
			name: "high_rubber_stamp_blocks_promote_at_a2",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA2,
				CleanStreak:     14,
				RubberStampRisk: HedwigRubberStampHigh,
			},
			wantLevel:  ControlLevelA2,
			wantDir:    HedwigDirectionHold,
			wantCode:   HedwigReasonRubberStampBrake,
			wantActive: true,
		},
		{
			name: "high_rubber_stamp_demotes_a3_to_a2",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA3,
				CleanStreak:     14,
				RubberStampRisk: HedwigRubberStampHigh,
			},
			wantLevel:  ControlLevelA2,
			wantDir:    HedwigDirectionDemote,
			wantCode:   HedwigReasonRubberStampBrake,
			wantActive: true,
		},
		{
			name: "cooldown_recommended_demotes_a4_to_a3",
			sig: HedwigSignals{
				CurrentLevel:        ControlLevelA4,
				CleanStreak:         14,
				RubberStampRisk:     HedwigRubberStampLow,
				CooldownRecommended: true,
			},
			wantLevel:  ControlLevelA3,
			wantDir:    HedwigDirectionDemote,
			wantCode:   HedwigReasonRubberStampBrake,
			wantActive: true,
		},
		{
			name: "incident_plus_high_rubber_stamp_marks_active_and_demotes_one_step",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA4,
				EvalFailures:    1,
				RubberStampRisk: HedwigRubberStampHigh,
			},
			wantLevel:  ControlLevelA3,
			wantDir:    HedwigDirectionDemote,
			wantCode:   HedwigReasonEvalOrGuard,
			wantActive: true,
		},
	})
}

func TestEvaluateHedwigCalibrationHoldBoundaries(t *testing.T) {
	runHedwigCalibCases(t, []hedwigCalibCase{
		{
			name: "elevated_rubber_stamp_forbids_promote_above_a2",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA2,
				CleanStreak:     15,
				RubberStampRisk: HedwigRubberStampElevated,
			},
			wantLevel: ControlLevelA2,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonBalanced,
		},
		{
			name: "short_streak_holds_balanced",
			sig: HedwigSignals{
				CurrentLevel:    ControlLevelA1,
				CleanStreak:     7,
				RubberStampRisk: HedwigRubberStampLow,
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
				RubberStampRisk: HedwigRubberStampLow,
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
				RubberStampRisk:   HedwigRubberStampLow,
			},
			wantLevel: ControlLevelA2,
			wantDir:   HedwigDirectionHold,
			wantCode:  HedwigReasonBalanced,
		},
	})
}

func TestEvaluateAntiRubberStamp(t *testing.T) {
	highSig := HedwigSignals{RubberStampRisk: HedwigRubberStampHigh}
	cooldownSig := HedwigSignals{RubberStampRisk: HedwigRubberStampLow, CooldownRecommended: true}
	lowSig := HedwigSignals{RubberStampRisk: HedwigRubberStampLow}
	elevatedSig := HedwigSignals{RubberStampRisk: HedwigRubberStampElevated}

	t.Run("inactive_signals_do_not_block", func(t *testing.T) {
		for _, sig := range []HedwigSignals{lowSig, elevatedSig} {
			chk := EvaluateAntiRubberStamp(sig, "high", "A3", []string{"internal/security/taint.go"})
			if chk.RequireDeliberateConfirm || chk.BlockAutoDelegation || chk.PromptReason != "" {
				t.Fatalf("expected inactive check, got %+v", chk)
			}
		}
	})

	t.Run("low_risk_non_critical_not_blocked_even_under_high_risk", func(t *testing.T) {
		chk := EvaluateAntiRubberStamp(highSig, "low", "A2", []string{"docs/guide.md", "mytestguard/helper.go"})
		if chk.RequireDeliberateConfirm || chk.BlockAutoDelegation {
			t.Fatalf("low-risk decision must not be blocked: %+v", chk)
		}
	})

	t.Run("high_risk_triggers_block", func(t *testing.T) {
		chk := EvaluateAntiRubberStamp(highSig, "high", "A2", []string{"internal/app/service.go"})
		if !chk.RequireDeliberateConfirm || !chk.BlockAutoDelegation || chk.PromptReason == "" {
			t.Fatalf("expected high-risk block, got %+v", chk)
		}
	})

	t.Run("gate_a3_triggers_block", func(t *testing.T) {
		for _, gate := range []string{"A3", "a3", "L3"} {
			chk := EvaluateAntiRubberStamp(highSig, "low", gate, []string{"internal/app/service.go"})
			if !chk.RequireDeliberateConfirm || !chk.BlockAutoDelegation {
				t.Fatalf("gate %q must trigger block: %+v", gate, chk)
			}
		}
	})

	criticalPaths := []string{
		"openspec/specs/work-review/spec.md",
		"docs/adr/ADR-0040.md",
		"sql/migrations/0042_hedwig.sql",
		"internal/desk/sql/migrations/0042_hedwig.sql",
		"internal/eval/runner.go",
		"internal/security/taint.go",
		"testguard/rules.go",
		"internal/gitcheck/testguard/rules.go",
	}
	for _, p := range criticalPaths {
		t.Run("critical_path/"+p, func(t *testing.T) {
			chk := EvaluateAntiRubberStamp(cooldownSig, "low", "A2", []string{p})
			if !chk.RequireDeliberateConfirm || !chk.BlockAutoDelegation || !strings.Contains(chk.PromptReason, p) {
				t.Fatalf("path %q must trigger block with path in reason: %+v", p, chk)
			}
		})
	}
}

package coord

import (
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestControlLevelsAndCalibration(t *testing.T) {
	for _, raw := range []string{"l3", "unknown", ""} {
		if _, ok := NormalizeControlLevel(raw); ok {
			t.Fatalf("accepted %q", raw)
		}
	}
	for raw, want := range map[string]string{" STRICT ": "a0", "semi_auto": "a2", " A3 ": "a3", "green_autopilot": "a4"} {
		if got, ok := NormalizeControlLevel(raw); !ok || got != want {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
	if ControlLevelToLegacyMode(ControlLevelA3) != ControlLevelA3 ||
		!(ControlLevelRank(ControlLevelA0) < ControlLevelRank(ControlLevelA1) &&
			ControlLevelRank(ControlLevelA1) < ControlLevelRank(ControlLevelA2) &&
			ControlLevelRank(ControlLevelA2) < ControlLevelRank(ControlLevelA3) &&
			ControlLevelRank(ControlLevelA3) < ControlLevelRank(ControlLevelA4)) {
		t.Fatalf("invalid A3 rank/mode mapping")
	}
	if stage, ok := deskkit.NormalizeGateStage("l3"); !ok || stage != "A3" {
		t.Fatalf("stage %q %v", stage, ok)
	}
	down := ComputeAutonomyCalibration("a4", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 8, OverrideCount: 2})
	if down.SuggestedLevel != "a3" || down.OverrideRate != 0.25 {
		t.Fatalf("calibration %+v", down)
	}
	downA3 := ComputeAutonomyCalibration("a3", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 8, OverrideCount: 2})
	if downA3.SuggestedLevel != "a2" {
		t.Fatalf("a3 downgrade calibration %+v", downA3)
	}
	up := ComputeAutonomyCalibration("a0", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 10})
	if up.SuggestedLevel != "a1" {
		t.Fatalf("calibration %+v", up)
	}
	upA2 := ComputeAutonomyCalibration("a2", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 10})
	if upA2.SuggestedLevel != "a3" {
		t.Fatalf("a2 upgrade calibration %+v", upA2)
	}
	upA3 := ComputeAutonomyCalibration("a3", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 10})
	if upA3.SuggestedLevel != "a4" {
		t.Fatalf("a3 upgrade calibration %+v", upA3)
	}
}

func TestAutonomyGateRejectsUnsafeDecisions(t *testing.T) {
	yes := true
	a2Cfg := AutonomySettings{ControlLevel: "a2"}
	a3Cfg := AutonomySettings{ControlLevel: "a3"}
	a4Cfg := AutonomySettings{ControlLevel: "a4"}
	baseA2 := AutonomyGateInput{Stage: "A2", ItemKind: "submit", Risk: "low", EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes}
	base := AutonomyGateInput{Stage: "A4", ItemKind: "merge", Risk: "low", EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes, MergeChecksPassed: &yes}
	if d := EvaluateAutonomyGate(a4Cfg, base); !d.Allowed {
		t.Fatalf("valid merge blocked: %+v", d)
	}
	a3Cases := map[string]func(*AutonomyGateInput){
		"A3":        func(i *AutonomyGateInput) { i.Stage = "A3"; i.ItemKind = "critical" },
		"taint":     func(i *AutonomyGateInput) { i.Tainted = true },
		"untrusted": func(i *AutonomyGateInput) { i.SourceUntrusted = true },
		"high-risk": func(i *AutonomyGateInput) { i.Risk = "high" },
		"perimeter": func(i *AutonomyGateInput) { i.Paths = []string{"internal/security/taint.go"} },
	}
	for name, change := range a3Cases {
		t.Run(name, func(t *testing.T) {
			in := baseA2
			change(&in)
			if d := EvaluateAutonomyGate(a2Cfg, in); d.Allowed || len(d.Blockers) == 0 {
				t.Fatalf("a2 must block %s: %+v", name, d)
			}
			if d := EvaluateAutonomyGate(a3Cfg, in); !d.Allowed {
				t.Fatalf("a3 must allow %s: %+v", name, d)
			}
			if d := EvaluateAutonomyGate(a4Cfg, in); !d.Allowed {
				t.Fatalf("a4 must allow %s: %+v", name, d)
			}
		})
	}
	a0Cases := map[string]func(*AutonomyGateInput){
		"missing-tree": func(i *AutonomyGateInput) { i.TreeSHAMatched = nil },
		"dirty":        func(i *AutonomyGateInput) { i.DirtyPaths = []string{"file"} },
		"merge-checks": func(i *AutonomyGateInput) { i.MergeChecksPassed = nil },
	}
	for name, change := range a0Cases {
		t.Run(name, func(t *testing.T) {
			in := base
			change(&in)
			if d := EvaluateAutonomyGate(a4Cfg, in); d.Allowed || len(d.Blockers) == 0 {
				t.Fatalf("unsafe decision %+v", d)
			}
		})
	}
}

func TestAutonomyGateA1ProposalServerAutoAcceptAndAskFailClosed(t *testing.T) {
	yes := true
	a0Cfg := AutonomySettings{ControlLevel: ControlLevelA0}
	a1Cfg := AutonomySettings{ControlLevel: ControlLevelA1}
	a2Cfg := AutonomySettings{ControlLevel: ControlLevelA2}
	a3Cfg := AutonomySettings{ControlLevel: ControlLevelA3}
	a4Cfg := AutonomySettings{ControlLevel: ControlLevelA4}

	baseProposal := AutonomyGateInput{
		Stage: "A1", ItemKind: "proposal", TaskID: "letter:42", PlanVersion: 1,
		LetterID: 42, Risk: RiskLow, Paths: []string{"docs/guide.md"},
	}
	if d := EvaluateAutonomyGate(a0Cfg, baseProposal); d.Allowed {
		t.Fatalf("a0 must block A1 proposal: %+v", d)
	}
	for _, cfg := range []AutonomySettings{a1Cfg, a2Cfg, a3Cfg, a4Cfg} {
		if d := EvaluateAutonomyGate(cfg, baseProposal); !d.Allowed {
			t.Fatalf("%s must allow trusted low-risk proposal without coordinator actor: %+v", cfg.ControlLevel, d)
		}
	}
	if d := EvaluateAutonomyGate(AutonomySettings{ControlLevel: ControlLevelA1, AuditSamplePct: 100}, baseProposal); d.Allowed || !d.AuditSampled {
		t.Fatalf("audit sample must escalate A1 proposal: %+v", d)
	}

	// Blockers for server-side proposal auto-accept on A1..A2; A3/A4 lifts risk/perimeter/taint/untrusted/warnings.
	for _, tc := range []struct {
		name      string
		allowAtA3 bool
		mut       func(*AutonomyGateInput)
	}{
		{"untrusted", true, func(i *AutonomyGateInput) { i.SourceUntrusted = true }},
		{"tainted", true, func(i *AutonomyGateInput) { i.Tainted = true }},
		{"medium-risk", true, func(i *AutonomyGateInput) { i.Risk = RiskMedium }},
		{"perimeter", true, func(i *AutonomyGateInput) { i.Paths = []string{"internal/security/taint.go"} }},
		{"preflight-warnings", true, func(i *AutonomyGateInput) { i.PreflightWarnings = 1 }},
		{"preflight-failed", false, func(i *AutonomyGateInput) { i.PreflightFailed = true }},
		{"wrong-stage", false, func(i *AutonomyGateInput) { i.Stage = "A2" }},
	} {
		t.Run("proposal/"+tc.name, func(t *testing.T) {
			in := baseProposal
			tc.mut(&in)
			for _, cfg := range []AutonomySettings{a1Cfg, a2Cfg} {
				if d := EvaluateAutonomyGate(cfg, in); d.Allowed {
					t.Fatalf("%s must block proposal %s: %+v", cfg.ControlLevel, tc.name, d)
				}
			}
			for _, cfg := range []AutonomySettings{a3Cfg, a4Cfg} {
				if d := EvaluateAutonomyGate(cfg, in); d.Allowed != tc.allowAtA3 {
					t.Fatalf("%s proposal %s got allowed=%v want %v: %+v", cfg.ControlLevel, tc.name, d.Allowed, tc.allowAtA3, d)
				}
			}
		})
	}

	// A1 ask and unknown kinds MUST remain fail-closed without CoordinatorActor across A1..A4.
	askNoActor := AutonomyGateInput{
		Stage: "A1", ItemKind: "ask", TaskID: "t-ask", PlanVersion: 1,
		Risk: RiskLow, Answer: "CSV", AnswerValid: &yes,
	}
	unknownNoActor := AutonomyGateInput{
		Stage: "A1", ItemKind: "", TaskID: "t-unk", PlanVersion: 1, Risk: RiskLow,
	}
	for _, cfg := range []AutonomySettings{a1Cfg, a2Cfg, a3Cfg, a4Cfg} {
		if d := EvaluateAutonomyGate(cfg, askNoActor); d.Allowed {
			t.Fatalf("%s must block A1 ask without coordinator actor: %+v", cfg.ControlLevel, d)
		}
		if d := EvaluateAutonomyGate(cfg, unknownNoActor); d.Allowed {
			t.Fatalf("%s must block unknown A1 kind without coordinator actor: %+v", cfg.ControlLevel, d)
		}
	}
}

func TestEvaluateAutonomyGateWithHedwig(t *testing.T) {
	yes := true
	a2Cfg := AutonomySettings{ControlLevel: ControlLevelA2}
	a3Cfg := AutonomySettings{ControlLevel: ControlLevelA3}
	a4Cfg := AutonomySettings{ControlLevel: ControlLevelA4}

	lowSig := HedwigSignals{CurrentLevel: ControlLevelA3, RubberStampRisk: HedwigRubberStampLow}
	highSig := HedwigSignals{CurrentLevel: ControlLevelA3, RubberStampRisk: HedwigRubberStampHigh}
	cooldownSig := HedwigSignals{CurrentLevel: ControlLevelA4, RubberStampRisk: HedwigRubberStampLow, CooldownRecommended: true}

	greenA3Submit := AutonomyGateInput{
		Stage: "A3", ItemKind: "submit", TaskID: "vrn-819-a3", PlanVersion: 1,
		Risk: deskkit.RiskHigh, EvaluatorPassed: &yes, TreeSHAMatched: &yes,
		TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes,
	}
	greenA2Submit := AutonomyGateInput{
		Stage: "A2", ItemKind: "submit", TaskID: "vrn-819-a2", PlanVersion: 1,
		Risk: RiskLow, EvaluatorPassed: &yes, TreeSHAMatched: &yes,
		TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes,
	}

	t.Run("low_rubber_stamp_allows_normal_delegation", func(t *testing.T) {
		dec, chk := EvaluateAutonomyGateWithHedwig(a3Cfg, greenA3Submit, lowSig, []string{"internal/security/taint.go"})
		if !dec.Allowed {
			t.Fatalf("expected allowed under low rubber-stamp risk: %+v", dec)
		}
		if chk.BlockAutoDelegation || chk.RequireDeliberateConfirm {
			t.Fatalf("unexpected anti-rubber-stamp trigger: %+v", chk)
		}
	})

	t.Run("high_rubber_stamp_allows_low_risk_non_critical_a2", func(t *testing.T) {
		dec, chk := EvaluateAutonomyGateWithHedwig(a2Cfg, greenA2Submit, highSig, []string{"docs/guide.md"})
		if !dec.Allowed {
			t.Fatalf("low-risk non-critical A2 should stay allowed: %+v", dec)
		}
		if chk.BlockAutoDelegation || chk.RequireDeliberateConfirm {
			t.Fatalf("low-risk non-critical A2 should not trigger check: %+v", chk)
		}
	})

	t.Run("high_rubber_stamp_blocks_critical_path_fail_closed", func(t *testing.T) {
		dec, chk := EvaluateAutonomyGateWithHedwig(a2Cfg, greenA2Submit, highSig, []string{"openspec/specs/work-review/spec.md"})
		if dec.Allowed {
			t.Fatalf("critical path under high rubber-stamp must be fail-closed blocked: %+v", dec)
		}
		if !chk.BlockAutoDelegation || !chk.RequireDeliberateConfirm {
			t.Fatalf("expected anti-rubber-stamp block check: %+v", chk)
		}
		if !strings.Contains(dec.Reason, AntiRubberStampGuardReasonCode) {
			t.Fatalf("reason %q must contain %q", dec.Reason, AntiRubberStampGuardReasonCode)
		}
		if len(dec.Blockers) == 0 || len(dec.GateSnapshot.Blockers) == 0 {
			t.Fatalf("expected anti_rubber_stamp_guard blocker recorded in decision and snapshot: %+v", dec)
		}
	})

	t.Run("cooldown_blocks_a4_merge_touching_migration_via_input_paths", func(t *testing.T) {
		mergeIn := AutonomyGateInput{
			Stage: "A4", ItemKind: "merge", TaskID: "vrn-819-merge", PlanVersion: 1,
			Risk: RiskLow, Paths: []string{"internal/desk/sql/migrations/0042_hedwig.sql"},
			EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes,
			ReflexionPassed: &yes, ErosionPassed: &yes, MergeChecksPassed: &yes,
		}
		dec, chk := EvaluateAutonomyGateWithHedwig(a4Cfg, mergeIn, cooldownSig, nil)
		if dec.Allowed {
			t.Fatalf("A4 merge touching sql/migrations during cooldown must be blocked: %+v", dec)
		}
		if !chk.BlockAutoDelegation || !strings.Contains(dec.Reason, AntiRubberStampGuardReasonCode) {
			t.Fatalf("expected anti_rubber_stamp_guard reason: dec=%+v chk=%+v", dec, chk)
		}
	})

	t.Run("already_blocked_decision_stays_blocked_with_check_populated", func(t *testing.T) {
		dec, chk := EvaluateAutonomyGateWithHedwig(a2Cfg, greenA3Submit, highSig, []string{"internal/eval/runner.go"})
		if dec.Allowed {
			t.Fatalf("expected a2 to keep blocking A3 submit: %+v", dec)
		}
		if !chk.RequireDeliberateConfirm || !chk.BlockAutoDelegation {
			t.Fatalf("expected check to report deliberate confirm needed: %+v", chk)
		}
	})
}

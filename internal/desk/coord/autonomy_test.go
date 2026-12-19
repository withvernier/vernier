package coord

import (
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestControlLevelsAndCalibration(t *testing.T) {
	for _, raw := range []string{"a3", "unknown", ""} {
		if _, ok := NormalizeControlLevel(raw); ok {
			t.Fatalf("accepted %q", raw)
		}
	}
	for raw, want := range map[string]string{" STRICT ": "a0", "semi_auto": "a2", "green_autopilot": "a4"} {
		if got, ok := NormalizeControlLevel(raw); !ok || got != want {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
	if stage, ok := deskkit.NormalizeGateStage("l3"); !ok || stage != "A3" {
		t.Fatalf("stage %q %v", stage, ok)
	}
	down := ComputeAutonomyCalibration("a4", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 8, OverrideCount: 2})
	if down.SuggestedLevel != "a2" || down.OverrideRate != 0.25 {
		t.Fatalf("calibration %+v", down)
	}
	up := ComputeAutonomyCalibration("a0", dbgen.AutonomyCalibrationCountsRow{DelegatedCount: 10})
	if up.SuggestedLevel != "a1" {
		t.Fatalf("calibration %+v", up)
	}
}

func TestAutonomyGateRejectsUnsafeDecisions(t *testing.T) {
	yes := true
	cfg := AutonomySettings{ControlLevel: "a4"}
	base := AutonomyGateInput{Stage: "A4", ItemKind: "merge", Risk: "low", EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes, MergeChecksPassed: &yes}
	if d := EvaluateAutonomyGate(cfg, base); !d.Allowed {
		t.Fatalf("valid merge blocked: %+v", d)
	}
	cases := map[string]func(*AutonomyGateInput){
		"A3":           func(i *AutonomyGateInput) { i.Stage = "A3" },
		"taint":        func(i *AutonomyGateInput) { i.Tainted = true },
		"untrusted":    func(i *AutonomyGateInput) { i.SourceUntrusted = true },
		"missing-tree": func(i *AutonomyGateInput) { i.TreeSHAMatched = nil },
		"dirty":        func(i *AutonomyGateInput) { i.DirtyPaths = []string{"file"} },
		"high-risk":    func(i *AutonomyGateInput) { i.Risk = "high" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			in := base
			change(&in)
			if d := EvaluateAutonomyGate(cfg, in); d.Allowed || len(d.Blockers) == 0 {
				t.Fatalf("unsafe decision %+v", d)
			}
		})
	}
}

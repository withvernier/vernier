package planning

import (
	"slices"
	"testing"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
)

func TestNormalizeDependsCanonicalizesLocalReferences(t *testing.T) {
	rows := []action.Criteria{{}, {Depends: []string{" vrn-42:r1 ", "R1", "vrn-43:r2", "VRN-44"}}}
	if err := NormalizeDepends(rows, 42); err != nil {
		t.Fatal(err)
	}
	if want := []string{"R1", "VRN-43:R2", "VRN-44"}; !slices.Equal(rows[1].Depends, want) {
		t.Fatalf("dependencies = %v, want %v", rows[1].Depends, want)
	}
}

func TestNormalizeDependsRejectsInvalidEdges(t *testing.T) {
	for _, dep := range []string{"R1", "R2", "R3", "VRN-42", "VRN-42:R1", "", "R0", "A-1", "1ABC-2", "ABCDEFGHIJK-1", "VRN-0", "RINT-0"} {
		rows := []action.Criteria{{Depends: []string{dep}}, {Depends: []string{"R1"}}}
		if err := NormalizeDepends(rows, 42); err == nil {
			t.Errorf("accepted invalid edge R1 -> %q with R2 -> R1", dep)
		}
	}
}

func TestNormalizeDependsSupportsCustomTaskPrefixes(t *testing.T) {
	rows := []action.Criteria{{}, {Depends: []string{" rint-42:r1 ", "R1", "proj2-7:r2", "RINT-99", "vrn-12"}}}
	if err := NormalizeDependsWithPrefix(rows, 42, " rint "); err != nil {
		t.Fatalf("NormalizeDependsWithPrefix: %v", err)
	}
	want := []string{"PROJ2-7:R2", "R1", "RINT-99", "VRN-12"}
	if !slices.Equal(rows[1].Depends, want) {
		t.Fatalf("dependencies = %v, want %v", rows[1].Depends, want)
	}

	selfTask := []action.Criteria{{Depends: []string{"RINT-42"}}}
	if err := NormalizeDependsWithPrefix(selfTask, 42, "RINT"); err == nil {
		t.Fatal("accepted self-task dependency RINT-42")
	}

	for _, valid := range []string{"VRN-12", "RINT-42", "PROJ2-7"} {
		if !IsTask(valid) {
			t.Errorf("IsTask(%q) = false, want true", valid)
		}
		if !IsTaskPart(valid + ":R1") {
			t.Errorf("IsTaskPart(%q) = false, want true", valid+":R1")
		}
	}
	for _, invalid := range []string{"A-1", "1ABC-2", "ABCDEFGHIJK-1", "VRN-0", "VRN-01", "BAD_KEY-5"} {
		if IsTask(invalid) {
			t.Errorf("IsTask(%q) = true, want false", invalid)
		}
		if IsTaskPart(invalid + ":R1") {
			t.Errorf("IsTaskPart(%q) = true, want false", invalid+":R1")
		}
	}
}

func TestCountBlockingWarningsExcludesInformationalCodes(t *testing.T) {
	warnings := []openspec.PlanPreflightWarning{
		{Code: SharedCheckScenarioCode, Part: "R1", Path: "suite"},
		{Code: SharedDirectoryReservationCode, Part: "R2", Path: "tests/"},
		{Code: "ghost_path_typo", Part: "R1", Path: "missing.go"},
		{Code: "erosion_headroom_low", Part: "R2", Path: "large.go"},
	}
	if got := CountBlockingWarnings(warnings); got != 2 {
		t.Fatalf("CountBlockingWarnings = %d, want 2", got)
	}
	infoOnly := warnings[:2]
	if got := CountBlockingWarnings(infoOnly); got != 0 {
		t.Fatalf("CountBlockingWarnings(informational only) = %d, want 0", got)
	}
}

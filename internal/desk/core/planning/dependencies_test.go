package planning

import (
	"slices"
	"strings"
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
	rows := []action.Criteria{{}, {Depends: []string{" rint-42:r1 ", "R1", "rint-7:r2", "RINT-99"}}}
	if err := NormalizeDependsWithPrefix(rows, 42, " rint "); err != nil {
		t.Fatalf("NormalizeDependsWithPrefix: %v", err)
	}
	want := []string{"R1", "RINT-7:R2", "RINT-99"}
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

func TestNormalizeDependsWithPrefixRejectsForeignProjectPrefix(t *testing.T) {
	for _, foreign := range []string{"VRN-101:R1", "VRN-102:R1", "OTHER-5:R1", "VRN-101", "OTHER-5"} {
		rows := []action.Criteria{{Depends: []string{foreign}}}
		err := NormalizeDependsWithPrefix(rows, 101, "APP")
		if err == nil {
			t.Fatalf("accepted foreign prefix dependency %q in project APP", foreign)
		}
		if !strings.Contains(err.Error(), "префикс") || !strings.Contains(err.Error(), "APP") {
			t.Fatalf("expected project prefix error for %q, got %v", foreign, err)
		}
	}

	// Foreign prefix check runs before cycle detection.
	cyclicWithForeign := []action.Criteria{
		{Depends: []string{"R2"}},
		{Depends: []string{"R1", "VRN-101:R1"}},
	}
	err := NormalizeDependsWithPrefix(cyclicWithForeign, 101, "APP")
	if err == nil || !strings.Contains(err.Error(), "префикс") {
		t.Fatalf("expected prefix error before cycle check, got %v", err)
	}

	// Same-prefix cross-task dependency and local part reference succeed.
	validRows := []action.Criteria{
		{Depends: []string{"APP-102:R1"}},
		{Depends: []string{"R1", "APP-101:R1", "APP-103"}},
	}
	if err := NormalizeDependsWithPrefix(validRows, 101, "APP"); err != nil {
		t.Fatalf("expected same-prefix and local dependencies to pass, got %v", err)
	}
	if want := []string{"APP-102:R1"}; !slices.Equal(validRows[0].Depends, want) {
		t.Fatalf("R1 depends = %v, want %v", validRows[0].Depends, want)
	}
	if want := []string{"APP-103", "R1"}; !slices.Equal(validRows[1].Depends, want) {
		t.Fatalf("R2 depends = %v, want %v", validRows[1].Depends, want)
	}

	// Same-prefix self-dependency is still rejected.
	selfDep := []action.Criteria{{Depends: []string{"APP-101:R1"}}}
	err = NormalizeDependsWithPrefix(selfDep, 101, "APP")
	if err == nil || !strings.Contains(err.Error(), "сама от себя") {
		t.Fatalf("expected self-dependency error for APP-101:R1, got %v", err)
	}

	// Empty projectPrefix defaults to VRN and rejects foreign prefixes.
	defaultPrefixRows := []action.Criteria{{Depends: []string{"APP-102:R1"}}}
	err = NormalizeDependsWithPrefix(defaultPrefixRows, 101, "")
	if err == nil || !strings.Contains(err.Error(), "префикс") || !strings.Contains(err.Error(), "VRN") {
		t.Fatalf("expected default VRN prefix error for APP-102:R1, got %v", err)
	}
}

func TestParseTaskNumberSupportsAnyValidPrefix(t *testing.T) {
	for raw, want := range map[string]int{
		"VRN-42":     42,
		"rint-99":    99,
		"PROJ2-7:R2": 7,
		"ABC123-1":   1,
	} {
		if got, ok := ParseTaskNumber(raw); !ok || got != want {
			t.Errorf("ParseTaskNumber(%q) = (%d, %v), want (%d, true)", raw, got, ok, want)
		}
	}
	for _, invalid := range []string{"", "R1", "VRN-0", "A-1", "BAD_KEY-5", "VRN-12:R0"} {
		if got, ok := ParseTaskNumber(invalid); ok || got != 0 {
			t.Errorf("ParseTaskNumber(%q) = (%d, %v), want (0, false)", invalid, got, ok)
		}
	}
}

func TestCountBlockingWarningsExcludesInformationalCodes(t *testing.T) {
	warnings := []openspec.PlanPreflightWarning{
		{Code: SharedCheckScenarioCode, Part: "R1", Path: "suite"},
		{Code: SharedDirectoryReservationCode, Part: "R2", Path: "tests/"},
		{Code: openspec.OversizedPlanPartCode, Part: "R1", Path: "internal/desk/a.go", FileCount: 8},
		{Code: openspec.MixedPartConcernsCode, Part: "R1", Path: "internal/desk/a.go"},
		{Code: "git_history_unavailable", Part: "R1", Path: ""},
		{Code: "ghost_path_typo", Part: "R1", Path: "missing.go"},
		{Code: "erosion_headroom_low", Part: "R2", Path: "large.go"},
		{Code: "directory_missing_trailing_slash", Part: "R3", Path: "tests"},
	}
	if got := CountBlockingWarnings(warnings); got != 4 {
		t.Fatalf("CountBlockingWarnings = %d, want 4", got)
	}
	infoOnly := warnings[:4]
	if got := CountBlockingWarnings(infoOnly); got != 0 {
		t.Fatalf("CountBlockingWarnings(informational only) = %d, want 0", got)
	}
	if IsInformationalWarning("directory_missing_trailing_slash") ||
		!IsInformationalWarning(SharedDirectoryReservationCode) ||
		!IsInformationalWarning(openspec.OversizedPlanPartCode) ||
		!IsInformationalWarning(openspec.MixedPartConcernsCode) {
		t.Fatal("unexpected IsInformationalWarning classification")
	}
}

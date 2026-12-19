package planning

import (
	"slices"
	"testing"

	"vernier/internal/desk/core/action"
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
	for _, dep := range []string{"R1", "R2", "R3", "VRN-42", "VRN-42:R1", "", "R0"} {
		rows := []action.Criteria{{Depends: []string{dep}}, {Depends: []string{"R1"}}}
		if err := NormalizeDepends(rows, 42); err == nil {
			t.Errorf("accepted invalid edge R1 -> %q with R2 -> R1", dep)
		}
	}
}

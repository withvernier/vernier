package merge

import (
	"slices"
	"testing"
)

type inputSnapshot = InputSnapshot

func inputSetDigest(in []inputSnapshot) string { return InputSetDigest(in) }

func TestShouldCutoffRecheck(t *testing.T) {
	baseCSV := inputSnapshot{
		TaskID:       "task-csv",
		Task:         "VRN-10",
		Part:         "R1",
		RequestID:    101,
		Version:      1,
		CriterionRev: 1,
		ArtifactRef:  "sha-csv-v1",
		ContractSHA:  "contract-csv-aaa",
	}
	baseExcel := inputSnapshot{
		TaskID:       "task-excel",
		Task:         "VRN-11",
		Part:         "R1",
		RequestID:    201,
		Version:      1,
		CriterionRev: 1,
		ArtifactRef:  "sha-excel-v1",
		ContractSHA:  "contract-excel-bbb",
	}

	t.Run("same contract_sha on updated upstream triggers early cutoff", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.Version = 2
		updatedExcel.ArtifactRef = "sha-excel-v2"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseCSV, baseExcel},
			[]inputSnapshot{baseCSV, updatedExcel},
		)
		if !cutoff {
			t.Fatalf("expected early cutoff=true when contract_sha is unchanged")
		}
		if !slices.Equal(unchanged, []string{"VRN-11:R1"}) {
			t.Fatalf("unchanged = %v, want [VRN-11:R1]", unchanged)
		}
	})

	t.Run("multiple updated upstreams all keep same contract_sha", func(t *testing.T) {
		updatedCSV := baseCSV
		updatedCSV.RequestID = 102
		updatedCSV.ArtifactRef = "sha-csv-v2"

		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.ArtifactRef = "sha-excel-v2"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseExcel, baseCSV},
			[]inputSnapshot{updatedCSV, updatedExcel},
		)
		if !cutoff {
			t.Fatalf("expected early cutoff=true when all changed upstreams keep contract_sha")
		}
		if !slices.Equal(unchanged, []string{"VRN-10:R1", "VRN-11:R1"}) {
			t.Fatalf("unchanged = %v, want [VRN-10:R1 VRN-11:R1]", unchanged)
		}
	})

	t.Run("changed contract_sha disables early cutoff", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.ArtifactRef = "sha-excel-v2"
		updatedExcel.ContractSHA = "contract-excel-ccc"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseCSV, baseExcel},
			[]inputSnapshot{baseCSV, updatedExcel},
		)
		if cutoff || len(unchanged) != 0 {
			t.Fatalf("expected cutoff=false on changed contract_sha, got cutoff=%v unchanged=%v", cutoff, unchanged)
		}
	})

	t.Run("empty contract_sha preserves legacy recheck behavior", func(t *testing.T) {
		legacyPrev := baseExcel
		legacyPrev.ContractSHA = ""
		legacyCurr := baseExcel
		legacyCurr.RequestID = 202
		legacyCurr.ArtifactRef = "sha-excel-v2"
		legacyCurr.ContractSHA = ""

		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{legacyPrev}, []inputSnapshot{legacyCurr}); cutoff {
			t.Fatalf("expected cutoff=false when contract_sha is empty in both snapshots")
		}

		// Empty in prev, non-empty in curr -> must not cut off.
		currWithSHA := legacyCurr
		currWithSHA.ContractSHA = "contract-new"
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{legacyPrev}, []inputSnapshot{currWithSHA}); cutoff {
			t.Fatalf("expected cutoff=false when prev contract_sha is empty")
		}

		// Non-empty in prev, empty in curr -> must not cut off.
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseExcel}, []inputSnapshot{legacyCurr}); cutoff {
			t.Fatalf("expected cutoff=false when curr contract_sha is empty")
		}
	})

	assertCutoffConsidersCriteriaAndInputDigest(t, baseExcel, baseCSV)
}

func assertCutoffConsidersCriteriaAndInputDigest(t *testing.T, baseExcel inputSnapshot, baseCSV inputSnapshot) {
	t.Helper()
	t.Run("changed criterion_rev disables early cutoff even with same contract_sha", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.CriterionRev = 2

		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseExcel}, []inputSnapshot{updatedExcel}); cutoff {
			t.Fatalf("expected cutoff=false when criterion_rev changed")
		}
	})

	t.Run("identical snapshots or mismatched input key sets return false", func(t *testing.T) {
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseCSV}, []inputSnapshot{baseCSV}); cutoff {
			t.Fatalf("expected cutoff=false when nothing changed")
		}
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseCSV}, []inputSnapshot{baseCSV, baseExcel}); cutoff {
			t.Fatalf("expected cutoff=false when input set cardinality changed")
		}
		if cutoff, _ := ShouldCutoffRecheck(nil, nil); cutoff {
			t.Fatalf("expected cutoff=false for empty snapshots")
		}
	})

	t.Run("inputSetDigest reflects contract_sha when present and stays stable when empty", func(t *testing.T) {
		a := baseExcel
		a.ContractSHA = ""
		b := baseExcel
		b.ContractSHA = "contract-v1"
		c := baseExcel
		c.ContractSHA = "contract-v2"

		if inputSetDigest([]inputSnapshot{a}) == inputSetDigest([]inputSnapshot{b}) {
			t.Fatalf("expected digest to differ when contract_sha is populated")
		}
		if inputSetDigest([]inputSnapshot{b}) == inputSetDigest([]inputSnapshot{c}) {
			t.Fatalf("expected digest to differ when contract_sha changes")
		}
	})
}

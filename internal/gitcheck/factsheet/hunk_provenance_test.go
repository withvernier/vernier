package factsheet

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClassifyHunkProvenanceAllLabelsAndDeterminism(t *testing.T) {
	blobA := strings.Repeat("a", 40)
	blobB := strings.Repeat("b", 40)
	blobC := strings.Repeat("c", 40)
	blobD := strings.Repeat("d", 40)
	blobE := strings.Repeat("e", 40)
	blobF := strings.Repeat("f", 40)

	in := ProvenanceInput{
		RunID:    42,
		Coverage: CoverageFull,
		Trace: &ProcessTrace{
			Coverage:       CoverageFull,
			ReadFiles:      []string{"pkg/observed.go"},
			BlindEditFiles: []string{"pkg/blind.go"},
			TurningPoints: []TraceTurningPoint{
				{ID: "tp-1", Kind: "blind_edit", Paths: []string{"pkg/blind_tp.go"}},
			},
		},
		WrittenFiles: []string{"pkg/observed.go", "pkg/blind.go", "pkg/blind_tp.go", "pkg/mixed.go"},
		DiffFiles: []DiffFileBlob{
			{Path: "pkg/unobserved.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobB},
			{Path: "pkg/observed.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobC},
			{Path: "pkg/blind.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobD},
			{Path: "pkg/blind_tp.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobD},
			{Path: "pkg/carried.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobE},
			{Path: "pkg/human.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobF},
			{Path: "pkg/mixed.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobF},
		},
		PrevDecisionBlobs: map[string]string{
			"pkg/carried.go": blobE,
		},
		WriteBlobSnapshots: []WriteBlobSnapshotInput{
			{Path: "pkg/observed.go", PrevBlobOID: blobA, NewBlobOID: blobC, OriginKind: "agent"},
			{Path: "pkg/mixed.go", PrevBlobOID: blobA, NewBlobOID: blobC, OriginKind: "agent"},
		},
		HumanDirectEdits: []HumanDirectEditInput{
			{Path: "pkg/human.go", NewBlobOID: blobF, ActorID: "local"},
		},
	}

	rep := ClassifyHunkProvenance(in)
	if rep.Epistemic != EpistemicObservedFact || rep.Coverage != CoverageFull || !rep.HasUnobservedDiff {
		t.Fatalf("unexpected report header: %+v", rep)
	}
	wantUnobserved := []string{"pkg/mixed.go", "pkg/unobserved.go"}
	if !slices.Equal(rep.UnobservedPaths, wantUnobserved) {
		t.Fatalf("UnobservedPaths = %v, want %v", rep.UnobservedPaths, wantUnobserved)
	}

	got := make(map[string]FileProvenance, len(rep.Files))
	for _, f := range rep.Files {
		got[f.Path] = f
	}
	wantLabels := map[string]struct {
		label  ProvenanceLabel
		reason string
	}{
		"pkg/observed.go":   {ProvenanceAgentObserved, ReasonAgentBlobMatched},
		"pkg/blind.go":      {ProvenanceBlindEdit, ReasonBlindEditObserved},
		"pkg/blind_tp.go":   {ProvenanceBlindEdit, ReasonBlindEditObserved},
		"pkg/carried.go":    {ProvenanceCarriedOver, ReasonCarriedOverBlob},
		"pkg/human.go":      {ProvenanceHumanDirect, ReasonConfirmedHumanDirect},
		"pkg/unobserved.go": {ProvenanceUnobservedDiff, ReasonNoObservedWriteEvent},
		"pkg/mixed.go":      {ProvenanceUnobservedDiff, ReasonBlobMismatchAfterWrite},
	}
	for p, want := range wantLabels {
		f, ok := got[p]
		if !ok {
			t.Fatalf("missing path %s in report", p)
		}
		if f.Label != want.label || f.Reason != want.reason || f.Epistemic != EpistemicObservedFact {
			t.Errorf("%s: got (%s, %s, %s), want (%s, %s, %s)", p, f.Label, f.Reason, f.Epistemic, want.label, want.reason, EpistemicObservedFact)
		}
	}
	if rep.Summary.TotalFiles != 7 || rep.Summary.AgentObserved != 1 || rep.Summary.BlindEdit != 2 ||
		rep.Summary.CarriedOver != 1 || rep.Summary.HumanDirect != 1 || rep.Summary.UnobservedDiff != 2 {
		t.Fatalf("unexpected summary: %+v", rep.Summary)
	}
}

func TestClassifyHunkProvenanceIncompleteCoverageDegradesHonestly(t *testing.T) {
	blobA := strings.Repeat("1", 40)
	blobB := strings.Repeat("2", 40)
	blobC := strings.Repeat("3", 40)

	for _, cov := range []string{"", CoveragePartial, CoverageNone, "untrusted"} {
		res := DetectUnobservedDiff(ProvenanceInput{
			Coverage: cov,
			DiffFiles: []DiffFileBlob{
				{Path: "a.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobB},
				{Path: "carried.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobC},
				{Path: "human.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobB},
			},
			PrevDecisionBlobs: map[string]string{"carried.go": blobC},
			HumanDirectEdits:  []HumanDirectEditInput{{Path: "human.go", NewBlobOID: blobB}},
		})
		if res.Blocking || len(res.UnobservedPaths) != 0 || res.Epistemic != EpistemicNotObserved {
			t.Fatalf("coverage=%q expected non-blocking not_observed, got %+v", cov, res)
		}

		rep := ClassifyHunkProvenance(ProvenanceInput{
			Coverage: cov,
			DiffFiles: []DiffFileBlob{
				{Path: "a.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobB},
				{Path: "carried.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobC},
				{Path: "human.go", Status: "M", OldBlobOID: blobA, NewBlobOID: blobB},
			},
			PrevDecisionBlobs: map[string]string{"carried.go": blobC},
			HumanDirectEdits:  []HumanDirectEditInput{{Path: "human.go", NewBlobOID: blobB}},
		})
		if rep.Summary.NotObserved != 1 || rep.Summary.CarriedOver != 1 || rep.Summary.HumanDirect != 1 || rep.Summary.UnobservedDiff != 0 {
			t.Fatalf("coverage=%q unexpected summary: %+v", cov, rep.Summary)
		}
	}
}

func TestComputeHunkFingerprintSurvivesLineNumberShiftsAndParseDiffHunks(t *testing.T) {
	patchV1 := strings.Join([]string{
		"diff --git a/pkg/calc.go b/pkg/calc.go",
		"--- a/pkg/calc.go",
		"+++ b/pkg/calc.go",
		"@@ -10,1 +10,1 @@ func Add()",
		"-return a + b",
		"+return a + b + 1",
	}, "\n")
	patchV2Shifted := strings.Join([]string{
		"diff --git a/pkg/calc.go b/pkg/calc.go",
		"--- a/pkg/calc.go",
		"+++ b/pkg/calc.go",
		"@@ -95,1 +120,1 @@ func Add()",
		"-return a + b",
		"+return a + b + 1",
	}, "\n")

	h1 := ParseDiffHunks(patchV1)["pkg/calc.go"]
	h2 := ParseDiffHunks(patchV2Shifted)["pkg/calc.go"]
	if len(h1) != 1 || len(h2) != 1 {
		t.Fatalf("expected 1 hunk each, got %d and %d", len(h1), len(h2))
	}
	fp1 := ComputeHunkFingerprint(h1[0].OldLines, h1[0].NewLines)
	fp2 := ComputeHunkFingerprint(h2[0].OldLines, h2[0].NewLines)
	if len(fp1) != 64 || fp1 != fp2 {
		t.Fatalf("expected identical 64-char fingerprint across shifted lines: %q vs %q", fp1, fp2)
	}

	fpDifferent := ComputeHunkFingerprint(h1[0].OldLines, []string{"return a + b + 2"})
	if fp1 == fpDifferent {
		t.Fatal("expected distinct fingerprint for changed hunk body")
	}
}

func TestBuildPopulatesFactSheetProvenanceAndUnobservedSummary(t *testing.T) {
	r := newTestRepo(t)
	r.write("a.go", "package demo\nfunc A() int { return 1 }\n")
	r.write("b.go", "package demo\nfunc B() int { return 1 }\n")
	baseSHA := r.commit("base")

	r.write("a.go", "package demo\nfunc A() int { return 2 }\n")
	r.write("b.go", "package demo\nfunc B() int { return 2 }\n")
	headSHA := r.commit("head")

	sheet, err := Build(context.Background(), Input{
		RepoDir: r.dir,
		BaseSHA: baseSHA,
		HeadSHA: headSHA,
		Provenance: &ProvenanceInput{
			RunID:        77,
			Coverage:     CoverageFull,
			ReadFiles:    []string{"a.go"},
			WrittenFiles: []string{"a.go"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if sheet.Provenance == nil {
		t.Fatal("expected sheet.Provenance to be populated")
	}
	if !sheet.Provenance.HasUnobservedDiff || !slices.Equal(sheet.Provenance.UnobservedPaths, []string{"b.go"}) {
		t.Fatalf("unexpected unobserved paths: %+v", sheet.Provenance)
	}
	if sheet.Summary.UnobservedDiffFiles != 1 {
		t.Fatalf("Summary.UnobservedDiffFiles = %d, want 1", sheet.Summary.UnobservedDiffFiles)
	}
	if len(sheet.Provenance.Files) != 2 || len(sheet.Provenance.Files[0].Hunks) == 0 || len(sheet.Provenance.Files[0].NewBlobOID) != 40 {
		t.Fatalf("expected full 40-char blob OID and parsed hunks, got %+v", sheet.Provenance.Files)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "a.go")); err != nil {
		t.Fatal(err)
	}
}

func TestClassifyHunkProvenanceDeletedFileAndHumanDirectSnapshot(t *testing.T) {
	zeroOID := strings.Repeat("0", 40)
	blobOld := strings.Repeat("a", 40)
	blobHuman := strings.Repeat("9", 40)

	rep := ClassifyHunkProvenance(ProvenanceInput{
		Coverage: CoverageFull,
		DiffFiles: []DiffFileBlob{
			{Path: "old.go", Status: "D", OldBlobOID: blobOld, NewBlobOID: zeroOID},
			{Path: "human_snap.go", Status: "M", OldBlobOID: blobOld, NewBlobOID: blobHuman},
		},
		WriteBlobSnapshots: []WriteBlobSnapshotInput{
			{Path: "old.go", PrevBlobOID: blobOld, NewBlobOID: "", OriginKind: "agent"},
			{Path: "human_snap.go", PrevBlobOID: blobOld, NewBlobOID: blobHuman, OriginKind: "human_direct"},
		},
	})
	if rep.HasUnobservedDiff || rep.Summary.AgentObserved != 1 || rep.Summary.HumanDirect != 1 {
		t.Fatalf("expected deleted agent file and human_direct snapshot without unobserved_diff, got %+v", rep)
	}
}

func TestParseDiffHunksGoGitDiffEdgeCases(t *testing.T) {
	if got := ParseDiffHunks("   \n\t\n"); len(got) != 0 {
		t.Fatalf("expected empty map for whitespace patch, got %+v", got)
	}

	patch := strings.Join([]string{
		"diff --git a/docs/front.md b/docs/front.md",
		"--- a/docs/front.md",
		"+++ b/docs/front.md",
		"@@ -1,2 +1,2 @@",
		"---",
		" title: old",
		"+++",
		"@@ -10,2 +10,2 @@ section",
		" ctx",
		"-old line\r",
		"+new line\r",
		`\ No newline at end of file`,
		"diff --git a/gone.go b/gone.go",
		"deleted file mode 100644",
		"--- a/gone.go",
		"+++ /dev/null",
		"@@ -1,1 +0,0 @@",
		"-package gone",
		"diff --git a/added.go b/added.go",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/added.go",
		"@@ -0,0 +1,1 @@",
		"+package added",
		"diff --git a/old_name.go b/new_name.go",
		"similarity index 80%",
		"rename from old_name.go",
		"rename to new_name.go",
		"--- a/old_name.go",
		"+++ b/new_name.go",
		"@@ -1,1 +1,1 @@",
		"-var x = 1",
		"+var x = 2",
		"diff --git a/bin.dat b/bin.dat",
		"Binary files a/bin.dat and b/bin.dat differ",
	}, "\n")

	got := ParseDiffHunks(patch)
	if _, hasBin := got["bin.dat"]; hasBin {
		t.Fatalf("binary file should not produce text hunks: %+v", got["bin.dat"])
	}

	front := got["docs/front.md"]
	if len(front) != 2 {
		t.Fatalf("docs/front.md hunks = %d, want 2: %+v", len(front), front)
	}
	if !slices.Equal(front[0].OldLines, []string{"--"}) || !slices.Equal(front[0].NewLines, []string{"++"}) {
		t.Fatalf("front[0] lines = (%q, %q), want ([--], [++])", front[0].OldLines, front[0].NewLines)
	}
	if front[1].Header != "@@ -10,2 +10,2 @@ section" {
		t.Fatalf("front[1].Header = %q, want %q", front[1].Header, "@@ -10,2 +10,2 @@ section")
	}
	if !slices.Equal(front[1].OldLines, []string{"old line"}) || !slices.Equal(front[1].NewLines, []string{"new line"}) {
		t.Fatalf("front[1] CRLF/no-EOL lines = (%q, %q)", front[1].OldLines, front[1].NewLines)
	}

	if gone := got["gone.go"]; len(gone) != 1 || !slices.Equal(gone[0].OldLines, []string{"package gone"}) || len(gone[0].NewLines) != 0 {
		t.Fatalf("gone.go hunks = %+v", gone)
	}
	if added := got["added.go"]; len(added) != 1 || len(added[0].OldLines) != 0 || !slices.Equal(added[0].NewLines, []string{"package added"}) {
		t.Fatalf("added.go hunks = %+v", added)
	}
	if renamed := got["new_name.go"]; len(renamed) != 1 || !slices.Equal(renamed[0].OldLines, []string{"var x = 1"}) || !slices.Equal(renamed[0].NewLines, []string{"var x = 2"}) {
		t.Fatalf("new_name.go hunks = %+v", renamed)
	}
}

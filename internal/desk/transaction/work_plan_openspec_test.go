package transaction

import (
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestValidatePlanOpenSpecExtraBaseFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const (
		manifestPath = "openspec/architecture.yaml"
		adrPath      = "docs/adr/ADR-0001-export.md"
		prefix       = "openspec/changes/add-export/"
		proposalBody = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export\n"
		deltaBody    = "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"
	)
	manifestBody := "components:\n  - {id: desk, capabilities: [mail]}\n"
	adrBody := "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"

	writePlanTestFile(t, dir, manifestPath, manifestBody)
	writePlanTestFile(t, dir, adrPath, adrBody)
	writePlanTestFile(t, dir, prefix+"proposal.md", proposalBody)
	writePlanTestFile(t, dir, prefix+"specs/mail/spec.md", deltaBody)
	writePlanTestFile(t, dir, prefix+"specs/old/spec.md", deltaBody)
	runPlanGit(t, dir, "init", "--template=", "-b", "main")
	runPlanGit(t, dir, "add", ".")
	runPlanGit(t, dir, "commit", "-m", "base with extra spec")

	bundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: adrPath, Body: adrBody},
			{Path: manifestPath, Body: manifestBody},
			{Path: prefix + "proposal.md", Body: proposalBody},
			{Path: prefix + "specs/mail/spec.md", Body: deltaBody},
		},
	}

	w := Work{
		Context: t.Context(),
		Services: &Services{
			Project: "r",
			Repos:   map[string]gitcheck.Repository{"r": {Key: "r", Path: dir, Branch: "main"}},
		},
	}

	extraPath := prefix + "specs/old/spec.md"

	// Plan without an owner for the extra OpenSpec file on base must be rejected.
	rowsWithoutOwner := []Criteria{
		{Text: "Code", Paths: []string{"src/export.go"}},
		{Text: "Tests", Paths: []string{"src/export_test.go"}, Depends: []string{"R1"}},
	}
	err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsWithoutOwner)
	if err == nil || !strings.Contains(err.Error(), extraPath) {
		t.Fatalf("expected extra OpenSpec file error naming %s, got %v", extraPath, err)
	}

	// Single-row plan without owner for extra OpenSpec file must also be rejected.
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsWithoutOwner[:1])
	if err == nil || !strings.Contains(err.Error(), extraPath) {
		t.Fatalf("expected single-row extra OpenSpec file error naming %s, got %v", extraPath, err)
	}

	// Plan with a part covering the exact extra file path is accepted.
	rowsExactOwner := []Criteria{
		{Text: "Clean old spec and code", Paths: []string{extraPath, "src/export.go"}},
		{Text: "Tests", Paths: []string{"src/export_test.go"}, Depends: []string{"R1"}},
	}
	if err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsExactOwner); err != nil {
		t.Fatalf("expected plan covering extra spec path to pass, got %v", err)
	}

	// Plan with a directory scope covering specs/ is also accepted.
	rowsDirOwner := []Criteria{
		{Text: "Clean specs", Paths: []string{prefix + "specs/"}},
		{Text: "Code", Paths: []string{"src/export.go"}, Depends: []string{"R1"}},
	}
	if err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsDirOwner); err != nil {
		t.Fatalf("expected plan covering specs directory to pass, got %v", err)
	}

	// Reverse dependency where the extra-file owner depends on a code part that cannot delete it must be rejected as a cycle.
	rowsCyclic := []Criteria{
		{Text: "Code", Paths: []string{"src/export.go"}},
		{Text: "Clean old spec", Paths: []string{extraPath}, Depends: []string{"R1"}},
	}
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsCyclic)
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") {
		t.Fatalf("expected cycle error when extra spec owner depends on non-owning part, got %v", err)
	}

	// Non-markdown files under specs/ are ignored, matching CheckPinnedFiles.
	writePlanTestFile(t, dir, prefix+"specs/notes.txt", "scratch")
	runPlanGit(t, dir, "rm", extraPath)
	runPlanGit(t, dir, "add", prefix+"specs/notes.txt")
	runPlanGit(t, dir, "commit", "-m", "remove extra md and add txt")
	if err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsWithoutOwner); err != nil {
		t.Fatalf("expected non-markdown file under specs/ to be ignored, got %v", err)
	}
}

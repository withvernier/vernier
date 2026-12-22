package transaction

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestValidatePlanOpenSpecDependencies(t *testing.T) {
	t.Parallel()

	const prefix = "openspec/changes/add-export/"
	bundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: "docs/adr/ADR-0001-export.md"},
			{Path: "openspec/architecture.yaml"},
			{Path: prefix + "proposal.md"},
			{Path: prefix + "specs/mail/spec.md"},
		},
	}

	// Split ownership of pinned OpenSpec files across R1 and R2 creates an implicit mutual dependency cycle.
	err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Specs", Paths: []string{prefix + "specs/"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error for split ownership, got %v", err)
	}

	// Explicit dependency from OpenSpec owner R1 to code part R2 creates a cycle with implicit OpenSpec readiness.
	err = validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Spec", Paths: []string{prefix}, Depends: []string{"R2"}},
		{Text: "Code", Paths: []string{"src/"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error for reverse dependency, got %v", err)
	}

	// Single OpenSpec owner R1 with code in R2 is acyclic and accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Spec", Paths: []string{prefix}},
		{Text: "Code", Paths: []string{"src/"}},
	}); err != nil {
		t.Fatalf("expected valid single-owner OpenSpec plan, got %v", err)
	}

	// Single OpenSpec owner R2 with code in R1 is acyclic and accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Code", Paths: []string{"src/"}},
		{Text: "Spec", Paths: []string{prefix}},
	}); err != nil {
		t.Fatalf("expected valid R2-owner OpenSpec plan, got %v", err)
	}

	// Nil bundle imposes no implicit OpenSpec dependencies.
	if err := validatePlanOpenSpecDependencies(nil, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Specs", Paths: []string{prefix + "specs/"}},
	}); err != nil {
		t.Fatalf("expected nil error without OpenSpec bundle, got %v", err)
	}

	// Single initial owner R1 covers the whole OpenSpec bundle, while R2 and R3 depend on R1
	// and re-touch distinct OpenSpec files; the plan is executable and must be accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Contract", Paths: []string{prefix, "docs/adr/ADR-0001-export.md", "openspec/architecture.yaml"}},
		{Text: "Code and proposal update", Paths: []string{"src/export.go", prefix + "proposal.md"}, Depends: []string{"R1"}},
		{Text: "Tests and specs update", Paths: []string{"src/export_test.go", prefix + "specs/"}, Depends: []string{"R1"}},
	}); err != nil {
		t.Fatalf("expected executable single-owner-first plan with follow-up OpenSpec touches to pass, got %v", err)
	}

	// Real cycle across split OpenSpec owners (proposal.md vs tasks.md with no common initial provider).
	tasksBundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: prefix + "proposal.md"},
			{Path: prefix + "tasks.md"},
		},
	}
	err = validatePlanOpenSpecDependencies(tasksBundle, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Tasks", Paths: []string{prefix + "tasks.md"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error when R1 owns only proposal.md and R2 owns only tasks.md, got %v", err)
	}

	// Explicit cycle R1 -> R2 -> R1 must be rejected.
	err = validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Part 1", Paths: []string{prefix, "src/a.go"}, Depends: []string{"R2"}},
		{Text: "Part 2", Paths: []string{"src/b.go"}, Depends: []string{"R1"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected cycle error for explicit R1 -> R2 -> R1 cycle, got %v", err)
	}
}

func runPlanGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"git",
		append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writePlanTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestValidatePlanSpecCustomPrefix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writePlanTestFile(t, dir, ".vernier/policy.yaml", "project:\n  task_prefix: APP\n")

	w := Work{
		Context: t.Context(),
		Services: &Services{
			Project: "r",
			Repos:   map[string]gitcheck.Repository{"r": {Key: "r", Path: dir, Branch: "main"}},
		},
	}
	if got := w.effectiveTaskPrefix("r"); got != "APP" {
		t.Fatalf("effectiveTaskPrefix(r) = %q, want APP", got)
	}
	if got := (Work{}).effectiveTaskPrefix("r"); got != "VRN" {
		t.Fatalf("default effectiveTaskPrefix = %q, want VRN", got)
	}

	rows := []Criteria{
		{Text: "Part 1", Paths: []string{"pkg/a.go"}},
		{Text: "Part 2", Paths: []string{"pkg/b.go"}, Depends: []string{"APP-101:R1", "APP-102:R1"}},
	}
	if err := w.normalizePlanCriteria("t1", "r", 101, rows); err != nil {
		t.Fatalf("normalizePlanCriteria with APP prefix failed: %v", err)
	}
	if len(rows[1].Depends) != 2 || rows[1].Depends[0] != "APP-102:R1" || rows[1].Depends[1] != "R1" {
		t.Fatalf("unexpected normalized APP depends: %+v", rows[1].Depends)
	}

	makeBundle := func(taskKey string) *openspec.Bundle {
		return &openspec.Bundle{
			Change: "add-export",
			Files: []openspec.File{
				{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
				{Path: "openspec/architecture.yaml", Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
				{Path: "openspec/changes/add-export/proposal.md", Body: "---\ntask: " + taskKey + "\nadrs: [ADR-0001]\n---\n# Export\n"},
				{Path: "openspec/changes/add-export/specs/mail/spec.md", Body: "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"},
			},
		}
	}

	// In an APP-prefixed repo, a bundle targeting VRN-101 must be rejected.
	vrnCmd := Command{OpenSpec: makeBundle("VRN-101")}
	if err := w.validatePlanSpec(&vrnCmd, "r", 101); err == nil {
		t.Fatal("expected validatePlanSpec to reject VRN-101 bundle in APP-prefixed repository")
	}

	// In an APP-prefixed repo, validatePlanSpec must validate against APP-101, never hardcoded VRN-101.
	appCmd := Command{OpenSpec: makeBundle("APP-101")}
	if err := w.validatePlanSpec(&appCmd, "r", 101); err != nil && strings.Contains(err.Error(), "VRN-101") {
		t.Fatalf("validatePlanSpec used hardcoded VRN-101 instead of APP-101: %v", err)
	}
}

func TestValidatePlanOpenSpecBaseAwareMissingOwner(t *testing.T) {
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
	runPlanGit(t, dir, "init", "--template=", "-b", "main")
	runPlanGit(t, dir, "add", manifestPath, adrPath)
	runPlanGit(t, dir, "commit", "-m", "base")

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

	// Missing spec.md on base with no owning part must be rejected with the missing path.
	rowsMissing := []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Code", Paths: []string{"src/export.go"}},
		{Text: "Tests", Paths: []string{"src/export_test.go"}},
	}
	err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing)
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected missing OpenSpec owner error naming %sspecs/mail/spec.md, got %v", prefix, err)
	}

	// Single-row plan missing spec.md on base must also be rejected.
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing[:1])
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected single-row missing OpenSpec owner error naming %sspecs/mail/spec.md, got %v", prefix, err)
	}

	// Without repo services, validation stays backward-compatible.
	if err := (Work{}).validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing); err != nil {
		t.Fatalf("expected nil error when repo services are unavailable, got %v", err)
	}

	// Committing stale spec.md on main still requires an owning part because content differs.
	writePlanTestFile(t, dir, prefix+"specs/mail/spec.md", strings.Replace(deltaBody, "export data", "export old", 1))
	runPlanGit(t, dir, "add", prefix+"specs/mail/spec.md")
	runPlanGit(t, dir, "commit", "-m", "stale spec")
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing)
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected modified base spec without owner to be rejected, got %v", err)
	}

	// Once main has the exact pinned spec.md, a plan without a spec owner is valid.
	writePlanTestFile(t, dir, prefix+"specs/mail/spec.md", deltaBody)
	runPlanGit(t, dir, "add", prefix+"specs/mail/spec.md")
	runPlanGit(t, dir, "commit", "-m", "exact pinned spec")
	if err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing); err != nil {
		t.Fatalf("expected plan without spec owner to pass when main matches pinned spec, got %v", err)
	}
}

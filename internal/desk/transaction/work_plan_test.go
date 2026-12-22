package transaction

import (
	"strings"
	"testing"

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

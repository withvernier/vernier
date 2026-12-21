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
}

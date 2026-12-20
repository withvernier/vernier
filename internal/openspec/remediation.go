package openspec

import (
	"fmt"
	"strings"

	"vernier/internal/openspec/core"
	"vernier/internal/openspec/erosion"
	"vernier/internal/openspec/reflexion"
)

type (
	Remediation      = core.Remediation
	RemediationError = core.RemediationError
	ArchViolation    = core.ArchViolation
)

// WrapRemediation attaches rem to err via *RemediationError.
func WrapRemediation(err error, rem Remediation) error {
	return core.WrapRemediation(err, rem)
}

// ExtractRemediation extracts a structured Remediation from err if present.
func ExtractRemediation(err error) (*Remediation, bool) {
	return core.ExtractRemediation(err)
}

// IsValidChangeSlug reports whether name is a valid non-reserved OpenSpec change slug.
func IsValidChangeSlug(name string) bool {
	return core.IsValidChangeSlug(name)
}

// RemediationForForbiddenImport builds an actionable remediation for an undeclared
// component-to-component dependency discovered by Reflexion analysis.
func RemediationForForbiddenImport(arch Architecture, edge ReflexionEdge) *Remediation {
	return reflexion.RemediationForForbiddenImport(arch, edge)
}

// ViolationsFromReflexion converts reflexion divergences into structured ArchViolation
// entries with actionable Remediation metadata.
func ViolationsFromReflexion(arch Architecture, report ReflexionReport) []ArchViolation {
	return reflexion.ViolationsFromReflexion(arch, report)
}

// RemediationForErosion builds an actionable Remediation for one ErosionViolation.
func RemediationForErosion(v ErosionViolation, budget ErosionBudget) *Remediation {
	return erosion.RemediationForErosion(v, budget)
}

// RemediationForEARS builds an actionable Remediation for an EARS verifiability linter error.
func RemediationForEARS(issue EARSIssue) Remediation {
	violation := fmt.Sprintf("%s:%d: %s", issue.File, issue.Line, issue.Message)
	if issue.Line <= 0 {
		violation = fmt.Sprintf("%s: %s", issue.File, issue.Message)
	}
	hint := issue.Suggestion
	if hint == "" {
		hint = "Rewrite the requirement or WHEN/THEN scenario using concrete, observable, testable EARS conditions and outcomes."
	}
	ruleID := issue.RuleID
	if ruleID == "" {
		ruleID = "spec.ears-vague-term"
	}
	return Remediation{
		Violation:       violation,
		RuleID:          ruleID,
		AllowedBoundary: "requirements and WHEN/THEN scenarios must use concrete, verifiable EARS formulations without vague terms or placeholders",
		RemediationHint: hint,
		NextCmd:         "vrn agent spec validate",
	}
}

// RemediationForSpecValidate builds a structured Remediation for a spec validate failure.
func RemediationForSpecValidate(change string, err error) Remediation {
	nextCmd := "vrn agent spec validate"
	if change != "" && IsValidChangeSlug(change) {
		nextCmd = "vrn agent spec validate " + change
	}

	if existing, ok := ExtractRemediation(err); ok {
		rem := *existing
		if rem.NextCmd == "" {
			rem.NextCmd = nextCmd
		}
		return rem
	}

	msg := ""
	if err != nil {
		msg = err.Error()
	}

	switch {
	case change != "" && !IsValidChangeSlug(change):
		return Remediation{
			Violation:       msg,
			RuleID:          "spec.invalid-change-name",
			AllowedBoundary: "lowercase kebab-case slug under openspec/changes/<slug> (excluding archive)",
			RemediationHint: fmt.Sprintf("Use a valid change slug from `vrn agent spec list` instead of %q.", change),
			NextCmd:         "vrn agent spec list",
		}
	case strings.Contains(msg, "тест не найден") || strings.Contains(msg, "не найдена функция") || strings.Contains(msg, "через #"):
		return Remediation{
			Violation:       msg,
			RuleID:          "spec.missing-test-reference",
			AllowedBoundary: "every baseline scenario test reference must resolve to an existing test (<file>#<TestName>)",
			RemediationHint: "Update the `- Test:` reference or restore the missing test symbol so OpenSpec traceability resolves cleanly.",
			NextCmd:         nextCmd,
		}
	case strings.Contains(msg, "WHEN") || strings.Contains(msg, "SHALL") || strings.Contains(msg, "сценарий") || strings.Contains(msg, "требований") || strings.Contains(msg, "секция"):
		return Remediation{
			Violation:       msg,
			RuleID:          "spec.invalid-requirement-format",
			AllowedBoundary: "requirements must use SHALL/MUST with #### Scenario blocks containing - **WHEN** and - **THEN**",
			RemediationHint: "Fix the OpenSpec markdown structure (requirements, SHALL/MUST, WHEN/THEN scenarios) in the reported spec.md file.",
			NextCmd:         nextCmd,
		}
	case strings.Contains(msg, "ADR"):
		return Remediation{
			Violation:       msg,
			RuleID:          "spec.invalid-adr",
			AllowedBoundary: "referenced ADRs must exist in docs/adr/ with valid frontmatter linking existing C4 components and capabilities",
			RemediationHint: "Verify ADR IDs in proposal.md frontmatter and ensure each ADR file under docs/adr/ has valid metadata.",
			NextCmd:         nextCmd,
		}
	case strings.Contains(msg, "C4"):
		return Remediation{
			Violation:       msg,
			RuleID:          "arch.invalid-manifest",
			AllowedBoundary: "openspec/architecture.yaml must map every capability, component, relation, and trace to existing code/tests",
			RemediationHint: "Fix the C4 component, relation, or trace mismatch in openspec/architecture.yaml.",
			NextCmd:         "vrn agent arch check",
		}
	default:
		return Remediation{
			Violation:       msg,
			RuleID:          "spec.validation-failed",
			AllowedBoundary: "valid OpenSpec change bundle (proposal.md, design.md, tasks.md, specs/<cap>/spec.md, referenced ADRs)",
			RemediationHint: "Inspect the reported OpenSpec validation error, fix the offending specification or manifest file, and re-run validation.",
			NextCmd:         nextCmd,
		}
	}
}

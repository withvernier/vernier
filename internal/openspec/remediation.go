package openspec

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/langast"
)

// Remediation describes a structured, actionable self-correction contract
// attached to sensor failures across arch check, erosion, reflexion, and spec validate.
type Remediation struct {
	Violation       string `json:"violation"`
	RuleID          string `json:"rule_id"`
	AllowedBoundary string `json:"allowed_boundary,omitempty"`
	RemediationHint string `json:"remediation_hint"`
	NextCmd         string `json:"next_cmd,omitempty"`
}

// RemediationError wraps an error with a structured Remediation payload while
// keeping standard error text and errors.Unwrap compatibility.
type RemediationError struct {
	Err         error
	Remediation Remediation
}

func (e *RemediationError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *RemediationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// WrapRemediation attaches rem to err via *RemediationError.
func WrapRemediation(err error, rem Remediation) error {
	if err == nil {
		return nil
	}
	if rem.Violation == "" {
		rem.Violation = err.Error()
	}
	return &RemediationError{Err: err, Remediation: rem}
}

// ExtractRemediation extracts a structured Remediation from err if present.
func ExtractRemediation(err error) (*Remediation, bool) {
	var remErr *RemediationError
	if errors.As(err, &remErr) {
		cp := remErr.Remediation
		return &cp, true
	}
	return nil, false
}

// ArchViolation represents a structured architectural boundary violation
// (for example, an undeclared/forbidden component import) with remediation guidance.
type ArchViolation struct {
	From        string       `json:"from"`
	To          string       `json:"to"`
	Samples     []string     `json:"samples,omitempty"`
	Remediation *Remediation `json:"remediation,omitempty"`
}

// IsValidChangeSlug reports whether name is a valid non-reserved OpenSpec change slug.
func IsValidChangeSlug(name string) bool {
	return slug.MatchString(name) && name != "archive"
}

// AllowedTargets returns the sorted list of C4 targets declared from componentID.
func (a Architecture) AllowedTargets(componentID string) []string {
	var targets []string
	for _, r := range a.Relations {
		if r.From == componentID && r.To != "" && !slices.Contains(targets, r.To) {
			targets = append(targets, r.To)
		}
	}
	slices.Sort(targets)
	return targets
}

// RemediationForForbiddenImport builds an actionable remediation for an undeclared
// component-to-component dependency discovered by Reflexion analysis.
func RemediationForForbiddenImport(arch Architecture, edge ReflexionEdge) *Remediation {
	violation := fmt.Sprintf("forbidden/undeclared import from component %q to %q", edge.From, edge.To)
	if len(edge.Samples) > 0 {
		violation += " (" + edge.Samples[0] + ")"
	}
	allowed := arch.AllowedTargets(edge.From)
	boundary := fmt.Sprintf("component %q has no declared outgoing C4 relations in %s", edge.From, manifest)
	if len(allowed) > 0 {
		boundary = fmt.Sprintf("component %q may depend only on: %s", edge.From, strings.Join(allowed, ", "))
	}
	hint := fmt.Sprintf("Remove the import from %q to %q (or invert the dependency via an allowed interface); if this edge is intentional, declare it in %s and update the owning ADR.", edge.From, edge.To, manifest)
	return &Remediation{
		Violation:       violation,
		RuleID:          "arch.forbidden-import",
		AllowedBoundary: boundary,
		RemediationHint: hint,
		NextCmd:         "vrn agent arch check",
	}
}

// ViolationsFromReflexion converts reflexion divergences into structured ArchViolation
// entries with actionable Remediation metadata.
func ViolationsFromReflexion(arch Architecture, report ReflexionReport) []ArchViolation {
	if len(report.Divergences) == 0 {
		return nil
	}
	out := make([]ArchViolation, 0, len(report.Divergences))
	for _, edge := range report.Divergences {
		out = append(out, ArchViolation{
			From:        edge.From,
			To:          edge.To,
			Samples:     edge.Samples,
			Remediation: RemediationForForbiddenImport(arch, edge),
		})
	}
	return out
}

// RemediationForErosion builds an actionable Remediation for one ErosionViolation.
func RemediationForErosion(v ErosionViolation, budget ErosionBudget) *Remediation {
	growthSuffix := ""
	if v.Status == "grown" && v.BaseActual != nil {
		if v.Metric == "clone_ratio" {
			growthSuffix = fmt.Sprintf(" (grew from %.4f)", *v.BaseActual)
		} else {
			growthSuffix = fmt.Sprintf(" (grew from %.0f)", *v.BaseActual)
		}
	}
	switch v.Metric {
	case "func_lines":
		target := v.File
		if v.Symbol != "" {
			target = v.Symbol + " in " + v.File
		}
		return &Remediation{
			Violation:       fmt.Sprintf("function %s has %.0f lines (limit %d)%s", target, v.Actual, budget.MaxFuncLines, growthSuffix),
			RuleID:          "arch.func-too-long",
			AllowedBoundary: fmt.Sprintf("max_func_lines <= %d", budget.MaxFuncLines),
			RemediationHint: fmt.Sprintf("Extract cohesive helper functions from %s so every function stays within %d lines.", target, budget.MaxFuncLines),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "file_lines":
		return &Remediation{
			Violation:       fmt.Sprintf("file %s has %.0f lines (limit %d)%s", v.File, v.Actual, budget.MaxFileLines, growthSuffix),
			RuleID:          "arch.file-too-long",
			AllowedBoundary: fmt.Sprintf("max_file_lines <= %d", budget.MaxFileLines),
			RemediationHint: fmt.Sprintf("Split %s into smaller cohesive files within the same package (or exclude generated files via %s).", v.File, CtxIgnoreFile),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "clone_ratio":
		violation := fmt.Sprintf("clone ratio %.4f exceeds limit %.4f%s", v.Actual, budget.MaxCloneRatio, growthSuffix)
		if v.Detail != "" {
			violation += " (" + v.Detail + ")"
		}
		return &Remediation{
			Violation:       violation,
			RuleID:          "arch.clone-ratio",
			AllowedBoundary: fmt.Sprintf("max_clone_ratio <= %.4f", budget.MaxCloneRatio),
			RemediationHint: fmt.Sprintf("Consolidate duplicated logic into shared helper functions across the reported files (or ignore generated code in %s).", CtxIgnoreFile),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "parse_error":
		langLabel := langast.DisplayName(langast.Language(v.Language))
		if v.Language == "" {
			langLabel = langast.DisplayName(langast.DetectByPath(v.File))
		}
		violation := fmt.Sprintf("%s parse error in %s", langLabel, v.File)
		if v.Detail != "" {
			violation += ": " + v.Detail
		}
		return &Remediation{
			Violation:       violation,
			RuleID:          "arch.parse-error",
			AllowedBoundary: fmt.Sprintf("valid %s source syntax", langLabel),
			RemediationHint: fmt.Sprintf("Fix the %s syntax error in %s before re-running architecture erosion checks.", langLabel, v.File),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	default:
		return &Remediation{
			Violation:       fmt.Sprintf("erosion violation %s in %s", v.Metric, v.File),
			RuleID:          "arch.erosion-violation",
			AllowedBoundary: "within configured erosion budget",
			RemediationHint: "Reduce complexity or duplication to stay within the configured erosion budget.",
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	}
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

package openspec

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// InvariantIssueDuplicateID reports two or more invariant blocks sharing the same INV-NNN identifier.
	InvariantIssueDuplicateID = "duplicate_invariant_id"
	// InvariantIssueMissingVerification reports an invariant declared without any - Test: or - Property: binding.
	InvariantIssueMissingVerification = "missing_invariant_verification"
)

var invariantHeadingRe = regexp.MustCompile(`^###\s+Invariant:\s+(INV-\d{3,})\s+(.+)$`)

// SpecInvariant describes a declarative invariant (INV-NNN) extracted from an OpenSpec markdown file.
type SpecInvariant struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Spec        string   `json:"spec"`
	Line        int      `json:"line"`
	HasProperty bool     `json:"has_property"`
	Tests       []string `json:"tests,omitempty"`
}

// InvariantValidationIssue describes a validation error for a declared OpenSpec invariant.
type InvariantValidationIssue struct {
	ID      string `json:"id"`
	Spec    string `json:"spec"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ParseSpecInvariants parses declarative "### Invariant: INV-NNN <title>" blocks from one OpenSpec document.
// Documents without invariant headings return nil.
func ParseSpecInvariants(specName, markdown string) []SpecInvariant {
	if strings.TrimSpace(markdown) == "" {
		return nil
	}
	normalized := strings.ReplaceAll(markdown, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var out []SpecInvariant
	active := -1
	fence := ""
	for idx, raw := range lines {
		lineNo := idx + 1
		s := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(s, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fence = s[:3]
			continue
		}
		if m := invariantHeadingRe.FindStringSubmatch(s); m != nil {
			title := strings.TrimSpace(m[2])
			if title != "" {
				out = append(out, SpecInvariant{
					ID:    m[1],
					Title: title,
					Spec:  specName,
					Line:  lineNo,
				})
				active = len(out) - 1
				continue
			}
		}
		if isInvariantBoundaryHeading(s) {
			active = -1
			continue
		}
		if active < 0 {
			continue
		}
		if prop, ok := cutInvariantDirective(s, "Property"); ok {
			if strings.TrimSpace(strings.Trim(prop, "`")) != "" {
				out[active].HasProperty = true
			}
			continue
		}
		if rawRef, ok := cutInvariantDirective(s, "Test"); ok {
			ref := strings.TrimSpace(strings.Trim(rawRef, "`"))
			if ref != "" {
				out[active].Tests = append(out[active].Tests, ref)
			}
		}
	}
	return out
}

// ValidateInvariants parses and validates all declarative invariants across a spec catalog.
// It checks global INV-NNN uniqueness and requires every invariant to bind at least one
// - Test: or - Property: verification target. Specs without invariants produce no issues.
func ValidateInvariants(specs map[string]string) ([]SpecInvariant, []InvariantValidationIssue) {
	if len(specs) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(specs))
	for name := range specs {
		names = append(names, name)
	}
	slices.Sort(names)

	var all []SpecInvariant
	var issues []InvariantValidationIssue
	seen := make(map[string]SpecInvariant)

	for _, name := range names {
		invs := ParseSpecInvariants(name, specs[name])
		for _, inv := range invs {
			all = append(all, inv)
			if first, dup := seen[inv.ID]; dup {
				issues = append(issues, InvariantValidationIssue{
					ID:      inv.ID,
					Spec:    inv.Spec,
					Line:    inv.Line,
					Code:    InvariantIssueDuplicateID,
					Message: fmt.Sprintf("duplicate invariant %s (first declared in %s:%d)", inv.ID, first.Spec, first.Line),
				})
			} else {
				seen[inv.ID] = inv
			}
			if !inv.HasProperty && len(inv.Tests) == 0 {
				issues = append(issues, InvariantValidationIssue{
					ID:      inv.ID,
					Spec:    inv.Spec,
					Line:    inv.Line,
					Code:    InvariantIssueMissingVerification,
					Message: fmt.Sprintf("invariant %s (%q) must declare at least one - Test: or - Property: binding", inv.ID, inv.Title),
				})
			}
		}
	}
	return all, issues
}

func isInvariantBoundaryHeading(line string) bool {
	return strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ")
}

func cutInvariantDirective(line, key string) (string, bool) {
	for _, prefix := range []string{"- " + key + ":", "- **" + key + "**:", "- **" + key + ":**"} {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

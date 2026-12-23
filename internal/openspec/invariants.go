package openspec

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
)

const (
	// InvariantIssueDuplicateID reports two or more invariant blocks sharing the same INV-NNN identifier.
	InvariantIssueDuplicateID = "duplicate_invariant_id"
	// InvariantIssueMissingVerification reports an invariant declared without any - Test:, - Property:, or - Verification: binding.
	InvariantIssueMissingVerification = "missing_invariant_verification"
	// InvariantIssueVerificationMissingPath reports an invariant verification target referencing an invalid or missing repository path.
	InvariantIssueVerificationMissingPath = "invariant_verification_missing_path"
	// InvariantIssueVerificationMissingSymbol reports an invariant verification target whose #symbol cannot be found in the referenced file.
	InvariantIssueVerificationMissingSymbol = "invariant_verification_missing_symbol"
)

var invariantHeadingRe = regexp.MustCompile(`^Invariant:\s+(INV-\d{3,})\s+(.+)$`)

// SpecInvariant describes a declarative invariant (INV-NNN) extracted from an OpenSpec markdown file.
type SpecInvariant struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Spec          string   `json:"spec"`
	Line          int      `json:"line"`
	HasProperty   bool     `json:"has_property"`
	Properties    []string `json:"properties,omitempty"`
	Tests         []string `json:"tests,omitempty"`
	Verifications []string `json:"verifications,omitempty"`
}

// InvariantValidationIssue describes a validation error for a declared OpenSpec invariant.
type InvariantValidationIssue struct {
	ID      string `json:"id"`
	Spec    string `json:"spec"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type verificationTarget struct {
	Path   string
	Symbol string
}

// ParseSpecInvariants parses declarative "### Invariant: INV-NNN <title>" blocks from one OpenSpec document.
// Documents without invariant headings return nil.
func ParseSpecInvariants(specName, markdown string) []SpecInvariant {
	doc, src := parseSpecMarkdown(markdown)
	var out []SpecInvariant
	var active *SpecInvariant
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Heading:
			if n.Level <= 3 {
				active = nil
			}
			if n.Level != 3 {
				continue
			}
			heading := src.heading(n)
			if m := invariantHeadingRe.FindStringSubmatch(heading.Text); m != nil {
				out = append(out, SpecInvariant{ID: m[1], Title: m[2], Spec: specName, Line: heading.Line + 1})
				active = &out[len(out)-1]
			}
		case *ast.List:
			if active != nil && n.Marker == '-' {
				for item := n.FirstChild(); item != nil; item = item.NextSibling() {
					if p := listItemParagraph(item); p != nil {
						parseInvariantDirectiveLine(active, src.line(p.Lines().At(0)).text)
					}
				}
			}
		}
	}
	return out
}

func parseInvariantDirectiveLine(inv *SpecInvariant, s string) {
	if prop, ok := cutInvariantDirective(s, "Property"); ok {
		if strings.TrimSpace(strings.Trim(prop, "`")) != "" {
			inv.HasProperty = true
			inv.Properties = append(inv.Properties, strings.TrimSpace(prop))
		}
		return
	}
	if rawVer, ok := cutInvariantDirective(s, "Verification"); ok {
		if strings.TrimSpace(strings.Trim(rawVer, "`")) != "" {
			inv.Verifications = append(inv.Verifications, strings.TrimSpace(rawVer))
		}
		return
	}
	if rawRef, ok := cutInvariantDirective(s, "Test"); ok {
		ref := normalizeInvariantTestRef(rawRef)
		if ref != "" {
			inv.Tests = append(inv.Tests, ref)
		}
	}
}

func normalizeInvariantTestRef(rawRef string) string {
	trimmed := strings.TrimSpace(rawRef)
	if strings.TrimSpace(strings.Trim(trimmed, "`")) == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "`") && strings.HasSuffix(trimmed, "`") && strings.Count(trimmed, "`") == 2 {
		return strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	return trimmed
}

// ValidateInvariants parses and validates all declarative invariants across a spec catalog.
// It checks global INV-NNN uniqueness and requires every invariant to bind at least one
// - Test:, - Property:, or - Verification: target. Specs without invariants produce no issues.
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
			if !inv.HasProperty && len(inv.Tests) == 0 && len(inv.Verifications) == 0 {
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

// ExtractVerificationPaths extracts explicit repository-relative file or directory paths
// referenced in an invariant's verification text while ignoring CLI flags, test names,
// URLs, and bare ./... package wildcards.
func ExtractVerificationPaths(verification string) []string {
	targets := extractVerificationTargets(verification, false)
	if len(targets) == 0 {
		return nil
	}
	var paths []string
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		if seen[t.Path] {
			continue
		}
		seen[t.Path] = true
		paths = append(paths, t.Path)
	}
	return paths
}

// ValidateInvariantsInFS parses and validates all declarative invariants across specs,
// and when repoFS is non-nil verifies that all extracted verification paths and #symbols exist inside repoFS.
func ValidateInvariantsInFS(specs map[string]string, repoFS fs.FS) ([]SpecInvariant, []InvariantValidationIssue) {
	invs, issues := ValidateInvariants(specs)
	if repoFS == nil || len(invs) == 0 {
		return invs, issues
	}
	for _, inv := range invs {
		for _, target := range collectInvariantVerificationTargets(inv) {
			if issue, ok := validateInvariantTargetInFS(inv, target, repoFS); !ok {
				issues = append(issues, issue)
			}
		}
	}
	return invs, issues
}

func collectInvariantVerificationTargets(inv SpecInvariant) []verificationTarget {
	var all []verificationTarget
	seen := make(map[verificationTarget]bool)
	addFrom := func(items []string, allowWholeRef bool) {
		for _, item := range items {
			for _, t := range extractVerificationTargets(item, allowWholeRef) {
				if !seen[t] {
					seen[t] = true
					all = append(all, t)
				}
			}
		}
	}
	addFrom(inv.Verifications, false)
	addFrom(inv.Tests, true)
	addFrom(inv.Properties, false)
	return all
}

func validateInvariantTargetInFS(inv SpecInvariant, target verificationTarget, repoFS fs.FS) (InvariantValidationIssue, bool) {
	rawPath := target.Path
	if isUnsafeInvariantPath(rawPath) {
		return InvariantValidationIssue{
			ID:      inv.ID,
			Spec:    inv.Spec,
			Line:    inv.Line,
			Code:    InvariantIssueVerificationMissingPath,
			Message: fmt.Sprintf("инвариант %s (%q) ссылается на недопустимый путь верификации %q (разрешены только относительные пути внутри репозитория)", inv.ID, inv.Title, rawPath),
		}, false
	}
	cleanPath := path.Clean(strings.TrimSuffix(rawPath, "/"))
	if !fs.ValidPath(cleanPath) || cleanPath == "." {
		return InvariantValidationIssue{
			ID:      inv.ID,
			Spec:    inv.Spec,
			Line:    inv.Line,
			Code:    InvariantIssueVerificationMissingPath,
			Message: fmt.Sprintf("инвариант %s (%q) ссылается на недопустимый путь верификации %q (разрешены только относительные пути внутри репозитория)", inv.ID, inv.Title, rawPath),
		}, false
	}
	info, err := fs.Stat(repoFS, cleanPath)
	if err != nil {
		return InvariantValidationIssue{
			ID:      inv.ID,
			Spec:    inv.Spec,
			Line:    inv.Line,
			Code:    InvariantIssueVerificationMissingPath,
			Message: fmt.Sprintf("инвариант %s (%q) ссылается на несуществующий путь верификации %q", inv.ID, inv.Title, cleanPath),
		}, false
	}
	if target.Symbol == "" {
		return InvariantValidationIssue{}, true
	}
	if info.IsDir() {
		return missingSymbolIssue(inv, cleanPath, target.Symbol), false
	}
	content, err := fs.ReadFile(repoFS, cleanPath)
	if err != nil || !hasVerificationSymbol(cleanPath, string(content), target.Symbol) {
		return missingSymbolIssue(inv, cleanPath, target.Symbol), false
	}
	return InvariantValidationIssue{}, true
}

func missingSymbolIssue(inv SpecInvariant, cleanPath, symbol string) InvariantValidationIssue {
	return InvariantValidationIssue{
		ID:      inv.ID,
		Spec:    inv.Spec,
		Line:    inv.Line,
		Code:    InvariantIssueVerificationMissingSymbol,
		Message: fmt.Sprintf("инвариант %s (%q) ссылается на отсутствующий символ #%s в файле %q", inv.ID, inv.Title, symbol, cleanPath),
	}
}

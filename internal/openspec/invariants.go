package openspec

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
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

var (
	invariantHeadingRe      = regexp.MustCompile(`^###\s+Invariant:\s+(INV-\d{3,})\s+(.+)$`)
	verificationMarkdownRef = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

	verificationRepoPrefixes = []string{
		"internal/", "cmd/", "web/", "macos/", "scripts/",
		"docs/", "openspec/", "pkg/", "api/", "test/", "tests/",
		".vernier/", ".github/",
	}
	verificationRepoRoots = map[string]bool{
		"internal": true, "cmd": true, "web": true, "macos": true, "scripts": true,
		"docs": true, "openspec": true, "pkg": true, "api": true, "test": true, "tests": true,
		".vernier": true, ".github": true,
	}
	verificationFileExts = map[string]bool{
		".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".mjs": true, ".cjs": true, ".swift": true, ".sh": true, ".bash": true,
		".zsh": true, ".sql": true, ".yaml": true, ".yml": true, ".json": true,
		".md": true, ".toml": true, ".py": true, ".rs": true, ".java": true,
		".kt": true, ".c": true, ".h": true, ".cpp": true, ".css": true,
		".html": true, ".xml": true, ".proto": true, ".graphql": true, ".txt": true,
	}
	verificationAbsPrefixes = []string{
		"/etc/", "/tmp/", "/var/", "/usr/", "/Users/", "/home/", "/root/", "/opt/",
	}
	verificationSkipArgFlags = map[string]bool{
		"-run": true, "--run": true, "-skip": true, "--skip": true,
		"-bench": true, "--bench": true, "-fuzz": true, "--fuzz": true,
		"-tags": true, "--tags": true, "-timeout": true, "-count": true,
		"-parallel": true, "-cpu": true,
	}
)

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
		parseInvariantDirectiveLine(&out[active], s)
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

type verificationTarget struct {
	Path   string
	Symbol string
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

func extractVerificationTargets(verification string, allowWholeRef bool) []verificationTarget {
	if strings.TrimSpace(verification) == "" {
		return nil
	}
	if allowWholeRef {
		if target, ok := parseWholeTestRefTarget(verification); ok {
			return []verificationTarget{target}
		}
	}
	expanded := verificationMarkdownRef.ReplaceAllString(verification, " $1 ")
	tokens := strings.FieldsFunc(expanded, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';'
	})

	var targets []verificationTarget
	seen := make(map[verificationTarget]bool)
	skipNext := false
	for _, raw := range tokens {
		tok := trimVerificationToken(raw)
		if tok == "" {
			continue
		}
		if skipNext {
			skipNext = false
			continue
		}
		if verificationSkipArgFlags[strings.ToLower(tok)] {
			skipNext = true
			continue
		}
		candidate, ok := normalizeVerificationTarget(tok)
		if !ok || seen[candidate] {
			continue
		}
		seen[candidate] = true
		targets = append(targets, candidate)
	}
	return targets
}

func parseWholeTestRefTarget(raw string) (verificationTarget, bool) {
	s := normalizeInvariantTestRef(raw)
	if strings.Count(s, "#") != 1 || strings.Contains(s, "`") {
		return verificationTarget{}, false
	}
	before, after, _ := strings.Cut(s, "#")
	if strings.ContainsAny(before, " \t\n\r,;") {
		return verificationTarget{}, false
	}
	sym := strings.TrimSpace(after)
	if sym == "" {
		return verificationTarget{}, false
	}
	p, ok := normalizeVerificationPath(trimVerificationToken(before), true)
	if !ok || strings.EqualFold(path.Ext(p), ".go") {
		return verificationTarget{}, false
	}
	return verificationTarget{Path: p, Symbol: sym}, true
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

func hasVerificationSymbol(relPath, content, symbol string) bool {
	if strings.EqualFold(path.Ext(relPath), ".go") {
		pat := regexp.MustCompile(`(?m)^\s*func\s+(?:\([^)]*\)\s+)?` + regexp.QuoteMeta(symbol) + `(?:\[[^\]]*\])?\s*\(`)
		return pat.MatchString(content)
	}
	return strings.Contains(content, symbol)
}

func isUnsafeInvariantPath(rawPath string) bool {
	if rawPath == "" || strings.HasPrefix(rawPath, "/") {
		return true
	}
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func trimVerificationToken(tok string) string {
	for {
		prev := tok
		tok = strings.Trim(tok, "`\"'()[]<>")
		if tok != ".." && !strings.HasSuffix(tok, "...") {
			tok = strings.TrimRight(tok, ".:!?")
		} else {
			tok = strings.TrimRight(tok, ":!?")
		}
		if tok == prev {
			return tok
		}
	}
}

func normalizeVerificationTarget(tok string) (verificationTarget, bool) {
	if tok == "" || strings.HasPrefix(tok, "-") || isVerificationURL(tok) {
		return verificationTarget{}, false
	}
	pathPart, sym, _ := strings.Cut(tok, "#")
	sym = strings.TrimSpace(sym)
	normPath, ok := normalizeVerificationPath(pathPart, sym != "")
	if !ok {
		return verificationTarget{}, false
	}
	return verificationTarget{Path: normPath, Symbol: sym}, true
}

func normalizeVerificationPath(tok string, hasSymbol bool) (string, bool) {
	if tok == "" || strings.HasPrefix(tok, "-") || isVerificationURL(tok) {
		return "", false
	}
	tok, ok := stripLineColSuffix(tok)
	if !ok || tok == "" || tok == "." || tok == "./" || tok == "./..." || tok == "..." {
		return "", false
	}
	isGoPkg := false
	if strings.HasSuffix(tok, "/...") {
		tok = strings.TrimSuffix(tok, "/...")
		isGoPkg = true
		if tok == "" || tok == "." {
			return "", false
		}
	}
	if strings.ContainsAny(tok, "*?{}[]<>|\"'$=\\") || strings.Contains(tok, "...") {
		return "", false
	}
	if hasParentTraversal(tok) {
		return tok, true
	}
	if strings.HasPrefix(tok, "/") {
		if hasVerificationFileExt(tok) || hasVerificationAbsPrefix(tok) {
			return tok, true
		}
		return "", false
	}
	hadDotSlash := false
	for strings.HasPrefix(tok, "./") {
		tok = strings.TrimPrefix(tok, "./")
		hadDotSlash = true
	}
	tok = strings.TrimSuffix(tok, "/")
	if tok == "" || tok == "." {
		return "", false
	}
	if isGoPkg && hadDotSlash {
		return tok, true
	}
	if !hadDotSlash && !hasVerificationRepoPrefix(tok) && isGoTestNameToken(tok) {
		return "", false
	}
	if hasVerificationRepoPrefix(tok) || ((hadDotSlash || isGoPkg) && verificationRepoRoots[tok]) {
		return tok, true
	}
	if (strings.Contains(tok, "/") || hadDotSlash || hasSymbol) && hasVerificationFileExt(tok) {
		return tok, true
	}
	return "", false
}

func isVerificationURL(tok string) bool {
	lower := strings.ToLower(tok)
	return strings.Contains(tok, "://") ||
		strings.HasPrefix(lower, "http:") ||
		strings.HasPrefix(lower, "https:") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "file:")
}

func stripLineColSuffix(tok string) (string, bool) {
	idx := strings.IndexByte(tok, ':')
	if idx < 0 {
		return tok, true
	}
	suffix := tok[idx+1:]
	if suffix == "" {
		return tok[:idx], true
	}
	parts := strings.Split(suffix, ":")
	if len(parts) > 2 {
		return "", false
	}
	for _, p := range parts {
		if p == "" || !isAllDigits(p) {
			return "", false
		}
	}
	return tok[:idx], true
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func hasParentTraversal(tok string) bool {
	for _, seg := range strings.Split(tok, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasVerificationRepoPrefix(tok string) bool {
	for _, prefix := range verificationRepoPrefixes {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func hasVerificationAbsPrefix(tok string) bool {
	for _, prefix := range verificationAbsPrefixes {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func hasVerificationFileExt(tok string) bool {
	ext := strings.ToLower(path.Ext(tok))
	return verificationFileExts[ext]
}

func isGoTestNameToken(tok string) bool {
	for _, prefix := range []string{"Test", "Fuzz", "Benchmark", "Example"} {
		if rest, ok := strings.CutPrefix(tok, prefix); ok && rest != "" {
			r := rune(rest[0])
			if r >= 'A' && r <= 'Z' {
				return true
			}
		}
	}
	return false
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

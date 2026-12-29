package openspec

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	// RuleDeskVendorHygiene identifies violations of the ADR-0067 prohibition on
	// direct plugin vendor names in Desk core production code.
	RuleDeskVendorHygiene = "arch.desk-vendor-hygiene"

	deskVendorRootRelPath   = "internal/desk"
	deskVendorStrictPrefix  = "internal/desk/plugindesk/"
)

var forbiddenDeskVendors = []string{
	"telegram",
	"slack",
	"discord",
	"github",
	"confluence",
	"jira",
}

// DeskVendorViolation describes a single direct plugin vendor reference found in
// production Go code under internal/desk/**.
type DeskVendorViolation struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Vendor string `json:"vendor"`
	Kind   string `json:"kind"`
	Symbol string `json:"symbol"`
	Strict bool   `json:"strict,omitempty"`
	Status string `json:"status,omitempty"`
}

// DeskVendorHygieneReport summarises AST vendor hygiene checks across
// internal/desk/** (brownfield ratchet against base) and internal/desk/plugindesk/**
// (strict zero tolerance).
type DeskVendorHygieneReport struct {
	OK                 bool                  `json:"ok"`
	BaseRef            string                `json:"base_ref,omitempty"`
	BaseSHA            string                `json:"base_sha,omitempty"`
	FilesChecked       int                   `json:"files_checked"`
	Violations         []DeskVendorViolation `json:"violations,omitempty"`
	BaselineViolations []DeskVendorViolation `json:"baseline_violations,omitempty"`
	NewCount           int                   `json:"new_count,omitempty"`
	BaselineCount      int                   `json:"baseline_count,omitempty"`
	ResolvedCount      int                   `json:"resolved_count,omitempty"`
	Remediation        *Remediation          `json:"remediation,omitempty"`
}

// IsDeskVendorHygieneCheckedPath reports whether rel (repository-relative path)
// is a production Go file under internal/desk/** subject to ADR-0067 vendor
// hygiene checks. Excludes plugins/*, *_test.go, dbgen/, desktest/, testdata/, ui/.
func IsDeskVendorHygieneCheckedPath(rel string) bool {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	sub, ok := strings.CutPrefix(clean, deskVendorRootRelPath+"/")
	if !ok || sub == "" {
		return false
	}
	if !strings.HasSuffix(sub, ".go") || strings.HasSuffix(sub, "_test.go") {
		return false
	}
	dir := path.Dir(sub)
	if dir != "." {
		for seg := range strings.SplitSeq(dir, "/") {
			if isDeskVendorExcludedDir(seg) {
				return false
			}
		}
	}
	return true
}

// IsDeskVendorStrictPath reports whether rel lies under internal/desk/plugindesk/
// where zero direct vendor mentions are permitted (no brownfield grandfathering).
func IsDeskVendorStrictPath(rel string) bool {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	return IsDeskVendorHygieneCheckedPath(clean) && strings.HasPrefix(clean, deskVendorStrictPrefix)
}

func isDeskVendorExcludedDir(name string) bool {
	switch name {
	case "dbgen", "desktest", "testdata", "ui":
		return true
	default:
		return false
	}
}

// CheckDeskVendorHygiene scans production Go files under <dir>/internal/desk/**
// for direct plugin vendor references.
func CheckDeskVendorHygiene(dir string) (DeskVendorHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	return CheckDeskVendorHygieneFS(os.DirFS(dir))
}

// CheckDeskVendorHygieneFS scans production Go files under internal/desk/** in fsys.
func CheckDeskVendorHygieneFS(fsys fs.FS) (DeskVendorHygieneReport, error) {
	if fsys == nil {
		return DeskVendorHygieneReport{}, errors.New("desk vendor hygiene check: filesystem is required")
	}
	info, err := fs.Stat(fsys, deskVendorRootRelPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DeskVendorHygieneReport{OK: true}, nil
		}
		return DeskVendorHygieneReport{}, fmt.Errorf("stat %s: %w", deskVendorRootRelPath, err)
	}
	if !info.IsDir() {
		return DeskVendorHygieneReport{OK: true}, nil
	}

	fset := token.NewFileSet()
	report := DeskVendorHygieneReport{OK: true}
	err = fs.WalkDir(fsys, deskVendorRootRelPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != deskVendorRootRelPath && isDeskVendorExcludedDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !IsDeskVendorHygieneCheckedPath(p) {
			return nil
		}
		report.FilesChecked++
		src, readErr := fs.ReadFile(fsys, p)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", p, readErr)
		}
		found, parseErr := scanGoSourceForDeskVendors(fset, p, src)
		if parseErr != nil {
			return parseErr
		}
		report.Violations = append(report.Violations, found...)
		return nil
	})
	if err != nil {
		return DeskVendorHygieneReport{}, err
	}

	sortDeskVendorViolations(report.Violations)
	if len(report.Violations) > 0 {
		report.OK = false
		report.Remediation = RemediationForDeskVendorHygiene(report.Violations)
	}
	return report, nil
}

// CompareDeskVendorHygieneFS compares headFS against baseFS: violations under
// internal/desk/plugindesk/** always fail strictly, while remaining internal/desk/**
// files use a brownfield ratchet so pre-existing mentions stay in BaselineViolations
// and any newly introduced mention fails.
func CompareDeskVendorHygieneFS(baseFS, headFS fs.FS) (DeskVendorHygieneReport, error) {
	if headFS == nil {
		return DeskVendorHygieneReport{}, errors.New("desk vendor hygiene comparison: head filesystem is required")
	}
	headReport, err := CheckDeskVendorHygieneFS(headFS)
	if err != nil {
		return DeskVendorHygieneReport{}, fmt.Errorf("check head desk vendor hygiene: %w", err)
	}
	if baseFS == nil {
		return headReport, nil
	}
	baseReport, err := CheckDeskVendorHygieneFS(baseFS)
	if err != nil {
		return DeskVendorHygieneReport{}, fmt.Errorf("check base desk vendor hygiene: %w", err)
	}
	return CompareDeskVendorHygieneReports(&baseReport, headReport), nil
}

// CompareDeskVendorHygieneReports applies strict checking to internal/desk/plugindesk/**
// and brownfield ratchet comparison to the rest of internal/desk/**.
func CompareDeskVendorHygieneReports(base *DeskVendorHygieneReport, head DeskVendorHygieneReport) DeskVendorHygieneReport {
	if base == nil {
		out := head
		out.Violations = slices.Clone(head.Violations)
		sortDeskVendorViolations(out.Violations)
		out.NewCount = len(out.Violations)
		out.OK = len(out.Violations) == 0
		if !out.OK && out.Remediation == nil {
			out.Remediation = RemediationForDeskVendorHygiene(out.Violations)
		}
		return out
	}

	type ratchetKey struct{ file, vendor, kind, symbol string }
	baseCounts := make(map[ratchetKey]int, len(base.Violations))
	for _, v := range base.Violations {
		if v.Strict || IsDeskVendorStrictPath(v.File) {
			continue
		}
		baseCounts[ratchetKey{v.File, v.Vendor, v.Kind, v.Symbol}]++
	}

	headViolations := slices.Clone(head.Violations)
	sortDeskVendorViolations(headViolations)

	out := DeskVendorHygieneReport{OK: true, FilesChecked: head.FilesChecked}
	for _, v := range headViolations {
		if v.Strict || IsDeskVendorStrictPath(v.File) {
			v.Strict = true
			v.Status = "strict"
			out.Violations = append(out.Violations, v)
			continue
		}
		k := ratchetKey{v.File, v.Vendor, v.Kind, v.Symbol}
		if baseCounts[k] > 0 {
			baseCounts[k]--
			v.Status = "existing"
			out.BaselineViolations = append(out.BaselineViolations, v)
			continue
		}
		v.Status = "new"
		out.Violations = append(out.Violations, v)
	}
	for _, rem := range baseCounts {
		out.ResolvedCount += rem
	}
	out.NewCount = len(out.Violations)
	out.BaselineCount = len(out.BaselineViolations)
	if len(out.Violations) > 0 {
		out.OK = false
		out.Remediation = RemediationForDeskVendorHygiene(out.Violations)
	}
	return out
}

// FormatDeskVendorViolations formats violations as deterministic lines.
func FormatDeskVendorViolations(violations []DeskVendorViolation) []string {
	lines := make([]string, 0, len(violations))
	for _, v := range violations {
		lines = append(lines, fmt.Sprintf("%s:%d: [%s] %s %q", v.File, v.Line, v.Vendor, v.Kind, v.Symbol))
	}
	return lines
}

// RemediationForDeskVendorHygiene builds an actionable Remediation for ADR-0067 violations.
func RemediationForDeskVendorHygiene(violations []DeskVendorViolation) *Remediation {
	if len(violations) == 0 {
		return nil
	}
	first := violations[0]
	return &Remediation{
		Violation:       fmt.Sprintf("direct plugin vendor reference %q found in Desk core (%d violation(s), first: %s:%d %s %q)", first.Vendor, len(violations), first.File, first.Line, first.Kind, first.Symbol),
		RuleID:          RuleDeskVendorHygiene,
		AllowedBoundary: "per ADR-0067, production Go code under internal/desk/plugindesk/** must contain zero plugin vendor names (telegram, slack, discord, github, confluence, jira), and internal/desk/** must not introduce new vendor references; vendor-specific code belongs in plugins/*",
		RemediationHint: "Replace vendor-specific symbols and literals in internal/desk/** with capability-driven contracts (ChatBridgeManager, SourceSignalBridgeManager, CommentPublisher, plugin manifest config/secrets) and keep vendor logic inside plugins/*.",
		NextCmd:         "vrn agent arch check -reflexion -strict",
	}
}

func scanGoSourceForDeskVendors(fset *token.FileSet, relPath string, src []byte) ([]DeskVendorViolation, error) {
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	slashPath := filepath.ToSlash(relPath)
	strict := IsDeskVendorStrictPath(slashPath)
	type dedupKey struct {
		line                 int
		vendor, kind, symbol string
	}
	seen := make(map[dedupKey]struct{})
	var violations []DeskVendorViolation
	add := func(pos token.Pos, kind, raw string) {
		vendor, matched := matchForbiddenDeskVendor(raw)
		if !matched {
			return
		}
		line := fset.Position(pos).Line
		sym := clampVendorSymbol(raw)
		k := dedupKey{line: line, vendor: vendor, kind: kind, symbol: sym}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		violations = append(violations, DeskVendorViolation{
			File: slashPath, Line: line, Vendor: vendor, Kind: kind, Symbol: sym, Strict: strict,
		})
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ImportSpec:
			// Exclude Go import paths such as "github.com/...".
			return false
		case *ast.Ident:
			add(node.Pos(), "ident", node.Name)
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				val, uErr := strconv.Unquote(node.Value)
				if uErr == nil {
					add(node.Pos(), "string", val)
				}
			}
		}
		return true
	})
	return violations, nil
}

func matchForbiddenDeskVendor(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return "", false
	}
	for _, vendor := range forbiddenDeskVendors {
		if strings.Contains(lower, vendor) {
			return vendor, true
		}
	}
	return "", false
}

func clampVendorSymbol(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}

func sortDeskVendorViolations(vs []DeskVendorViolation) {
	slices.SortFunc(vs, func(a, b DeskVendorViolation) int {
		return cmp.Or(
			strings.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			strings.Compare(a.Vendor, b.Vendor),
			strings.Compare(a.Kind, b.Kind),
			strings.Compare(a.Symbol, b.Symbol),
		)
	})
}

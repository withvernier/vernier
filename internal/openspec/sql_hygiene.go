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
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// RuleDeskInlineSQL identifies violations of the inline SQL prohibition in internal/desk/**.
	RuleDeskInlineSQL = "arch.desk-inline-sql"

	deskRootRelPath   = "internal/desk"
	deskBackupOpsPath = "pgops/backup_ops.go"
	inlineSQLMinLen   = 12
	inlineSQLMaxRunes = 80
)

var deskInlineSQLPattern = regexp.MustCompile(`(?i)^\s*(?:with\s+[a-z_][a-z0-9_]*\s+as\s*\(|select\s+|insert\s+into\s+|update\s+[a-z_][a-z0-9_.]*\s+set\s+|delete\s+from\s+|create\s+(?:table|index|unique\s+index|view|trigger|function|or\s+replace)\s+|alter\s+table\s+)`)

// DeskInlineSQLViolation describes a single inline SQL/DDL string literal found
// in a production Go source file under internal/desk/**.
type DeskInlineSQLViolation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
	Status  string `json:"status,omitempty"`
	key     string
}

// DeskInlineSQLReport summarises AST inline SQL checks and optional ratchet
// comparison against a base tree for internal/desk/**.
type DeskInlineSQLReport struct {
	OK                 bool                     `json:"ok"`
	BaseRef            string                   `json:"base_ref,omitempty"`
	BaseSHA            string                   `json:"base_sha,omitempty"`
	FilesChecked       int                      `json:"files_checked"`
	CheckedRoot        bool                     `json:"checked_root"`
	CheckedSubpkg      bool                     `json:"checked_subpkg"`
	Violations         []DeskInlineSQLViolation `json:"violations,omitempty"`
	BaselineViolations []DeskInlineSQLViolation `json:"baseline_violations,omitempty"`
	NewCount           int                      `json:"new_count,omitempty"`
	BaselineCount      int                      `json:"baseline_count,omitempty"`
	ResolvedCount      int                      `json:"resolved_count,omitempty"`
	Remediation        *Remediation             `json:"remediation,omitempty"`
}

// IsDeskInlineSQLCheckedPath reports whether rel (repository-relative path)
// is a production Go file under internal/desk/** subject to inline SQL checks.
func IsDeskInlineSQLCheckedPath(rel string) bool {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	sub, ok := strings.CutPrefix(clean, deskRootRelPath+"/")
	if !ok || sub == "" || sub == deskBackupOpsPath {
		return false
	}
	if !strings.HasSuffix(sub, ".go") || strings.HasSuffix(sub, "_test.go") {
		return false
	}
	dir := path.Dir(sub)
	if dir != "." {
		for seg := range strings.SplitSeq(dir, "/") {
			if isDeskInlineSQLExcludedDir(seg) {
				return false
			}
		}
	}
	return true
}

func isDeskInlineSQLExcludedDir(name string) bool {
	switch name {
	case "dbgen", "desktest", "testdata", "ui":
		return true
	default:
		return false
	}
}

// CheckDeskInlineSQL scans production Go files under <dir>/internal/desk/** for
// inline SQL/DDL string literals. If internal/desk does not exist in dir, it
// returns an empty OK report.
func CheckDeskInlineSQL(dir string) (DeskInlineSQLReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	return CheckDeskInlineSQLFS(os.DirFS(dir))
}

// CheckDeskInlineSQLFS scans production Go files under internal/desk/** in fsys
// for inline SQL/DDL string literals. If internal/desk does not exist in fsys,
// it returns an empty OK report.
func CheckDeskInlineSQLFS(fsys fs.FS) (DeskInlineSQLReport, error) {
	if fsys == nil {
		return DeskInlineSQLReport{}, errors.New("desk inline SQL check: filesystem is required")
	}
	info, err := fs.Stat(fsys, deskRootRelPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DeskInlineSQLReport{OK: true}, nil
		}
		return DeskInlineSQLReport{}, fmt.Errorf("stat %s: %w", deskRootRelPath, err)
	}
	if !info.IsDir() {
		return DeskInlineSQLReport{OK: true}, nil
	}

	fset := token.NewFileSet()
	report := DeskInlineSQLReport{OK: true}
	err = fs.WalkDir(fsys, deskRootRelPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != deskRootRelPath && isDeskInlineSQLExcludedDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !IsDeskInlineSQLCheckedPath(p) {
			return nil
		}
		sub := strings.TrimPrefix(p, deskRootRelPath+"/")
		if path.Dir(sub) == "." {
			report.CheckedRoot = true
		} else {
			report.CheckedSubpkg = true
		}
		report.FilesChecked++

		src, readErr := fs.ReadFile(fsys, p)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", p, readErr)
		}
		found, parseErr := scanGoSourceForInlineSQL(fset, p, src)
		if parseErr != nil {
			return parseErr
		}
		report.Violations = append(report.Violations, found...)
		return nil
	})
	if err != nil {
		return DeskInlineSQLReport{}, err
	}

	sortDeskInlineSQLViolations(report.Violations)
	if len(report.Violations) > 0 {
		report.OK = false
		report.Remediation = RemediationForDeskInlineSQL(report.Violations)
	}
	return report, nil
}

// CompareDeskInlineSQLFS compares headFS against baseFS using a ratchet rule:
// violations already present in baseFS (matched per file and normalized SQL
// literal so line shifts do not cause false positives) pass in BaselineViolations,
// while any newly introduced or duplicated inline SQL literal fails (OK=false).
// When baseFS is nil, headFS is checked strictly without a baseline.
func CompareDeskInlineSQLFS(baseFS, headFS fs.FS) (DeskInlineSQLReport, error) {
	if headFS == nil {
		return DeskInlineSQLReport{}, errors.New("desk inline SQL comparison: head filesystem is required")
	}
	headReport, err := CheckDeskInlineSQLFS(headFS)
	if err != nil {
		return DeskInlineSQLReport{}, fmt.Errorf("check head desk inline SQL: %w", err)
	}
	if baseFS == nil {
		return headReport, nil
	}
	baseReport, err := CheckDeskInlineSQLFS(baseFS)
	if err != nil {
		return DeskInlineSQLReport{}, fmt.Errorf("check base desk inline SQL: %w", err)
	}
	return CompareDeskInlineSQLReports(&baseReport, headReport), nil
}

// CompareDeskInlineSQLReports applies the brownfield inline SQL ratchet between
// an optional base report and a head report. When base is nil, all violations
// in head are treated as blocking.
func CompareDeskInlineSQLReports(base *DeskInlineSQLReport, head DeskInlineSQLReport) DeskInlineSQLReport {
	if base == nil {
		out := head
		out.Violations = slices.Clone(head.Violations)
		sortDeskInlineSQLViolations(out.Violations)
		out.OK = len(out.Violations) == 0
		if !out.OK && out.Remediation == nil {
			out.Remediation = RemediationForDeskInlineSQL(out.Violations)
		}
		return out
	}

	type ratchetKey struct {
		file string
		sql  string
	}
	baseCounts := make(map[ratchetKey]int, len(base.Violations))
	for _, v := range base.Violations {
		baseCounts[ratchetKey{file: v.File, sql: violationRatchetSQL(v)}]++
	}

	headViolations := slices.Clone(head.Violations)
	sortDeskInlineSQLViolations(headViolations)

	out := DeskInlineSQLReport{
		OK:            true,
		FilesChecked:  head.FilesChecked,
		CheckedRoot:   head.CheckedRoot,
		CheckedSubpkg: head.CheckedSubpkg,
	}
	for _, v := range headViolations {
		k := ratchetKey{file: v.File, sql: violationRatchetSQL(v)}
		if baseCounts[k] > 0 {
			baseCounts[k]--
			v.Status = "existing"
			out.BaselineViolations = append(out.BaselineViolations, v)
			continue
		}
		v.Status = "new"
		out.Violations = append(out.Violations, v)
	}
	for _, remaining := range baseCounts {
		out.ResolvedCount += remaining
	}

	out.NewCount = len(out.Violations)
	out.BaselineCount = len(out.BaselineViolations)
	if len(out.Violations) > 0 {
		out.OK = false
		out.Remediation = RemediationForDeskInlineSQL(out.Violations)
	}
	return out
}

// FormatDeskInlineSQLViolations formats violations as deterministic "file:line: snippet" lines.
func FormatDeskInlineSQLViolations(violations []DeskInlineSQLViolation) []string {
	lines := make([]string, 0, len(violations))
	for _, v := range violations {
		lines = append(lines, fmt.Sprintf("%s:%d: %s", v.File, v.Line, v.Snippet))
	}
	return lines
}

// RemediationForDeskInlineSQL builds an actionable Remediation for inline SQL violations.
func RemediationForDeskInlineSQL(violations []DeskInlineSQLViolation) *Remediation {
	if len(violations) == 0 {
		return nil
	}
	first := violations[0]
	return &Remediation{
		Violation:       fmt.Sprintf("inline SQL found in internal/desk (%d violation(s), first: %s:%d)", len(violations), first.File, first.Line),
		RuleID:          RuleDeskInlineSQL,
		AllowedBoundary: "all SQL queries and DDL in internal/desk/** must live in internal/desk/sql/queries/*.sql or internal/desk/sql/migrations/*.sql and be generated via sqlc into internal/desk/dbgen/",
		RemediationHint: "Move the inline SQL string literal(s) into internal/desk/sql/queries/*.sql, run `make sqlc` to regenerate internal/desk/dbgen/, and replace the raw query with the generated sqlc method.",
		NextCmd:         "vrn agent arch check -reflexion -strict",
	}
}

func scanGoSourceForInlineSQL(fset *token.FileSet, relPath string, src []byte) ([]DeskInlineSQLViolation, error) {
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	var violations []DeskInlineSQLViolation
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		trimmed := strings.TrimSpace(val)
		if len(trimmed) < inlineSQLMinLen {
			return true
		}
		if deskInlineSQLPattern.MatchString(trimmed) {
			pos := fset.Position(lit.Pos())
			violations = append(violations, DeskInlineSQLViolation{
				File:    filepath.ToSlash(relPath),
				Line:    pos.Line,
				Snippet: truncateSQLSnippet(trimmed, inlineSQLMaxRunes),
				key:     normalizeInlineSQLKey(trimmed),
			})
		}
		return true
	})
	return violations, nil
}

func violationRatchetSQL(v DeskInlineSQLViolation) string {
	if v.key != "" {
		return v.key
	}
	return normalizeInlineSQLKey(v.Snippet)
}

func normalizeInlineSQLKey(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateSQLSnippet(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

func sortDeskInlineSQLViolations(list []DeskInlineSQLViolation) {
	slices.SortFunc(list, func(a, b DeskInlineSQLViolation) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		return cmp.Compare(a.Snippet, b.Snippet)
	})
}

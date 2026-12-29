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
	// RuleEnvHygiene identifies violations of the ADR-0065 prohibition on direct
	// os.Getenv / os.LookupEnv / os.Setenv calls in domain packages.
	RuleEnvHygiene = "arch.env-hygiene"

	envHygieneRootRelPath = "internal"
	envHygieneDynamicKey  = "<dynamic>"
	envHygieneFuncRefKey  = "<ref>"
)

var envHygieneAllowedPrefixes = []string{
	"internal/runtimeconfig/",
	"internal/processenv/",
	"internal/agentcli/",
	"internal/hook/",
}

// EnvHygieneViolation describes a single direct os.Getenv, os.LookupEnv, or
// os.Setenv call found in a production domain Go file under internal/**.
type EnvHygieneViolation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Call    string `json:"call"`
	EnvVar  string `json:"env_var,omitempty"`
	Snippet string `json:"snippet"`
	Status  string `json:"status,omitempty"`
	key     string
}

// EnvHygieneReport summarises AST environment hygiene checks and optional
// brownfield ratchet comparison against a base tree for domain packages.
type EnvHygieneReport struct {
	OK                 bool                  `json:"ok"`
	BaseRef            string                `json:"base_ref,omitempty"`
	BaseSHA            string                `json:"base_sha,omitempty"`
	FilesChecked       int                   `json:"files_checked"`
	Violations         []EnvHygieneViolation `json:"violations,omitempty"`
	BaselineViolations []EnvHygieneViolation `json:"baseline_violations,omitempty"`
	NewCount           int                   `json:"new_count,omitempty"`
	BaselineCount      int                   `json:"baseline_count,omitempty"`
	ResolvedCount      int                   `json:"resolved_count,omitempty"`
	Remediation        *Remediation          `json:"remediation,omitempty"`
}

// IsEnvHygieneCheckedPath reports whether rel (repository-relative path) is a
// production domain Go file subject to ADR-0065 environment hygiene checks.
func IsEnvHygieneCheckedPath(rel string) bool {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	sub, ok := strings.CutPrefix(clean, envHygieneRootRelPath+"/")
	if !ok || sub == "" {
		return false
	}
	if !strings.HasSuffix(sub, ".go") || strings.HasSuffix(sub, "_test.go") {
		return false
	}
	for _, prefix := range envHygieneAllowedPrefixes {
		if strings.HasPrefix(clean, prefix) {
			return false
		}
	}
	dir := path.Dir(sub)
	if dir != "." {
		for seg := range strings.SplitSeq(dir, "/") {
			if isEnvHygieneExcludedDir(seg) {
				return false
			}
		}
	}
	return true
}

func isEnvHygieneExcludedDir(name string) bool {
	switch name {
	case "dbgen", "desktest", "testdata", "ui":
		return true
	default:
		return false
	}
}

func isEnvHygieneAllowedDir(relDir string) bool {
	withSlash := strings.TrimSuffix(filepath.ToSlash(relDir), "/") + "/"
	for _, prefix := range envHygieneAllowedPrefixes {
		if withSlash == prefix {
			return true
		}
	}
	return false
}

// CheckEnvHygiene scans production domain Go files under <dir>/internal/** for
// direct os.Getenv, os.LookupEnv, and os.Setenv calls. If internal/ does not
// exist in dir, it returns an empty OK report.
func CheckEnvHygiene(dir string) (EnvHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	return CheckEnvHygieneFS(os.DirFS(dir))
}

// CheckEnvHygieneFS scans production domain Go files under internal/** in fsys
// for direct os.Getenv, os.LookupEnv, and os.Setenv calls. If internal/ does
// not exist in fsys, it returns an empty OK report.
func CheckEnvHygieneFS(fsys fs.FS) (EnvHygieneReport, error) {
	if fsys == nil {
		return EnvHygieneReport{}, errors.New("env hygiene check: filesystem is required")
	}
	info, err := fs.Stat(fsys, envHygieneRootRelPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return EnvHygieneReport{OK: true}, nil
		}
		return EnvHygieneReport{}, fmt.Errorf("stat %s: %w", envHygieneRootRelPath, err)
	}
	if !info.IsDir() {
		return EnvHygieneReport{OK: true}, nil
	}

	fset := token.NewFileSet()
	report := EnvHygieneReport{OK: true}
	err = fs.WalkDir(fsys, envHygieneRootRelPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != envHygieneRootRelPath && (isEnvHygieneExcludedDir(d.Name()) || isEnvHygieneAllowedDir(p)) {
				return fs.SkipDir
			}
			return nil
		}
		if !IsEnvHygieneCheckedPath(p) {
			return nil
		}
		report.FilesChecked++

		src, readErr := fs.ReadFile(fsys, p)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", p, readErr)
		}
		found, parseErr := scanGoSourceForEnvCalls(fset, p, src)
		if parseErr != nil {
			return parseErr
		}
		report.Violations = append(report.Violations, found...)
		return nil
	})
	if err != nil {
		return EnvHygieneReport{}, err
	}

	sortEnvHygieneViolations(report.Violations)
	if len(report.Violations) > 0 {
		report.OK = false
		report.Remediation = RemediationForEnvHygiene(report.Violations)
	}
	return report, nil
}

// CompareEnvHygieneFS compares headFS against baseFS using a brownfield ratchet:
// violations already present in baseFS (matched per file, call name, and env
// variable so line shifts do not cause false positives) pass in
// BaselineViolations, while any newly introduced or duplicated direct os env
// call fails (OK=false). When baseFS is nil, headFS is checked strictly.
func CompareEnvHygieneFS(baseFS, headFS fs.FS) (EnvHygieneReport, error) {
	if headFS == nil {
		return EnvHygieneReport{}, errors.New("env hygiene comparison: head filesystem is required")
	}
	headReport, err := CheckEnvHygieneFS(headFS)
	if err != nil {
		return EnvHygieneReport{}, fmt.Errorf("check head env hygiene: %w", err)
	}
	if baseFS == nil {
		return headReport, nil
	}
	baseReport, err := CheckEnvHygieneFS(baseFS)
	if err != nil {
		return EnvHygieneReport{}, fmt.Errorf("check base env hygiene: %w", err)
	}
	return CompareEnvHygieneReports(&baseReport, headReport), nil
}

// CompareEnvHygieneReports applies the brownfield env hygiene ratchet between
// an optional base report and a head report. When base is nil, all violations
// in head are treated as blocking.
func CompareEnvHygieneReports(base *EnvHygieneReport, head EnvHygieneReport) EnvHygieneReport {
	if base == nil {
		out := head
		out.Violations = slices.Clone(head.Violations)
		sortEnvHygieneViolations(out.Violations)
		out.OK = len(out.Violations) == 0
		if !out.OK && out.Remediation == nil {
			out.Remediation = RemediationForEnvHygiene(out.Violations)
		}
		return out
	}

	type ratchetKey struct {
		file string
		sig  string
	}
	baseCounts := make(map[ratchetKey]int, len(base.Violations))
	for _, v := range base.Violations {
		baseCounts[ratchetKey{file: v.File, sig: violationRatchetEnvKey(v)}]++
	}

	headViolations := slices.Clone(head.Violations)
	sortEnvHygieneViolations(headViolations)

	out := EnvHygieneReport{
		OK:           true,
		FilesChecked: head.FilesChecked,
	}
	for _, v := range headViolations {
		k := ratchetKey{file: v.File, sig: violationRatchetEnvKey(v)}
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
		out.Remediation = RemediationForEnvHygiene(out.Violations)
	}
	return out
}

// FormatEnvHygieneViolations formats violations as deterministic
// "file:line: snippet" lines.
func FormatEnvHygieneViolations(violations []EnvHygieneViolation) []string {
	lines := make([]string, 0, len(violations))
	for _, v := range violations {
		lines = append(lines, fmt.Sprintf("%s:%d: %s", v.File, v.Line, v.Snippet))
	}
	return lines
}

// RemediationForEnvHygiene builds an actionable Remediation for ADR-0065 env
// hygiene violations.
func RemediationForEnvHygiene(violations []EnvHygieneViolation) *Remediation {
	if len(violations) == 0 {
		return nil
	}
	first := violations[0]
	return &Remediation{
		Violation:       fmt.Sprintf("direct os env call found in domain package (%d violation(s), first: %s:%d %s)", len(violations), first.File, first.Line, first.Snippet),
		RuleID:          RuleEnvHygiene,
		AllowedBoundary: "per ADR-0065, direct os.Getenv/os.LookupEnv/os.Setenv/os.Unsetenv/os.Environ calls or function values are restricted to cmd/**, internal/runtimeconfig, internal/processenv, internal/agentcli, and internal/hook",
		RemediationHint: "Inject typed configuration from internal/runtimeconfig (or options struct for eval/coordinator) and use internal/processenv for inter-process environment contracts instead of calling or passing os.Getenv/LookupEnv/Setenv/Unsetenv/Environ in domain packages.",
		NextCmd:         "go test -race ./internal/openspec/...",
	}
}

func scanGoSourceForEnvCalls(fset *token.FileSet, relPath string, src []byte) ([]EnvHygieneViolation, error) {
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	osAliases, dotImport := collectOSImportAliases(file.Imports)
	if len(osAliases) == 0 && !dotImport {
		return nil, nil
	}

	slashPath := filepath.ToSlash(relPath)
	callFuns := make(map[ast.Expr]struct{})
	ignoredIdents := collectNonValueEnvIdents(file, dotImport)
	var violations []EnvHygieneViolation
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			fnName, matched := matchForbiddenOSEnvCall(node.Fun, osAliases, dotImport)
			if !matched {
				return true
			}
			callFuns[node.Fun] = struct{}{}
			pos := fset.Position(node.Pos())
			envVar, argRepr := extractEnvVarArg(node.Args)
			canonicalCall := "os." + fnName
			violations = append(violations, EnvHygieneViolation{
				File:    slashPath,
				Line:    pos.Line,
				Call:    canonicalCall,
				EnvVar:  envVar,
				Snippet: formatEnvCallSnippet(canonicalCall, argRepr, fnName == "Setenv"),
				key:     buildEnvRatchetKey(canonicalCall, envVar),
			})
		case *ast.SelectorExpr:
			if _, seen := callFuns[node]; seen {
				return true
			}
			fnName, matched := matchForbiddenOSEnvCall(node, osAliases, false)
			if !matched {
				return true
			}
			pos := fset.Position(node.Pos())
			canonicalCall := "os." + fnName
			violations = append(violations, EnvHygieneViolation{
				File:    slashPath,
				Line:    pos.Line,
				Call:    canonicalCall,
				Snippet: canonicalCall,
				key:     canonicalCall + ":" + envHygieneFuncRefKey,
			})
		case *ast.Ident:
			if !dotImport || node.Obj != nil {
				return true
			}
			if _, seen := callFuns[node]; seen {
				return true
			}
			if _, ignored := ignoredIdents[node]; ignored || !isForbiddenOSEnvFunc(node.Name) {
				return true
			}
			pos := fset.Position(node.Pos())
			canonicalCall := "os." + node.Name
			violations = append(violations, EnvHygieneViolation{
				File:    slashPath,
				Line:    pos.Line,
				Call:    canonicalCall,
				Snippet: canonicalCall,
				key:     canonicalCall + ":" + envHygieneFuncRefKey,
			})
		}
		return true
	})
	return violations, nil
}

func collectNonValueEnvIdents(file *ast.File, dotImport bool) map[*ast.Ident]struct{} {
	if !dotImport {
		return nil
	}
	ignored := make(map[*ast.Ident]struct{})
	mark := func(id *ast.Ident) {
		if id != nil {
			ignored[id] = struct{}{}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			mark(node.Sel)
		case *ast.Field:
			for _, name := range node.Names {
				mark(name)
			}
		case *ast.KeyValueExpr:
			if id, ok := node.Key.(*ast.Ident); ok {
				mark(id)
			}
		case *ast.FuncDecl:
			mark(node.Name)
		case *ast.TypeSpec:
			mark(node.Name)
		case *ast.ValueSpec:
			for _, name := range node.Names {
				mark(name)
			}
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE {
				for _, lhs := range node.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						mark(id)
					}
				}
			}
		}
		return true
	})
	return ignored
}

func collectOSImportAliases(imports []*ast.ImportSpec) (aliases map[string]struct{}, dotImport bool) {
	for _, spec := range imports {
		if spec == nil || spec.Path == nil {
			continue
		}
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || importPath != "os" {
			continue
		}
		if spec.Name == nil {
			if aliases == nil {
				aliases = make(map[string]struct{}, 1)
			}
			aliases["os"] = struct{}{}
			continue
		}
		switch spec.Name.Name {
		case "_":
			continue
		case ".":
			dotImport = true
		default:
			if aliases == nil {
				aliases = make(map[string]struct{}, 1)
			}
			aliases[spec.Name.Name] = struct{}{}
		}
	}
	return aliases, dotImport
}

func matchForbiddenOSEnvCall(fun ast.Expr, osAliases map[string]struct{}, dotImport bool) (string, bool) {
	switch fn := fun.(type) {
	case *ast.SelectorExpr:
		ident, ok := fn.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		if _, isOS := osAliases[ident.Name]; !isOS {
			return "", false
		}
		if isForbiddenOSEnvFunc(fn.Sel.Name) {
			return fn.Sel.Name, true
		}
	case *ast.Ident:
		if dotImport && isForbiddenOSEnvFunc(fn.Name) {
			return fn.Name, true
		}
	}
	return "", false
}

func isForbiddenOSEnvFunc(name string) bool {
	switch name {
	case "Getenv", "LookupEnv", "Setenv", "Unsetenv", "Environ":
		return true
	default:
		return false
	}
}

func extractEnvVarArg(args []ast.Expr) (envVar, argRepr string) {
	if len(args) == 0 {
		return "", ""
	}
	switch first := args[0].(type) {
	case *ast.BasicLit:
		if first.Kind == token.STRING {
			if unquoted, err := strconv.Unquote(first.Value); err == nil {
				return unquoted, strconv.Quote(unquoted)
			}
		}
	case *ast.Ident:
		return "", first.Name
	}
	return "", "<expr>"
}

func formatEnvCallSnippet(canonicalCall, argRepr string, isSetenv bool) string {
	if isSetenv {
		if argRepr == "" {
			return canonicalCall + "(...)"
		}
		return fmt.Sprintf("%s(%s, ...)", canonicalCall, argRepr)
	}
	return fmt.Sprintf("%s(%s)", canonicalCall, argRepr)
}

func buildEnvRatchetKey(call, envVar string) string {
	if envVar == "" {
		return call + ":" + envHygieneDynamicKey
	}
	return call + ":" + envVar
}

func violationRatchetEnvKey(v EnvHygieneViolation) string {
	if v.key != "" {
		return v.key
	}
	return buildEnvRatchetKey(v.Call, v.EnvVar)
}

func sortEnvHygieneViolations(list []EnvHygieneViolation) {
	slices.SortFunc(list, func(a, b EnvHygieneViolation) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Call, b.Call); c != 0 {
			return c
		}
		if c := cmp.Compare(a.EnvVar, b.EnvVar); c != 0 {
			return c
		}
		return cmp.Compare(a.Snippet, b.Snippet)
	})
}

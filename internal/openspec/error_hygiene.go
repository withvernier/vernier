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
	// RuleErrorHygiene identifies violations of ADR-0068 error handling hygiene.
	RuleErrorHygiene                        = "arch.error-hygiene"
	ErrorHygieneKindStringMatch             = "error_string_match"
	ErrorHygieneKindDirectCompare           = "direct_sentinel_compare"
	ErrorHygieneKindSentinelOutsideErrorsGo = "sentinel_outside_errors_go"
	errorHygieneDynamicKey                  = "<dynamic>"
)

var errorHygieneRootDirs = []string{"cmd", "internal", "pkg", "plugins"}

// ErrorHygieneViolation describes a single ADR-0068 error hygiene violation found
// in a production Go source file.
type ErrorHygieneViolation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Kind    string `json:"kind"`
	Symbol  string `json:"symbol,omitempty"`
	Snippet string `json:"snippet"`
	Status  string `json:"status,omitempty"`
	key     string
}

// ErrorHygieneReport summarises AST error hygiene checks and optional brownfield
// ratchet comparison against a base tree across production Go packages.
type ErrorHygieneReport struct {
	OK                 bool                    `json:"ok"`
	BaseRef            string                  `json:"base_ref,omitempty"`
	BaseSHA            string                  `json:"base_sha,omitempty"`
	FilesChecked       int                     `json:"files_checked"`
	Violations         []ErrorHygieneViolation `json:"violations,omitempty"`
	BaselineViolations []ErrorHygieneViolation `json:"baseline_violations,omitempty"`
	NewCount           int                     `json:"new_count,omitempty"`
	BaselineCount      int                     `json:"baseline_count,omitempty"`
	ResolvedCount      int                     `json:"resolved_count,omitempty"`
	Remediation        *Remediation            `json:"remediation,omitempty"`
}

// IsErrorHygieneCheckedPath reports whether rel (repository-relative path) is a
// production Go source file subject to ADR-0068 error hygiene checks.
func IsErrorHygieneCheckedPath(rel string) bool {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") {
		return false
	}
	root, sub, ok := strings.Cut(clean, "/")
	if !ok || sub == "" || !slices.Contains(errorHygieneRootDirs, root) {
		return false
	}
	if !strings.HasSuffix(sub, ".go") || strings.HasSuffix(sub, "_test.go") {
		return false
	}
	if strings.HasSuffix(sub, ".pb.go") || strings.HasSuffix(sub, ".gen.go") || strings.HasSuffix(sub, ".sql.go") {
		return false
	}
	if dir := path.Dir(sub); dir != "." {
		for seg := range strings.SplitSeq(dir, "/") {
			if isErrorHygieneExcludedDir(seg) {
				return false
			}
		}
	}
	return true
}

func isErrorHygieneExcludedDir(name string) bool {
	return name == "dbgen" || name == "desktest" || name == "testdata" || name == "ui" ||
		name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".")
}

// CheckErrorHygiene scans production Go files under <dir>/{cmd,internal,pkg,plugins}/**.
func CheckErrorHygiene(dir string) (ErrorHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	return CheckErrorHygieneFS(os.DirFS(dir))
}

// CheckErrorHygieneFS scans production Go files under {cmd,internal,pkg,plugins}/** in fsys.
func CheckErrorHygieneFS(fsys fs.FS) (ErrorHygieneReport, error) {
	if fsys == nil {
		return ErrorHygieneReport{}, errors.New("error hygiene check: filesystem is required")
	}
	fset := token.NewFileSet()
	report := ErrorHygieneReport{OK: true}
	for _, root := range errorHygieneRootDirs {
		info, err := fs.Stat(fsys, root)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return ErrorHygieneReport{}, fmt.Errorf("stat %s: %w", root, err)
		}
		if !info.IsDir() {
			continue
		}
		walkErr := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if d.IsDir() {
				if p != root && isErrorHygieneExcludedDir(d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if !IsErrorHygieneCheckedPath(p) {
				return nil
			}
			report.FilesChecked++
			src, readErr := fs.ReadFile(fsys, p)
			if readErr != nil {
				return fmt.Errorf("read %s: %w", p, readErr)
			}
			found, parseErr := scanGoSourceForErrorHygiene(fset, p, src)
			if parseErr != nil {
				return parseErr
			}
			report.Violations = append(report.Violations, found...)
			return nil
		})
		if walkErr != nil {
			return ErrorHygieneReport{}, walkErr
		}
	}
	sortErrorHygieneViolations(report.Violations)
	if len(report.Violations) > 0 {
		report.OK = false
		report.Remediation = RemediationForErrorHygiene(report.Violations)
	}
	return report, nil
}

// CompareErrorHygieneFS compares headFS against baseFS using a brownfield ratchet.
// When baseFS is nil, headFS is checked strictly.
func CompareErrorHygieneFS(baseFS, headFS fs.FS) (ErrorHygieneReport, error) {
	if headFS == nil {
		return ErrorHygieneReport{}, errors.New("error hygiene comparison: head filesystem is required")
	}
	headReport, err := CheckErrorHygieneFS(headFS)
	if err != nil {
		return ErrorHygieneReport{}, fmt.Errorf("check head error hygiene: %w", err)
	}
	if baseFS == nil {
		return headReport, nil
	}
	baseReport, err := CheckErrorHygieneFS(baseFS)
	if err != nil {
		return ErrorHygieneReport{}, fmt.Errorf("check base error hygiene: %w", err)
	}
	return CompareErrorHygieneReports(&baseReport, headReport), nil
}

// CompareErrorHygieneReports applies the brownfield error hygiene ratchet between
// an optional base report and a head report.
func CompareErrorHygieneReports(base *ErrorHygieneReport, head ErrorHygieneReport) ErrorHygieneReport {
	if base == nil {
		out := head
		out.Violations = slices.Clone(head.Violations)
		sortErrorHygieneViolations(out.Violations)
		out.NewCount = len(out.Violations)
		out.OK = len(out.Violations) == 0
		if !out.OK && out.Remediation == nil {
			out.Remediation = RemediationForErrorHygiene(out.Violations)
		}
		return out
	}
	type ratchetKey struct{ file, kind, sig string }
	baseCounts := make(map[ratchetKey]int, len(base.Violations))
	for _, v := range base.Violations {
		baseCounts[ratchetKey{v.File, v.Kind, violationRatchetErrorKey(v)}]++
	}
	headViolations := slices.Clone(head.Violations)
	sortErrorHygieneViolations(headViolations)

	out := ErrorHygieneReport{OK: true, FilesChecked: head.FilesChecked}
	for _, v := range headViolations {
		k := ratchetKey{v.File, v.Kind, violationRatchetErrorKey(v)}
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
		out.Remediation = RemediationForErrorHygiene(out.Violations)
	}
	return out
}

// FormatErrorHygieneViolations formats violations as deterministic "file:line: [kind] snippet" lines.
func FormatErrorHygieneViolations(violations []ErrorHygieneViolation) []string {
	lines := make([]string, 0, len(violations))
	for _, v := range violations {
		lines = append(lines, fmt.Sprintf("%s:%d: [%s] %s", v.File, v.Line, v.Kind, v.Snippet))
	}
	return lines
}

// RemediationForErrorHygiene builds an actionable Remediation for ADR-0068 violations.
func RemediationForErrorHygiene(violations []ErrorHygieneViolation) *Remediation {
	if len(violations) == 0 {
		return nil
	}
	first := violations[0]
	return &Remediation{
		Violation:       fmt.Sprintf("error hygiene violation (%s) in production Go code (%d violation(s), first: %s:%d %s)", first.Kind, len(violations), first.File, first.Line, first.Snippet),
		RuleID:          RuleErrorHygiene,
		AllowedBoundary: "per ADR-0068, production Go code must classify errors via errors.Is/errors.As or typed domain errors (no strings.Contains/HasPrefix/HasSuffix on err.Error() except secret/token redaction, no direct err == Err... / err != Err..., and exported var Err... sentinels must live in errors.go of their package)",
		RemediationHint: "Declare exported sentinel errors (var Err...) in the package's errors.go, wrap underlying errors with %w or internal/errx, and inspect them with errors.Is / errors.As instead of err.Error() substring checks or == / !=.",
		NextCmd:         "vrn agent arch check -reflexion -strict",
	}
}

func scanGoSourceForErrorHygiene(fset *token.FileSet, relPath string, src []byte) ([]ErrorHygieneViolation, error) {
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	slashPath := filepath.ToSlash(relPath)
	strAliases, strDot := collectPkgImportAliases(file.Imports, "strings")

	var violations []ErrorHygieneViolation
	if path.Base(slashPath) != "errors.go" {
		violations = append(violations, scanExportedSentinelVars(fset, slashPath, file.Decls)...)
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			violations = append(violations, scanNodeForErrorExprs(
				fset, slashPath, d.Body, strAliases, strDot,
				isSecretRedactionFuncName(d.Name.Name), isErrorIsMethodDecl(d),
			)...)
		case *ast.GenDecl:
			if d.Tok != token.IMPORT {
				violations = append(violations, scanNodeForErrorExprs(fset, slashPath, d, strAliases, strDot, false, false)...)
			}
		}
	}
	return violations, nil
}

func scanExportedSentinelVars(fset *token.FileSet, slashPath string, decls []ast.Decl) []ErrorHygieneViolation {
	var out []ErrorHygieneViolation
	for _, decl := range decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if name == nil || !isSentinelErrIdentName(name.Name) {
					continue
				}
				var val ast.Expr
				if i < len(vs.Values) {
					val = vs.Values[i]
				} else if len(vs.Values) == 1 {
					val = vs.Values[0]
				}
				if isLikelyErrorSentinelSpec(vs.Type, val) {
					out = append(out, ErrorHygieneViolation{
						File: slashPath, Line: fset.Position(name.Pos()).Line,
						Kind: ErrorHygieneKindSentinelOutsideErrorsGo, Symbol: name.Name,
						Snippet: "var " + name.Name, key: name.Name,
					})
				}
			}
		}
	}
	return out
}

func scanNodeForErrorExprs(fset *token.FileSet, slashPath string, root ast.Node, strAliases map[string]struct{}, strDot, inRedactionFunc, inIsMethod bool) []ErrorHygieneViolation {
	if root == nil {
		return nil
	}
	var out []ErrorHygieneViolation
	var inspectNode func(ast.Node, bool, bool)
	inspectNode = func(n ast.Node, redaction, isMethod bool) {
		if n == nil {
			return
		}
		ast.Inspect(n, func(cur ast.Node) bool {
			if cur == nil {
				return false
			}
			if lit, ok := cur.(*ast.FuncLit); ok && cur != n {
				inspectNode(lit.Body, redaction, false)
				return false
			}
			switch node := cur.(type) {
			case *ast.CallExpr:
				if len(strAliases) > 0 || strDot {
					if v, matched := checkStringsErrorCall(fset, slashPath, node, strAliases, strDot, redaction); matched {
						out = append(out, v)
					}
				}
			case *ast.BinaryExpr:
				if !isMethod {
					if v, matched := checkDirectSentinelCompare(fset, slashPath, node); matched {
						out = append(out, v)
					}
				}
			}
			return true
		})
	}
	inspectNode(root, inRedactionFunc, inIsMethod)
	return out
}

func checkStringsErrorCall(fset *token.FileSet, slashPath string, call *ast.CallExpr, strAliases map[string]struct{}, strDot, inRedactionFunc bool) (ErrorHygieneViolation, bool) {
	fnName, ok := matchPkgFuncCall(call.Fun, strAliases, strDot)
	if !ok || (fnName != "Contains" && fnName != "HasPrefix" && fnName != "HasSuffix") || len(call.Args) < 2 {
		return ErrorHygieneViolation{}, false
	}
	if !exprContainsErrDotError(call.Args[0]) || inRedactionFunc || isSecretRedactionArg(call.Args[1]) {
		return ErrorHygieneViolation{}, false
	}
	needleKey, needleRepr := extractStringMatchArg(call.Args[1])
	canonical := "strings." + fnName
	return ErrorHygieneViolation{
		File: slashPath, Line: fset.Position(call.Pos()).Line,
		Kind: ErrorHygieneKindStringMatch, Symbol: canonical,
		Snippet: fmt.Sprintf("%s(err.Error(), %s)", canonical, needleRepr),
		key:     canonical + ":" + needleKey,
	}, true
}

func checkDirectSentinelCompare(fset *token.FileSet, slashPath string, bin *ast.BinaryExpr) (ErrorHygieneViolation, bool) {
	if bin.Op != token.EQL && bin.Op != token.NEQ {
		return ErrorHygieneViolation{}, false
	}
	sentinel, other, ok := extractSentinelOperand(bin.X, bin.Y)
	if !ok || isNilIdent(other) {
		return ErrorHygieneViolation{}, false
	}
	op := bin.Op.String()
	return ErrorHygieneViolation{
		File: slashPath, Line: fset.Position(bin.Pos()).Line,
		Kind: ErrorHygieneKindDirectCompare, Symbol: sentinel,
		Snippet: fmt.Sprintf("%s %s %s", formatCompactExpr(bin.X), op, formatCompactExpr(bin.Y)),
		key:     op + ":" + sentinel,
	}, true
}

func extractSentinelOperand(x, y ast.Expr) (sentinel string, other ast.Expr, ok bool) {
	if sym, matched := matchSentinelRefExpr(y); matched {
		return sym, x, true
	}
	if sym, matched := matchSentinelRefExpr(x); matched {
		return sym, y, true
	}
	return "", nil, false
}

func matchSentinelRefExpr(expr ast.Expr) (string, bool) {
	switch e := unwrapParens(expr).(type) {
	case *ast.Ident:
		if isSentinelErrIdentName(e.Name) {
			return e.Name, true
		}
	case *ast.SelectorExpr:
		if pkgIdent, ok := e.X.(*ast.Ident); ok && e.Sel != nil {
			sel := e.Sel.Name
			if isSentinelErrIdentName(sel) || (pkgIdent.Name == "io" && sel == "EOF") {
				return pkgIdent.Name + "." + sel, true
			}
		}
	}
	return "", false
}

func isSentinelErrIdentName(name string) bool {
	if !strings.HasPrefix(name, "Err") || len(name) <= 3 || strings.HasPrefix(name, "ErrCode") || strings.HasPrefix(name, "Error") {
		return false
	}
	return name[3] >= 'A' && name[3] <= 'Z'
}

func isLikelyErrorSentinelSpec(typ, val ast.Expr) bool {
	if typ != nil {
		if id, ok := typ.(*ast.Ident); ok {
			return id.Name == "error"
		}
		return true
	}
	if val == nil {
		return false
	}
	unwrapped := unwrapParens(val)
	if lit, ok := unwrapped.(*ast.BasicLit); ok {
		return lit.Kind != token.INT && lit.Kind != token.FLOAT && lit.Kind != token.IMAG && lit.Kind != token.CHAR && lit.Kind != token.STRING
	}
	if u, ok := unwrapped.(*ast.UnaryExpr); ok && (u.Op == token.SUB || u.Op == token.ADD) {
		if _, isLit := unwrapParens(u.X).(*ast.BasicLit); isLit {
			return false
		}
	}
	return true
}

func isErrorIsMethodDecl(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Recv == nil || fn.Name == nil || fn.Name.Name != "Is" || fn.Type == nil {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
		return false
	}
	pID, okP := fn.Type.Params.List[0].Type.(*ast.Ident)
	rID, okR := fn.Type.Results.List[0].Type.(*ast.Ident)
	return okP && okR && pID.Name == "error" && rID.Name == "bool"
}

func exprContainsErrDotError(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok && len(call.Args) == 0 {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil && sel.Sel.Name == "Error" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func isSecretRedactionFuncName(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "redact") || strings.Contains(lower, "scrub") || strings.Contains(lower, "sanitize") || strings.Contains(lower, "mask")
}

var secretIdentTokens = []string{"secret", "token", "apikey", "api_key", "password", "passwd", "bearer", "credential"}

func isSecretRedactionArg(arg ast.Expr) bool {
	matched := false
	ast.Inspect(arg, func(n ast.Node) bool {
		if matched || n == nil {
			return false
		}
		if id, ok := n.(*ast.Ident); ok {
			lower := strings.ToLower(id.Name)
			if lower == "tok" || slices.ContainsFunc(secretIdentTokens, func(s string) bool { return strings.Contains(lower, s) }) {
				matched = true
				return false
			}
		}
		return true
	})
	return matched
}

func collectPkgImportAliases(imports []*ast.ImportSpec, targetPkg string) (aliases map[string]struct{}, dotImport bool) {
	defaultName := path.Base(targetPkg)
	for _, spec := range imports {
		if spec == nil || spec.Path == nil {
			continue
		}
		if importPath, err := strconv.Unquote(spec.Path.Value); err != nil || importPath != targetPkg {
			continue
		}
		name := defaultName
		if spec.Name != nil {
			name = spec.Name.Name
		}
		switch name {
		case "_":
		case ".":
			dotImport = true
		default:
			if aliases == nil {
				aliases = make(map[string]struct{}, 1)
			}
			aliases[name] = struct{}{}
		}
	}
	return aliases, dotImport
}

func matchPkgFuncCall(fun ast.Expr, aliases map[string]struct{}, dotImport bool) (string, bool) {
	switch fn := unwrapParens(fun).(type) {
	case *ast.SelectorExpr:
		if ident, ok := fn.X.(*ast.Ident); ok && fn.Sel != nil {
			if _, ok := aliases[ident.Name]; ok {
				return fn.Sel.Name, true
			}
		}
	case *ast.Ident:
		if dotImport {
			return fn.Name, true
		}
	}
	return "", false
}

func extractStringMatchArg(arg ast.Expr) (key, repr string) {
	switch a := unwrapParens(arg).(type) {
	case *ast.BasicLit:
		if a.Kind == token.STRING {
			if unquoted, err := strconv.Unquote(a.Value); err == nil {
				norm := strings.Join(strings.Fields(unquoted), " ")
				runes := []rune(norm)
				clamped := norm
				if len(runes) > 60 {
					clamped = string(runes[:60]) + "..."
				}
				return norm, strconv.Quote(clamped)
			}
		}
	case *ast.Ident:
		return errorHygieneDynamicKey + ":" + a.Name, a.Name
	case *ast.SelectorExpr:
		s := formatCompactExpr(a)
		return errorHygieneDynamicKey + ":" + s, s
	}
	return errorHygieneDynamicKey, "<expr>"
}

func formatCompactExpr(expr ast.Expr) string {
	switch e := unwrapParens(expr).(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return formatCompactExpr(e.X) + "." + e.Sel.Name
	case *ast.CallExpr:
		return formatCompactExpr(e.Fun) + "(...)"
	default:
		return "<expr>"
	}
}

func unwrapParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := unwrapParens(expr).(*ast.Ident)
	return ok && id.Name == "nil"
}

func violationRatchetErrorKey(v ErrorHygieneViolation) string {
	if v.key != "" {
		return v.key
	}
	if v.Symbol != "" {
		return v.Symbol + ":" + v.Snippet
	}
	return v.Snippet
}

func sortErrorHygieneViolations(list []ErrorHygieneViolation) {
	slices.SortFunc(list, func(a, b ErrorHygieneViolation) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Snippet, b.Snippet))
	})
}

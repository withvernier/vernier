package openspec

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

const (
	DefaultMaxFuncLines  = 120
	DefaultMaxFileLines  = 600
	DefaultMaxCloneRatio = 0.15
	DefaultCloneWindow   = 6
)

// ErosionBudget configures limits for erosion_fitness checks.
type ErosionBudget struct {
	MaxFuncLines  int     `json:"max_func_lines"`
	MaxFileLines  int     `json:"max_file_lines"`
	MaxCloneRatio float64 `json:"max_clone_ratio"`
	CloneWindow   int     `json:"clone_window,omitempty"`
}

// DefaultErosionBudget returns the standard erosion limits.
func DefaultErosionBudget() ErosionBudget {
	return ErosionBudget{MaxFuncLines: DefaultMaxFuncLines, MaxFileLines: DefaultMaxFileLines, MaxCloneRatio: DefaultMaxCloneRatio, CloneWindow: DefaultCloneWindow}
}

func normalizeBudget(b ErosionBudget) ErosionBudget {
	if b.MaxFuncLines <= 0 {
		b.MaxFuncLines = DefaultMaxFuncLines
	}
	if b.MaxFileLines <= 0 {
		b.MaxFileLines = DefaultMaxFileLines
	}
	if b.MaxCloneRatio <= 0 {
		b.MaxCloneRatio = DefaultMaxCloneRatio
	}
	if b.CloneWindow <= 0 {
		b.CloneWindow = DefaultCloneWindow
	}
	return b
}

// ErosionViolation describes a single budget violation or parse diagnostic.
type ErosionViolation struct {
	File        string       `json:"file"`
	Symbol      string       `json:"symbol,omitempty"`
	Language    string       `json:"language,omitempty"`
	Scope       string       `json:"scope,omitempty"`
	Metric      string       `json:"metric"`
	Actual      float64      `json:"actual"`
	Limit       float64      `json:"limit"`
	BaseActual  *float64     `json:"base_actual,omitempty"`
	Delta       *float64     `json:"delta,omitempty"`
	Status      string       `json:"status,omitempty"`
	Detail      string       `json:"detail,omitempty"`
	Remediation *Remediation `json:"remediation,omitempty"`
}

// ErosionMetrics summarizes aggregated measurements across checked files.
type ErosionMetrics struct {
	FilesChecked    int            `json:"files_checked"`
	FilesIgnored    int            `json:"files_ignored"`
	FilesGenerated  int            `json:"files_generated,omitempty"`
	GoFiles         int            `json:"go_files,omitempty"`
	TSFiles         int            `json:"ts_files,omitempty"`
	FilesByLanguage map[string]int `json:"files_by_language,omitempty"`
	Functions       int            `json:"functions"`
	MaxFuncLines    int            `json:"max_func_lines"`
	MaxFileLines    int            `json:"max_file_lines"`
	TotalCodeLines  int            `json:"total_code_lines"`
	ClonedCodeLines int            `json:"cloned_code_lines"`
	CloneRatio      float64        `json:"clone_ratio"`
}

// ErosionReport is the structured result returned by CheckErosion and CompareErosionFS.
type ErosionReport struct {
	OK                 bool                  `json:"ok"`
	Budget             ErosionBudget         `json:"budget"`
	Metrics            ErosionMetrics        `json:"metrics"`
	Breakdown          ErosionScopeBreakdown `json:"breakdown"`
	Base               *ErosionBaseSummary   `json:"base,omitempty"`
	Violations         []ErosionViolation    `json:"violations,omitempty"`
	BaselineViolations []ErosionViolation    `json:"baseline_violations,omitempty"`
	Remediation        *Remediation          `json:"remediation,omitempty"`
}

// CheckErosion walks supported source files under dir (filtered by .ctxignore
// and generated-file markers) and evaluates function length, file size,
// and normalized sliding-window clone ratio against budget.
func CheckErosion(dir string, budget ErosionBudget) (ErosionReport, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return ErosionReport{}, err
	}
	if !info.IsDir() {
		return ErosionReport{}, fmt.Errorf("erosion: %q is not a directory", dir)
	}
	return CheckErosionFS(os.DirFS(dir), budget)
}

// CheckErosionFS walks supported source files in fsys and evaluates erosion metrics.
func CheckErosionFS(fsys fs.FS, budget ErosionBudget) (ErosionReport, error) {
	if fsys == nil {
		return ErosionReport{}, fmt.Errorf("erosion: nil filesystem")
	}
	budget = normalizeBudget(budget)
	ignore, err := LoadCtxIgnoreFS(fsys)
	if err != nil {
		return ErosionReport{}, fmt.Errorf("load %s: %w", CtxIgnoreFile, err)
	}
	report := ErosionReport{Budget: budget}
	var corpus []fileCodeLines
	err = fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || rel == "." {
			return walkErr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if ignore.Match(rel, true) {
				return fs.SkipDir
			}
			return nil
		}
		lang, ok := erosionLanguage(rel)
		if !ok {
			return nil
		}
		if ignore.Match(rel, false) {
			report.Metrics.FilesIgnored++
			return nil
		}
		return checkErosionFileFS(fsys, rel, lang, budget, &report, &corpus)
	})
	if err != nil {
		return ErosionReport{}, err
	}
	finalizeErosionReport(&report, corpus, budget)
	return report, nil
}

func checkErosionFileFS(fsys fs.FS, rel, lang string, budget ErosionBudget, report *ErosionReport, corpus *[]fileCodeLines) error {
	data, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return err
	}
	if isGeneratedSource(lang, rel, data) {
		report.Metrics.FilesIgnored++
		report.Metrics.FilesGenerated++
		return nil
	}
	scope := classifyErosionScope(rel)
	sm := report.Breakdown.scopePtr(scope)
	report.Metrics.FilesChecked++
	sm.FilesChecked++
	recordLanguageFileCount(lang, &report.Metrics, sm)

	fileLines := countLines(data)
	report.Metrics.MaxFileLines = max(report.Metrics.MaxFileLines, fileLines)
	sm.MaxFileLines = max(sm.MaxFileLines, fileLines)
	if fileLines > budget.MaxFileLines {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Language: lang, Scope: scope, Metric: "file_lines",
			Actual: float64(fileLines), Limit: float64(budget.MaxFileLines),
		})
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if lang == "go" {
		checkErosionGoFile(rel, lang, scope, data, budget, report, sm, corpus)
		return nil
	}
	checkErosionTreeSitterFile(rel, lang, scope, data, budget, report, sm, corpus)
	return nil
}

func recordLanguageFileCount(lang string, m *ErosionMetrics, sm *ErosionScopeMetrics) {
	if lang == "go" {
		m.GoFiles++
		sm.GoFiles++
	} else if lang == "ts" || lang == "tsx" {
		m.TSFiles++
		sm.TSFiles++
	}
	if m.FilesByLanguage == nil {
		m.FilesByLanguage = make(map[string]int)
	}
	m.FilesByLanguage[lang]++
	if sm.FilesByLanguage == nil {
		sm.FilesByLanguage = make(map[string]int)
	}
	sm.FilesByLanguage[lang]++
}

func checkErosionGoFile(rel, lang, scope string, data []byte, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics, corpus *[]fileCodeLines) {
	fset := token.NewFileSet()
	parsed, parseErr := parser.ParseFile(fset, rel, data, parser.SkipObjectResolution)
	if parseErr != nil {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Language: lang, Scope: scope, Metric: "parse_error", Detail: parseErr.Error(),
		})
		return
	}
	for _, decl := range parsed.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			recordFuncMetric(rel, lang, scope, formatFuncSymbol(fn), fset.Position(fn.End()).Line-fset.Position(fn.Pos()).Line+1, budget, report, sm)
		}
	}
	if normLines := extractGoNormalizedCodeLines(rel, data, parsed, fset); len(normLines) > 0 {
		*corpus = append(*corpus, fileCodeLines{file: rel, lang: lang, scope: scope, lines: normLines})
	}
}

func recordFuncMetric(rel, lang, scope, symbol string, length int, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics) {
	length = max(length, 1)
	report.Metrics.Functions++
	sm.Functions++
	report.Metrics.MaxFuncLines = max(report.Metrics.MaxFuncLines, length)
	sm.MaxFuncLines = max(sm.MaxFuncLines, length)
	if length > budget.MaxFuncLines {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Symbol: symbol, Language: lang, Scope: scope, Metric: "func_lines",
			Actual: float64(length), Limit: float64(budget.MaxFuncLines),
		})
	}
}

func parseErosionAST(lang string, data []byte) (*gotreesitter.Tree, *gotreesitter.Language, string) {
	grammar, err := langast.Grammar(langast.Language(lang))
	if err != nil {
		return nil, nil, err.Error()
	}
	tree, err := gotreesitter.NewParser(grammar).Parse(data)
	if err != nil {
		return nil, nil, err.Error()
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, "empty AST"
	}
	if root := tree.RootNode(); root.HasError() || root.HasErrorOrMissing() {
		detail := formatASTParseError(root, grammar, lang)
		tree.Release()
		return nil, nil, detail
	}
	return tree, grammar, ""
}

func checkErosionTreeSitterFile(rel, lang, scope string, data []byte, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics, corpus *[]fileCodeLines) {
	tree, grammar, errDetail := parseErosionAST(lang, data)
	if errDetail != "" {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Language: lang, Scope: scope, Metric: "parse_error", Detail: errDetail,
		})
		return
	}
	defer tree.Release()

	seen := make(map[string]int)
	emit := func(symbol string, lines int) {
		if symbol == "" {
			symbol = "<anonymous>"
		}
		seen[symbol]++
		if seen[symbol] > 1 {
			symbol = fmt.Sprintf("%s#%d", symbol, seen[symbol])
		}
		recordFuncMetric(rel, lang, scope, symbol, lines, budget, report, sm)
	}

	root := tree.RootNode()
	switch lang {
	case "ts", "tsx", "js", "jsx":
		collectTSFunctions(root, grammar, data, "", emit)
	case "java":
		collectJavaFunctions(root, grammar, data, "", emit)
	case "swift":
		collectSwiftFunctions(root, grammar, data, "", emit)
	case "kotlin":
		collectKotlinFunctions(root, grammar, data, "", emit)
	case "python":
		collectPythonFunctions(root, grammar, data, "", emit)
	case "rust":
		collectRustFunctions(root, grammar, data, "", emit)
	}

	if normLines := extractTreeSitterNormalizedCodeLines(root, grammar, data); len(normLines) > 0 {
		*corpus = append(*corpus, fileCodeLines{file: rel, lang: lang, scope: scope, lines: normLines})
	}
}

func collectTSFunctions(container *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	for i := range container.NamedChildCount() {
		collectTSStatement(container.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectTSStatement(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "export_statement":
		if decl := node.ChildByFieldName("declaration", lang); decl != nil {
			collectTSStatement(decl, lang, src, prefix, emit)
		} else if val := node.ChildByFieldName("value", lang); val != nil {
			if fn := unwrapTSFunctionNode(val, lang, src); fn != nil {
				name := astFieldText(fn, "name", lang, src)
				if name == "" {
					name = "default"
				}
				emit(qualifyErosionSymbol(prefix, name), astNodeLines(fn))
			} else if val.Type(lang) == "class" {
				collectTSStatement(val, lang, src, prefix, emit)
			}
		} else {
			collectTSFunctions(node, lang, src, prefix, emit)
		}
	case "function_declaration", "generator_function_declaration":
		name := astFieldText(node, "name", lang, src)
		if name == "" {
			name = "default"
		}
		emit(qualifyErosionSymbol(prefix, name), astNodeLines(node))
	case "lexical_declaration", "variable_declaration":
		for i := range node.NamedChildCount() {
			decl := node.NamedChild(i)
			if decl == nil || decl.Type(lang) != "variable_declarator" {
				continue
			}
			nameNode := decl.ChildByFieldName("name", lang)
			if nameNode != nil && nameNode.Type(lang) == "identifier" {
				if fn := unwrapTSFunctionNode(decl.ChildByFieldName("value", lang), lang, src); fn != nil {
					emit(qualifyErosionSymbol(prefix, nameNode.Text(src)), astNodeLines(fn))
				}
			}
		}
	case "class_declaration", "abstract_class_declaration", "class":
		className := astFieldText(node, "name", lang, src)
		if className == "" {
			className = "default"
		}
		collectTSClassMembers(node.ChildByFieldName("body", lang), lang, src, qualifyErosionSymbol(prefix, className), emit)
	case "internal_module", "module":
		if body := node.ChildByFieldName("body", lang); body != nil {
			collectTSFunctions(body, lang, src, qualifyErosionSymbol(prefix, astFieldText(node, "name", lang, src)), emit)
		}
	}
}

func collectTSClassMembers(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte, classPrefix string, emit func(string, int)) {
	if body == nil {
		return
	}
	for i := range body.NamedChildCount() {
		m := body.NamedChild(i)
		if m == nil {
			continue
		}
		switch m.Type(lang) {
		case "method_definition":
			emit(qualifyErosionSymbol(classPrefix, astFieldText(m, "name", lang, src)), astNodeLines(m))
		case "public_field_definition", "field_definition":
			if fn := unwrapTSFunctionNode(m.ChildByFieldName("value", lang), lang, src); fn != nil {
				emit(qualifyErosionSymbol(classPrefix, astFieldText(m, "name", lang, src)), astNodeLines(fn))
			}
		}
	}
}

func unwrapTSFunctionNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) *gotreesitter.Node {
	for range 6 {
		if node == nil {
			return nil
		}
		switch node.Type(lang) {
		case "arrow_function", "function_expression", "generator_function", "function_declaration", "generator_function_declaration":
			return node
		case "parenthesized_expression", "as_expression", "satisfies_expression", "non_null_expression":
			node = node.NamedChild(0)
		case "type_assertion":
			if n := node.NamedChildCount(); n > 0 {
				node = node.NamedChild(n - 1)
			} else {
				return nil
			}
		case "call_expression":
			callee := node.ChildByFieldName("function", lang)
			args := node.ChildByFieldName("arguments", lang)
			if callee == nil || args == nil || args.NamedChildCount() == 0 {
				return nil
			}
			switch strings.TrimSpace(callee.Text(src)) {
			case "memo", "forwardRef", "lazy", "React.memo", "React.forwardRef", "React.lazy":
				node = args.NamedChild(0)
			default:
				return nil
			}
		default:
			return nil
		}
	}
	return nil
}

func astFieldText(node *gotreesitter.Node, field string, lang *gotreesitter.Language, src []byte) string {
	if node != nil {
		if child := node.ChildByFieldName(field, lang); child != nil {
			return strings.TrimSpace(child.Text(src))
		}
	}
	return ""
}

func qualifyErosionSymbol(prefix, name string) string {
	if prefix == "" || name == "" {
		return prefix + name
	}
	return prefix + "." + name
}

func astNodeLines(node *gotreesitter.Node) int {
	return max(int(node.EndPoint().Row)-int(node.StartPoint().Row)+1, 1)
}

func finalizeErosionReport(report *ErosionReport, corpus []fileCodeLines, budget ErosionBudget) {
	totalLines, clonedLines, topFile, topLang, involvedFiles := computeClones(corpus, budget.CloneWindow)
	report.Metrics.TotalCodeLines = totalLines
	report.Metrics.ClonedCodeLines = clonedLines
	if totalLines > 0 {
		report.Metrics.CloneRatio = math.Round((float64(clonedLines)/float64(totalLines))*10000) / 10000
	}
	if report.Metrics.CloneRatio > budget.MaxCloneRatio {
		detail := ""
		if len(involvedFiles) > 0 {
			detail = "cloned across: " + strings.Join(involvedFiles, ", ")
		}
		if topLang == "" {
			topLang, _ = erosionLanguage(topFile)
		}
		report.Violations = append(report.Violations, ErosionViolation{
			File: topFile, Language: topLang, Scope: classifyErosionScope(topFile),
			Metric: "clone_ratio", Actual: report.Metrics.CloneRatio, Limit: budget.MaxCloneRatio, Detail: detail,
		})
	}
	sortErosionViolations(report.Violations)
	report.Breakdown.Main.Violations = 0
	report.Breakdown.Test.Violations = 0
	for i := range report.Violations {
		report.Violations[i].Remediation = RemediationForErosion(report.Violations[i], budget)
		report.Breakdown.scopePtr(report.Violations[i].Scope).Violations++
	}
	if len(report.Violations) > 0 {
		report.Remediation = report.Violations[0].Remediation
	}
	report.OK = len(report.Violations) == 0
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte("\n"))
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func formatFuncSymbol(fn *ast.FuncDecl) string {
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		if recv := formatExpr(fn.Recv.List[0].Type); recv != "" {
			return "(" + recv + ")." + fn.Name.Name
		}
	}
	return fn.Name.Name
}

func formatExpr(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return "*" + formatExpr(e.X)
	case *ast.IndexExpr:
		return formatExpr(e.X)
	case *ast.IndexListExpr:
		return formatExpr(e.X)
	case *ast.SelectorExpr:
		return formatExpr(e.X) + "." + e.Sel.Name
	}
	return ""
}

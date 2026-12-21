package erosion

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

	"vernier/internal/openspec/core"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

const (
	DefaultMaxFuncLines  = 120
	DefaultMaxFileLines  = 600
	DefaultMaxCloneRatio = 0.15
	DefaultCloneWindow   = 6
)

// ErosionBudget configures limits for erosion_fitness checks.
type ErosionBudget struct {
	MaxFuncLines           int                     `json:"max_func_lines"`
	MaxFileLines           int                     `json:"max_file_lines"`
	MaxCloneRatio          float64                 `json:"max_clone_ratio"`
	CloneWindow            int                     `json:"clone_window,omitempty"`
	MaxNesting             int                     `json:"max_nesting,omitempty"`
	MaxCognitiveComplexity int                     `json:"max_cognitive_complexity,omitempty"`
	AntiFragmentation      AntiFragmentationBudget `json:"anti_fragmentation,omitzero"`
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
	if b.MaxNesting < 0 {
		b.MaxNesting = 0
	}
	if b.MaxCognitiveComplexity < 0 {
		b.MaxCognitiveComplexity = 0
	}
	return b
}

// ErosionViolation describes a single budget violation or parse diagnostic.
type ErosionViolation struct {
	File        string            `json:"file"`
	Line        int               `json:"line,omitempty"`
	Symbol      string            `json:"symbol,omitempty"`
	Language    string            `json:"language,omitempty"`
	Scope       string            `json:"scope,omitempty"`
	Metric      string            `json:"metric"`
	Actual      float64           `json:"actual"`
	Limit       float64           `json:"limit"`
	BaseActual  *float64          `json:"base_actual,omitempty"`
	Delta       *float64          `json:"delta,omitempty"`
	Status      string            `json:"status,omitempty"`
	Detail      string            `json:"detail,omitempty"`
	Remediation *core.Remediation `json:"remediation,omitempty"`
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
	MaxFuncLines           int            `json:"max_func_lines"`
	MaxFileLines           int            `json:"max_file_lines"`
	MaxNesting             int            `json:"max_nesting,omitempty"`
	MaxCognitiveComplexity int            `json:"max_cognitive_complexity,omitempty"`
	TotalCodeLines         int            `json:"total_code_lines"`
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
	DualContour        *DualContourSummary   `json:"dual_contour,omitempty"`
	Violations         []ErosionViolation    `json:"violations,omitempty"`
	BaselineViolations []ErosionViolation    `json:"baseline_violations,omitempty"`
	Remediation        *core.Remediation     `json:"remediation,omitempty"`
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
	ignore, err := core.LoadCtxIgnoreFS(fsys)
	if err != nil {
		return ErosionReport{}, fmt.Errorf("load %s: %w", core.CtxIgnoreFile, err)
	}
	report := ErosionReport{Budget: budget}
	var corpus []fileCodeLines
	var observations []fileObservation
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
		return checkErosionFileFS(fsys, rel, lang, budget, &report, &corpus, &observations)
	})
	if err != nil {
		return ErosionReport{}, err
	}
	finalizeErosionReport(&report, corpus, observations, budget)
	return report, nil
}

func checkErosionFileFS(fsys fs.FS, rel, lang string, budget ErosionBudget, report *ErosionReport, corpus *[]fileCodeLines, observations *[]fileObservation) error {
	data, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return err
	}
	if isGeneratedSource(lang, rel, data) {
		report.Metrics.FilesIgnored++
		report.Metrics.FilesGenerated++
		return nil
	}
	scope := ClassifyScope(rel)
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
	obs := fileObservation{rel: rel, scope: scope, lines: fileLines}
	if len(bytes.TrimSpace(data)) == 0 {
		*observations = append(*observations, obs)
		return nil
	}
	if lang == "go" {
		checkErosionGoFile(rel, lang, scope, data, budget, report, sm, corpus, &obs)
		*observations = append(*observations, obs)
		return nil
	}
	checkErosionTreeSitterFile(rel, lang, scope, data, budget, report, sm, corpus, &obs)
	*observations = append(*observations, obs)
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

func checkErosionGoFile(rel, lang, scope string, data []byte, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics, corpus *[]fileCodeLines, obs *fileObservation) {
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
			startLine := fset.Position(fn.Pos()).Line
			length := fset.Position(fn.End()).Line - startLine + 1
			nesting := goFuncNesting(fn)
			complexity := goFuncCognitiveComplexity(fn)
			obs.funcCount++
			obs.maxNesting = max(obs.maxNesting, nesting)
			recordFuncMetric(rel, lang, scope, formatFuncSymbol(fn), startLine, length, nesting, complexity, budget, report, sm)
		}
	}
	if normLines := extractGoNormalizedCodeLines(rel, data, parsed, fset); len(normLines) > 0 {
		*corpus = append(*corpus, fileCodeLines{file: rel, lang: lang, scope: scope, lines: normLines})
	}
}

func recordFuncMetric(rel, lang, scope, symbol string, startLine, length, nesting, complexity int, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics) {
	length = max(length, 1)
	report.Metrics.Functions++
	sm.Functions++
	report.Metrics.MaxFuncLines = max(report.Metrics.MaxFuncLines, length)
	sm.MaxFuncLines = max(sm.MaxFuncLines, length)
	report.Metrics.MaxNesting = max(report.Metrics.MaxNesting, nesting)
	sm.MaxNesting = max(sm.MaxNesting, nesting)
	report.Metrics.MaxCognitiveComplexity = max(report.Metrics.MaxCognitiveComplexity, complexity)
	sm.MaxCognitiveComplexity = max(sm.MaxCognitiveComplexity, complexity)
	if length > budget.MaxFuncLines {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: "func_lines",
			Actual: float64(length), Limit: float64(budget.MaxFuncLines),
		})
	}
	if budget.MaxNesting > 0 && nesting > budget.MaxNesting {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: "func_nesting",
			Actual: float64(nesting), Limit: float64(budget.MaxNesting),
		})
	}
	if budget.MaxCognitiveComplexity > 0 && complexity > budget.MaxCognitiveComplexity {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: metricFuncCognitiveComplexity,
			Actual: float64(complexity), Limit: float64(budget.MaxCognitiveComplexity),
		})
	}
}

func checkErosionTreeSitterFile(rel, lang, scope string, data []byte, budget ErosionBudget, report *ErosionReport, sm *ErosionScopeMetrics, corpus *[]fileCodeLines, obs *fileObservation) {
	tree, grammar, errDetail := parseErosionAST(lang, data)
	if errDetail != "" {
		report.Violations = append(report.Violations, ErosionViolation{
			File: rel, Language: lang, Scope: scope, Metric: "parse_error", Detail: errDetail,
		})
		return
	}
	defer tree.Release()

	seen := make(map[string]int)
	emit := func(symbol string, fnNode *gotreesitter.Node) {
		if symbol == "" {
			symbol = "<anonymous>"
		}
		seen[symbol]++
		if seen[symbol] > 1 {
			symbol = fmt.Sprintf("%s#%d", symbol, seen[symbol])
		}
		startLine := int(fnNode.StartPoint().Row) + 1
		nesting := treeSitterFuncNesting(fnNode, grammar, lang)
		complexity := treeSitterFuncCognitiveComplexity(fnNode, grammar, data, lang)
		obs.funcCount++
		obs.maxNesting = max(obs.maxNesting, nesting)
		recordFuncMetric(rel, lang, scope, symbol, startLine, astNodeLines(fnNode), nesting, complexity, budget, report, sm)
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

func finalizeErosionReport(report *ErosionReport, corpus []fileCodeLines, observations []fileObservation, budget ErosionBudget) {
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
			File: topFile, Language: topLang, Scope: ClassifyScope(topFile),
			Metric: "clone_ratio", Actual: report.Metrics.CloneRatio, Limit: budget.MaxCloneRatio, Detail: detail,
		})
	}
	report.DualContour = buildDualContourSummary(observations, report.Metrics.CloneRatio, budget)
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

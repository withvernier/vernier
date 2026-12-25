package erosion

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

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

type erosionFileCandidate struct {
	rel  string
	lang string
}

type erosionFileResult struct {
	err            error
	generated      bool
	scope          string
	lang           string
	fileLines      int
	functions      int
	maxFuncLines   int
	maxNesting     int
	maxComplexity  int
	violations     []ErosionViolation
	hasCorpus      bool
	corpus         fileCodeLines
	hasObservation bool
	observation    fileObservation
}

// CheckErosionFS walks supported source files in fsys and evaluates erosion metrics.
func CheckErosionFS(fsys fs.FS, budget ErosionBudget) (ErosionReport, error) {
	return checkErosionFSWithCache(fsys, budget, nil)
}

func checkErosionFSWithCache(fsys fs.FS, budget ErosionBudget, cache *erosionFileCache) (ErosionReport, error) {
	return checkErosionFSWithOptions(fsys, budget, cache, runtime.GOMAXPROCS(0))
}

func checkErosionFSWithOptions(fsys fs.FS, budget ErosionBudget, cache *erosionFileCache, workers int) (ErosionReport, error) {
	if fsys == nil {
		return ErosionReport{}, fmt.Errorf("erosion: nil filesystem")
	}
	budget = normalizeBudget(budget)
	ignore, err := core.LoadCtxIgnoreFS(fsys)
	if err != nil {
		return ErosionReport{}, fmt.Errorf("load %s: %w", core.CtxIgnoreFile, err)
	}
	candidates, ignored, err := collectErosionCandidates(fsys, ignore)
	if err != nil {
		return ErosionReport{}, err
	}
	report := ErosionReport{
		Budget:  budget,
		Metrics: ErosionMetrics{FilesIgnored: ignored},
	}
	results := analyzeErosionCandidates(fsys, candidates, budget, cache, workers)
	corpus, observations, err := mergeErosionResults(&report, results)
	if err != nil {
		return ErosionReport{}, err
	}
	finalizeErosionReport(&report, corpus, observations, budget)
	return report, nil
}

func collectErosionCandidates(fsys fs.FS, ignore *core.CtxIgnore) ([]erosionFileCandidate, int, error) {
	var candidates []erosionFileCandidate
	ignored := 0
	err := fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, walkErr error) error {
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
			ignored++
			return nil
		}
		candidates = append(candidates, erosionFileCandidate{rel: rel, lang: lang})
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return candidates, ignored, nil
}

func analyzeErosionCandidates(fsys fs.FS, candidates []erosionFileCandidate, budget ErosionBudget, cache *erosionFileCache, workers int) []erosionFileResult {
	n := len(candidates)
	if n == 0 {
		return nil
	}
	results := make([]erosionFileResult, n)
	if workers <= 1 || n == 1 {
		for i, c := range candidates {
			results[i] = analyzeErosionFileFS(fsys, c.rel, c.lang, budget, cache)
			if results[i].err != nil {
				break
			}
		}
		return results
	}
	if workers > n {
		workers = n
	}
	var next atomic.Int64
	var hasErr atomic.Bool
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for !hasErr.Load() {
				idx := int(next.Add(1) - 1)
				if idx >= n {
					return
				}
				res := analyzeErosionFileFS(fsys, candidates[idx].rel, candidates[idx].lang, budget, cache)
				results[idx] = res
				if res.err != nil {
					hasErr.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()
	return results
}

func mergeErosionResults(report *ErosionReport, results []erosionFileResult) ([]fileCodeLines, []fileObservation, error) {
	corpus := make([]fileCodeLines, 0, len(results))
	observations := make([]fileObservation, 0, len(results))
	for _, res := range results {
		if res.err != nil {
			return nil, nil, res.err
		}
		if res.generated {
			report.Metrics.FilesIgnored++
			report.Metrics.FilesGenerated++
			continue
		}
		sm := report.Breakdown.scopePtr(res.scope)
		report.Metrics.FilesChecked++
		sm.FilesChecked++
		recordLanguageFileCount(res.lang, &report.Metrics, sm)

		report.Metrics.MaxFileLines = max(report.Metrics.MaxFileLines, res.fileLines)
		sm.MaxFileLines = max(sm.MaxFileLines, res.fileLines)
		report.Metrics.Functions += res.functions
		sm.Functions += res.functions
		report.Metrics.MaxFuncLines = max(report.Metrics.MaxFuncLines, res.maxFuncLines)
		sm.MaxFuncLines = max(sm.MaxFuncLines, res.maxFuncLines)
		report.Metrics.MaxNesting = max(report.Metrics.MaxNesting, res.maxNesting)
		sm.MaxNesting = max(sm.MaxNesting, res.maxNesting)
		report.Metrics.MaxCognitiveComplexity = max(report.Metrics.MaxCognitiveComplexity, res.maxComplexity)
		sm.MaxCognitiveComplexity = max(sm.MaxCognitiveComplexity, res.maxComplexity)
		if len(res.violations) > 0 {
			report.Violations = append(report.Violations, res.violations...)
		}
		if res.hasCorpus {
			corpus = append(corpus, res.corpus)
		}
		if res.hasObservation {
			observations = append(observations, res.observation)
		}
	}
	return corpus, observations, nil
}

func analyzeErosionFileFS(fsys fs.FS, rel, lang string, budget ErosionBudget, cache *erosionFileCache) erosionFileResult {
	data, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return erosionFileResult{err: err}
	}
	scope := ClassifyScope(rel)
	var cacheKey erosionFileCacheKey
	if cache != nil {
		cacheKey = erosionFileCacheKey{
			rel:   rel,
			lang:  lang,
			scope: scope,
			hash:  sha256.Sum256(data),
		}
		if cached, ok := cache.get(cacheKey); ok {
			return cached
		}
	}
	res := analyzeErosionFileData(rel, lang, scope, data, budget)
	if cache != nil {
		cache.set(cacheKey, res)
	}
	return res
}

func analyzeErosionFileData(rel, lang, scope string, data []byte, budget ErosionBudget) erosionFileResult {
	if isGeneratedSource(lang, rel, data) {
		return erosionFileResult{generated: true}
	}
	fileLines := countLines(data)
	res := erosionFileResult{
		scope:          scope,
		lang:           lang,
		fileLines:      fileLines,
		hasObservation: true,
		observation:    fileObservation{rel: rel, scope: scope, lines: fileLines},
	}
	if fileLines > budget.MaxFileLines {
		res.violations = append(res.violations, ErosionViolation{
			File: rel, Language: lang, Scope: scope, Metric: "file_lines",
			Actual: float64(fileLines), Limit: float64(budget.MaxFileLines),
		})
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return res
	}
	if lang == "go" {
		analyzeErosionGoFile(rel, lang, scope, data, budget, &res)
		return res
	}
	analyzeErosionTreeSitterFile(rel, lang, scope, data, budget, &res)
	return res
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

func analyzeErosionGoFile(rel, lang, scope string, data []byte, budget ErosionBudget, res *erosionFileResult) {
	fset := token.NewFileSet()
	parsed, parseErr := parser.ParseFile(fset, rel, data, parser.SkipObjectResolution)
	if parseErr != nil {
		res.violations = append(res.violations, ErosionViolation{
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
			recordFileFuncMetric(rel, lang, scope, formatFuncSymbol(fn), startLine, length, nesting, complexity, budget, res)
		}
	}
	if normLines := extractGoNormalizedCodeLines(rel, data, parsed, fset); len(normLines) > 0 {
		res.hasCorpus = true
		res.corpus = fileCodeLines{file: rel, lang: lang, scope: scope, lines: normLines}
	}
}

func recordFileFuncMetric(rel, lang, scope, symbol string, startLine, length, nesting, complexity int, budget ErosionBudget, res *erosionFileResult) {
	length = max(length, 1)
	res.functions++
	res.observation.funcCount++
	res.observation.maxNesting = max(res.observation.maxNesting, nesting)
	res.maxFuncLines = max(res.maxFuncLines, length)
	res.maxNesting = max(res.maxNesting, nesting)
	res.maxComplexity = max(res.maxComplexity, complexity)
	if length > budget.MaxFuncLines {
		res.violations = append(res.violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: "func_lines",
			Actual: float64(length), Limit: float64(budget.MaxFuncLines),
		})
	}
	if budget.MaxNesting > 0 && nesting > budget.MaxNesting {
		res.violations = append(res.violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: "func_nesting",
			Actual: float64(nesting), Limit: float64(budget.MaxNesting),
		})
	}
	if budget.MaxCognitiveComplexity > 0 && complexity > budget.MaxCognitiveComplexity {
		res.violations = append(res.violations, ErosionViolation{
			File: rel, Line: startLine, Symbol: symbol, Language: lang, Scope: scope, Metric: metricFuncCognitiveComplexity,
			Actual: float64(complexity), Limit: float64(budget.MaxCognitiveComplexity),
		})
	}
}

func analyzeErosionTreeSitterFile(rel, lang, scope string, data []byte, budget ErosionBudget, res *erosionFileResult) {
	tree, grammar, errDetail := parseErosionAST(lang, data)
	if errDetail != "" {
		res.violations = append(res.violations, ErosionViolation{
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
		recordFileFuncMetric(rel, lang, scope, symbol, startLine, astNodeLines(fnNode), nesting, complexity, budget, res)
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
		res.hasCorpus = true
		res.corpus = fileCodeLines{file: rel, lang: lang, scope: scope, lines: normLines}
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

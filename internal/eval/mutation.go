package eval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultMaxMutants caps generated mutants per evaluation to keep the gate bounded.
	DefaultMaxMutants   = 16
	maxPerMutantTimeout = 30 * time.Second
	minPerMutantTimeout = 5 * time.Second
)

// MutationKind classifies a single deterministic AST mutation operator.
type MutationKind string

const (
	MutationRelOp    MutationKind = "rel_op"
	MutationBoolOp   MutationKind = "bool_op"
	MutationBoolLit  MutationKind = "bool_lit"
	MutationBoundary MutationKind = "boundary"
)

// MutationStatus classifies the outcome of executing tests against one mutant.
type MutationStatus string

const (
	MutationKilled   MutationStatus = "killed"
	MutationSurvived MutationStatus = "survived"
	MutationError    MutationStatus = "error"
	MutationTimeout  MutationStatus = "timeout"
)

// MutationFinding records one applied mutant and its verification outcome.
type MutationFinding struct {
	File     string         `json:"file,omitempty"`
	Line     int            `json:"line,omitempty"`
	Kind     MutationKind   `json:"kind,omitempty"`
	Original string         `json:"original,omitempty"`
	Mutated  string         `json:"mutated,omitempty"`
	Status   MutationStatus `json:"status,omitempty"`
}

// MutationSummary aggregates diff-scoped mutation testing results.
type MutationSummary struct {
	Enabled         bool              `json:"enabled,omitempty"`
	BaseRef         string            `json:"base_ref,omitempty"`
	MutantsTotal    int               `json:"mutants_total,omitempty"`
	MutantsKilled   int               `json:"mutants_killed,omitempty"`
	MutantsSurvived int               `json:"mutants_survived,omitempty"`
	MutantsErrored  int               `json:"mutants_errored,omitempty"`
	MutationScore   float64           `json:"mutation_score,omitempty"`
	Findings        []MutationFinding `json:"findings,omitempty"`
}

type astMutant struct {
	File        string
	Line        int
	Kind        MutationKind
	Original    string
	Mutated     string
	StartOffset int
	EndOffset   int
	Replacement string
}

func validateMutationRequest(req Request) error {
	if !req.Mutate {
		return nil
	}
	if req.MaxMutants < 0 {
		return fmt.Errorf("eval: max_mutants must be >= 0, got %d", req.MaxMutants)
	}
	if req.MinMutationScore < 0 || req.MinMutationScore > 1 {
		return fmt.Errorf("eval: min_mutation_score must be in [0, 1], got %v", req.MinMutationScore)
	}
	baseRef := strings.TrimSpace(req.MutateBaseRef)
	if baseRef != "" && (strings.HasPrefix(baseRef, "-") || strings.ContainsAny(baseRef, "\x00\r\n")) {
		return fmt.Errorf("eval: invalid mutate base git ref %q", baseRef)
	}
	return nil
}

func runDiffScopedMutations(
	ctx context.Context,
	repoRoot, slotDir, ref, commitSHA string,
	plan bootstrapPlan,
	req Request,
	commands, cmdEnv []string,
	timeout time.Duration,
) (*MutationSummary, error) {
	baseRef := strings.TrimSpace(req.MutateBaseRef)
	if baseRef == "" {
		if ref == "" || ref == "HEAD" {
			baseRef = "HEAD~1"
		} else {
			baseRef = commitSHA + "~1"
		}
	}
	baseSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("eval: resolve mutate base commit for %q: %w", baseRef, err)
	}

	maxMutants := req.MaxMutants
	if maxMutants <= 0 {
		maxMutants = DefaultMaxMutants
	}

	changedLines, err := diffChangedGoLines(ctx, repoRoot, baseSHA, commitSHA)
	if err != nil {
		return nil, err
	}
	mutants, err := generateDiffMutants(slotDir, changedLines, maxMutants)
	if err != nil {
		return nil, err
	}

	summary := &MutationSummary{Enabled: true, BaseRef: baseRef}
	if len(mutants) == 0 {
		summary.MutationScore = 1.0
		return summary, nil
	}

	mutBoot, err := plan.prepare(ctx, "", slotDir)
	if err != nil {
		return nil, err
	}
	defer mutBoot.clean()

	perMutant := computeMutantTimeout(timeout)
	summary.Findings = make([]MutationFinding, 0, len(mutants))
	for _, m := range mutants {
		if ctx.Err() != nil {
			break
		}
		finding, runErr := runSingleMutant(ctx, slotDir, cmdEnv, commands, perMutant, m)
		if runErr != nil {
			return nil, runErr
		}
		summary.MutantsTotal++
		switch finding.Status {
		case MutationKilled:
			summary.MutantsKilled++
		case MutationSurvived:
			summary.MutantsSurvived++
		default:
			summary.MutantsErrored++
		}
		summary.Findings = append(summary.Findings, finding)
	}

	if scored := summary.MutantsKilled + summary.MutantsSurvived; scored > 0 {
		summary.MutationScore = float64(summary.MutantsKilled) / float64(scored)
	} else if summary.MutantsTotal == 0 {
		summary.MutationScore = 1.0
	}
	return summary, nil
}

func computeMutantTimeout(total time.Duration) time.Duration {
	if total <= 0 {
		total = DefaultTimeout
	}
	per := min(total/4, maxPerMutantTimeout)
	if per < minPerMutantTimeout {
		per = min(total, minPerMutantTimeout)
	}
	return per
}

func diffChangedGoLines(ctx context.Context, repoRoot, baseSHA, headSHA string) (map[string]map[int]bool, error) {
	raw, err := gitRaw(ctx, repoRoot, "diff", "-U0", "--no-renames", baseSHA, headSHA, "--", "*.go")
	if err != nil {
		return nil, fmt.Errorf("eval: git diff for mutation targets: %w", err)
	}
	return parseUnifiedDiffAddedLines(raw), nil
}

func parseUnifiedDiffAddedLines(raw []byte) map[string]map[int]bool {
	result := make(map[string]map[int]bool)
	curFile := ""
	for _, lineBytes := range bytes.Split(raw, []byte("\n")) {
		line := strings.TrimSuffix(string(lineBytes), "\r")
		switch {
		case strings.HasPrefix(line, "+++ "):
			curFile = parseDiffTargetPath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "@@ ") && curFile != "":
			start, count, ok := parseHunkNewRange(line)
			if !ok || count <= 0 {
				continue
			}
			lines := result[curFile]
			if lines == nil {
				lines = make(map[int]bool)
				result[curFile] = lines
			}
			for ln := start; ln < start+count; ln++ {
				lines[ln] = true
			}
		}
	}
	return result
}

func parseDiffTargetPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(trimmed, "\"") {
		unquoted, err := strconv.Unquote(trimmed)
		if err != nil {
			return ""
		}
		trimmed = unquoted
	}
	trimmed = strings.TrimPrefix(trimmed, "b/")
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	if !isMutableGoFile(cleaned) {
		return ""
	}
	return cleaned
}

func parseHunkNewRange(header string) (start, count int, ok bool) {
	rest, found := strings.CutPrefix(header, "@@ ")
	if !found {
		return 0, 0, false
	}
	rangePart, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	for field := range strings.FieldsSeq(rangePart) {
		if !strings.HasPrefix(field, "+") {
			continue
		}
		spec := strings.TrimPrefix(field, "+")
		startStr, countStr, hasCount := strings.Cut(spec, ",")
		s, err := strconv.Atoi(startStr)
		if err != nil || s < 0 {
			return 0, 0, false
		}
		if !hasCount {
			return s, 1, true
		}
		c, err := strconv.Atoi(countStr)
		if err != nil || c < 0 {
			return 0, 0, false
		}
		return s, c, true
	}
	return 0, 0, false
}

func isMutableGoFile(relPath string) bool {
	return strings.HasSuffix(relPath, ".go") &&
		!strings.HasSuffix(relPath, "_test.go") &&
		!strings.HasSuffix(relPath, ".pb.go") &&
		!strings.HasSuffix(relPath, ".sql.go")
}

func isGeneratedGoSource(src []byte) bool {
	head := src
	if len(head) > 2048 {
		head = head[:2048]
	}
	for _, lineBytes := range bytes.Split(head, []byte("\n")) {
		line := strings.TrimSpace(string(lineBytes))
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if strings.HasPrefix(line, "// Code generated ") && strings.Contains(line, "DO NOT EDIT.") {
			return true
		}
	}
	return false
}

func generateDiffMutants(rootDir string, changedLines map[string]map[int]bool, maxMutants int) ([]astMutant, error) {
	if maxMutants <= 0 || len(changedLines) == 0 {
		return nil, nil
	}
	files := make([]string, 0, len(changedLines))
	for rel := range changedLines {
		files = append(files, rel)
	}
	slices.Sort(files)

	mutants := make([]astMutant, 0, maxMutants)
	for _, rel := range files {
		if len(mutants) >= maxMutants {
			break
		}
		absPath := filepath.Join(rootDir, filepath.FromSlash(rel))
		src, err := os.ReadFile(absPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("eval: read Go file %q for mutation: %w", rel, err)
		}
		if isGeneratedGoSource(src) {
			continue
		}
		found := extractGoMutants(rel, src, changedLines[rel], maxMutants-len(mutants))
		mutants = append(mutants, found...)
	}
	return mutants, nil
}

func extractGoMutants(relPath string, src []byte, changedLines map[int]bool, limit int) []astMutant {
	if limit <= 0 || len(changedLines) == 0 {
		return nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil
	}
	tf := fset.File(file.Pos())
	if tf == nil {
		return nil
	}

	var mutants []astMutant
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		if len(mutants) >= limit {
			return false
		}
		if gd, ok := n.(*ast.GenDecl); ok && gd.Tok == token.CONST {
			return false
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)
		if m, ok := matchMutantNode(tf, relPath, src, changedLines, n, parent); ok {
			mutants = append(mutants, m)
		}
		return true
	})
	return mutants
}

func matchMutantNode(tf *token.File, relPath string, src []byte, changedLines map[int]bool, n, parent ast.Node) (astMutant, bool) {
	switch node := n.(type) {
	case *ast.BinaryExpr:
		return matchBinaryExprMutant(tf, relPath, src, changedLines, node)
	case *ast.Ident:
		return matchBoolLitMutant(tf, relPath, src, changedLines, node, parent)
	default:
		return astMutant{}, false
	}
}

type opMutationSpec struct {
	kind    MutationKind
	orig    string
	mutated string
	repl    string
}

var binaryOpMutations = map[token.Token]opMutationSpec{
	token.LSS:  {MutationRelOp, "<", "<=", "<="},
	token.LEQ:  {MutationRelOp, "<=", "<", "<"},
	token.GTR:  {MutationRelOp, ">", ">=", ">="},
	token.GEQ:  {MutationRelOp, ">=", ">", ">"},
	token.EQL:  {MutationRelOp, "==", "!=", "!="},
	token.NEQ:  {MutationRelOp, "!=", "==", "=="},
	token.LAND: {MutationBoolOp, "&&", "||", "||"},
	token.LOR:  {MutationBoolOp, "||", "&&", "&&"},
}

func matchBinaryExprMutant(tf *token.File, relPath string, src []byte, changedLines map[int]bool, expr *ast.BinaryExpr) (astMutant, bool) {
	line := tf.Line(expr.OpPos)
	if !changedLines[line] {
		return astMutant{}, false
	}
	opStr := expr.Op.String()
	start := tf.Offset(expr.OpPos)
	end := start + len(opStr)
	if start < 0 || end > len(src) || string(src[start:end]) != opStr {
		return astMutant{}, false
	}

	spec, ok := binaryOpMutations[expr.Op]
	if !ok {
		if !isIntOneLit(expr.Y) {
			return astMutant{}, false
		}
		switch expr.Op {
		case token.ADD:
			spec = opMutationSpec{MutationBoundary, "+ 1", "- 1", "-"}
		case token.SUB:
			spec = opMutationSpec{MutationBoundary, "- 1", "+ 1", "+"}
		default:
			return astMutant{}, false
		}
	}

	return astMutant{
		File: relPath, Line: line, Kind: spec.kind,
		Original: spec.orig, Mutated: spec.mutated,
		StartOffset: start, EndOffset: end, Replacement: spec.repl,
	}, true
}

func matchBoolLitMutant(tf *token.File, relPath string, src []byte, changedLines map[int]bool, ident *ast.Ident, parent ast.Node) (astMutant, bool) {
	if (ident.Name != "true" && ident.Name != "false") || isNonValueIdentPosition(ident, parent) {
		return astMutant{}, false
	}
	line := tf.Line(ident.Pos())
	if !changedLines[line] {
		return astMutant{}, false
	}
	start := tf.Offset(ident.Pos())
	end := start + len(ident.Name)
	if start < 0 || end > len(src) || string(src[start:end]) != ident.Name {
		return astMutant{}, false
	}
	mutated := "false"
	if ident.Name == "false" {
		mutated = "true"
	}
	return astMutant{
		File: relPath, Line: line, Kind: MutationBoolLit,
		Original: ident.Name, Mutated: mutated,
		StartOffset: start, EndOffset: end, Replacement: mutated,
	}, true
}

func isNonValueIdentPosition(ident *ast.Ident, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.SelectorExpr:
		return p.Sel == ident
	case *ast.KeyValueExpr:
		return p.Key == ident
	case *ast.Field:
		return true
	case *ast.ValueSpec:
		return slices.Contains(p.Names, ident)
	case *ast.AssignStmt:
		return slices.Contains(p.Lhs, ast.Expr(ident))
	default:
		return false
	}
}

func isIntOneLit(expr ast.Expr) bool {
	lit, ok := expr.(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == "1"
}

func applyByteMutation(src []byte, m astMutant) ([]byte, bool) {
	if m.StartOffset < 0 || m.EndOffset < m.StartOffset || m.EndOffset > len(src) {
		return nil, false
	}
	out := make([]byte, 0, len(src)-(m.EndOffset-m.StartOffset)+len(m.Replacement))
	out = append(out, src[:m.StartOffset]...)
	out = append(out, m.Replacement...)
	out = append(out, src[m.EndOffset:]...)
	return out, true
}

func runSingleMutant(ctx context.Context, slotDir string, cmdEnv, commands []string, perMutantTimeout time.Duration, m astMutant) (finding MutationFinding, retErr error) {
	finding = MutationFinding{File: m.File, Line: m.Line, Kind: m.Kind, Original: m.Original, Mutated: m.Mutated}
	absPath := filepath.Join(slotDir, filepath.FromSlash(m.File))
	info, err := os.Stat(absPath)
	if err != nil {
		return MutationFinding{}, fmt.Errorf("eval: stat mutant target %q: %w", m.File, err)
	}
	origBytes, err := os.ReadFile(absPath)
	if err != nil {
		return MutationFinding{}, fmt.Errorf("eval: read mutant target %q: %w", m.File, err)
	}
	mutatedBytes, ok := applyByteMutation(origBytes, m)
	if !ok {
		finding.Status = MutationError
		return finding, nil
	}

	perm := info.Mode().Perm()
	if err := os.WriteFile(absPath, mutatedBytes, perm); err != nil {
		return MutationFinding{}, fmt.Errorf("eval: write mutant %q: %w", m.File, err)
	}
	defer func() {
		if restoreErr := os.WriteFile(absPath, origBytes, perm); restoreErr != nil && retErr == nil {
			retErr = fmt.Errorf("eval: restore mutant target %q: %w", m.File, restoreErr)
		}
	}()

	mutCtx, cancel := context.WithTimeout(ctx, perMutantTimeout)
	defer cancel()
	for _, cmdStr := range commands {
		res := runSingleCommand(mutCtx, slotDir, cmdEnv, cmdStr)
		if !res.Passed {
			finding.Status = classifyMutantFailure(res, mutCtx.Err())
			return finding, nil
		}
	}
	finding.Status = MutationSurvived
	return finding, nil
}

func classifyMutantFailure(res CheckResult, ctxErr error) MutationStatus {
	if res.FailureKind == FailureTimeout || errors.Is(ctxErr, context.DeadlineExceeded) {
		return MutationTimeout
	}
	if isMutantBuildError(res) {
		return MutationError
	}
	return MutationKilled
}

var buildErrorNeedles = []string{`"action":"build-fail"`, `"failedbuild":`, "invalid operation:", "mismatched types", "declared and not used", "cannot use "}

func isMutantBuildError(res CheckResult) bool {
	if res.FailureKind == FailureInfra {
		return true
	}
	if res.FactsV1 != nil && res.FactsV1.TestsFailed > 0 {
		return false
	}
	if looksLikeBuildError(res.Output) {
		return true
	}
	lower := strings.ToLower(res.Output)
	for _, needle := range buildErrorNeedles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

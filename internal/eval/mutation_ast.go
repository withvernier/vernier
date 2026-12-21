package eval

import (
	"bytes"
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
)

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

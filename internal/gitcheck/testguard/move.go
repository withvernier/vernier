package testguard

import (
	"go/ast"
	"go/scanner"
	"go/token"
	"strings"
	"unicode"
)

// Only scan potential moves. Statement boundaries let a strengthened test append
// checks without allowing a formerly tested expression to become part of a stub.
type goMoveBody struct {
	pkg  string
	src  []byte
	ends []int
}

func summarizeGoMove(fset *token.FileSet, pkg string, body *ast.BlockStmt, src []byte) goMoveBody {
	if body == nil || len(body.List) == 0 {
		return goMoveBody{}
	}
	file := fset.File(body.Pos())
	start := file.Offset(body.List[0].Pos())
	move := goMoveBody{pkg: strings.TrimSuffix(pkg, "_test"), src: src[start:file.Offset(body.End())]}
	for _, stmt := range body.List {
		move.ends = append(move.ends, file.Offset(stmt.End())-start)
	}
	return move
}

func preservesGoMoveBody(before, after testFuncSummary) bool {
	a, b := before.moveBody, after.moveBody
	n := len(a.ends)
	if n == 0 || n > len(b.ends) || before.assertions == after.assertions && n != len(b.ends) {
		return false
	}
	left, right := a.tokens(n), b.tokens(n)
	if len(left) != len(right) {
		return false
	}
	renames, reverse := map[string]string{}, map[string]string{}
	for i := 0; i < len(left); i++ {
		if i+2 < len(left) && left[i] == a.pkg && right[i] == b.pkg && left[i+1] == "." && right[i+1] == "." {
			x, y := left[i+2], right[i+2]
			if !compatibleGoSymbol(x, y) || renames[x] != "" && renames[x] != y || reverse[y] != "" && reverse[y] != x {
				return false
			}
			renames[x], reverse[y] = y, x
			i += 2
		} else if left[i] != right[i] {
			return false
		}
	}
	return true
}

func (m goMoveBody) tokens(n int) []string {
	src := m.src[:m.ends[n-1]]
	file := token.NewFileSet().AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	var tokens []string
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			return tokens
		}
		if tok == token.SEMICOLON {
			lit = ";"
		} else if lit == "" {
			lit = tok.String()
		}
		tokens = append(tokens, lit)
	}
}

// A package move may add or remove a qualifier at a Go word boundary
// (Chunk → DocChunk, NewEmbedder → NewHTTPEmbedder, FuseRRF → FuseHybridRRF).
func compatibleGoSymbol(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if !ast.IsExported(a) || !ast.IsExported(b) || len(a) == len(b) {
		return false
	}
	for i, r := range a {
		if unicode.IsUpper(r) && len(a[i:]) >= 3 && strings.HasPrefix(b, a[:i]) && strings.HasSuffix(b, a[i:]) && ast.IsExported(b[i:]) {
			return true
		}
	}
	return false
}

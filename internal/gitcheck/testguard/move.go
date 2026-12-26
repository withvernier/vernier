package testguard

import (
	"go/ast"
	"go/scanner"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only scan potential moves. Statement boundaries let a strengthened test append
// checks without allowing a formerly tested expression to become part of a stub.
type goMoveBody struct {
	pkg        string
	isExternal bool
	src        []byte
	ends       []int
}

type goMoveToken struct {
	kind token.Token
	lit  string
}

type goMoveMatcher struct {
	left      []goMoveToken
	right     []goMoveToken
	leftPkgs  map[string]bool
	rightPkgs map[string]bool
	renames   map[string]string
	reverse   map[string]string
}

func summarizeGoMove(fset *token.FileSet, pkg string, body *ast.BlockStmt, src []byte) goMoveBody {
	if body == nil || len(body.List) == 0 {
		return goMoveBody{}
	}
	file := fset.File(body.Pos())
	start := file.Offset(body.List[0].Pos())
	move := goMoveBody{
		pkg:        strings.TrimSuffix(pkg, "_test"),
		isExternal: strings.HasSuffix(pkg, "_test"),
		src:        src[start:file.Offset(body.End())],
	}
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
	m := goMoveMatcher{
		left:      left,
		right:     right,
		leftPkgs:  allowedMoveQualifiers(left, a.pkg, a.isExternal, b.pkg),
		rightPkgs: allowedMoveQualifiers(right, b.pkg, b.isExternal, a.pkg),
		renames:   map[string]string{},
		reverse:   map[string]string{},
	}
	return m.match()
}

func (m *goMoveMatcher) match() bool {
	i, j := 0, 0
	for i < len(m.left) && j < len(m.right) {
		lPkg := m.pkgSelectorAt(m.left, m.leftPkgs, i)
		rPkg := m.pkgSelectorAt(m.right, m.rightPkgs, j)
		switch {
		case lPkg && rPkg:
			if !m.bindSymbol(m.left[i].lit+"."+m.left[i+2].lit, m.right[j].lit+"."+m.right[j+2].lit, m.left[i+2].lit, m.right[j+2].lit) {
				return false
			}
			i += 3
			j += 3
		case lPkg && isUnqualifiedIdentAt(m.right, j):
			if !m.bindSymbol(m.left[i].lit+"."+m.left[i+2].lit, m.right[j].lit, m.left[i+2].lit, m.right[j].lit) {
				return false
			}
			i += 3
			j++
		case isUnqualifiedIdentAt(m.left, i) && rPkg:
			if !m.bindSymbol(m.left[i].lit, m.right[j].lit+"."+m.right[j+2].lit, m.left[i].lit, m.right[j+2].lit) {
				return false
			}
			i++
			j += 3
		default:
			if !m.matchSingleToken(i, j) {
				return false
			}
			i++
			j++
		}
	}
	return i == len(m.left) && j == len(m.right)
}

func (m *goMoveMatcher) pkgSelectorAt(tokens []goMoveToken, pkgs map[string]bool, idx int) bool {
	if idx+2 >= len(tokens) || tokens[idx].kind != token.IDENT || !pkgs[tokens[idx].lit] {
		return false
	}
	if idx > 0 && tokens[idx-1].kind == token.PERIOD {
		return false
	}
	return tokens[idx+1].kind == token.PERIOD && tokens[idx+2].kind == token.IDENT
}

func (m *goMoveMatcher) matchSingleToken(i, j int) bool {
	lt, rt := m.left[i], m.right[j]
	if lt.kind != rt.kind {
		return false
	}
	if lt.kind != token.IDENT {
		return lt.lit == rt.lit
	}
	lMember := isMemberToken(m.left, i)
	rMember := isMemberToken(m.right, j)
	if lMember != rMember {
		return false
	}
	if lMember {
		return m.bindMember(lt.lit, rt.lit)
	}
	return m.bindSymbol(lt.lit, rt.lit, lt.lit, rt.lit)
}

func (m *goMoveMatcher) bindSymbol(leftKey, rightKey, leftSym, rightSym string) bool {
	if !compatibleGoMoveSymbol(leftSym, rightSym) {
		return false
	}
	if leftKey == rightKey && isGoPredeclaredIdent(leftSym) {
		return true
	}
	return m.recordBijection(leftKey, rightKey)
}

func (m *goMoveMatcher) bindMember(leftSym, rightSym string) bool {
	if leftSym != rightSym && (isGoPredeclaredIdent(leftSym) || isGoPredeclaredIdent(rightSym) || !sameExportToggle(leftSym, rightSym)) {
		return false
	}
	return m.recordBijection("."+leftSym, "."+rightSym)
}

func (m *goMoveMatcher) recordBijection(leftKey, rightKey string) bool {
	if prev, ok := m.renames[leftKey]; ok && prev != rightKey {
		return false
	}
	if prev, ok := m.reverse[rightKey]; ok && prev != leftKey {
		return false
	}
	m.renames[leftKey] = rightKey
	m.reverse[rightKey] = leftKey
	return true
}

func allowedMoveQualifiers(tokens []goMoveToken, ownPkg string, ownExternal bool, otherPkg string) map[string]bool {
	pkgs := map[string]bool{}
	if ownExternal && ownPkg != "" && !identUsedOutsidePkgSelector(tokens, ownPkg) {
		pkgs[ownPkg] = true
	}
	if otherPkg != "" && otherPkg != ownPkg && !identUsedOutsidePkgSelector(tokens, otherPkg) {
		pkgs[otherPkg] = true
	}
	return pkgs
}

func identUsedOutsidePkgSelector(tokens []goMoveToken, name string) bool {
	for i, tok := range tokens {
		if tok.kind != token.IDENT || tok.lit != name {
			continue
		}
		if isMemberToken(tokens, i) {
			continue
		}
		if i+2 < len(tokens) && tokens[i+1].kind == token.PERIOD && tokens[i+2].kind == token.IDENT {
			continue
		}
		return true
	}
	return false
}

func isUnqualifiedIdentAt(tokens []goMoveToken, idx int) bool {
	return tokens[idx].kind == token.IDENT && (idx == 0 || tokens[idx-1].kind != token.PERIOD)
}

func isMemberToken(tokens []goMoveToken, i int) bool {
	return (i > 0 && tokens[i-1].kind == token.PERIOD) || isFieldKeyToken(tokens, i)
}

func isFieldKeyToken(tokens []goMoveToken, i int) bool {
	if i <= 0 || i+1 >= len(tokens) || tokens[i].kind != token.IDENT {
		return false
	}
	prev := tokens[i-1].kind
	return (prev == token.LBRACE || prev == token.COMMA) && tokens[i+1].kind == token.COLON
}

func (m goMoveBody) tokens(n int) []goMoveToken {
	src := m.src[:m.ends[n-1]]
	file := token.NewFileSet().AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	var tokens []goMoveToken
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
		if tok == token.RBRACE && len(tokens) > 0 && tokens[len(tokens)-1].kind == token.SEMICOLON {
			tokens = tokens[:len(tokens)-1]
		}
		tokens = append(tokens, goMoveToken{kind: tok, lit: lit})
	}
}

func compatibleGoMoveSymbol(a, b string) bool {
	if a == b {
		return true
	}
	if isGoPredeclaredIdent(a) || isGoPredeclaredIdent(b) {
		return false
	}
	if !ast.IsExported(a) && !ast.IsExported(b) {
		return false
	}
	return compatibleGoSymbol(exportGoSymbol(a), exportGoSymbol(b))
}

func exportGoSymbol(name string) string {
	r, size := utf8.DecodeRuneInString(name)
	if r == utf8.RuneError || !unicode.IsLower(r) {
		return name
	}
	return string(unicode.ToUpper(r)) + name[size:]
}

func sameExportToggle(a, b string) bool {
	if a == b || a == "" || b == "" || ast.IsExported(a) == ast.IsExported(b) {
		return false
	}
	return exportGoSymbol(a) == exportGoSymbol(b)
}

func isGoPredeclaredIdent(name string) bool {
	switch name {
	case "_", "true", "false", "iota", "nil",
		"any", "bool", "byte", "comparable", "complex64", "complex128",
		"error", "float32", "float64", "int", "int8", "int16", "int32", "int64",
		"rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"append", "cap", "clear", "close", "complex", "copy", "delete",
		"imag", "len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover":
		return true
	default:
		return false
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

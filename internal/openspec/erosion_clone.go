package openspec

import (
	"crypto/sha256"
	"go/ast"
	"go/scanner"
	"go/token"
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

type fileCodeLines struct {
	file  string
	lang  string
	scope string
	lines []string
}

type lineRange struct {
	start int
	end   int
}

// extractGoNormalizedCodeLines tokenizes Go source with go/scanner (omitting comments,
// package clauses, and import blocks) and builds one whitespace-normalized line per code line.
func extractGoNormalizedCodeLines(filename string, data []byte, parsed *ast.File, fset *token.FileSet) []string {
	skipRanges := goPackageAndImportRanges(parsed, fset)

	scanFset := token.NewFileSet()
	file := scanFset.AddFile(filename, scanFset.Base(), len(data))
	var s scanner.Scanner
	s.Init(file, data, nil, 0)

	var lines, cur []string
	curLine := -1
	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, strings.Join(cur, " "))
			cur = cur[:0]
		}
	}
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		line := file.Line(pos)
		if inLineRanges(line, skipRanges) {
			continue
		}
		if curLine != -1 && line != curLine {
			flush()
		}
		curLine = line
		if lit == "" {
			lit = tok.String()
		}
		cur = append(cur, lit)
	}
	flush()
	return lines
}

func goPackageAndImportRanges(parsed *ast.File, fset *token.FileSet) []lineRange {
	if parsed == nil || fset == nil {
		return nil
	}
	var ranges []lineRange
	if parsed.Package.IsValid() {
		pkgLine := fset.Position(parsed.Package).Line
		ranges = append(ranges, lineRange{start: pkgLine, end: pkgLine})
	}
	for _, decl := range parsed.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			continue
		}
		start := fset.Position(gd.Pos()).Line
		end := fset.Position(gd.End()).Line
		ranges = append(ranges, lineRange{start: start, end: end})
	}
	return ranges
}

func inLineRanges(line int, ranges []lineRange) bool {
	for _, r := range ranges {
		if line >= r.start && line <= r.end {
			return true
		}
	}
	return false
}

// extractTreeSitterNormalizedCodeLines walks gotreesitter leaf tokens across any supported
// language, excluding package/import/use declarations and comments, and groups tokens by line.
func extractTreeSitterNormalizedCodeLines(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	if root == nil || lang == nil {
		return nil
	}
	var lines, cur []string
	curRow := -1
	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, strings.Join(cur, " "))
			cur = cur[:0]
		}
	}

	var walk func(*gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil {
			return
		}
		if isCloneExcludedNodeType(node.Type(lang)) {
			return
		}
		if node.ChildCount() == 0 {
			norm := strings.Join(strings.Fields(node.Text(src)), " ")
			if norm == "" {
				return
			}
			row := int(node.StartPoint().Row)
			if curRow != -1 && row != curRow {
				flush()
			}
			curRow = row
			cur = append(cur, norm)
			return
		}
		for i := range node.ChildCount() {
			walk(node.Child(i))
		}
	}

	walk(root)
	flush()
	return lines
}

func isCloneExcludedNodeType(nodeType string) bool {
	switch nodeType {
	case "comment", "line_comment", "block_comment", "multiline_comment", "doc_comment", "hash_bang_line",
		"package_declaration", "package_header", "package_clause",
		"import_declaration", "import_statement", "import_from_statement", "future_import_statement",
		"import_list", "import_header", "use_declaration":
		return true
	default:
		return false
	}
}

type windowPos struct{ fileIdx, start int }

func computeClones(corpus []fileCodeLines, window int) (totalLines, clonedLines int, topFile, topLang string, involvedFiles []string) {
	if window < 1 {
		window = DefaultCloneWindow
	}
	cloned := make([][]bool, len(corpus))
	windows := make(map[[32]byte][]windowPos)
	for i, item := range corpus {
		n := len(item.lines)
		totalLines += n
		cloned[i] = make([]bool, n)
		langKey := item.lang + "\x00" + item.scope + "\x00"
		for start := 0; start <= n-window; start++ {
			digest := sha256.Sum256([]byte(langKey + strings.Join(item.lines[start:start+window], "\n") + "\n"))
			windows[digest] = append(windows[digest], windowPos{fileIdx: i, start: start})
		}
	}
	for _, positions := range windows {
		if len(positions) < 2 {
			continue
		}
		for _, pos := range positions {
			for j := pos.start; j < pos.start+window; j++ {
				cloned[pos.fileIdx][j] = true
			}
		}
	}
	maxClonedInFile := 0
	for i, marks := range cloned {
		fileCloned := 0
		for _, m := range marks {
			if m {
				fileCloned++
				clonedLines++
			}
		}
		if fileCloned > 0 {
			involvedFiles = append(involvedFiles, corpus[i].file)
			if fileCloned > maxClonedInFile {
				maxClonedInFile = fileCloned
				topFile = corpus[i].file
				topLang = corpus[i].lang
			}
		}
	}
	slices.Sort(involvedFiles)
	return totalLines, clonedLines, topFile, topLang, involvedFiles
}

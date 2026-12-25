package erosion

import (
	"crypto/sha256"
	"go/ast"
	"go/scanner"
	"go/token"
	"hash"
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

func hashCloneWindow(h hash.Hash, langKey []byte, lines []string, buf []byte, dst *[sha256.Size]byte) []byte {
	h.Reset()
	h.Write(langKey)
	for _, line := range lines {
		buf = append(append(buf[:0], line...), '\n')
		h.Write(buf)
	}
	h.Sum(dst[:0])
	return buf
}

func markWindowCloned(marks []bool, start, window int) {
	for j := start; j < start+window; j++ {
		marks[j] = true
	}
}

func computeClones(corpus []fileCodeLines, window int) (totalLines, clonedLines int, topFile, topLang string, involvedFiles []string) {
	if window < 1 {
		window = DefaultCloneWindow
	}
	totalWindows := 0
	for _, item := range corpus {
		n := len(item.lines)
		totalLines += n
		if n >= window {
			totalWindows += n - window + 1
		}
	}
	cloned := make([][]bool, len(corpus))
	windows := make(map[[sha256.Size]byte]windowPos, totalWindows)
	h := sha256.New()
	var digest [sha256.Size]byte
	var lineBuf []byte
	for i, item := range corpus {
		n := len(item.lines)
		cloned[i] = make([]bool, n)
		if n < window {
			continue
		}
		langKey := []byte(item.lang + "\x00" + item.scope + "\x00")
		for start := 0; start <= n-window; start++ {
			lineBuf = hashCloneWindow(h, langKey, item.lines[start:start+window], lineBuf, &digest)
			if prev, seen := windows[digest]; seen {
				if prev.fileIdx >= 0 {
					markWindowCloned(cloned[prev.fileIdx], prev.start, window)
					windows[digest] = windowPos{fileIdx: -1}
				}
				markWindowCloned(cloned[i], start, window)
			} else {
				windows[digest] = windowPos{fileIdx: i, start: start}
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

package openspec

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"vernier/internal/langast"
)

var (
	verificationMarkdownRef = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

	verificationRepoPrefixes = []string{
		"internal/", "cmd/", "web/", "macos/", "scripts/",
		"docs/", "openspec/", "pkg/", "api/", "test/", "tests/",
		".vernier/", ".github/",
	}
	verificationFileExts = map[string]bool{
		".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".mjs": true, ".cjs": true, ".swift": true, ".sh": true, ".bash": true,
		".zsh": true, ".sql": true, ".yaml": true, ".yml": true, ".json": true,
		".md": true, ".toml": true, ".py": true, ".rs": true, ".java": true,
		".kt": true, ".c": true, ".h": true, ".cpp": true, ".css": true,
		".html": true, ".xml": true, ".proto": true, ".graphql": true, ".txt": true,
	}
	verificationAbsPrefixes = []string{
		"/etc/", "/tmp/", "/var/", "/usr/", "/Users/", "/home/", "/root/", "/opt/",
	}
	verificationSkipArgFlags = map[string]bool{
		"-run": true, "--run": true, "-skip": true, "--skip": true,
		"-bench": true, "--bench": true, "-fuzz": true, "--fuzz": true,
		"-tags": true, "--tags": true, "-timeout": true, "-count": true,
		"-parallel": true, "-cpu": true,
	}
)

func extractVerificationTargets(verification string, allowWholeRef bool) []verificationTarget {
	if strings.TrimSpace(verification) == "" {
		return nil
	}
	if allowWholeRef {
		if target, ok := parseWholeTestRefTarget(verification); ok {
			return []verificationTarget{target}
		}
	}
	expanded := verificationMarkdownRef.ReplaceAllString(verification, " $1 ")

	var targets []verificationTarget
	seen := make(map[verificationTarget]bool)
	skipNext := false
	for pos := 0; pos < len(expanded); {
		raw, nextPos := nextVerificationToken(expanded, pos, skipNext)
		pos = nextPos
		if raw == "" {
			continue
		}
		if skipNext {
			skipNext = false
			continue
		}
		tok := trimVerificationToken(raw)
		if tok == "" {
			continue
		}
		if verificationSkipArgFlags[strings.ToLower(tok)] {
			skipNext = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		for part := range strings.SplitSeq(raw, ",") {
			sub := trimVerificationToken(strings.TrimSpace(part))
			candidate, ok := normalizeVerificationTarget(sub)
			if !ok || seen[candidate] {
				continue
			}
			seen[candidate] = true
			targets = append(targets, candidate)
		}
	}
	return targets
}

// nextVerificationToken reads the next whitespace/semicolon-delimited argument.
// Quotes preserve internal whitespace for flag arguments (such as -run "a, b" or -run="a, b").
func nextVerificationToken(s string, pos int, isFlagValue bool) (string, int) {
	for pos < len(s) {
		r, size := utf8.DecodeRuneInString(s[pos:])
		if !unicode.IsSpace(r) && r != ';' {
			break
		}
		pos += size
	}
	if pos >= len(s) {
		return "", pos
	}
	start := pos
	if isFlagValue && (s[pos] == '"' || s[pos] == '\'') {
		if end, ok := findClosingQuotePos(s, pos+1, s[pos]); ok {
			pos = end + 1
		}
	}
	for pos < len(s) {
		ch := s[pos]
		if (ch == '"' || ch == '\'') && pos > start && s[pos-1] == '=' && looksLikeFlagPrefix(s[start:pos]) {
			if end, ok := findClosingQuotePos(s, pos+1, ch); ok {
				pos = end + 1
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[pos:])
		if unicode.IsSpace(r) || r == ';' {
			break
		}
		pos += size
	}
	return s[start:pos], pos
}

func looksLikeFlagPrefix(prefix string) bool {
	trimmed := strings.TrimLeft(prefix, "`\"'()[]<>")
	return strings.HasPrefix(trimmed, "-")
}

func findClosingQuotePos(s string, start int, quote byte) (int, bool) {
	for i := start; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' {
			return 0, false
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == quote {
			return i, true
		}
	}
	return 0, false
}

func parseWholeTestRefTarget(raw string) (verificationTarget, bool) {
	s := normalizeInvariantTestRef(raw)
	if strings.Count(s, "#") != 1 || strings.Contains(s, "`") {
		return verificationTarget{}, false
	}
	before, after, _ := strings.Cut(s, "#")
	if strings.ContainsAny(before, " \t\n\r,;") {
		return verificationTarget{}, false
	}
	sym := strings.TrimSpace(after)
	if sym == "" {
		return verificationTarget{}, false
	}
	p, ok := normalizeVerificationPath(trimVerificationToken(before), true)
	if !ok || strings.EqualFold(path.Ext(p), ".go") {
		return verificationTarget{}, false
	}
	return verificationTarget{Path: p, Symbol: sym}, true
}

func hasVerificationSymbol(relPath, content, symbol string) bool {
	if strings.EqualFold(path.Ext(relPath), ".go") {
		return hasGoVerificationSymbol(relPath, content, symbol)
	}
	if langast.DetectByPath(relPath) != langast.LangUnknown {
		src := []byte(content)
		if langast.IsTestPath(relPath) {
			if ok, err := langast.HasTest(relPath, src, symbol); err == nil && ok {
				return true
			}
		}
		if ok, err := langast.HasSymbol(relPath, src, symbol); err == nil && ok {
			return true
		}
		return false
	}
	return strings.Contains(content, symbol)
}

func hasGoVerificationSymbol(relPath, content, symbol string) bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, content, parser.SkipObjectResolution)
	if err != nil || file == nil {
		return false
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil || fn.Body == nil {
			continue
		}
		if fn.Name.Name == symbol {
			return true
		}
		if recv := goFuncReceiverTypeName(fn.Recv); recv != "" && recv+"."+fn.Name.Name == symbol {
			return true
		}
	}
	return false
}

func goFuncReceiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func isUnsafeInvariantPath(rawPath string) bool {
	if rawPath == "" || strings.HasPrefix(rawPath, "/") {
		return true
	}
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func trimVerificationToken(tok string) string {
	for {
		prev := tok
		tok = strings.Trim(tok, "`\"'()[]<>")
		if tok != ".." && !strings.HasSuffix(tok, "...") {
			tok = strings.TrimRight(tok, ".:!?")
		} else {
			tok = strings.TrimRight(tok, ":!?")
		}
		if tok == prev {
			return tok
		}
	}
}

func normalizeVerificationTarget(tok string) (verificationTarget, bool) {
	if tok == "" || strings.HasPrefix(tok, "-") || isVerificationURL(tok) {
		return verificationTarget{}, false
	}
	pathPart, sym, _ := strings.Cut(tok, "#")
	sym = strings.TrimSpace(sym)
	normPath, ok := normalizeVerificationPath(pathPart, sym != "")
	if !ok {
		return verificationTarget{}, false
	}
	return verificationTarget{Path: normPath, Symbol: sym}, true
}

func normalizeVerificationPath(tok string, hasSymbol bool) (string, bool) {
	if tok == "" || strings.HasPrefix(tok, "-") || isVerificationURL(tok) {
		return "", false
	}
	tok, ok := stripLineColSuffix(tok)
	if !ok || tok == "" || tok == "." || tok == "./" || tok == "./..." || tok == "..." {
		return "", false
	}
	isGoPkg := false
	if strings.HasSuffix(tok, "/...") {
		tok = strings.TrimSuffix(tok, "/...")
		isGoPkg = true
		if tok == "" || tok == "." {
			return "", false
		}
	}
	if strings.ContainsAny(tok, "*?{}[]<>|\"'$=\\") || strings.Contains(tok, "...") {
		return "", false
	}
	if hasParentTraversal(tok) {
		return tok, true
	}
	if strings.HasPrefix(tok, "/") {
		if hasVerificationFileExt(tok) || hasVerificationAbsPrefix(tok) {
			return tok, true
		}
		return "", false
	}
	hadDotSlash := false
	for strings.HasPrefix(tok, "./") {
		tok = strings.TrimPrefix(tok, "./")
		hadDotSlash = true
	}
	tok = strings.TrimSuffix(tok, "/")
	if tok == "" || tok == "." {
		return "", false
	}
	if hadDotSlash || isGoPkg {
		if isRelativePathLike(tok) {
			return tok, true
		}
		return "", false
	}
	if !hasVerificationRepoPrefix(tok) && isGoTestNameToken(tok) {
		return "", false
	}
	if hasVerificationRepoPrefix(tok) {
		return tok, true
	}
	if (strings.Contains(tok, "/") || hasSymbol) && hasVerificationFileExt(tok) {
		return tok, true
	}
	return "", false
}

func isRelativePathLike(tok string) bool {
	if tok == "" || tok == "." || strings.Contains(tok, "//") {
		return false
	}
	hasAlphaNum := false
	for _, r := range tok {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
			break
		}
	}
	return hasAlphaNum
}

func isVerificationURL(tok string) bool {
	lower := strings.ToLower(tok)
	return strings.Contains(tok, "://") ||
		strings.HasPrefix(lower, "http:") ||
		strings.HasPrefix(lower, "https:") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "file:")
}

func stripLineColSuffix(tok string) (string, bool) {
	idx := strings.IndexByte(tok, ':')
	if idx < 0 {
		return tok, true
	}
	suffix := tok[idx+1:]
	if suffix == "" {
		return tok[:idx], true
	}
	parts := strings.Split(suffix, ":")
	if len(parts) > 2 {
		return "", false
	}
	for _, p := range parts {
		if p == "" || !isAllDigits(p) {
			return "", false
		}
	}
	return tok[:idx], true
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func hasParentTraversal(tok string) bool {
	for _, seg := range strings.Split(tok, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasVerificationRepoPrefix(tok string) bool {
	for _, prefix := range verificationRepoPrefixes {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func hasVerificationAbsPrefix(tok string) bool {
	for _, prefix := range verificationAbsPrefixes {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func hasVerificationFileExt(tok string) bool {
	ext := strings.ToLower(path.Ext(tok))
	return verificationFileExts[ext]
}

func isGoTestNameToken(tok string) bool {
	for _, prefix := range []string{"Test", "Fuzz", "Benchmark", "Example"} {
		if rest, ok := strings.CutPrefix(tok, prefix); ok && rest != "" {
			r := rune(rest[0])
			if r >= 'A' && r <= 'Z' {
				return true
			}
		}
	}
	return false
}

type specMarkdownSource struct {
	bytes  []byte
	starts []int
}

func parseSpecMarkdown(body string) (mdast.Node, specMarkdownSource) {
	norm := strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r")
	src := specMarkdownSource{bytes: []byte(norm), starts: []int{0}}
	for i := 0; i < len(norm); i++ {
		if norm[i] == '\n' {
			src.starts = append(src.starts, i+1)
		}
	}
	return markdownASTParser.Parse(text.NewReader(src.bytes)), src
}

func (s specMarkdownSource) heading(node *mdast.Heading) markdownHeadingAST {
	return buildHeadingAST(s.bytes, s.starts, node)
}

func (s specMarkdownSource) line(seg text.Segment) indexedLine {
	return indexedLine{
		lineNo: lineIndexAtOffset(s.starts, seg.Start) + 1,
		text:   strings.TrimSpace(string(seg.Value(s.bytes))),
	}
}

// Only the opening paragraph of a direct list item can declare a directive.
// Goldmark represents tight-list paragraphs as TextBlock nodes.
func listItemParagraph(item mdast.Node) mdast.Node {
	n := item.FirstChild()
	switch n.(type) {
	case *mdast.Paragraph, *mdast.TextBlock:
		if n.Lines().Len() > 0 {
			return n
		}
	}
	return nil
}

func cutInvariantDirective(line, key string) (string, bool) {
	for _, prefix := range []string{key + ":", "**" + key + "**:", "**" + key + ":**"} {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

// fenceTracker is used by the standalone EARS linter and drift helpers.
type fenceTracker struct {
	inFence  bool
	fenceCh  byte
	fenceLen int
}

func (f *fenceTracker) step(trimmed string) bool {
	if f.inFence {
		if isFenceClose(trimmed, f.fenceCh, f.fenceLen) {
			f.inFence = false
			f.fenceCh = 0
			f.fenceLen = 0
		}
		return true
	}
	if ch, n, ok := parseFenceOpen(trimmed); ok {
		f.inFence = true
		f.fenceCh = ch
		f.fenceLen = n
		return true
	}
	return false
}

package langast

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

const (
	DefaultRepoMapBudget = 8192
	defaultRefsLimit     = 200
)

var identNodeTypes = map[string]bool{
	"identifier": true, "type_identifier": true, "field_identifier": true, "property_identifier": true,
	"shorthand_property_identifier": true, "shorthand_property_identifier_pattern": true,
	"simple_identifier": true, "jsx_identifier": true,
}

type RepoMapOptions struct {
	Dir               string
	Budget, MaxFiles  int
	IncludeTests      bool
	ComponentResolver func(relPath string) string
}
type FileMapEntry struct {
	Path        string   `json:"path"`
	Language    Language `json:"language"`
	Package     string   `json:"package,omitempty"`
	Component   string   `json:"component,omitempty"`
	Lines       int      `json:"lines"`
	Centrality  int      `json:"centrality"`
	Imports     []string `json:"imports,omitempty"`
	Annotations []string `json:"annotations,omitempty"`
	Symbols     []string `json:"symbols,omitempty"`
}
type RepoMap struct {
	Coverage      Coverage            `json:"coverage"`
	Root          string              `json:"root"`
	Dir           string              `json:"dir,omitempty"`
	Budget        int                 `json:"budget"`
	UsedBytes     int                 `json:"used_bytes"`
	TotalFiles    int                 `json:"total_files"`
	IncludedFiles int                 `json:"included_files"`
	Truncated     bool                `json:"truncated,omitempty"`
	Languages     map[string]int      `json:"languages"`
	ByComponent   map[string][]string `json:"by_component,omitempty"`
	Files         []FileMapEntry      `json:"files"`
	Text          string              `json:"text"`
}
type SymbolRef struct {
	Path     string   `json:"path"`
	Language Language `json:"language"`
	Line     int      `json:"line"`
	Column   int      `json:"column"`
	Kind     string   `json:"kind"`
	Snippet  string   `json:"snippet"`
}
type RefsReport struct {
	Coverage    Coverage    `json:"coverage"`
	Symbol      string      `json:"symbol"`
	Definitions []SymbolRef `json:"definitions"`
	References  []SymbolRef `json:"references"`
	Total       int         `json:"total"`
	Truncated   bool        `json:"truncated,omitempty"`
	Files       []string    `json:"files"`
}
type identToken struct {
	name, receiver string
	line, col      int
	selector       bool // The preceding identifier is the left side of this selector.
	declaration    bool // The parser identified this as a declaration name.
	claimed        bool // Paired with an outline entry in this query.
	imported       bool
}

// BuildRepoMap walks source files under root (optionally scoped to opts.Dir), outlines symbols,
// ranks files by reference/import centrality, groups by C4 component, and fits output within opts.Budget.
func BuildRepoMap(root string, opts RepoMapOptions) (RepoMap, error) {
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return RepoMap{}, err
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = DefaultRepoMapBudget
	}
	files, coverage, err := scanRepoFiles(absRoot, opts.Dir, opts.IncludeTests, opts.MaxFiles)
	if err != nil {
		return RepoMap{}, err
	}
	langs, centrality, entries := make(map[string]int), computeCentrality(files), make([]FileMapEntry, 0, len(files))
	for _, f := range files {
		langs[string(f.outline.Language)]++
		comp := ""
		if opts.ComponentResolver != nil {
			comp = strings.TrimSpace(opts.ComponentResolver(f.rel))
		}
		entries = append(entries, FileMapEntry{Path: f.rel, Language: f.outline.Language, Package: f.outline.Package, Component: comp, Lines: f.outline.Lines, Centrality: centrality[f.rel], Imports: f.outline.Imports, Annotations: f.outline.Annotations, Symbols: compactFileSymbols(f.outline.Symbols)})
	}
	slices.SortFunc(entries, func(a, b FileMapEntry) int {
		if d := b.Centrality - a.Centrality; d != 0 {
			return d
		}
		if d := len(b.Annotations) - len(a.Annotations); d != 0 {
			return d
		}
		if d := len(b.Symbols) - len(a.Symbols); d != 0 {
			return d
		}
		return strings.Compare(a.Path, b.Path)
	})
	included, byComp, text, truncated := renderBudgetedRepoMap(entries, budget)
	coverage.classify(coverage.IndexedFiles > coverage.PartialParses)
	coverage.OutputTruncated = truncated
	return RepoMap{Coverage: coverage, Root: filepath.ToSlash(absRoot), Dir: filepath.ToSlash(strings.TrimSpace(opts.Dir)), Budget: budget, UsedBytes: len(text), TotalFiles: len(files), IncludedFiles: len(included), Truncated: truncated, Languages: langs, ByComponent: byComp, Files: included, Text: text}, nil
}

// FindRefs locates AST definitions and references of symbol (bare or Type.Method / Type::fn) under root.
func FindRefs(root, symbol, subDir string, limit int) (RefsReport, error) {
	target := strings.TrimSpace(symbol)
	if target == "" {
		return RefsReport{}, fmt.Errorf("укажите имя символа для поиска ссылок")
	}
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return RefsReport{}, err
	}
	if limit <= 0 {
		limit = defaultRefsLimit
	}
	files, coverage, err := scanRepoFiles(absRoot, subDir, true, 0)
	if err != nil {
		return RefsReport{}, err
	}
	normTarget := strings.ReplaceAll(target, "::", ".")
	parts := strings.Split(normTarget, ".")
	bare, qualifier := parts[len(parts)-1], parts[:len(parts)-1]
	report := RefsReport{Coverage: coverage, Symbol: target, Definitions: []SymbolRef{}, References: []SymbolRef{}, Files: []string{}}
	found := false
	for _, f := range files {
		// Pair all declarations of the same name in source order before filtering
		// by owner. Multiple classes can declare a method on the same line.
		defs := declarationsNamed(f.outline.Symbols, bare)
		if _, ok := f.idents[bare]; !ok && len(defs) == 0 {
			continue
		}
		tokens, _ := scanIdentifiersCached(f.outline.Language, f.src)
		lines := bytes.Split(f.src, []byte{'\n'})
		ref := func(tok identToken, kind string) SymbolRef {
			return SymbolRef{Path: f.rel, Language: f.outline.Language, Line: tok.line, Column: tok.col,
				Kind: kind, Snippet: referenceSnippet(lines, tok)}
		}
		before := report.Total
		firstDef := len(report.Definitions)
		for _, def := range defs {
			tok := declarationToken(tokens, def, f.outline.Language)
			if len(qualifier) != 0 && def.Qualified != normTarget {
				continue
			}
			report.Definitions = append(report.Definitions, ref(tok, "definition"))
			report.Total++
		}
		// Go groups methods under their types, which may reorder declarations.
		slices.SortFunc(report.Definitions[firstDef:], func(a, b SymbolRef) int {
			if a.Line != b.Line {
				return a.Line - b.Line
			}
			return a.Column - b.Column
		})
		for i, tok := range tokens {
			if tok.name != bare || tok.claimed || tok.declaration || !matchesReceiver(tokens, i, qualifier) {
				continue
			}
			report.Total++
			if len(report.References) >= limit {
				report.Truncated = true
				continue
			}
			kind := "reference"
			if tok.imported {
				kind = "import"
			}
			report.References = append(report.References, ref(tok, kind))
		}
		if report.Total > before {
			found = found || !f.outline.parseIncomplete
			report.Files = append(report.Files, f.rel)
		}
	}
	report.Coverage.classify(found)
	report.Coverage.OutputTruncated = report.Truncated
	return report, nil
}

// Keep the occurrence visible even when the start of the line is a long comment.
func referenceSnippet(lines [][]byte, tok identToken) string {
	if tok.line < 1 || tok.line > len(lines) {
		return ""
	}
	line := lines[tok.line-1]
	const width = 140
	if start := tok.col - 1; start+len(tok.name) > width-3 && start < len(line) {
		line = line[max(0, start-width/3):]
	}
	return strings.ToValidUTF8(compactOneLine(string(line), width), "")
}

func computeCentrality(files []parsedRepoFile) map[string]int {
	symOwners, stemOwners := make(map[string][]string), make(map[string][]string)
	for _, f := range files {
		for _, name := range exportedOrTopSymbols(f.outline.Symbols) {
			if len(name) >= 3 {
				symOwners[name] = append(symOwners[name], f.rel)
			}
		}
		if stem := meaningfulStem(f.rel); stem != "" {
			stemOwners[stem] = append(stemOwners[stem], f.rel)
		}
	}
	scores := make(map[string]int, len(files))
	for _, f := range files {
		seen := make(map[string]struct{})
		addOwners := func(owners []string) {
			for _, owner := range owners {
				if owner != f.rel {
					seen[owner] = struct{}{}
				}
			}
		}
		for id := range f.idents {
			addOwners(symOwners[id])
		}
		for _, imp := range f.outline.Imports {
			addOwners(stemOwners[path.Base(strings.ReplaceAll(imp, ".", "/"))])
		}
		for owner := range seen {
			scores[owner]++
		}
	}
	return scores
}

func renderBudgetedRepoMap(entries []FileMapEntry, budget int) ([]FileMapEntry, map[string][]string, string, bool) {
	var b strings.Builder
	included, byComp, truncated := make([]FileMapEntry, 0, len(entries)), make(map[string][]string), false
	for _, e := range entries {
		var item strings.Builder
		compTag, annTag := "", ""
		if e.Component != "" {
			compTag = " c4=" + e.Component
		}
		if len(e.Annotations) > 0 {
			annTag = " " + strings.Join(e.Annotations, " ")
		}
		if b.Len() > 0 {
			item.WriteByte('\n')
		}
		fmt.Fprintf(&item, "%s (%s%s, refs=%d)%s", e.Path, e.Language, compTag, e.Centrality, annTag)
		limit := min(8, len(e.Symbols))
		for _, s := range e.Symbols[:limit] {
			fmt.Fprintf(&item, "\n  %s", s)
		}
		if len(e.Symbols) > limit {
			fmt.Fprintf(&item, "\n  ... +%d symbols", len(e.Symbols)-limit)
		}
		block := item.String()
		if b.Len()+len(block) > budget {
			truncated = true
			break
		}
		b.WriteString(block)
		included = append(included, e)
		if e.Component != "" {
			byComp[e.Component] = append(byComp[e.Component], e.Path)
		}
	}
	if len(byComp) == 0 {
		byComp = nil
	}
	for k := range byComp {
		slices.Sort(byComp[k])
	}
	return included, byComp, b.String(), truncated
}

func compactFileSymbols(syms []SymbolOutline) []string {
	var out []string
	fmtLine := func(indent string, s SymbolOutline, name string) string {
		if len(s.Annotations) > 0 {
			return fmt.Sprintf("%sL%d-L%d %s %s [%s]", indent, s.StartLine, s.EndLine, s.Kind, name, strings.Join(s.Annotations, " "))
		}
		return fmt.Sprintf("%sL%d-L%d %s %s", indent, s.StartLine, s.EndLine, s.Kind, name)
	}
	for _, s := range syms {
		out = append(out, fmtLine("", s, s.Name))
		for _, ch := range s.Children {
			if ch.Exported || len(ch.Annotations) > 0 {
				out = append(out, fmtLine("  ", ch, ch.Qualified))
			}
		}
	}
	return out
}

func exportedOrTopSymbols(syms []SymbolOutline) []string {
	var out []string
	for _, s := range syms {
		if s.Name != "" && (s.Exported || s.Kind == "class" || s.Kind == "interface" || s.Kind == "record" || s.Kind == "struct" || s.Kind == "enum") {
			out = append(out, s.Name)
		}
	}
	return dedupeSortedStrings(out)
}

func matchesReceiver(tokens []identToken, i int, qualifier []string) bool {
	if len(qualifier) == 0 {
		return true
	}
	if receiver := tokens[i].receiver; receiver != "" {
		return len(qualifier) == 1 && receiver == qualifier[0]
	}
	// Follow only adjacent selector operands. Avoid storing every prefix of
	// a long chain in the identifier cache.
	for j := len(qualifier) - 1; j >= 0; j-- {
		if i == 0 || !tokens[i].selector || tokens[i-1].name != qualifier[j] {
			return false
		}
		i--
	}
	return !tokens[i].selector
}

func scanIdentifiersCached(lang Language, src []byte) ([]identToken, bool) {
	cache := DefaultBlobCache()
	var key BlobCacheKey
	if cache != nil {
		key = NewBlobCacheKey(lang, "idents", src)
		if cached, hit := cache.getIdents(key); hit {
			return cached, true
		}
	}
	all, ok := scanAllIdentifiers(lang, src)
	if !ok {
		return nil, false
	}
	if cache != nil {
		cache.putIdents(key, all)
	}
	return all, true
}

func scanAllIdentifiers(lang Language, src []byte) ([]identToken, bool) {
	if lang == LangGo {
		return scanGoIdentifiers(src)
	}
	tree, grammar, err := parseTolerant(lang, src)
	if err != nil {
		return nil, false
	}
	defer tree.Release()

	var out []identToken
	var lastEnd uint32
	var walk func(*gotreesitter.Node, bool)
	walk = func(n *gotreesitter.Node, imported bool) {
		kind := n.Type(grammar)
		switch kind {
		case "import_statement", "import_from_statement", "import_declaration", "import_header", "use_declaration":
			imported = true
		}
		if n.NamedChildCount() == 0 {
			if !identNodeTypes[kind] || n.StartByte() == n.EndByte() {
				return
			}
			pt := n.StartPoint()
			tok := identToken{name: n.Text(src), line: int(pt.Row) + 1, col: int(pt.Column) + 1, imported: imported}
			tok.declaration = isDeclarationName(n, grammar)
			tok.selector = len(out) > 0 && lastEnd <= n.StartByte() && isSelectorGap(src[lastEnd:n.StartByte()])
			out = append(out, tok)
			lastEnd = n.EndByte()
			return
		}
		eachChild(n, func(ch *gotreesitter.Node) { walk(ch, imported) })
	}
	walk(tree.RootNode(), false)
	return out, true
}

func isDeclarationName(n *gotreesitter.Node, grammar *gotreesitter.Language) bool {
	parent := n.Parent()
	if parent == nil {
		return false
	}
	kind := parent.Type(grammar)
	if !strings.HasSuffix(kind, "_declaration") && !strings.HasSuffix(kind, "_definition") &&
		!strings.HasSuffix(kind, "_item") && kind != "variable_declarator" {
		return false
	}
	return parent.ChildByFieldName("name", grammar) == n
}

func isSelectorGap(gap []byte) bool {
	separator := false
	for gap = bytes.TrimSpace(gap); len(gap) > 0; gap = bytes.TrimSpace(gap) {
		switch {
		case bytes.HasPrefix(gap, []byte("/*")):
			_, gap, _ = bytes.Cut(gap[2:], []byte("*/"))
		case bytes.HasPrefix(gap, []byte("//")):
			_, gap, _ = bytes.Cut(gap, []byte("\n"))
		case !separator && bytes.HasPrefix(gap, []byte(".")):
			separator, gap = true, gap[1:]
		case !separator && (bytes.HasPrefix(gap, []byte("::")) || bytes.HasPrefix(gap, []byte("?."))):
			separator, gap = true, gap[2:]
		default:
			return false
		}
	}
	return separator
}

func scanGoIdentifiers(src []byte) ([]identToken, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		return nil, false
	}
	var out []identToken
	ast.PreorderStack(file, nil, func(node ast.Node, stack []ast.Node) bool {
		id, ok := node.(*ast.Ident)
		if !ok || id.Name == "." {
			return true
		}
		pos := fset.PositionFor(id.Pos(), false)
		tok := identToken{name: id.Name, line: pos.Line, col: pos.Column}
		switch parent := stack[len(stack)-1].(type) {
		case *ast.FuncDecl:
			tok.declaration = id == parent.Name
			tok.receiver = goReceiverTypeName(parent.Recv)
		case *ast.TypeSpec:
			tok.declaration = id == parent.Name
		case *ast.ImportSpec:
			tok.imported = true
		case *ast.SelectorExpr:
			if id == parent.Sel {
				tok.receiver = goReceiverBinding(parent.X, file.Scope)
				switch base := ast.Unparen(parent.X).(type) {
				case *ast.Ident:
					tok.selector = base.Obj == nil || tok.receiver != ""
				case *ast.SelectorExpr:
					tok.selector = true
				}
			}
		}
		out = append(out, tok)
		return true
	})
	return out, true
}

func bareSymbolName(sym string) string {
	s := strings.ReplaceAll(sym, "::", ".")
	return s[strings.LastIndexByte(s, '.')+1:]
}
func meaningfulStem(rel string) string {
	if stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel)); len(stem) >= 3 && stem != "index" && stem != "main" {
		return stem
	}
	return ""
}

func declarationsNamed(syms []SymbolOutline, bare string) []SymbolOutline {
	var defs []SymbolOutline
	var walk func([]SymbolOutline)
	walk = func(list []SymbolOutline) {
		for _, s := range list {
			if s.Name == bare {
				defs = append(defs, s)
			}
			walk(s.Children)
		}
	}
	walk(syms)
	return defs
}

// Impact only needs to know which files declare the target.
func findOutlineDefLines(syms []SymbolOutline, _ []byte, normTarget, bare string) map[int]bool {
	lines := make(map[int]bool)
	for _, def := range declarationsNamed(syms, bare) {
		if normTarget == bare || def.Qualified == normTarget {
			lines[def.StartLine] = true
		}
	}
	return lines
}

func declarationToken(tokens []identToken, def SymbolOutline, lang Language) identToken {
	start, _ := slices.BinarySearchFunc(tokens, def.StartLine, func(tok identToken, line int) int {
		return tok.line - line
	})
	first := -1
	for i := start; i < len(tokens) && tokens[i].line <= def.EndLine; i++ {
		tok := tokens[i]
		if tok.name != def.Name || tok.claimed {
			continue
		}
		if tok.declaration && (lang != LangGo || qualifyPrefix(tok.receiver, tok.name) == def.Qualified) {
			tokens[i].claimed = true
			return tok
		}
		if first < 0 && !tok.declaration {
			first = i
		}
	}
	// Some grammars omit a name field. Use the first matching identifier in the outline range.
	if first >= 0 {
		tokens[first].claimed = true
		return tokens[first]
	}
	return identToken{name: def.Name, line: def.StartLine, col: 1}
}

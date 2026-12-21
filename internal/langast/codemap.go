package langast

import (
	"fmt"
	"go/scanner"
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
	name      string
	line, col int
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
	bare, normTarget := bareSymbolName(target), strings.ReplaceAll(target, "::", ".")
	report := RefsReport{Coverage: coverage, Symbol: target, Definitions: []SymbolRef{}, References: []SymbolRef{}, Files: []string{}}
	found := false
	fileSet := make(map[string]struct{})
	for _, f := range files {
		defLines := findOutlineDefLines(f.outline.Symbols, f.src, normTarget, bare)
		for _, line := range sortedKeys(defLines) {
			report.Total++
			report.Definitions = append(report.Definitions, SymbolRef{Path: f.rel, Language: f.outline.Language, Line: line, Column: 1, Kind: "definition", Snippet: lineSnippet(f.src, line)})
			found = found || !f.outline.parseIncomplete
			fileSet[f.rel] = struct{}{}
		}
		if _, ok := f.idents[bare]; !ok {
			continue
		}
		for _, tok := range scanIdentifiers(f.outline.Language, f.src, bare) {
			if defLines[tok.line] {
				continue
			}
			snip, kind := lineSnippet(f.src, tok.line), "reference"
			if isImportLine(f.outline.Language, snip) {
				kind = "import"
			}
			if target != bare && kind != "import" && !strings.Contains(snip, target) && !strings.Contains(snip, normTarget) && !strings.Contains(snip, "."+bare) && !strings.Contains(snip, "::"+bare) {
				continue
			}
			report.Total++
			found = found || !f.outline.parseIncomplete
			fileSet[f.rel] = struct{}{}
			if len(report.References) >= limit {
				report.Truncated = true
				continue
			}
			report.References = append(report.References, SymbolRef{Path: f.rel, Language: f.outline.Language, Line: tok.line, Column: tok.col, Kind: kind, Snippet: snip})
		}
	}
	report.Files = sortedKeys(fileSet)
	report.Coverage.classify(found)
	report.Coverage.OutputTruncated = report.Truncated
	return report, nil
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
		fmt.Fprintf(&item, "%s (%s%s, refs=%d)%s\n", e.Path, e.Language, compTag, e.Centrality, annTag)
		limit := min(8, len(e.Symbols))
		for _, s := range e.Symbols[:limit] {
			fmt.Fprintf(&item, "  %s\n", s)
		}
		if len(e.Symbols) > limit {
			fmt.Fprintf(&item, "  ... +%d symbols\n", len(e.Symbols)-limit)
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
	return included, byComp, strings.TrimRight(b.String(), "\n"), truncated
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

func scanIdentifiers(lang Language, src []byte, filter string) []identToken {
	all, ok := scanIdentifiersCached(lang, src)
	if !ok {
		return nil
	}
	if filter == "" {
		return all
	}
	var out []identToken
	for _, tok := range all {
		if tok.name == filter {
			out = append(out, tok)
		}
	}
	return out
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
		fset := token.NewFileSet()
		var sc scanner.Scanner
		sc.Init(fset.AddFile("", fset.Base(), len(src)), src, nil, 0)
		var out []identToken
		for {
			pos, tok, lit := sc.Scan()
			if tok == token.EOF {
				return out, true
			}
			if tok == token.IDENT {
				p := fset.Position(pos)
				out = append(out, identToken{name: lit, line: p.Line, col: p.Column})
			}
		}
	}
	tree, grammar, err := parseTolerant(lang, src)
	if err != nil {
		return nil, false
	}
	defer tree.Release()

	var out []identToken
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		if n.NamedChildCount() == 0 {
			if identNodeTypes[n.Type(grammar)] {
				if txt := strings.TrimSpace(n.Text(src)); txt != "" {
					pt := n.StartPoint()
					out = append(out, identToken{name: txt, line: int(pt.Row) + 1, col: int(pt.Column) + 1})
				}
			}
			return
		}
		eachChild(n, walk)
	}
	walk(tree.RootNode())
	return out, true
}

func bareSymbolName(sym string) string {
	s := strings.ReplaceAll(sym, "::", ".")
	return s[strings.LastIndexByte(s, '.')+1:]
}
func isImportLine(lang Language, snippet string) bool {
	tr := strings.TrimSpace(snippet)
	return (lang == LangRust && strings.HasPrefix(tr, "use ")) || strings.HasPrefix(tr, "import ") || strings.HasPrefix(tr, "import(") || (lang == LangPython && strings.HasPrefix(tr, "from "))
}
func meaningfulStem(rel string) string {
	if stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel)); len(stem) >= 3 && stem != "index" && stem != "main" {
		return stem
	}
	return ""
}

func findOutlineDefLines(syms []SymbolOutline, src []byte, normTarget, bare string) map[int]bool {
	lines := make(map[int]bool)
	var walk func([]SymbolOutline)
	walk = func(list []SymbolOutline) {
		for _, s := range list {
			if s.Qualified == normTarget || (normTarget == bare && s.Name == bare) {
				defLine := s.StartLine
				if len(s.Annotations) > 0 && len(src) > 0 {
					for ln := s.StartLine; ln <= min(s.EndLine, s.StartLine+len(s.Annotations)+4); ln++ {
						if strings.Contains(lineSnippet(src, ln), s.Name) {
							defLine = ln
							break
						}
					}
				}
				lines[defLine] = true
			}
			walk(s.Children)
		}
	}
	walk(syms)
	return lines
}

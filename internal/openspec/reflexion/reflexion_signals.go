package reflexion

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

func (c *reflexionCollector) analyzeGoFile(rel, fromComp string) {
	data, err := fs.ReadFile(c.fsys, rel)
	if err != nil {
		c.gap(fromComp, rel, "read_error")
		return
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), rel, data, parser.SkipObjectResolution|parser.ParseComments)
	if err != nil {
		c.gap(fromComp, rel, "parse_error")
		return
	}
	c.instrumentedComps[fromComp] = true
	var hasEmbed bool
	ctx := goHTTPContext{
		httpAlias:  "http",
		chiAlias:   "chi",
		humaAlias:  "huma",
		sseAliases: make(map[string]bool),
	}
	modPrefix := ""
	if c.goModule != "" {
		modPrefix = c.goModule + "/"
	}
	for _, imp := range parsed.Imports {
		impPath, uerr := strconv.Unquote(imp.Path.Value)
		if uerr != nil {
			continue
		}
		alias := ""
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		switch {
		case impPath == "embed":
			hasEmbed = true
		case impPath == "net/http":
			ctx.hasNetHTTP, ctx.hasRouterPkg = true, true
			if alias != "" && alias != "_" && alias != "." {
				ctx.httpAlias = alias
			}
		case strings.HasSuffix(impPath, "/chi/v5") || strings.HasSuffix(impPath, "/chi"):
			ctx.hasChi, ctx.hasRouterPkg = true, true
			if alias != "" && alias != "_" && alias != "." {
				ctx.chiAlias = alias
			}
		case strings.HasSuffix(impPath, "/huma/v2") || strings.Contains(impPath, "/huma/v2/"):
			ctx.hasHuma, ctx.hasRouterPkg = true, true
			if strings.HasSuffix(impPath, "/huma/v2") && alias != "" && alias != "_" && alias != "." {
				ctx.humaAlias = alias
			}
		case strings.Contains(strings.ToLower(impPath), "sse"):
			if alias != "" && alias != "_" && alias != "." {
				ctx.sseAliases[alias] = true
			} else {
				base := path.Base(impPath)
				ctx.sseAliases[base] = true
				ctx.sseAliases[strings.TrimPrefix(base, "go-")] = true
			}
		}
		if modPrefix != "" && strings.HasPrefix(impPath, modPrefix) {
			targetRel := strings.TrimPrefix(impPath, modPrefix)
			if toComp := MatchComponentPrefix(c.prefixes, targetRel); toComp != "" && toComp != fromComp {
				c.record(fromComp, toComp, "go_import", rel+" -> "+targetRel)
				c.checkGoInternalLeak(rel, fromComp, targetRel, toComp)
			}
		}
	}

	mayHaveRoutes := ctx.hasRouterPkg || hasRouteBytes(data)
	if hasEmbed {
		c.extractGoEmbeds(rel, fromComp, parsed)
	}
	if mayHaveRoutes {
		c.extractGoHTTPRoutes(rel, fromComp, parsed, ctx)
	}
}

func hasRouteBytes(data []byte) bool {
	return bytes.Contains(data, []byte("/api/")) ||
		bytes.Contains(data, []byte("/mcp")) ||
		bytes.Contains(data, []byte("/files/")) ||
		bytes.Contains(data, []byte("text/event-stream"))
}

// extractGoEmbeds extracts //go:embed directives attached strictly to package-level
// var declarations (ast.GenDecl with token.VAR: decl.Doc or ValueSpec.Doc).
func (c *reflexionCollector) extractGoEmbeds(rel, fromComp string, file *ast.File) {
	baseDir := path.Dir(rel)
	processGroup := func(cg *ast.CommentGroup) {
		if cg == nil {
			return
		}
		for _, comment := range cg.List {
			for _, pat := range parseGoEmbedPatterns(comment.Text) {
				pat = strings.TrimPrefix(pat, "all:")
				if pat == "" || strings.HasPrefix(pat, "/") || strings.Contains(pat, "..") {
					continue
				}
				globPat := pat
				if baseDir != "" && baseDir != "." {
					globPat = path.Join(baseDir, pat)
				}
				matches, err := fs.Glob(c.fsys, globPat)
				if err != nil {
					continue
				}
				for _, match := range matches {
					c.recordEmbedMatch(match, rel, fromComp)
				}
			}
		}
	}

	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR || len(gd.Specs) == 0 {
			continue
		}
		processGroup(gd.Doc)
		for _, spec := range gd.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				processGroup(vs.Doc)
			}
		}
	}
}

func (c *reflexionCollector) recordEmbedMatch(match, rel, fromComp string) {
	cleanMatch := normalizeRelPath(match)
	if cleanMatch == "" {
		return
	}
	info, err := fs.Stat(c.fsys, cleanMatch)
	if err != nil {
		return
	}
	recordPath := func(embRel string) {
		embRel = normalizeRelPath(embRel)
		if embRel == "" {
			return
		}
		if toComp := MatchComponentPrefix(c.prefixes, embRel); toComp != "" && toComp != fromComp {
			c.record(fromComp, toComp, "go_embed", rel+" [embed] -> "+embRel)
		}
	}
	if !info.IsDir() {
		recordPath(cleanMatch)
		return
	}
	_ = fs.WalkDir(c.fsys, cleanMatch, func(cur string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			if name := d.Name(); name == ".git" || name == "node_modules" || name == ".worktrees" || name == "vendor" {
				return fs.SkipDir
			}
			return nil
		}
		recordPath(cur)
		return nil
	})
}

func parseGoEmbedPatterns(line string) []string {
	if !strings.HasPrefix(line, "//go:embed") || len(line) <= len("//go:embed") {
		return nil
	}
	if next := line[len("//go:embed")]; next != ' ' && next != '\t' {
		return nil
	}
	s := line[len("//go:embed"):]
	var patterns []string
	for i := 0; i < len(s); {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' || s[i] == '`' {
			quote, start := s[i], i
			i++
			for i < len(s) {
				if quote == '"' && s[i] == '\\' && i+1 < len(s) {
					i += 2
					continue
				}
				if s[i] == quote {
					i++
					break
				}
				i++
			}
			if unq, err := strconv.Unquote(s[start:i]); err == nil && unq != "" {
				patterns = append(patterns, unq)
			}
			continue
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		if tok := s[start:i]; tok != "" {
			patterns = append(patterns, tok)
		}
	}
	return patterns
}

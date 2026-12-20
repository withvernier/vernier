package reflexion

import (
	"bufio"
	"bytes"
	"io/fs"
	"path"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

func (c *reflexionCollector) indexRustFile(rel, fromComp string) {
	data, tree, grammar := c.parseSource(rel, fromComp, langast.LangRust)
	if tree == nil {
		return
	}
	defer tree.Release()
	srcRoot := c.registerRustCrateForFile(rel, fromComp)

	rec := rsFileRecord{rel: rel, comp: fromComp, srcRoot: srcRoot}
	walkRustUses(tree.RootNode(), grammar, data, &rec)
	c.rsFiles = append(c.rsFiles, rec)
}

func (c *reflexionCollector) registerRustCrateForFile(rel, comp string) string {
	if idx := strings.LastIndex(rel, "/src/"); idx >= 0 {
		crateDir := rel[:idx]
		if name := c.readCargoCrateName(path.Join(crateDir, "Cargo.toml")); name != "" {
			c.rsCrates[name] = comp
		} else if base := normalizeRustCrateName(path.Base(crateDir)); base != "" {
			c.rsCrates[base] = comp
		}
		return crateDir + "/src"
	}
	if strings.HasPrefix(rel, "src/") {
		if name := c.readCargoCrateName("Cargo.toml"); name != "" {
			c.rsCrates[name] = comp
		}
		return "src"
	}
	return path.Dir(rel)
}

func (c *reflexionCollector) readCargoCrateName(cargoRel string) string {
	data, err := fs.ReadFile(c.fsys, cargoRel)
	if err != nil {
		return ""
	}
	inPackage := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inPackage = line == "[package]"
			continue
		}
		if inPackage {
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "name" {
				if unq, ok := unquoteASTString(strings.TrimSpace(v)); ok {
					return normalizeRustCrateName(unq)
				}
			}
		}
	}
	return ""
}

func normalizeRustCrateName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "-", "_"))
	if isIdentToken(name) {
		return name
	}
	return ""
}

func walkRustUses(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, rec *rsFileRecord) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "line_comment", "block_comment":
		return
	case "use_declaration":
		if arg := node.ChildByFieldName("argument", lang); arg != nil {
			rec.usePaths = append(rec.usePaths, expandRustUseTree(arg, lang, src, "")...)
		}
		return
	case "mod_item":
		if node.ChildByFieldName("body", lang) == nil {
			if name := langast.FieldText(node, "name", lang, src); isIdentToken(name) {
				rec.extMods = append(rec.extMods, name)
			}
		}
	}
	for i := range node.NamedChildCount() {
		walkRustUses(node.NamedChild(i), lang, src, rec)
	}
}

func expandRustUseTree(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string) []string {
	if node == nil {
		return nil
	}
	join := func(seg string) string {
		seg = strings.TrimSpace(seg)
		if seg == "" || (seg == "self" && prefix != "") {
			return prefix
		}
		if prefix == "" {
			return seg
		}
		return prefix + "::" + seg
	}
	switch node.Type(lang) {
	case "identifier", "crate", "super", "self", "scoped_identifier":
		if full := join(node.Text(src)); full != "" {
			return []string{full}
		}
	case "use_as_clause":
		return expandRustUseTree(node.ChildByFieldName("path", lang), lang, src, prefix)
	case "use_wildcard":
		if p := node.ChildByFieldName("path", lang); p != nil {
			return expandRustUseTree(p, lang, src, prefix)
		}
		if prefix != "" {
			return []string{prefix}
		}
	case "scoped_use_list":
		nextPrefix := prefix
		if p := node.ChildByFieldName("path", lang); p != nil {
			nextPrefix = join(p.Text(src))
		}
		return expandRustUseTree(node.ChildByFieldName("list", lang), lang, src, nextPrefix)
	case "use_list":
		var out []string
		for i := range node.NamedChildCount() {
			out = append(out, expandRustUseTree(node.NamedChild(i), lang, src, prefix)...)
		}
		return out
	}
	return nil
}

func (c *reflexionCollector) resolveRustPass2() {
	for _, f := range c.rsFiles {
		fileDir := path.Dir(f.rel)
		for _, mod := range f.extMods {
			for _, cand := range []string{path.Join(fileDir, mod+".rs"), path.Join(fileDir, mod, "mod.rs"), path.Join(fileDir, mod)} {
				if toComp := MatchComponentPrefix(c.prefixes, cand); toComp != "" && toComp != f.comp {
					c.record(f.comp, toComp, "rs_import", f.rel+" -> mod "+mod)
					break
				}
			}
		}
		for _, up := range f.usePaths {
			if toComp := c.resolveRustUsePath(f, up); toComp != "" && toComp != f.comp {
				c.record(f.comp, toComp, "rs_import", f.rel+" -> "+up)
			}
		}
	}
}

func (c *reflexionCollector) resolveRustUsePath(f rsFileRecord, usePath string) string {
	segs := strings.Split(strings.TrimPrefix(usePath, "::"), "::")
	if len(segs) == 0 {
		return ""
	}
	switch segs[0] {
	case "std", "core", "alloc":
		return ""
	case "crate":
		return c.matchRustRelPath(f.srcRoot, segs[1:])
	case "self":
		return c.matchRustRelPath(path.Dir(f.rel), segs[1:])
	case "super":
		base, i := path.Dir(f.rel), 0
		for i < len(segs) && segs[i] == "super" {
			base = path.Dir(base)
			i++
		}
		return c.matchRustRelPath(base, segs[i:])
	default:
		return c.rsCrates[segs[0]]
	}
}

func (c *reflexionCollector) matchRustRelPath(base string, segs []string) string {
	if len(segs) == 0 || base == ".." || strings.HasPrefix(base, "../") {
		return ""
	}
	for n := len(segs); n >= 1; n-- {
		joined := path.Clean(path.Join(append([]string{base}, segs[:n]...)...))
		if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") {
			continue
		}
		for _, cand := range []string{joined, joined + ".rs", joined + "/mod.rs"} {
			if comp := MatchComponentPrefix(c.prefixes, cand); comp != "" {
				return comp
			}
		}
	}
	return ""
}

package langast

import (
	"os"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

type tsLink struct {
	file, provider, specifier string
	name, exported            string
}

type tsExportImpact struct {
	module, name, origin string
}

func isImpactTS(lang Language) bool {
	return lang == LangTS || lang == LangTSX || lang == LangJS || lang == LangJSX
}

func resolveTSLinks(root string, files []parsedRepoFile, targets map[string]bool, links impactLinks) {
	modules := make(map[string]parsedRepoFile)
	for _, f := range files {
		if isImpactTS(f.outline.Language) {
			modules[f.rel] = f
		}
	}
	if !hasTSTarget(modules, targets) {
		return
	}
	resolver := NewTSResolver(os.DirFS(root))
	reverse := make(map[string][]tsLink)
	exports := make(map[string]map[string]bool)
	var queue []tsExportImpact
	for _, f := range files {
		if !isImpactTS(f.outline.Language) {
			continue
		}
		edges, names := tsModuleLinks(f, resolver)
		exports[f.rel] = names
		if targets[f.rel] {
			for name := range names {
				queue = append(queue, tsExportImpact{f.rel, name, f.rel})
			}
		}
		for _, edge := range edges {
			links.importContext(f.rel, edge.provider, edge.specifier, targets)
			reverse[edge.provider] = append(reverse[edge.provider], edge)
		}
	}
	propagateTSReexports(queue, reverse, exports, targets, links)
}

func hasTSTarget(modules map[string]parsedRepoFile, targets map[string]bool) bool {
	for target := range targets {
		if _, ok := modules[target]; ok {
			return true
		}
	}
	return false
}

func propagateTSReexports(queue []tsExportImpact, reverse map[string][]tsLink, exports map[string]map[string]bool, targets map[string]bool, links impactLinks) {
	seen := make(map[tsExportImpact]bool)
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		if seen[current] {
			continue
		}
		seen[current] = true
		for _, edge := range reverse[current.module] {
			if edge.name != current.name && (edge.name != "*" || current.name == "default") {
				continue
			}
			kind := "ts_import_binding"
			if edge.exported != "" {
				kind = "ts_reexport"
				name := edge.exported
				if name == "*" {
					name = current.name
				}
				if !exports[edge.file][name] {
					queue = append(queue, tsExportImpact{edge.file, name, current.origin})
				}
			}
			if targets[edge.file] {
				continue
			}
			links.direct[edge.file] = append(links.direct[edge.file], ImpactEvidence{
				Path: edge.file, Kind: kind, RelatedPath: current.module, Symbol: current.name, Specifier: edge.specifier, OriginPath: current.origin,
			})
		}
	}
}

func tsModuleLinks(f parsedRepoFile, resolver *TSResolver) ([]tsLink, map[string]bool) {
	names := namesInFile(f, true)
	tree, lang, err := parseTolerant(f.outline.Language, f.src)
	if err != nil {
		return nil, names
	}
	defer tree.Release()
	var out []tsLink
	eachChild(tree.RootNode(), func(node *gotreesitter.Node) {
		kind := node.Type(lang)
		if kind != "import_statement" && kind != "export_statement" {
			return
		}
		spec := strings.Trim(fieldText(node, "source", lang, f.src), `"'`)
		if kind == "export_statement" && spec == "" {
			for i := range node.ChildCount() {
				if node.Child(i).Type(lang) == "default" {
					names["default"] = true
				}
			}
			for _, local := range appendTSBindings(nil, node, lang, f.src, tsLink{}) {
				if local.exported != "" {
					names[local.exported] = true
				}
			}
		}
		provider := resolver.Resolve(f.rel, spec).File
		if provider == "" {
			return
		}
		edge := tsLink{file: f.rel, provider: provider, specifier: spec}
		out = append(out, edge)
		out = appendTSBindings(out, node, lang, f.src, edge)
	})
	return out, names
}

func appendTSBindings(out []tsLink, node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, edge tsLink) []tsLink {
	for i := range node.ChildCount() {
		child := node.Child(i)
		switch child.Type(lang) {
		case "*":
			if node.Type(lang) == "export_statement" {
				edge.name, edge.exported = "*", "*"
				out = append(out, edge)
			}
		case "import_clause", "named_imports", "export_clause":
			out = appendTSBindings(out, child, lang, src, edge)
		case "identifier":
			if node.Type(lang) == "import_clause" {
				edge.name = "default"
				out = append(out, edge)
			}
		case "import_specifier", "export_specifier":
			edge.name = fieldText(child, "name", lang, src)
			if child.Type(lang) == "export_specifier" {
				edge.exported = fieldText(child, "alias", lang, src)
				if edge.exported == "" {
					edge.exported = edge.name
				}
			}
			if edge.name != "" {
				out = append(out, edge)
			}
		}
	}
	return out
}

package langast

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"

	"golang.org/x/mod/modfile"
)

// GoModulePath extracts the module directive, tolerating a leading UTF-8 BOM.
func GoModulePath(raw []byte) string {
	return modfile.ModulePath(bytes.TrimPrefix(raw, []byte("\uFEFF")))
}

type modulePaths struct {
	fsys fs.FS
	dirs map[string]string
}

func (m modulePaths) importPath(dir string) string {
	if name, ok := m.dirs[dir]; ok {
		return name
	}
	var name string
	if raw, err := fs.ReadFile(m.fsys, path.Join(dir, "go.mod")); err == nil {
		name = GoModulePath(raw)
	} else if dir != "." {
		if parent := m.importPath(path.Dir(dir)); parent != "" {
			name = path.Join(parent, path.Base(dir))
		}
	}
	m.dirs[dir] = name
	return name
}

type goTarget struct {
	file    parsedRepoFile
	names   map[string]bool
	methods map[string]bool
}

func resolveGoLinks(root string, files []parsedRepoFile, targets map[string]bool, links impactLinks) {
	modules := modulePaths{fsys: os.DirFS(root), dirs: make(map[string]string)}
	packages := make(map[string][]goTarget)
	providers := make(map[string][]parsedRepoFile)
	for _, f := range files {
		if f.outline.Language != LangGo {
			continue
		}
		if targets[f.rel] {
			pkg := impactPackage(f)
			packages[pkg] = append(packages[pkg], newGoTarget(f))
		}
		if imp := modules.importPath(path.Dir(f.rel)); imp != "" && !f.outline.IsTest {
			providers[imp] = append(providers[imp], f)
		}
	}
	if len(packages) == 0 {
		return
	}
	for _, f := range files {
		if f.outline.Language != LangGo {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f.rel, f.src, 0)
		if err != nil {
			continue
		}
		if !targets[f.rel] {
			addGoPackageLinks(f, parsed, packages[impactPackage(f)], links)
		}
		addGoImportLinks(f, parsed, providers, targets, links)
	}
}

func newGoTarget(f parsedRepoFile) goTarget {
	target := goTarget{file: f, names: make(map[string]bool), methods: make(map[string]bool)}
	for _, symbol := range f.outline.Symbols {
		if symbol.Kind == "method" {
			target.methods[symbol.Qualified] = true
			continue
		}
		target.names[symbol.Name] = true
		for _, child := range symbol.Children {
			if child.Kind == "method" {
				target.methods[child.Qualified] = true
			}
		}
	}
	return target
}

func addGoPackageLinks(f parsedRepoFile, parsed *ast.File, targets []goTarget, links impactLinks) {
	if len(targets) == 0 {
		return
	}
	for _, target := range targets {
		for _, ident := range parsed.Unresolved {
			if target.names[ident.Name] {
				links.direct[f.rel] = append(links.direct[f.rel], ImpactEvidence{
					Path: f.rel, Kind: "go_package_reference", RelatedPath: target.file.rel, Symbol: ident.Name,
				})
			}
		}
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver := goReceiverBinding(selector.X, parsed.Scope)
		if receiver == "" {
			return true
		}
		symbol := receiver + "." + selector.Sel.Name
		for _, target := range targets {
			if target.methods[symbol] {
				links.direct[f.rel] = append(links.direct[f.rel], ImpactEvidence{
					Path: f.rel, Kind: "go_method_reference", RelatedPath: target.file.rel, Symbol: symbol,
				})
			}
		}
		return true
	})
}

func addGoImportLinks(f parsedRepoFile, parsed *ast.File, providers map[string][]parsedRepoFile, targets map[string]bool, links impactLinks) {
	type binding struct {
		provider parsedRepoFile
		spec     string
		names    map[string]bool
	}
	aliases := make(map[string][]binding)
	for _, imp := range parsed.Imports {
		spec, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		for _, provider := range providers[spec] {
			links.importContext(f.rel, provider.rel, spec, targets)
			if !targets[provider.rel] || targets[f.rel] {
				continue
			}
			alias := provider.outline.Package
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			if alias == "_" || alias == "." {
				continue
			}
			names := namesInFile(provider, true)
			if len(names) == 0 {
				continue
			}
			aliases[alias] = append(aliases[alias], binding{provider, spec, names})
		}
	}
	if len(aliases) == 0 {
		return
	}
	ast.Inspect(parsed, func(n ast.Node) bool {
		if selector, ok := n.(*ast.SelectorExpr); ok {
			if qualifier, ok := selector.X.(*ast.Ident); ok && qualifier.Obj == nil {
				for _, b := range aliases[qualifier.Name] {
					if b.names[selector.Sel.Name] {
						links.direct[f.rel] = append(links.direct[f.rel], ImpactEvidence{
							Path: f.rel, Kind: "go_import_reference", RelatedPath: b.provider.rel,
							Symbol: selector.Sel.Name, Specifier: b.spec,
						})
					}
				}
			}
		}
		return true
	})
}

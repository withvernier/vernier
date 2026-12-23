package langast

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TSResolver shares configuration and package discovery across one repository scan.
type TSResolver struct {
	fsys       fs.FS
	configs    map[string]*tsConfig
	packages   map[string]*tsPackage
	workspaces map[string]map[string]*tsPackage
}

type TSResolution struct {
	File      string
	Package   string
	Candidate string
}

func NewTSResolver(fsys fs.FS) *TSResolver {
	return &TSResolver{fsys: fsys, configs: map[string]*tsConfig{}, packages: map[string]*tsPackage{}, workspaces: map[string]map[string]*tsPackage{}}
}

func (r *TSResolver) resolvePath(candidate string) TSResolution {
	if !fs.ValidPath(candidate) {
		return TSResolution{}
	}
	for _, name := range tsImportFiles(candidate) {
		if info, err := fs.Stat(r.fsys, name); err == nil && info.Mode().IsRegular() {
			return TSResolution{File: name, Candidate: candidate}
		}
	}
	return TSResolution{Candidate: candidate}
}

func (r *TSResolver) Resolve(from, spec string) TSResolution {
	dir := path.Dir(from)
	switch {
	case spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		return r.resolvePath(path.Join(dir, spec))
	case spec == "" || strings.HasPrefix(spec, "/"):
		return TSResolution{}
	}
	var fallback TSResolution
	if cfg := r.config(dir); cfg != nil {
		if pattern, star := tsPattern(cfg.paths, spec); pattern != "" {
			for _, target := range cfg.paths[pattern] {
				res := r.resolvePath(path.Join(cfg.dir, strings.Replace(target, "*", star, 1)))
				if res.File != "" {
					return res
				}
				if fallback.Candidate == "" {
					fallback = res
				}
			}
		}
		if cfg.base != "" {
			if res := r.resolvePath(path.Join(cfg.base, spec)); res.File != "" {
				return res
			}
		}
	}
	if pkg := r.resolvePackage(dir, spec); pkg.File != "" || pkg.Package != "" {
		return pkg
	}
	return fallback
}

func tsPattern[V any](rules map[string]V, spec string) (best, star string) {
	if _, ok := rules[spec]; ok {
		return spec, ""
	}
	longest := -1
	for pattern := range rules {
		pre, post, wild := strings.Cut(pattern, "*")
		if !wild || len(spec) < len(pre)+len(post) || !strings.HasPrefix(spec, pre) || !strings.HasSuffix(spec, post) {
			continue
		}
		if len(pre) > longest || len(pre) == longest && len(pattern) > len(best) {
			longest, best, star = len(pre), pattern, spec[len(pre):len(spec)-len(post)]
		}
	}
	return
}

func tsImportFiles(candidate string) []string {
	if candidate == "." {
		return []string{"index.ts", "index.tsx", "index.js", "index.jsx", "index.mts", "index.cts", "index.mjs", "index.cjs"}
	}
	ext := path.Ext(candidate)
	base := strings.TrimSuffix(candidate, ext)
	files := []string{candidate}
	switch ext {
	case ".js":
		return append(files, base+".ts", base+".tsx", base+".jsx")
	case ".jsx":
		return append(files, base+".tsx")
	case ".mjs":
		return append(files, base+".mts")
	case ".cjs":
		return append(files, base+".cts")
	case ".ts", ".tsx", ".mts", ".cts":
		return files
	default:
		for _, suffix := range []string{".ts", ".tsx", ".js", ".jsx", "/index.ts", "/index.tsx", "/index.js", "/index.jsx", ".mts", ".cts", ".mjs", ".cjs", "/index.mts", "/index.cts", "/index.mjs", "/index.cjs"} {
			files = append(files, candidate+suffix)
		}
	}
	return files
}

type tsConfig struct {
	dir, base string
	paths     map[string][]string
}

func (r *TSResolver) config(dir string) *tsConfig {
	if cfg, ok := r.configs[dir]; ok {
		return cfg
	}
	cfg := r.loadConfig(path.Join(dir, "tsconfig.json"), 0)
	if cfg == nil && dir != "." {
		cfg = r.config(path.Dir(dir))
	}
	r.configs[dir] = cfg
	return cfg
}

// Parse JSONC as an object so quoted strings retain comment markers.
func (r *TSResolver) loadConfig(name string, depth int) *tsConfig {
	if depth > 4 || !fs.ValidPath(name) {
		return nil
	}
	raw, err := fs.ReadFile(r.fsys, name)
	if err != nil {
		return nil
	}
	dir := path.Dir(name)
	src := append(append([]byte("("), raw...), '\n', ')')
	tree, grammar, err := parseTolerant(LangTS, src)
	if err != nil {
		return nil
	}
	defer tree.Release()
	var obj *gotreesitter.Node
	eachChild(tree.RootNode(), func(stmt *gotreesitter.Node) {
		if stmt.Type(grammar) == "expression_statement" && stmt.NamedChild(0) != nil {
			eachChild(stmt.NamedChild(0), func(n *gotreesitter.Node) {
				if n.Type(grammar) == "object" {
					obj = n
				}
			})
		}
	})
	if obj == nil {
		return nil
	}
	cfg := &tsConfig{dir: dir}
	value := func(node *gotreesitter.Node, key string) string {
		var v string
		if n := tsObjectProperty(node, key, grammar, src); n != nil {
			_ = json.Unmarshal([]byte(n.Text(src)), &v)
		}
		return v
	}
	if ext := value(obj, "extends"); strings.HasPrefix(ext, "./") || strings.HasPrefix(ext, "../") {
		if !strings.HasSuffix(ext, ".json") {
			ext += ".json"
		}
		if parent := r.loadConfig(path.Join(dir, ext), depth+1); parent != nil {
			*cfg = *parent
		}
	}
	options := tsObjectProperty(obj, "compilerOptions", grammar, src)
	if base := value(options, "baseUrl"); base != "" {
		cfg.base = path.Join(dir, base)
		cfg.dir = cfg.base
	}
	if tsObjectProperty(options, "paths", grammar, src) == nil {
		return cfg
	}
	cfg.paths = map[string][]string{}
	cfg.dir = dir
	if cfg.base != "" {
		cfg.dir = cfg.base
	}
	eachChild(tsObjectProperty(options, "paths", grammar, src), func(pair *gotreesitter.Node) {
		var name string
		if json.Unmarshal([]byte(fieldText(pair, "key", grammar, src)), &name) != nil {
			return
		}
		var targets []string
		eachChild(pair.ChildByFieldName("value", grammar), func(value *gotreesitter.Node) {
			var target string
			if json.Unmarshal([]byte(value.Text(src)), &target) == nil {
				targets = append(targets, target)
			}
		})
		if len(targets) > 0 {
			cfg.paths[name] = targets
		}
	})
	return cfg
}

func tsObjectProperty(node *gotreesitter.Node, name string, lang *gotreesitter.Language, src []byte) *gotreesitter.Node {
	var found *gotreesitter.Node
	eachChild(node, func(pair *gotreesitter.Node) {
		if strings.Trim(fieldText(pair, "key", lang, src), `"'`) == name {
			found = pair.ChildByFieldName("value", lang)
		}
	})
	return found
}

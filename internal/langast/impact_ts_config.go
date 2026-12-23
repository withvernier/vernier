package langast

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/tailscale/hujson"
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

func (r *TSResolver) loadConfig(name string, depth int) *tsConfig {
	if depth > 4 || !fs.ValidPath(name) {
		return nil
	}
	raw, err := fs.ReadFile(r.fsys, name)
	if err != nil {
		return nil
	}
	raw = bytes.TrimPrefix(raw, []byte("\uFEFF"))
	standard, err := hujson.Standardize(raw)
	if err != nil {
		return nil
	}
	var config *struct {
		Extends         json.RawMessage `json:"extends"`
		CompilerOptions json.RawMessage `json:"compilerOptions"`
	}
	if err := json.Unmarshal(standard, &config); err != nil || config == nil {
		return nil
	}
	dir := path.Dir(name)
	cfg := &tsConfig{dir: dir}
	// Array extends leaves local options usable.
	var ext string
	_ = json.Unmarshal(config.Extends, &ext)
	if strings.HasPrefix(ext, "./") || strings.HasPrefix(ext, "../") {
		if !strings.HasSuffix(ext, ".json") {
			ext += ".json"
		}
		if parent := r.loadConfig(path.Join(dir, ext), depth+1); parent != nil {
			*cfg = *parent
		}
	}
	var options struct {
		BaseURL json.RawMessage `json:"baseUrl"`
		Paths   json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(config.CompilerOptions, &options); err != nil {
		return cfg
	}
	var base string
	if json.Unmarshal(options.BaseURL, &base) == nil && base != "" {
		cfg.base = path.Join(dir, base)
		cfg.dir = cfg.base
	}
	if options.Paths == nil {
		return cfg
	}
	cfg.paths = map[string][]string{}
	cfg.dir = dir
	if cfg.base != "" {
		cfg.dir = cfg.base
	}
	var paths map[string]json.RawMessage
	if err := json.Unmarshal(options.Paths, &paths); err != nil {
		return cfg
	}
	for pattern, rawTargets := range paths {
		var entries []json.RawMessage
		if err := json.Unmarshal(rawTargets, &entries); err != nil {
			continue
		}
		var targets []string
		for _, entry := range entries {
			var target string
			if json.Unmarshal(entry, &target) == nil {
				targets = append(targets, target)
			}
		}
		if len(targets) > 0 {
			cfg.paths[pattern] = targets
		}
	}
	return cfg
}

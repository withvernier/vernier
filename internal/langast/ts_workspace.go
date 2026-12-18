package langast

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

type tsPackage struct {
	dir                                                                   string
	Name                                                                  string
	Dependencies, DevDependencies, PeerDependencies, OptionalDependencies map[string]string
	Imports                                                               map[string]any
	Exports                                                               json.RawMessage
	Workspaces                                                            json.RawMessage
}

func (r *TSResolver) manifest(dir string) *tsPackage {
	if p, ok := r.packages[dir]; ok {
		return p
	}
	var p *tsPackage
	if raw, err := fs.ReadFile(r.fsys, path.Join(dir, "package.json")); err == nil {
		p = &tsPackage{dir: dir}
		if json.Unmarshal(raw, p) != nil {
			p = &tsPackage{dir: dir}
		}
	}
	r.packages[dir] = p
	return p
}

func (r *TSResolver) workspace(dir string) map[string]*tsPackage {
	if ws, ok := r.workspaces[dir]; ok {
		return ws
	}
	var cfg struct {
		Packages []string `yaml:"packages"`
	}
	if raw, err := fs.ReadFile(r.fsys, path.Join(dir, "pnpm-workspace.yaml")); err == nil {
		if yaml.Unmarshal(raw, &cfg) != nil {
			cfg.Packages = nil
		}
	} else if p := r.manifest(dir); p != nil && len(p.Workspaces) > 0 {
		if json.Unmarshal(p.Workspaces, &cfg.Packages) != nil {
			_ = json.Unmarshal(p.Workspaces, &cfg)
		}
	} else {
		if dir != "." {
			r.workspaces[dir] = r.workspace(path.Dir(dir))
		} else {
			r.workspaces[dir] = nil
		}
		return r.workspaces[dir]
	}
	ws := map[string]*tsPackage{}
	r.workspaces[dir] = ws
	err := fs.WalkDir(r.fsys, dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && name != dir && IsExcludedDir(d.Name()) {
			return fs.SkipDir
		}
		if d.Name() != "package.json" || !d.Type().IsRegular() {
			return nil
		}
		folder := path.Dir(name)
		rel := strings.TrimPrefix(folder, dir+"/")
		included := false
		for _, pattern := range cfg.Packages {
			glob, exclude := strings.CutPrefix(pattern, "!")
			if ok, _ := doublestar.Match(path.Clean(glob), rel); ok {
				if exclude {
					return nil
				}
				included = true
			}
		}
		if !included {
			return nil
		}
		if p := r.manifest(folder); p != nil && p.Name != "" {
			if _, exists := ws[p.Name]; exists {
				ws[p.Name] = nil
			} else {
				ws[p.Name] = p
			}
		}
		return nil
	})
	if err != nil {
		clear(ws)
	}
	return ws
}

func (r *TSResolver) resolvePackage(dir, spec string) TSResolution {
	var owner *tsPackage
	for {
		owner = r.manifest(dir)
		if owner != nil {
			break
		}
		if dir == "." {
			return TSResolution{}
		}
		dir = path.Dir(dir)
	}
	if strings.HasPrefix(spec, "#") {
		return r.packageTarget(owner, owner.Imports, spec, false)
	}
	name, sub, _ := strings.Cut(spec, "/")
	if strings.HasPrefix(name, "@") {
		part, rest, _ := strings.Cut(sub, "/")
		name, sub = name+"/"+part, rest
	}
	declared := false
	for _, deps := range []map[string]string{owner.Dependencies, owner.DevDependencies, owner.PeerDependencies, owner.OptionalDependencies} {
		if v, ok := deps[name]; ok {
			declared = strings.HasPrefix(v, "workspace:")
			break
		}
	}
	if !declared || sub != "" && !fs.ValidPath(sub) {
		return TSResolution{}
	}
	ws := r.workspace(dir)
	pkg := ws[name]
	if pkg == nil || ws[owner.Name] != owner {
		return TSResolution{}
	}
	if len(pkg.Exports) == 0 {
		if sub == "" {
			return TSResolution{Package: pkg.dir}
		}
		return r.resolvePath(path.Join(pkg.dir, sub))
	}
	var target any
	if json.Unmarshal(pkg.Exports, &target) != nil {
		return TSResolution{}
	}
	key := "."
	if sub != "" {
		key = "./" + sub
	}
	return r.packageTarget(pkg, target, key, true)
}

func (r *TSResolver) packageTarget(pkg *tsPackage, target any, key string, export bool) TSResolution {
	star := ""
	if rules, ok := target.(map[string]any); ok {
		pattern, match := tsPattern(rules, key)
		if pattern != "" {
			target, star = rules[pattern], match
		} else if key != "." {
			return TSResolution{}
		}
	} else if key != "." {
		return TSResolution{}
	}
	if conditions, ok := target.(map[string]any); ok {
		var exists bool
		if target, exists = conditions["import"]; !exists {
			target = conditions["default"]
		}
	}
	raw, ok := target.(string)
	if !ok || !strings.HasPrefix(raw, "./") {
		return TSResolution{}
	}
	rel := strings.Replace(strings.TrimPrefix(raw, "./"), "*", star, 1)
	if !fs.ValidPath(rel) || strings.Contains(rel, "*") {
		return TSResolution{}
	}
	res := r.resolvePath(path.Join(pkg.dir, rel))
	if res.File != "" {
		return res
	}
	if export {
		return TSResolution{Package: pkg.dir}
	}
	return TSResolution{}
}

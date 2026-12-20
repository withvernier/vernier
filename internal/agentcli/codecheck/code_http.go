package codecheck

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/gitcheck"
	"vernier/internal/langast"
	"vernier/internal/openspec"
)

func CodeHTTPCommand(ctx context.Context, args []string) (deskclient.Object, error) {
	f := flag.NewFlagSet("code http", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir := f.String("dir", ".", "")
	snapshot := f.String("snapshot", "", "")
	base := f.String("base", "", "")
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 0 || strings.HasPrefix(*base, "-") {
		return nil, errors.New("code http [-dir ROOT] [-snapshot FILE] [-base REF]")
	}
	reg, err := openspec.BuildHTTPRegistry(ctx, *dir, *snapshot)
	if err != nil {
		return nil, err
	}
	out := object{"coverage": reg.Coverage, "routes": reg.Routes, "dynamic": reg.Dynamic, "snapshot": reg.Snapshot, "warnings": reg.Warnings}
	if *base == "" {
		return out, nil
	}
	sha, err := deskclient.GitResolveCommit(ctx, *dir, *base)
	if err != nil {
		return nil, err
	}
	old, err := baseHTTPRegistry(ctx, *dir, sha, *snapshot)
	if err != nil {
		return nil, fmt.Errorf("базовый HTTP-реестр: %w", err)
	}
	out["base"] = object{"sha": sha, "coverage": old.Coverage, "snapshot": old.Snapshot, "warnings": old.Warnings}
	out["changes"] = compareHTTPRegistries(old, reg)
	return out, nil
}

func compareHTTPRegistries(old, current openspec.HTTPRegistry) object {
	keys := func(reg openspec.HTTPRegistry) map[string]*openspec.HTTPRoute {
		result := map[string]*openspec.HTTPRoute{}
		for _, route := range reg.Routes {
			result[route.Method+" "+route.Path] = route
		}
		return result
	}
	a, b := keys(old), keys(current)
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range b {
		if a[key] == nil {
			added = append(added, key)
		} else if !reflect.DeepEqual(routeContract(a[key]), routeContract(value)) {
			changed = append(changed, key)
		}
	}
	for key := range a {
		if b[key] == nil {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	slices.Sort(changed)
	return object{"added": added, "removed": removed, "changed": changed}
}

// Coordinates locate the evidence but do not change a route's contract.
func routeContract(route *openspec.HTTPRoute) openspec.HTTPRoute {
	out := *route
	out.Snapshot = slices.Clone(route.Snapshot)
	for i := range out.Snapshot {
		out.Snapshot[i].Index = 0
	}
	out.Registrations = slices.Clone(route.Registrations)
	for i, c := range out.Registrations {
		c.Source.Line = 0
		if c.Handler != nil {
			h := *c.Handler
			h.Line = 0
			c.Handler = &h
		}
		out.Registrations[i] = c
	}
	for _, sources := range []*[]langast.HTTPSource{&out.Tests, &out.Clients} {
		*sources = slices.Clone(*sources)
		for i := range *sources {
			(*sources)[i].Line = 0
		}
	}
	return out
}

func baseHTTPRegistry(ctx context.Context, dir, sha, snapshot string) (openspec.HTTPRegistry, error) {
	top, err := deskclient.GitResolveTopLevel(ctx, dir)
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	prefix, err := filepath.Rel(top, abs)
	if err != nil || !filepath.IsLocal(prefix) {
		return openspec.HTTPRegistry{}, errors.New("каталог вне репозитория")
	}
	prefix = filepath.ToSlash(prefix)
	include := func(name string) bool {
		if prefix != "." {
			name = strings.TrimPrefix(name, prefix+"/")
		}
		return name == snapshot || (snapshot == "" && name == openspec.DefaultHTTPSnapshot) ||
			strings.HasPrefix(name, "openspec/") || strings.HasPrefix(name, "docs/adr/") ||
			langast.IsSourcePath(name) && !slices.ContainsFunc(strings.Split(name, "/"), langast.IsExcludedDir)
	}
	files, err := (gitcheck.Repository{Path: top}).DocumentsWithLimit(ctx, sha, 32768, 128<<20, include, prefix)
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	temp, err := os.MkdirTemp("", "vrn-http-")
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	defer os.RemoveAll(temp)
	root, err := os.OpenRoot(temp)
	if err != nil {
		return openspec.HTTPRegistry{}, err
	}
	defer root.Close()
	for name, body := range files {
		if prefix != "." {
			name = strings.TrimPrefix(name, prefix+"/")
		}
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return openspec.HTTPRegistry{}, err
		}
		if err := root.WriteFile(name, []byte(body), 0600); err != nil {
			return openspec.HTTPRegistry{}, err
		}
	}
	missing := false
	if snapshot != "" {
		if _, err := root.Stat(snapshot); errors.Is(err, fs.ErrNotExist) {
			snapshot = ""
			missing = true
		}
	}
	reg, err := openspec.BuildHTTPRegistry(ctx, temp, snapshot)
	if missing {
		reg.Warnings = append(reg.Warnings, "Выбранный снимок отсутствует в базовом коммите")
	}
	return reg, err
}

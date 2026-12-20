package codecheck

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/langast"
	"vernier/internal/openspec"
)

func CodeCommand(ctx context.Context, c deskclient.Client, args []string) (deskclient.Object, error) {
	if len(args) == 0 {
		return nil, errors.New(deskclient.PassthroughHelp("code"))
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "map":
		return codeMapCommand(rest)
	case "outline":
		return codeOutlineCommand(rest)
	case "refs":
		return codeRefsCommand(rest)
	case "http":
		return CodeHTTPCommand(ctx, rest)
	case "impact":
		return CodeImpactCommand(ctx, c, rest)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда code %q; используйте map, outline, refs, http или impact", sub)
	}
}

func codeMapCommand(args []string) (object, error) {
	root, subDir, budget, includeTests, err := parseCodeMapArgs(args)
	if err != nil {
		return nil, err
	}
	var resolver func(string) string
	if arch, aerr := openspec.LoadArchitecture(root); aerr == nil {
		resolver = func(rel string) string {
			if hints := openspec.ResolvePathHints(arch, []string{rel}); len(hints) > 0 {
				return hints[0].Component
			}
			return ""
		}
	}
	rm, err := langast.BuildRepoMap(root, langast.RepoMapOptions{
		Dir:               subDir,
		Budget:            budget,
		IncludeTests:      includeTests,
		ComponentResolver: resolver,
	})
	if err != nil {
		return nil, err
	}
	out := object{
		"coverage":       rm.Coverage,
		"root":           rm.Root,
		"budget":         rm.Budget,
		"used_bytes":     rm.UsedBytes,
		"total_files":    rm.TotalFiles,
		"included_files": rm.IncludedFiles,
		"truncated":      rm.Truncated,
		"languages":      rm.Languages,
		"files":          rm.Files,
		"text":           rm.Text,
	}
	if rm.Dir != "" {
		out["dir"] = rm.Dir
	}
	if len(rm.ByComponent) > 0 {
		out["by_component"] = rm.ByComponent
	}
	return out, nil
}

func codeOutlineCommand(args []string) (object, error) {
	root, pos, err := parseCodeDirAndPos(args)
	if err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, errors.New("укажите путь к файлу или каталогу: vrn agent code outline PATH [-dir ROOT]")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	target := pos[0]
	full := target
	if !filepath.IsAbs(full) {
		full = filepath.Join(absRoot, filepath.FromSlash(target))
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		src, rerr := os.ReadFile(full)
		if rerr != nil {
			return nil, rerr
		}
		rel := filepath.ToSlash(target)
		if r, rerr := filepath.Rel(absRoot, full); rerr == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		ol, oerr := langast.OutlineFile(rel, src)
		if oerr != nil {
			return nil, oerr
		}
		out := object{
			"path":        ol.Path,
			"language":    ol.Language,
			"lines":       ol.Lines,
			"is_test":     ol.IsTest,
			"imports":     ol.Imports,
			"annotations": ol.Annotations,
			"symbols":     ol.Symbols,
			"text":        langast.FormatOutlineText(ol),
		}
		if ol.Package != "" {
			out["package"] = ol.Package
		}
		return out, nil
	}

	var outlines []langast.FileOutline
	var texts []string
	err = filepath.WalkDir(full, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() && p != full && (langast.IsExcludedDir(d.Name()) || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !langast.IsSourcePath(p) {
			return nil
		}
		src, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		rel := filepath.ToSlash(p)
		if r, rerr := filepath.Rel(absRoot, p); rerr == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		if ol, oerr := langast.OutlineFile(rel, src); oerr == nil {
			outlines = append(outlines, ol)
			texts = append(texts, langast.FormatOutlineText(ol))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	relDir := filepath.ToSlash(target)
	if r, rerr := filepath.Rel(absRoot, full); rerr == nil && !strings.HasPrefix(r, "..") {
		relDir = filepath.ToSlash(r)
	}
	return object{
		"dir":   relDir,
		"count": len(outlines),
		"files": outlines,
		"text":  strings.Join(texts, "\n\n"),
	}, nil
}

func codeRefsCommand(args []string) (object, error) {
	root, subDir, symbol, limit, err := parseCodeRefsArgs(args)
	if err != nil {
		return nil, err
	}
	rep, err := langast.FindRefs(root, symbol, subDir, limit)
	if err != nil {
		return nil, err
	}
	out := object{
		"coverage":    rep.Coverage,
		"symbol":      rep.Symbol,
		"total":       rep.Total,
		"truncated":   rep.Truncated,
		"definitions": rep.Definitions,
		"references":  rep.References,
		"files":       rep.Files,
	}
	if hints := openspec.ResolvePathHintsFromDir(root, rep.Files); len(hints) > 0 {
		out["components"] = hints
	}
	return out, nil
}

func checkActiveTaskCollisions(ctx context.Context, c deskclient.Client, recPaths []string) ([]object, []string) {
	if c.Origin == "" || len(recPaths) == 0 {
		return nil, recPaths
	}
	shortCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	s, err := c.Read(shortCtx)
	if err != nil {
		return nil, recPaths
	}
	colliding := make(map[string]bool)
	var collisions []object
	for _, t := range s.Data.Tasks {
		if t.ClosedStatus != "" || len(t.Runs) == 0 {
			continue
		}
		activeParts := make(map[string]bool, len(t.Runs))
		for _, run := range t.Runs {
			activeParts[run.Part] = true
		}
		for _, p := range t.Parts {
			if !activeParts[p.Key] {
				continue
			}
			var overlap []string
			for _, cand := range recPaths {
				for _, pp := range p.Paths {
					if pathsOverlap(cand, pp) {
						overlap = append(overlap, cand)
						colliding[cand] = true
						break
					}
				}
			}
			if len(overlap) > 0 {
				collisions = append(collisions, object{"task": t.ID, "part": p.Key, "paths": overlap})
			}
		}
	}
	if len(collisions) == 0 {
		return nil, recPaths
	}
	free := make([]string, 0, len(recPaths))
	for _, p := range recPaths {
		if !colliding[p] {
			free = append(free, p)
		}
	}
	return collisions, free
}

func pathsOverlap(a, b string) bool {
	na := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(a))), "./")
	nb := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(b))), "./")
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.HasPrefix(na, nb+"/") || strings.HasPrefix(nb, na+"/")
}

func parseCodeMapArgs(args []string) (root, subDir string, budget int, includeTests bool, err error) {
	root, budget = ".", langast.DefaultRepoMapBudget
	posOnly := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !posOnly && arg == "--" {
			posOnly = true
			continue
		}
		if !posOnly && strings.HasPrefix(arg, "-") {
			name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "--"), "-"), "=")
			switch name {
			case "dir":
				if !hasEq {
					if i+1 >= len(args) {
						return "", "", 0, false, errors.New("укажите значение флага -dir")
					}
					i++
					val = args[i]
				}
				root = val
			case "budget":
				if !hasEq {
					if i+1 >= len(args) {
						return "", "", 0, false, errors.New("укажите значение флага -budget")
					}
					i++
					val = args[i]
				}
				n, perr := strconv.Atoi(val)
				if perr != nil || n <= 0 {
					return "", "", 0, false, fmt.Errorf("некорректное значение -budget %q", val)
				}
				budget = n
			case "tests":
				if !hasEq {
					includeTests = true
				} else if includeTests, err = strconv.ParseBool(val); err != nil {
					return "", "", 0, false, fmt.Errorf("некорректное значение -tests %q", val)
				}
			default:
				return "", "", 0, false, fmt.Errorf("неизвестный флаг %q", arg)
			}
			continue
		}
		if subDir != "" {
			return "", "", 0, false, errors.New("укажите не более одного каталога для code map")
		}
		subDir = arg
	}
	return root, subDir, budget, includeTests, nil
}

func parseCodeRefsArgs(args []string) (root, subDir, symbol string, limit int, err error) {
	root, limit = ".", 200
	var pos []string
	posOnly := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !posOnly && arg == "--" {
			posOnly = true
			continue
		}
		if !posOnly && strings.HasPrefix(arg, "-") {
			name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "--"), "-"), "=")
			switch name {
			case "dir":
				if !hasEq {
					if i+1 >= len(args) {
						return "", "", "", 0, errors.New("укажите значение флага -dir")
					}
					i++
					val = args[i]
				}
				root = val
			case "limit":
				if !hasEq {
					if i+1 >= len(args) {
						return "", "", "", 0, errors.New("укажите значение флага -limit")
					}
					i++
					val = args[i]
				}
				n, perr := strconv.Atoi(val)
				if perr != nil || n <= 0 {
					return "", "", "", 0, fmt.Errorf("некорректное значение -limit %q", val)
				}
				limit = n
			default:
				return "", "", "", 0, fmt.Errorf("неизвестный флаг %q", arg)
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return "", "", "", 0, errors.New("использование: vrn agent code refs SYMBOL [DIR] [-dir ROOT] [-limit 200]")
	}
	symbol = pos[0]
	if len(pos) == 2 {
		subDir = pos[1]
	}
	return root, subDir, symbol, limit, nil
}

func parseCodeDirAndPos(args []string) (root string, pos []string, err error) {
	root = "."
	posOnly := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !posOnly && arg == "--" {
			posOnly = true
			continue
		}
		if !posOnly && strings.HasPrefix(arg, "-") {
			name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "--"), "-"), "=")
			if name != "dir" {
				return "", nil, fmt.Errorf("неизвестный флаг %q", arg)
			}
			if !hasEq {
				if i+1 >= len(args) {
					return "", nil, errors.New("укажите значение флага -dir")
				}
				i++
				val = args[i]
			}
			root = val
			continue
		}
		pos = append(pos, arg)
	}
	return root, pos, nil
}

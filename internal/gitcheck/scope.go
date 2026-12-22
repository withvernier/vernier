package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// NormalizeScope preserves exact file names and trailing slashes on directories.
func NormalizeScope(paths []string) ([]string, error) {
	set, err := exactScope(paths)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	slices.Sort(out)
	return out, nil
}

func exactScope(paths []string) (pathSet, error) {
	set := make(pathSet, len(paths))
	for _, name := range paths {
		if !validPath(strings.TrimSuffix(name, "/")) {
			return nil, fmt.Errorf("недопустимый путь %q. Укажите файл или каталог относительно корня без шаблонов, .git и переходов между каталогами", name)
		}
		set[name] = true
	}
	return set, nil
}

// OverlapDetail describes one concrete overlapping entry between two scopes.
type OverlapDetail struct {
	Path  string
	Left  string
	Right string
}

// ScopesOverlap also detects aliases on case-insensitive, normalization-insensitive volumes.
// Write permissions themselves always compare exact Git names.
func ScopesOverlap(a, b []string) bool {
	return len(OverlappingPaths(a, b)) > 0
}

// OverlappingPaths returns a deterministic, sorted, deduplicated list of concrete
// overlapping paths (files or directories) between scopes a and b, preserving
// directory prefix and case/normalization alias semantics.
func OverlappingPaths(a, b []string) []string {
	details := OverlapDetails(a, b)
	if len(details) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(details))
	out := make([]string, 0, len(details))
	for _, d := range details {
		if !seen[d.Path] {
			seen[d.Path] = true
			out = append(out, d.Path)
		}
	}
	slices.Sort(out)
	return out
}

// OverlapDetails returns deterministic, sorted details for every overlapping pair
// between scopes a and b.
func OverlapDetails(a, b []string) []OverlapDetail {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	fold := cases.Fold()
	type entry struct {
		raw    string
		folded string
		trim   string
		isDir  bool
	}
	prepare := func(paths []string) []entry {
		entries := make([]entry, 0, len(paths))
		for _, p := range paths {
			f := norm.NFC.String(fold.String(p))
			entries = append(entries, entry{
				raw:    p,
				folded: f,
				trim:   strings.TrimSuffix(f, "/"),
				isDir:  strings.HasSuffix(f, "/"),
			})
		}
		return entries
	}
	left, right := prepare(a), prepare(b)
	seen := make(map[OverlapDetail]bool)
	var details []OverlapDetail
	for _, l := range left {
		for _, r := range right {
			var path string
			switch {
			case l.folded == r.folded:
				path = l.raw
				if r.raw < path {
					path = r.raw
				}
			case l.trim == r.trim:
				if l.isDir {
					path = r.raw
				} else {
					path = l.raw
				}
			case l.isDir && strings.HasPrefix(r.trim, l.folded):
				path = r.raw
			case r.isDir && strings.HasPrefix(l.trim, r.folded):
				path = l.raw
			default:
				continue
			}
			d := OverlapDetail{Path: path, Left: l.raw, Right: r.raw}
			if !seen[d] {
				seen[d] = true
				details = append(details, d)
			}
		}
	}
	slices.SortFunc(details, func(x, y OverlapDetail) int {
		if x.Path != y.Path {
			return strings.Compare(x.Path, y.Path)
		}
		if x.Left != y.Left {
			return strings.Compare(x.Left, y.Left)
		}
		return strings.Compare(x.Right, y.Right)
	})
	return details
}

type pathSet map[string]bool

func (set pathSet) contains(name string) bool {
	if set[name] {
		return true
	}
	for i, r := range name {
		if r == '/' && set[name[:i+1]] {
			return true
		}
	}
	return false
}

func (set pathSet) checkAllowed(name string) error {
	if !validPath(strings.TrimSuffix(name, "/")) {
		return fmt.Errorf("недопустимый путь %q в рабочем дереве", name)
	}
	if !set.contains(name) {
		return fmt.Errorf("путь %q вне утверждённой области изменений", name)
	}
	return nil
}

func trimLeadingDotSlash(name string) string {
	for strings.HasPrefix(name, "./") && len(name) > 2 {
		name = name[2:]
	}
	return name
}

// CheckWritePaths checks every operand, including both names of a rename.
func CheckWritePaths(root string, scope, paths []string) error {
	if len(paths) == 0 {
		return errors.New("укажите все пути для записи")
	}
	allowed, err := exactScope(scope)
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || err != nil || !info.IsDir() {
		return errors.New("не удалось подтвердить корень рабочего дерева")
	}
	for _, raw := range paths {
		// Do not clean away a link/.. pair before checking the original path.
		name := filepath.ToSlash(raw)
		if filepath.IsAbs(raw) {
			var ok bool
			name, ok = strings.CutPrefix(name, filepath.ToSlash(root)+"/")
			if !ok {
				return fmt.Errorf("путь %q вне рабочего дерева", raw)
			}
		}
		name = trimLeadingDotSlash(name)
		if err := allowed.checkAllowed(name); err != nil {
			return err
		}
		if err := checkWorktreeFile(root, name); err != nil {
			return err
		}
	}
	return nil
}

func checkWorktreeFile(root, name string) error {
	isDirPath := strings.HasSuffix(name, "/")
	clean := strings.TrimSuffix(name, "/")
	current, target := root, filepath.Join(root, filepath.FromSlash(clean))
	for part := range strings.SplitSeq(clean, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("не удалось проверить путь %q", name)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("путь %q содержит символическую ссылку", name)
		}
		if current == target && !isDirPath {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("укажите отдельные файлы для записи вместо %q", name)
			}
			if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
				return fmt.Errorf("не удалось исключить жёсткие ссылки на файл %q", name)
			}
			return nil
		}
		if !info.IsDir() {
			return fmt.Errorf("часть пути %q не является каталогом", name)
		}
		if _, err := os.Lstat(filepath.Join(current, ".git")); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("не удалось исключить вложенный репозиторий в пути %q", name)
		}
	}
	return nil
}

// CheckDiff compares the two commit trees independently of the index and checkout.
func (r Repository) CheckDiff(ctx context.Context, base, head string, scope []string) error {
	_, err := r.CheckDiffPaths(ctx, base, head, scope)
	return err
}

// CheckDiffPaths compares the two commit trees, validates allowed paths and file modes,
// and returns the sorted list of changed paths.
func (r Repository) CheckDiffPaths(ctx context.Context, base, head string, scope []string) ([]string, error) {
	allowed, err := exactScope(scope)
	if err != nil {
		return nil, err
	}
	for _, sha := range []string{base, head} {
		if err := r.CheckCommit(ctx, sha); err != nil {
			return nil, err
		}
	}
	return r.diffPathsAllowed(ctx, base, head, allowed)
}

func (r Repository) diffPathsAllowed(ctx context.Context, base, head string, allowed pathSet) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := r.gitCommand(ctx, "-c", "core.fsmonitor=false", "diff", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none", base, head, "--")
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("не удалось сравнить деревья коммитов Git")
	}
	seen := map[string]bool{}
	var paths []string
	// Without rename detection each record has one header and one unquoted path.
	for rest := string(out); rest != ""; {
		header, tail, _ := strings.Cut(rest, "\x00")
		name, next, ok := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !ok || len(fields) != 5 || !strings.HasPrefix(header, ":") {
			return nil, errors.New("не удалось разобрать список изменений Git")
		}
		if err := allowed.checkAllowed(name); err != nil {
			return nil, err
		}
		switch fields[1] {
		case "000000", "100644", "100755":
		case "120000":
			return nil, fmt.Errorf("изменение символической ссылки %q запрещено", name)
		default:
			return nil, fmt.Errorf("неподдерживаемый тип файла %q", name)
		}
		if !seen[name] {
			seen[name] = true
			paths = append(paths, name)
		}
		rest = next
	}
	slices.Sort(paths)
	return paths, nil
}

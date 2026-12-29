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

type preparedEntry struct {
	raw    string
	folded string
	trim   string
	isDir  bool
}

// PreparedScope holds pre-normalized path entries for repeated overlap checks.
type PreparedScope struct {
	entries []preparedEntry
	hasDir  bool
}

// PrepareScope normalizes scope paths once (case-folding, NFC Unicode, directory flags)
// for reuse across multiple overlap checks.
func PrepareScope(paths []string) PreparedScope {
	if len(paths) == 0 {
		return PreparedScope{}
	}
	var fold cases.Caser
	var foldInit bool
	entries := make([]preparedEntry, len(paths))
	hasDir := false
	for i, p := range paths {
		f := foldAndNormalizePath(p, &fold, &foldInit)
		isDir := strings.HasSuffix(f, "/")
		trim := f
		if isDir {
			trim = f[:len(f)-1]
			hasDir = true
		}
		entries[i] = preparedEntry{
			raw:    p,
			folded: f,
			trim:   trim,
			isDir:  isDir,
		}
	}
	return PreparedScope{entries: entries, hasDir: hasDir}
}

// Empty reports whether the prepared scope contains no paths.
func (s PreparedScope) Empty() bool {
	return len(s.entries) == 0
}

// HasDir reports whether the prepared scope contains any directory path.
func (s PreparedScope) HasDir() bool {
	return s.hasDir
}

// VisitNormalized calls fn for each normalized path entry in declaration order.
func (s PreparedScope) VisitNormalized(fn func(trim, folded string, isDir bool)) {
	for _, e := range s.entries {
		fn(e.trim, e.folded, e.isDir)
	}
}

func foldAndNormalizePath(p string, fold *cases.Caser, foldInit *bool) string {
	hasUpper := false
	for i := range len(p) {
		c := p[i]
		if c >= 0x80 {
			if !*foldInit {
				*fold = cases.Fold()
				*foldInit = true
			}
			return norm.NFC.String(fold.String(p))
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return p
	}
	b := make([]byte, len(p))
	for i := range len(p) {
		c := p[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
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
	return uniqueOverlapPaths(OverlapDetails(a, b))
}

// OverlappingPreparedPaths returns a deterministic, sorted, deduplicated list of concrete
// overlapping paths between two pre-normalized scopes.
func OverlappingPreparedPaths(a, b PreparedScope) []string {
	return uniqueOverlapPaths(OverlapPreparedDetails(a, b))
}

func uniqueOverlapPaths(details []OverlapDetail) []string {
	if len(details) == 0 {
		return nil
	}
	if len(details) == 1 {
		return []string{details[0].Path}
	}
	out := make([]string, 0, len(details))
	for _, d := range details {
		if len(out) == 0 || out[len(out)-1] != d.Path {
			out = append(out, d.Path)
		}
	}
	return out
}

// OverlapDetails returns deterministic, sorted details for every overlapping pair
// between scopes a and b.
func OverlapDetails(a, b []string) []OverlapDetail {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	return OverlapPreparedDetails(PrepareScope(a), PrepareScope(b))
}

// OverlapPreparedDetails returns deterministic, sorted details for every overlapping pair
// between two pre-normalized scopes.
func OverlapPreparedDetails(a, b PreparedScope) []OverlapDetail {
	if len(a.entries) == 0 || len(b.entries) == 0 {
		return nil
	}
	var seen map[OverlapDetail]bool
	var details []OverlapDetail
	for _, l := range a.entries {
		for _, r := range b.entries {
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
			if len(details) == 0 {
				details = append(details, d)
				continue
			}
			if seen == nil {
				if details[0] == d {
					continue
				}
				seen = make(map[OverlapDetail]bool, 4)
				seen[details[0]] = true
			}
			if !seen[d] {
				seen[d] = true
				details = append(details, d)
			}
		}
	}
	if len(details) > 1 {
		slices.SortFunc(details, func(x, y OverlapDetail) int {
			if x.Path != y.Path {
				return strings.Compare(x.Path, y.Path)
			}
			if x.Left != y.Left {
				return strings.Compare(x.Left, y.Left)
			}
			return strings.Compare(x.Right, y.Right)
		})
	}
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
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return ErrWorktreeRootUnverified
	}
	info, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorktreeRootUnverified, err)
	}
	if !info.IsDir() {
		return ErrWorktreeRootUnverified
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
			return fmt.Errorf("не удалось проверить путь %q: %w", name, err)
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
			if err != nil {
				return fmt.Errorf("не удалось исключить вложенный репозиторий в пути %q: %w", name, err)
			}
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
		return nil, fmt.Errorf("не удалось сравнить деревья коммитов Git: %w", err)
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

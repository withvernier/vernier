// Package freshness inspects the source files and Git history used to build Vernier.
package freshness

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var commandRoots = []string{"cmd/vrn", "cmd/vrn-agent", "cmd/vrn-desk"}

const migrationRoot = "internal/desk/sql/migrations"
const usageSpecsRoot = "internal/openspec/usage_specs"

var goRoots = append(slices.Clone(commandRoots), "internal")
var webExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".css", ".html", ".json", ".svg"}
var buildFiles = []string{
	"go.mod", "go.sum", "go.work", "go.work.sum",
	"web/package.json", "web/bun.lock", "web/bun.lockb",
	"web/index.html", "web/tsconfig.json", "web/vite.config.ts",
	"internal/desk/tables.sql", "internal/desk/state.sql", "internal/desk/extensions.sql",
	"internal/desk/sql/schema/schema.sql", "internal/desk/sql/schema/tables.sql", "internal/desk/sql/schema/extensions.sql",
	"internal/desk/ui/placeholder.txt", "skills/embed.go",
}

var buildFilesSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(buildFiles))
	for _, f := range buildFiles {
		m[f] = struct{}{}
	}
	return m
}()

const fastSourceLogWindow = 64

// Snapshot distinguishes the current HEAD from the last commit that
// changed build inputs. A deletion can make the binary stale even when
// the remaining files all predate it.
type Snapshot struct {
	External   bool
	Known      bool
	NewestFile string
	NewestTime time.Time
	HeadSHA    string
	HeadTime   time.Time
	SourceTime time.Time
	Deleted    string
}

// Inspect reads local timestamps and, for Git checkouts, first-parent history.
// Without Git, a matching file is sufficient to determine freshness.
func Inspect(ctx context.Context, dir string, inGit bool) Snapshot {
	if !hasVernierSources(ctx, dir, inGit) {
		return Snapshot{External: true}
	}
	var snap Snapshot
	if !inGit {
		snap.NewestFile, snap.NewestTime = newestSourceFile(dir)
		snap.Known = snap.NewestFile != ""
		return snap
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.NewestFile, snap.NewestTime = newestSourceFile(dir)
	}()

	const format = "--format=%H%x00%ct"
	head, headErr := runGit(ctx, dir, "log", "-1", format)
	snap.HeadSHA, snap.HeadTime = parseCommit(head)
	if headErr != nil || snap.HeadTime.IsZero() {
		wg.Wait()
		return snap
	}

	var (
		sourceTime  time.Time
		sourceErr   error
		deletedPath string
		deletionErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		sourceTime, sourceErr = latestSourceCommitTime(ctx, dir)
	}()
	go func() {
		defer wg.Done()
		deletedPath, deletionErr = firstDeletedSourceFile(ctx, dir)
	}()
	wg.Wait()

	snap.SourceTime = sourceTime
	snap.Deleted = deletedPath
	snap.Known = sourceErr == nil && !snap.SourceTime.IsZero() && deletionErr == nil
	return snap
}

func latestSourceCommitTime(ctx context.Context, dir string) (time.Time, error) {
	args := append([]string{
		"log", "-n", strconv.Itoa(fastSourceLogWindow),
		"--first-parent", "-m", "--no-renames", "--name-only", "-z",
		"--format=%x1e%ct%x00", "--",
	}, coarsePaths()...)
	raw, err := runGit(ctx, dir, args...)
	if err == nil {
		if ts, found := parseFirstMatchingCommitTime(raw); found {
			return ts, nil
		}
		// Fewer than fastSourceLogWindow commits exist in the repo under coarsePaths:
		// no matching build source commit exists at all.
		if strings.Count(raw, "\x1e") < fastSourceLogWindow {
			return time.Time{}, nil
		}
	}
	// Fallback when the last fastSourceLogWindow commits only touched excluded paths (e.g. *_test.go).
	const format = "--format=%H%x00%ct"
	fallbackArgs := append([]string{"log", "-1", "--first-parent", format, "--"}, pathspecs()...)
	product, productErr := runGit(ctx, dir, fallbackArgs...)
	if productErr != nil {
		return time.Time{}, productErr
	}
	_, ts := parseCommit(product)
	return ts, nil
}

func parseFirstMatchingCommitTime(raw string) (time.Time, bool) {
	for rec := range strings.SplitSeq(raw, "\x1e") {
		if rec == "" {
			continue
		}
		tsRaw, rest, ok := strings.Cut(rec, "\x00")
		if !ok {
			continue
		}
		sec, err := strconv.ParseInt(strings.TrimSpace(tsRaw), 10, 64)
		if err != nil {
			continue
		}
		for p := range strings.SplitSeq(rest, "\x00") {
			p = strings.TrimLeft(p, "\r\n")
			if p == "" {
				continue
			}
			if isBuildSourcePath(p) {
				return time.Unix(sec, 0).UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func firstDeletedSourceFile(ctx context.Context, dir string) (string, error) {
	raw, err := runGit(ctx, dir, "diff", "--no-renames", "--name-only", "--diff-filter=D", "-z", "HEAD")
	if err != nil {
		return "", err
	}
	for p := range strings.SplitSeq(raw, "\x00") {
		if p != "" && isBuildSourcePath(p) {
			return p, nil
		}
	}
	return "", nil
}

func coarsePaths() []string {
	paths := make([]string, 0, len(buildFiles)+len(goRoots)+3)
	paths = append(paths, buildFiles...)
	paths = append(paths, goRoots...)
	paths = append(paths, "skills", "web/src", "web/public")
	return paths
}

func isBuildSourcePath(relPath string) bool {
	relPath = filepath.ToSlash(strings.TrimSpace(relPath))
	if relPath == "" {
		return false
	}
	if _, ok := buildFilesSet[relPath]; ok {
		return true
	}
	for _, root := range []string{migrationRoot, usageSpecsRoot, "skills", "web/src", "web/public"} {
		if rel, ok := strings.CutPrefix(relPath, root+"/"); ok {
			return !hasSkippedSegment(rel) && isSource(root, pathBase(rel))
		}
	}
	for _, root := range goRoots {
		if rel, ok := strings.CutPrefix(relPath, root+"/"); ok {
			return !hasSkippedSegment(rel) && isSource(root, pathBase(rel))
		}
	}
	return false
}

func hasSkippedSegment(rel string) bool {
	idx := strings.LastIndexByte(rel, '/')
	if idx < 0 {
		return false
	}
	for seg := range strings.SplitSeq(rel[:idx], "/") {
		if seg != "" && skipDir(seg) {
			return true
		}
	}
	return false
}

func pathBase(rel string) string {
	if idx := strings.LastIndexByte(rel, '/'); idx >= 0 {
		return rel[idx+1:]
	}
	return rel
}

func hasVernierSources(ctx context.Context, dir string, inGit bool) bool {
	for _, root := range commandRoots {
		if info, err := os.Stat(filepath.Join(dir, root)); err == nil && info.IsDir() {
			return true
		}
	}
	// The last CLI source directory may have been deleted in this checkout or in HEAD.
	if inGit {
		out, err := runGit(ctx, dir, append([]string{"log", "-1", "--format=%H", "--"}, commandRoots...)...)
		return err == nil && strings.TrimSpace(out) != ""
	}
	return false
}

func newestSourceFile(repoRoot string) (string, time.Time) {
	var newestFile string
	var newestMtime time.Time
	consider := func(path string, info fs.FileInfo) {
		if !info.Mode().IsRegular() || !info.ModTime().After(newestMtime) {
			return
		}
		newestMtime = info.ModTime().UTC()
		newestFile = path
	}

	roots := append(slices.Clone(goRoots),
		"skills", "web/src", "web/public", migrationRoot, usageSpecsRoot)
	for _, root := range roots {
		subPath := filepath.Join(repoRoot, root)
		_ = filepath.WalkDir(subPath, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				if path != subPath && skipDir(entry.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !isSource(root, entry.Name()) {
				return nil
			}
			relative, relErr := filepath.Rel(repoRoot, path)
			info, infoErr := entry.Info()
			if relErr == nil && infoErr == nil {
				consider(filepath.ToSlash(relative), info)
			}
			return nil
		})
	}
	for _, path := range buildFiles {
		if info, err := os.Stat(filepath.Join(repoRoot, path)); err == nil {
			consider(path, info)
		}
	}
	return newestFile, newestMtime
}

func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "__tests__"
}

func isSource(root, name string) bool {
	switch root {
	case "skills":
		return strings.HasSuffix(name, ".md") || name == "openai.yaml"
	case migrationRoot:
		return strings.HasSuffix(name, ".sql")
	case usageSpecsRoot:
		return strings.HasSuffix(name, ".md")
	case "web/src", "web/public":
		name = strings.ToLower(name)
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		if strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") ||
			strings.HasSuffix(stem, "-test-fixtures") {
			return false
		}
		return slices.Contains(webExtensions, ext)
	default:
		return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
	}
}

func pathspecs() []string {
	paths := slices.Clone(buildFiles)
	for _, root := range goRoots {
		paths = append(paths, ":(glob)"+root+"/**/*.go")
	}
	paths = append(paths, ":(glob)skills/**/*.md", ":(glob)skills/**/openai.yaml",
		":(glob)"+migrationRoot+"/**/*.sql",
		":(glob)"+usageSpecsRoot+"/**/*.md",
	)
	for _, root := range []string{"web/src", "web/public"} {
		prefix := root + "/**/*"
		for _, ext := range webExtensions {
			paths = append(paths,
				":(glob,icase)"+prefix+ext,
				":(exclude,glob,icase)"+prefix+".test"+ext,
				":(exclude,glob,icase)"+prefix+".spec"+ext,
				":(exclude,glob,icase)"+prefix+"-test-fixtures"+ext,
			)
		}
	}
	return append(paths,
		":(exclude,glob)**/*_test.go",
		":(exclude,glob)**/.*/**",
		":(exclude,glob)**/node_modules/**",
		":(exclude,glob)**/testdata/**",
		":(exclude,glob)**/__tests__/**",
	)
}

func parseCommit(out string) (string, time.Time) {
	sha, ts, ok := strings.Cut(strings.TrimSpace(out), "\x00")
	if !ok {
		return "", time.Time{}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return sha, time.Time{}
	}
	return sha, time.Unix(sec, 0).UTC()
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	return string(out), err
}

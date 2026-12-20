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
	snap.NewestFile, snap.NewestTime = newestSourceFile(dir)
	if !inGit {
		snap.Known = snap.NewestFile != ""
		return snap
	}
	const format = "--format=%H%x00%ct"
	head, headErr := runGit(ctx, dir, "log", "-1", format)
	snap.HeadSHA, snap.HeadTime = parseCommit(head)
	if headErr != nil || snap.HeadTime.IsZero() {
		return snap
	}
	paths := pathspecs()
	// Compare merges against the target's first parent, so merge commits only
	// count when they bring source changes into the branch.
	args := append([]string{"log", "-1", "--first-parent", format, "--"}, paths...)
	product, productErr := runGit(ctx, dir, args...)
	_, snap.SourceTime = parseCommit(product)
	args = append([]string{"diff", "--no-renames", "--name-only", "--diff-filter=D", "-z", "HEAD", "--"}, paths...)
	deleted, deletionErr := runGit(ctx, dir, args...)
	snap.Deleted, _, _ = strings.Cut(deleted, "\x00")
	snap.Known = productErr == nil && !snap.SourceTime.IsZero() && deletionErr == nil
	return snap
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

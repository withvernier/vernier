package agentcli

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var freshnessCommandRoots = []string{"cmd/vrn", "cmd/vrn-agent", "cmd/vrn-desk"}

const freshnessMigrationRoot = "internal/desk/sql/migrations"
const freshnessUsageSpecsRoot = "internal/openspec/usage_specs"

var freshnessGoRoots = append(append([]string(nil), freshnessCommandRoots...), "internal")
var freshnessWebExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".css", ".html", ".json", ".svg"}
var freshnessBuildFiles = []string{
	"go.mod", "go.sum", "go.work", "go.work.sum",
	"web/package.json", "web/bun.lock", "web/bun.lockb",
	"web/index.html", "web/tsconfig.json", "web/vite.config.ts",
	"internal/desk/tables.sql", "internal/desk/state.sql", "internal/desk/extensions.sql",
	"internal/desk/ui/placeholder.txt", "skills/embed.go",
}

type freshnessMetadata struct {
	headSHA    string
	headTime   time.Time
	sourceTime time.Time
	deleted    string
	known      bool
}

func checkBinaryFreshness(ctx context.Context, repoRoot string, inGit bool, exePath string) (object, bool) {
	if strings.TrimSpace(exePath) == "" {
		return object{"ok": false, "stale": false, "status": "error", "error": "не удалось определить путь бинарника"}, false
	}
	resolvedExe := exePath
	if eval, err := filepath.EvalSymlinks(exePath); err == nil {
		resolvedExe = eval
	}
	exeInfo, err := os.Stat(resolvedExe)
	if err != nil {
		return object{"ok": false, "stale": false, "status": "error", "binary_path": resolvedExe, "error": err.Error()}, false
	}
	binMtime := exeInfo.ModTime().UTC()
	res := object{
		"ok": true, "stale": false, "status": "fresh",
		"binary_path": resolvedExe, "binary_mtime": binMtime.Format(time.RFC3339),
	}
	if !hasVernierSources(ctx, repoRoot, inGit) {
		res["status"] = "external_repo"
		return res, true
	}

	newestFile, newestMtime := findNewestSourceFile(repoRoot)
	if newestFile != "" {
		res["newest_source"] = newestFile
		res["newest_source_mtime"] = newestMtime.Format(time.RFC3339)
	}
	metadata := freshnessMetadata{known: !inGit && newestFile != ""}
	if inGit {
		metadata = readFreshnessMetadata(ctx, repoRoot)
	}
	if metadata.headSHA != "" {
		res["head_sha"] = metadata.headSHA
	}
	if !metadata.headTime.IsZero() {
		res["head_time"] = metadata.headTime.Format(time.RFC3339)
	}

	switch {
	case metadata.deleted != "":
		res["reason"] = fmt.Sprintf("исходный файл удалён: %s", metadata.deleted)
	case newestMtime.After(binMtime):
		res["reason"] = fmt.Sprintf("бинарник старше исходного файла %s", newestFile)
	case metadata.sourceTime.After(binMtime):
		res["reason"] = "бинарник старше последнего коммита, изменившего исходники или зависимости"
	case !metadata.known:
		res["ok"], res["status"] = false, "unknown"
		res["reason"] = "не удалось определить актуальность по исходникам и метаданным Git"
		return res, false
	default:
		return res, true
	}
	res["ok"], res["stale"], res["status"] = false, true, "stale"
	return res, false
}

func hasVernierSources(ctx context.Context, dir string, inGit bool) bool {
	for _, root := range freshnessCommandRoots {
		if info, err := os.Stat(filepath.Join(dir, root)); err == nil && info.IsDir() {
			return true
		}
	}
	// The last CLI source directory may have been deleted in this checkout or in HEAD.
	if inGit {
		out, err := freshnessGit(ctx, dir, append([]string{"log", "-1", "--format=%H", "--"}, freshnessCommandRoots...)...)
		return err == nil && strings.TrimSpace(out) != ""
	}
	return false
}

func findNewestSourceFile(repoRoot string) (string, time.Time) {
	var newestFile string
	var newestMtime time.Time
	consider := func(path string, info fs.FileInfo) {
		if !info.Mode().IsRegular() || !info.ModTime().After(newestMtime) {
			return
		}
		newestMtime = info.ModTime().UTC()
		newestFile = path
	}

	roots := append(append([]string(nil), freshnessGoRoots...),
		"skills", "web/src", "web/public", freshnessMigrationRoot, freshnessUsageSpecsRoot)
	for _, root := range roots {
		subPath := filepath.Join(repoRoot, root)
		_ = filepath.WalkDir(subPath, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				if path != subPath && skipFreshnessDir(entry.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !isFreshnessSource(root, entry.Name()) {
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
	for _, path := range freshnessBuildFiles {
		if info, err := os.Stat(filepath.Join(repoRoot, path)); err == nil {
			consider(path, info)
		}
	}
	return newestFile, newestMtime
}

func skipFreshnessDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "__tests__"
}

func isFreshnessSource(root, name string) bool {
	switch root {
	case "skills":
		return strings.HasSuffix(name, ".md") || name == "openai.yaml"
	case freshnessMigrationRoot:
		return strings.HasSuffix(name, ".sql")
	case freshnessUsageSpecsRoot:
		return strings.HasSuffix(name, ".md")
	case "web/src", "web/public":
		name = strings.ToLower(name)
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		if strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") ||
			strings.HasSuffix(stem, "-test-fixtures") {
			return false
		}
		for _, supported := range freshnessWebExtensions {
			if ext == supported {
				return true
			}
		}
		return false
	default:
		return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
	}
}

func freshnessPathspecs() []string {
	paths := append([]string(nil), freshnessBuildFiles...)
	for _, root := range freshnessGoRoots {
		paths = append(paths, ":(glob)"+root+"/**/*.go")
	}
	paths = append(paths, ":(glob)skills/**/*.md", ":(glob)skills/**/openai.yaml",
		":(glob)"+freshnessMigrationRoot+"/**/*.sql",
		":(glob)"+freshnessUsageSpecsRoot+"/**/*.md",
	)
	for _, root := range []string{"web/src", "web/public"} {
		for _, ext := range freshnessWebExtensions {
			prefix := root + "/**/*"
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

func readFreshnessMetadata(ctx context.Context, dir string) freshnessMetadata {
	const format = "--format=%H%x00%ct"
	head, headErr := freshnessGit(ctx, dir, "log", "-1", format)
	headSHA, headTime := parseFreshnessCommit(head)
	metadata := freshnessMetadata{headSHA: headSHA, headTime: headTime}
	if headErr != nil || headTime.IsZero() {
		return metadata
	}
	paths := freshnessPathspecs()
	// Compare merges against the target's first parent, so merge commits only
	// count when they bring source changes into the branch.
	args := append([]string{"log", "-1", "--first-parent", format, "--"}, paths...)
	product, productErr := freshnessGit(ctx, dir, args...)
	_, metadata.sourceTime = parseFreshnessCommit(product)
	args = append([]string{"diff", "--no-renames", "--name-only", "--diff-filter=D", "-z", "HEAD", "--"}, paths...)
	deleted, deletionErr := freshnessGit(ctx, dir, args...)
	metadata.deleted, _, _ = strings.Cut(deleted, "\x00")
	metadata.known = productErr == nil && !metadata.sourceTime.IsZero() && deletionErr == nil
	return metadata
}

func parseFreshnessCommit(out string) (string, time.Time) {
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

func freshnessGit(ctx context.Context, dir string, args ...string) (string, error) {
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

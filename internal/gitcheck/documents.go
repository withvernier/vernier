package gitcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"testing/fstest"
	"time"

	"vernier/internal/langast"
	"vernier/internal/runtimeconfig"
)

const (
	defaultDocumentsMaxFiles = 4096
	defaultDocumentsMaxBytes = 16 << 20
)

// Documents reads ordinary files from one commit. No checkout or Git filters are involved.
func (r Repository) Documents(ctx context.Context, sha string, include func(string) bool, dirs ...string) (map[string]string, error) {
	return r.DocumentsWithLimit(ctx, sha, defaultDocumentsMaxFiles, defaultDocumentsMaxBytes, include, dirs...)
}

// DocumentsWithLimit reads ordinary files from one commit within explicit file-count and total-byte caps.
func (r Repository) DocumentsWithLimit(ctx context.Context, sha string, maxFiles, maxBytes int, include func(string) bool, dirs ...string) (map[string]string, error) {
	invalid := errors.New("не удалось прочитать документы Git")
	if !shaPattern.MatchString(sha) || len(dirs) == 0 || maxFiles <= 0 || maxBytes <= 0 {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := r.git(ctx, append([]string{"--literal-pathspecs", "ls-tree", "-rlz", "--full-tree", sha, "--"}, dirs...)...)
	if err != nil {
		return nil, invalid
	}
	type entry struct {
		path, oid string
		size      int
	}
	var files []entry
	var input strings.Builder
	total := 0
	for line := range strings.SplitSeq(list, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok || !include(name) {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 4 || (f[0] != "100644" && f[0] != "100755") || f[1] != "blob" || !shaPattern.MatchString(f[2]) {
			return nil, invalid
		}
		n, e := strconv.Atoi(f[3])
		if e != nil || n < 0 || n > maxBytes-total || len(files) >= maxFiles {
			return nil, invalid
		}
		total += n
		files = append(files, entry{name, f[2], n})
		input.WriteString(f[2] + "\n")
	}
	out := map[string]string{}
	if len(files) == 0 {
		return out, nil
	}
	cmd := r.gitCommand(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(input.String())
	data, err := cmd.Output()
	if err != nil {
		return nil, invalid
	}
	for _, f := range files {
		header, rest, ok := bytes.Cut(data, []byte("\n"))
		if !ok || string(header) != f.oid+" blob "+strconv.Itoa(f.size) || len(rest) <= f.size || rest[f.size] != '\n' {
			return nil, invalid
		}
		out[f.path] = string(rest[:f.size])
		data = rest[f.size+1:]
	}
	return out, nil
}

// SourceTreeFS returns an in-memory fs.FS snapshot of production source files
// (.go, .ts, .tsx, go.mod, tsconfig*.json), the root .ctxignore, and tracked
// non-excluded asset paths at commit sha, excluding node_modules, vendor, dist,
// and internal/desk/ui.
func (r Repository) SourceTreeFS(ctx context.Context, sha string) (fs.FS, error) {
	invalid := errors.New("не удалось прочитать дерево исходников Git")
	if !shaPattern.MatchString(sha) {
		return nil, invalid
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return nil, err
	}
	limits := cfg.Integrations
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := r.git(ctx, "--literal-pathspecs", "ls-tree", "-rlz", "--full-tree", sha)
	if err != nil {
		return nil, invalid
	}
	type entry struct {
		path, oid string
		size      int
	}
	mapFS := make(fstest.MapFS)
	var toFetch []entry
	var input strings.Builder
	total := 0
	for line := range strings.SplitSeq(list, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok || name == "" || isExcludedSourceTreePath(name) {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 4 || (f[0] != "100644" && f[0] != "100755") || f[1] != "blob" || !shaPattern.MatchString(f[2]) {
			continue
		}
		n, e := strconv.Atoi(f[3])
		if e != nil || n < 0 {
			continue
		}
		if !needsSourceTreeBody(name) {
			mapFS[name] = &fstest.MapFile{Mode: 0o644}
			continue
		}
		if n > limits.TreeMaxBytes-total {
			return nil, fmt.Errorf("%w: превышен предел integrations.tree_max_bytes (%d)", invalid, limits.TreeMaxBytes)
		}
		if len(toFetch) >= limits.TreeMaxFiles {
			return nil, fmt.Errorf("%w: превышен предел integrations.tree_max_files (%d)", invalid, limits.TreeMaxFiles)
		}
		total += n
		toFetch = append(toFetch, entry{name, f[2], n})
		input.WriteString(f[2] + "\n")
	}
	if len(toFetch) == 0 {
		return mapFS, nil
	}
	cmd := r.gitCommand(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(input.String())
	data, err := cmd.Output()
	if err != nil {
		return nil, invalid
	}
	for _, f := range toFetch {
		header, rest, ok := bytes.Cut(data, []byte("\n"))
		if !ok || string(header) != f.oid+" blob "+strconv.Itoa(f.size) || len(rest) <= f.size || rest[f.size] != '\n' {
			return nil, invalid
		}
		mapFS[f.path] = &fstest.MapFile{
			Data: rest[:f.size:f.size],
			Mode: 0o644,
		}
		data = rest[f.size+1:]
	}
	return mapFS, nil
}

func isExcludedSourceTreePath(p string) bool {
	if p == "internal/desk/ui" || strings.HasPrefix(p, "internal/desk/ui/") {
		return true
	}
	if strings.HasSuffix(p, ".d.ts") || strings.HasSuffix(p, ".d.mts") || strings.HasSuffix(p, ".d.cts") {
		return true
	}
	if langast.IsTestPath(p) {
		return true
	}
	for seg := range strings.SplitSeq(p, "/") {
		if langast.IsExcludedDir(seg) {
			return true
		}
	}
	return false
}

func needsSourceTreeBody(p string) bool {
	return p == ".ctxignore" || langast.IsBuildMarker(p) || langast.IsSourcePath(p)
}

// FileCommitInfo describes the most recent commit that modified a tracked file.
type FileCommitInfo struct {
	SHA       string
	ShortSHA  string
	UpdatedAt string
}

// FileLastModified computes the last-modified commit metadata for files under dirs at commit sha
// in a single git log pass.
func (r Repository) FileLastModified(ctx context.Context, sha string, dirs ...string) (map[string]FileCommitInfo, error) {
	invalid := errors.New("не удалось прочитать историю файлов Git")
	if !shaPattern.MatchString(sha) || len(dirs) == 0 {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	args := append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"--literal-pathspecs",
		"log",
		"--format=%x1e%H%x1f%cI",
		"--name-only",
		"-z",
		sha,
		"--",
	}, dirs...)
	cmd := r.gitCommand(ctx, args...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	raw, err := cmd.Output()
	if err != nil {
		return nil, invalid
	}
	out := make(map[string]FileCommitInfo)
	for record := range strings.SplitSeq(string(raw), "\x1e") {
		if record == "" {
			continue
		}
		header, rest, ok := strings.Cut(record, "\x00")
		if !ok {
			continue
		}
		fullSHA, committedAt, ok := strings.Cut(strings.TrimSpace(header), "\x1f")
		if !ok || !shaPattern.MatchString(fullSHA) {
			continue
		}
		shortSHA := fullSHA
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		info := FileCommitInfo{
			SHA:       fullSHA,
			ShortSHA:  shortSHA,
			UpdatedAt: strings.TrimSpace(committedAt),
		}
		for filePath := range strings.SplitSeq(rest, "\x00") {
			p := strings.TrimPrefix(filePath, "\n")
			p = strings.TrimPrefix(p, "\r\n")
			if p == "" {
				continue
			}
			if _, seen := out[p]; !seen {
				out[p] = info
			}
		}
	}
	return out, nil
}

package deskcmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const mergeSyncNextHint = "Разрешите конфликты, выполните git add и vrn-agent merge-sync --continue"

type MergeSyncCmd struct {
	Continue bool   `name:"continue" help:"Завершить слияние после разрешения конфликтов и проверки маркеров."`
	Abort    bool   `name:"abort" help:"Отменить незавершённое слияние."`
	Target   string `name:"target" help:"Целевая ветка для слияния (по умолчанию из vrn-desk или main)."`
	Dir      string `name:"dir" default:"." help:"Каталог Git worktree."`
}

func (c *MergeSyncCmd) Run(r *Context) error {
	res, err := c.execute(r)
	return r.WriteJSON(res, err)
}

func (c *MergeSyncCmd) execute(r *Context) (object, error) {
	if c.Continue && c.Abort {
		return nil, errors.New("флаги --continue и --abort взаимоисключающие")
	}
	dir := strings.TrimSpace(c.Dir)
	if dir == "" {
		dir = "."
	}
	topDir, err := mergeSyncGit(r.Ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || topDir == "" {
		return nil, errors.New("каталог не является рабочим деревом Git")
	}
	if resolved, err := filepath.EvalSymlinks(topDir); err == nil {
		topDir = resolved
	}
	branch, err := mergeSyncGit(r.Ctx, topDir, "symbolic-ref", "--short", "HEAD")
	if err != nil || branch == "" {
		return nil, errors.New("merge-sync запрещён в detached HEAD")
	}

	if c.Abort {
		return c.runAbort(r.Ctx, topDir, branch)
	}
	target := c.ResolveTargetBranch(r, topDir, branch)
	if c.Continue {
		return c.runContinue(r.Ctx, topDir, branch, target)
	}
	return c.runStart(r.Ctx, topDir, branch, target)
}

func (c *MergeSyncCmd) ResolveTargetBranch(r *Context, topDir, branch string) string {
	if explicit := strings.TrimSpace(c.Target); explicit != "" {
		return explicit
	}
	if r != nil && r.Client.HTTP != nil {
		shortCtx, cancel := context.WithTimeout(r.Ctx, 750*time.Millisecond)
		defer cancel()
		if s, err := r.Client.ReadSummary(shortCtx); err == nil {
			for _, t := range s.Data.Tasks {
				for _, u := range t.Runs {
					if (u.Root == topDir || u.Branch == branch) && strings.TrimSpace(t.Branch) != "" {
						return strings.TrimSpace(t.Branch)
					}
				}
			}
			if active := strings.TrimSpace(s.ActiveBranch); active != "" {
				return active
			}
			if repo, ok := s.Repos[s.Project]; ok && strings.TrimSpace(repo.Branch) != "" {
				return strings.TrimSpace(repo.Branch)
			}
		}
	}
	return "main"
}

func (c *MergeSyncCmd) runAbort(ctx context.Context, topDir, branch string) (object, error) {
	if !HasMergeHead(ctx, topDir) {
		return nil, errors.New("в worktree нет активного слияния (MERGE_HEAD отсутствует)")
	}
	if _, err := mergeSyncGit(ctx, topDir, "merge", "--abort"); err != nil {
		return nil, fmt.Errorf("не удалось отменить слияние: %w", err)
	}
	head, err := mergeSyncGit(ctx, topDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	return object{
		"status": "aborted",
		"branch": branch,
		"head":   head,
	}, nil
}

func (c *MergeSyncCmd) runContinue(ctx context.Context, topDir, branch, target string) (object, error) {
	if !HasMergeHead(ctx, topDir) {
		return nil, errors.New("в worktree нет активного слияния (MERGE_HEAD отсутствует)")
	}
	unmerged, err := listUnmergedFiles(ctx, topDir)
	if err != nil {
		return nil, err
	}
	if len(unmerged) > 0 {
		return object{
			"status":    "conflict",
			"branch":    branch,
			"target":    target,
			"conflicts": unmerged,
			"next":      mergeSyncNextHint,
		}, errors.New("остались неразрешённые конфликтующие файлы")
	}
	paths, err := listMergeCheckFiles(ctx, topDir)
	if err != nil {
		return nil, err
	}
	markerFiles, err := scanConflictMarkers(topDir, paths)
	if err != nil {
		return nil, err
	}
	if len(markerFiles) > 0 {
		return object{
			"status":       "conflict_markers",
			"branch":       branch,
			"marker_files": markerFiles,
		}, fmt.Errorf("обнаружены незакрытые маркеры конфликта: %s", strings.Join(markerFiles, ", "))
	}
	commitArgs := append(identityFallbackArgs(ctx, topDir), "commit", "--no-edit")
	if _, err := mergeSyncGit(ctx, topDir, commitArgs...); err != nil {
		return nil, fmt.Errorf("не удалось завершить merge-коммит: %w", err)
	}
	head, err := mergeSyncGit(ctx, topDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	return object{
		"status": "synced",
		"branch": branch,
		"target": target,
		"head":   head,
	}, nil
}

func (c *MergeSyncCmd) runStart(ctx context.Context, topDir, branch, target string) (object, error) {
	if branch == target {
		return nil, fmt.Errorf("merge-sync запрещён на целевой ветке %q", target)
	}
	if HasMergeHead(ctx, topDir) {
		return nil, errors.New("в worktree уже активно слияние (MERGE_HEAD); используйте --continue или --abort")
	}
	statusOut, err := mergeSyncGitRaw(ctx, topDir, "status", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("не удалось проверить статус рабочего дерева: %w", err)
	}
	if strings.TrimSpace(statusOut) != "" {
		return nil, errors.New("рабочее дерево содержит незакоммиченные изменения; зафиксируйте или очистите их перед merge-sync")
	}
	if _, err := mergeSyncGit(ctx, topDir, "rev-parse", "--verify", "--quiet", target+"^{commit}"); err != nil {
		return nil, fmt.Errorf("целевая ветка %q не найдена", target)
	}

	mergeArgs := append(identityFallbackArgs(ctx, topDir), "merge", "--no-edit", target)
	if _, err := mergeSyncGit(ctx, topDir, mergeArgs...); err != nil {
		if HasMergeHead(ctx, topDir) {
			conflicts, listErr := listUnmergedFiles(ctx, topDir)
			if listErr != nil {
				return nil, listErr
			}
			return object{
				"status":    "conflict",
				"branch":    branch,
				"target":    target,
				"conflicts": conflicts,
				"next":      mergeSyncNextHint,
			}, fmt.Errorf("конфликт слияния с %s (%d файлов)", target, len(conflicts))
		}
		return nil, fmt.Errorf("ошибка git merge %s: %w", target, err)
	}
	head, err := mergeSyncGit(ctx, topDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	return object{
		"status": "synced",
		"branch": branch,
		"target": target,
		"head":   head,
	}, nil
}

func HasMergeHead(ctx context.Context, dir string) bool {
	_, err := mergeSyncGit(ctx, dir, "rev-parse", "-q", "--verify", "MERGE_HEAD")
	return err == nil
}

func listUnmergedFiles(ctx context.Context, dir string) ([]string, error) {
	raw, err := mergeSyncGitRaw(ctx, dir, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	return parseNullPaths(raw), nil
}

func listMergeCheckFiles(ctx context.Context, dir string) ([]string, error) {
	seen := map[string]bool{}
	var paths []string
	add := func(list []string) {
		for _, p := range list {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	staged, err := mergeSyncGitRaw(ctx, dir, "diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
	if err != nil {
		return nil, err
	}
	add(parseNullPaths(staged))
	unstaged, err := mergeSyncGitRaw(ctx, dir, "diff", "--name-only", "--diff-filter=ACMR", "-z")
	if err != nil {
		return nil, err
	}
	add(parseNullPaths(unstaged))
	slices.Sort(paths)
	return paths, nil
}

func parseNullPaths(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for item := range strings.SplitSeq(raw, "\x00") {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	slices.Sort(out)
	return out
}

func scanConflictMarkers(topDir string, paths []string) ([]string, error) {
	var hits []string
	for _, rel := range paths {
		full := filepath.Join(topDir, filepath.FromSlash(rel))
		lineNums, err := FileConflictMarkerLines(full)
		if err != nil {
			return nil, fmt.Errorf("проверка маркеров в %s: %w", rel, err)
		}
		for _, line := range lineNums {
			hits = append(hits, fmt.Sprintf("%s:%d", rel, line))
		}
	}
	return hits, nil
}

func FileConflictMarkerLines(fullPath string) ([]int, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	// Skip binary files detected by NUL byte in the first 8 KiB.
	var probe [8192]byte
	n, readErr := f.Read(probe[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, readErr
	}
	if bytes.IndexByte(probe[:n], 0) >= 0 {
		return nil, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	var lines []int
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSuffix(sc.Text(), "\r")
		if isConflictMarkerLine(line) {
			lines = append(lines, lineNo)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func isConflictMarkerLine(line string) bool {
	if strings.HasPrefix(line, "<<<<<<<") || strings.HasPrefix(line, ">>>>>>>") || strings.HasPrefix(line, "|||||||") {
		return true
	}
	return line == "======="
}

func identityFallbackArgs(ctx context.Context, dir string) []string {
	var args []string
	if name, err := mergeSyncGit(ctx, dir, "config", "--get", "user.name"); err != nil || name == "" {
		args = append(args, "-c", "user.name=Vernier Agent")
	}
	if email, err := mergeSyncGit(ctx, dir, "config", "--get", "user.email"); err != nil || email == "" {
		args = append(args, "-c", "user.email=vrn-agent@local")
	}
	return args
}

func mergeSyncGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := mergeSyncGitRaw(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

func mergeSyncGitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return stdout.String(), fmt.Errorf("%w: %s", err, msg)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

package testguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"vernier/internal/gitcheck/gitcmd"
)

// CheckWorktreeTestWeakening compares supported test files between base commit and the live working tree.
func CheckWorktreeTestWeakening(ctx context.Context, r gitcmd.Repo, base, worktreeRoot string) (TestWeakeningReport, error) {
	if worktreeRoot == "" {
		worktreeRoot = r.Path
	}
	report := TestWeakeningReport{
		BaseSHA:      base,
		HeadSHA:      "worktree",
		FilesChecked: []string{},
		Findings:     []TestWeakeningFinding{},
	}
	rootInfo, err := os.Lstat(worktreeRoot)
	if !filepath.IsAbs(worktreeRoot) || filepath.Clean(worktreeRoot) != worktreeRoot || err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return report, errors.New("не удалось подтвердить корень рабочего дерева")
	}
	wt := gitcmd.Repo{Path: worktreeRoot, Branch: r.Branch, Timeout: r.Timeout}
	if err := wt.CheckCommit(ctx, base); err != nil {
		return report, err
	}

	candidates, err := collectWorktreeTestCandidates(ctx, wt, base)
	if err != nil {
		return report, err
	}

	rootFS, err := os.OpenRoot(worktreeRoot)
	if err != nil {
		return report, errors.New("не удалось открыть корень рабочего дерева")
	}
	defer rootFS.Close()

	paths := make([]string, 0, len(candidates))
	for name := range candidates {
		paths = append(paths, name)
	}
	slices.Sort(paths)

	analyzed := make([]analyzedTestFile, 0, len(paths))
	for _, name := range paths {
		if !gitcmd.ValidPath(name) {
			return report, fmt.Errorf("недопустимый путь %q в рабочем дереве", name)
		}
		c := candidates[name]
		if c.isSymlink {
			return report, fmt.Errorf("изменение символической ссылки %q запрещено", name)
		}
		report.FilesChecked = append(report.FilesChecked, name)

		var beforeSrc []byte
		if c.hasBefore {
			beforeSrc, err = wt.Blob(ctx, base, name)
			if err != nil {
				return report, err
			}
		}
		afterSrc, err := readWorktreeRegularFile(rootFS, name)
		if err != nil {
			return report, err
		}
		beforeTests, err := analyzeTestSource(name, beforeSrc)
		if err != nil {
			return report, err
		}
		afterTests, err := analyzeTestSource(name, afterSrc)
		if err != nil {
			return report, err
		}
		analyzed = append(analyzed, analyzedTestFile{
			path:        name,
			lang:        classifyTestFile(name),
			beforeTests: beforeTests,
			afterTests:  afterTests,
		})
	}

	report.Findings = compareAnalyzedTestFiles(analyzed)
	finalizeTestWeakeningReport(&report)
	return report, nil
}

type worktreeTestCandidate struct {
	hasBefore bool
	isSymlink bool
}

func collectWorktreeTestCandidates(ctx context.Context, r gitcmd.Repo, base string) (map[string]worktreeTestCandidate, error) {
	raw, err := r.Raw(ctx, "diff", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, "--")
	if err != nil {
		return nil, errors.New("не удалось сравнить рабочее дерево с базовым коммитом Git")
	}
	diffEntries, err := parseRawDiffZ(raw)
	if err != nil {
		return nil, err
	}

	candidates := map[string]worktreeTestCandidate{}
	for _, e := range diffEntries {
		if classifyTestFile(e.path) == langNone {
			continue
		}
		candidates[e.path] = worktreeTestCandidate{
			hasBefore: e.status != "A" && e.oldMode != "000000",
			isSymlink: e.newMode == "120000",
		}
	}

	untrackedRaw, err := r.Raw(ctx, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return nil, errors.New("не удалось получить список неотслеживаемых файлов Git")
	}
	for name := range strings.SplitSeq(string(untrackedRaw), "\x00") {
		if name == "" || classifyTestFile(name) == langNone {
			continue
		}
		if _, exists := candidates[name]; !exists {
			candidates[name] = worktreeTestCandidate{hasBefore: false}
		}
	}
	return candidates, nil
}

func readWorktreeRegularFile(rootFS *os.Root, rel string) ([]byte, error) {
	parts := strings.Split(rel, "/")
	var current string
	for i, part := range parts {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		info, err := rootFS.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("не удалось проверить путь %q", rel)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("путь %q содержит символическую ссылку", rel)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, fmt.Errorf("часть пути %q не является каталогом", rel)
			}
			if gitcmd.HasNestedGit(rootFS, current) {
				return nil, fmt.Errorf("не удалось исключить вложенный репозиторий в пути %q", rel)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("путь %q не является обычным файлом", rel)
		}
		f, err := rootFS.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil, fmt.Errorf("не удалось прочитать файл %q", rel)
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !os.SameFile(info, fi) || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("путь %q не является обычным файлом", rel)
		}
		return io.ReadAll(f)
	}
	return nil, nil
}

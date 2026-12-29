package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

func MaterializeDerivedArtifacts(ctx context.Context, repo gitcheck.Repository, targetHead, mergeTreeOID string, rules []mergepolicy.DerivedArtifactRule, defaultTimeout time.Duration) (string, error) {
	currentTree := mergeTreeOID
	// Verify against the final candidate, even if a later build changes inputs.
	for _, verify := range []bool{false, true} {
		for _, rule := range rules {
			if bool(rule.VerifyOnly) != verify {
				continue
			}
			changed, err := repo.TreeDiffPaths(ctx, targetHead, currentTree)
			if err != nil {
				return "", err
			}
			if !AnyPathMatchesScope(changed, rule.Triggers) {
				continue
			}
			nextTree, err := runDerivedArtifactRule(ctx, repo, currentTree, rule, defaultTimeout)
			if err != nil {
				return "", err
			}
			currentTree = nextTree
		}
	}
	return currentTree, nil
}

func CreateScratchWorkspace(ctx context.Context, repo gitcheck.Repository) (tmpRoot, workDir, scratchGitDir string, err error) {
	commonDir, err := repo.CommonDir(ctx)
	if err != nil {
		return "", "", "", err
	}
	tmpRoot, err = os.MkdirTemp("", "vrn-derived-*")
	if err != nil {
		return "", "", "", fmt.Errorf("не удалось создать изолированный каталог материализации: %w", err)
	}
	if err := os.Chmod(tmpRoot, 0o700); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", fmt.Errorf("не удалось ограничить права каталога материализации: %w", err)
	}
	workDir = filepath.Join(tmpRoot, "work")
	scratchGitDir = filepath.Join(tmpRoot, "scratch.git")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", fmt.Errorf("не удалось подготовить рабочий каталог материализации: %w", err)
	}
	if err := initScratchGitRepo(ctx, scratchGitDir, filepath.Join(commonDir, "objects")); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", err
	}
	return tmpRoot, workDir, scratchGitDir, nil
}

func StageAndVerifyDerivedTree(ctx context.Context, scratchGitDir, workDir, baseTreeOID, afterIdx string, outputs []string) (string, []string, error) {
	if err := ensureNoNestedGitDir(workDir); err != nil {
		return "", nil, err
	}
	if _, err := RunScratchGit(ctx, scratchGitDir, workDir, afterIdx, "read-tree", baseTreeOID); err != nil {
		return "", nil, fmt.Errorf("не удалось подготовить индекс проверки материализации: %w", err)
	}
	if _, err := RunScratchGit(ctx, scratchGitDir, workDir, afterIdx, "add", "-A", "--force", "--", "."); err != nil {
		return "", nil, fmt.Errorf("не удалось проиндексировать результаты материализации: %w", err)
	}
	newTreeOID, err := RunScratchGit(ctx, scratchGitDir, workDir, afterIdx, "write-tree")
	if err != nil {
		return "", nil, fmt.Errorf("не удалось сформировать дерево результатов материализации: %w", err)
	}
	if newTreeOID == baseTreeOID {
		return baseTreeOID, nil, nil
	}
	diffRaw, err := RunScratchGitRaw(ctx, scratchGitDir, workDir, afterIdx,
		"diff-tree", "-r", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--ignore-submodules=none",
		baseTreeOID, newTreeOID, "--",
	)
	if err != nil {
		return "", nil, fmt.Errorf("не удалось вычислить дифф материализации: %w", err)
	}
	changedPaths, err := verifyDerivedDiff(workDir, diffRaw, outputs)
	if err != nil {
		return "", nil, err
	}
	return newTreeOID, changedPaths, nil
}

func runDerivedArtifactRule(ctx context.Context, repo gitcheck.Repository, baseTreeOID string, rule mergepolicy.DerivedArtifactRule, defaultTimeout time.Duration) (string, error) {
	tmpRoot, workDir, scratchGitDir, err := CreateScratchWorkspace(ctx, repo)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpRoot)

	beforeIdx := filepath.Join(tmpRoot, "before.index")
	if _, err := RunScratchGit(ctx, scratchGitDir, workDir, beforeIdx, "read-tree", baseTreeOID); err != nil {
		return "", fmt.Errorf("не удалось развернуть дерево слияния для материализации: %w", err)
	}
	if _, err := RunScratchGit(ctx, scratchGitDir, workDir, beforeIdx, "checkout-index", "-a", "-f"); err != nil {
		return "", fmt.Errorf("не удалось выгрузить файлы дерева слияния для материализации: %w", err)
	}
	timeout := rule.TimeoutSec.Duration()
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if err := RunDerivedWithTimeout(ctx, workDir, rule.Command, timeout); err != nil {
		return "", err
	}
	newTreeOID, changedPaths, err := StageAndVerifyDerivedTree(ctx, scratchGitDir, workDir, baseTreeOID, filepath.Join(tmpRoot, "after.index"), rule.Outputs)
	if err != nil {
		return "", err
	}
	if len(changedPaths) == 0 {
		return baseTreeOID, nil
	}
	if rule.VerifyOnly {
		return "", fmt.Errorf("%w (%d), первые пути %q", ErrDerivedVerifyOnlyDrift, len(changedPaths), changedPaths[:min(5, len(changedPaths))])
	}
	if err := repo.PublishVerifiedTree(ctx, baseTreeOID, newTreeOID, workDir, changedPaths); err != nil {
		return "", err
	}
	return newTreeOID, nil
}

func initScratchGitRepo(ctx context.Context, scratchGitDir, mainObjectsDir string) error {
	cmd := exec.CommandContext(ctx, "git",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"init", "--bare", "--template=", scratchGitDir,
	)
	cmd.Env = ScratchGitEnv("", "", "")
	if _, err := cmd.Output(); err != nil {
		return fmt.Errorf("не удалось инициализировать изолированное хранилище Git: %w", err)
	}
	alternatesPath := filepath.Join(scratchGitDir, "objects", "info", "alternates")
	if err := os.WriteFile(alternatesPath, []byte(mainObjectsDir+"\n"), 0600); err != nil {
		return fmt.Errorf("не удалось подключить alternates изолированного хранилища Git: %w", err)
	}
	return nil
}

func RunScratchGit(ctx context.Context, gitDir, workDir, indexFile string, args ...string) (string, error) {
	out, err := RunScratchGitRaw(ctx, gitDir, workDir, indexFile, args...)
	return strings.TrimSpace(string(out)), err
}

func RunScratchGitRaw(ctx context.Context, gitDir, workDir, indexFile string, args ...string) ([]byte, error) {
	fullArgs := append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = workDir
	cmd.Env = ScratchGitEnv(gitDir, workDir, indexFile)
	return cmd.Output()
}

func ScratchGitEnv(gitDir, workDir, indexFile string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	if gitDir != "" {
		env = append(env, "GIT_DIR="+gitDir)
	}
	if workDir != "" {
		env = append(env, "GIT_WORK_TREE="+workDir)
	}
	if indexFile != "" {
		env = append(env, "GIT_INDEX_FILE="+indexFile)
	}
	return env
}

func RunDerivedWithTimeout(ctx context.Context, workDir, command string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "sh", "-c", command)
	cmd.Dir = workDir
	cmd.Env = cleanDerivedCommandEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return nil
		}
		if killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			return killErr
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w (%w)", ErrDerivedMaterializationTimeout, cmdCtx.Err(), err)
		}
		trimmed := strings.TrimSpace(string(out))
		if len(trimmed) > 512 {
			trimmed = trimmed[:512]
		}
		if trimmed != "" {
			slog.Warn(fmt.Sprintf("derived regen command failed: %v: %s", err, trimmed))
		}
		if cmdCtx.Err() != nil {
			return fmt.Errorf("%w: %w (%w)", ErrDerivedMaterializationFailed, cmdCtx.Err(), err)
		}
		return fmt.Errorf("%w: %w", ErrDerivedMaterializationFailed, err)
	}
	return nil
}

func cleanDerivedCommandEnv(base []string) []string {
	out := make([]string, 0, len(base)+8)
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM",
			"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0",
			"GIT_CONFIG_KEY_1", "GIT_CONFIG_VALUE_1":
			continue
		default:
			out = append(out, entry)
		}
	}
	out = append(out,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.fsmonitor",
		"GIT_CONFIG_VALUE_1=false",
	)
	return out
}

func ensureNoNestedGitDir(workDir string) error {
	return filepath.WalkDir(workDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("не удалось проверить каталог материализации на вложенные .git: %w", walkErr)
		}
		if path == workDir {
			return nil
		}
		if strings.EqualFold(strings.TrimRight(d.Name(), " ."), ".git") {
			return ErrDerivedGitForbidden
		}
		return nil
	})
}

func verifyDerivedDiff(workDir string, raw []byte, outputs []string) ([]string, error) {
	var changed []string
	for rest := string(raw); rest != ""; {
		header, tail, hasHeader := strings.Cut(rest, "\x00")
		name, next, hasName := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !hasHeader || !hasName || len(fields) != 5 || !strings.HasPrefix(header, ":") {
			return nil, ErrDerivedDiffParse
		}
		newMode := fields[1]
		switch newMode {
		case "000000", "100644", "100755":
		case "120000":
			return nil, fmt.Errorf("%w %q", ErrDerivedSymlinkForbidden, name)
		default:
			return nil, fmt.Errorf("%w %q", ErrDerivedUnsupportedObject, name)
		}
		if _, err := gitcheck.NormalizeScope([]string{name}); err != nil {
			return nil, fmt.Errorf("%w %q: %w", ErrDerivedInvalidPath, name, err)
		}
		if !PathMatchesScopeList(name, outputs) {
			return nil, fmt.Errorf("%w: %q", ErrDerivedOutsideOutputs, name)
		}
		if newMode != "000000" {
			if err := VerifyDerivedWorkFile(workDir, name); err != nil {
				return nil, err
			}
		}
		changed = append(changed, name)
		rest = next
	}
	slices.Sort(changed)
	return slices.Compact(changed), nil
}

func VerifyDerivedWorkFile(workDir, relPath string) error {
	current := workDir
	target := filepath.Join(workDir, filepath.FromSlash(relPath))
	for part := range strings.SplitSeq(relPath, "/") {
		if strings.EqualFold(strings.TrimRight(part, " ."), ".git") {
			return fmt.Errorf("%w: %q", ErrDerivedGitForbidden, relPath)
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("не удалось проверить файл материализации %q: %w", relPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %q", ErrDerivedSymlinkForbidden, relPath)
		}
		if current == target {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%w: результат материализации %q не является обычным файлом", ErrDerivedUnsupportedObject, relPath)
			}
			return nil
		}
		if !info.IsDir() {
			return fmt.Errorf("%w: компонент пути материализации %q не является каталогом", ErrDerivedInvalidPath, relPath)
		}
	}
	return nil
}

func AnyPathMatchesScope(paths, scope []string) bool {
	for _, p := range paths {
		if PathMatchesScopeList(p, scope) {
			return true
		}
	}
	return false
}

func PathMatchesScopeList(path string, scope []string) bool {
	for _, entry := range scope {
		if strings.HasSuffix(entry, "/") {
			if strings.HasPrefix(path, entry) {
				return true
			}
		} else if path == entry {
			return true
		}
	}
	return false
}

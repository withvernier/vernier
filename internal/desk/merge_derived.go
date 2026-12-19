package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

var derivedCommandTimeout = 2 * time.Minute

type derivedMergeRule = schedule.DerivedRule

type resolvedDerivedMerge struct {
	repo                                          gitcheck.Repository
	source, targetHead, sha, commit, tree, checks string
	checkout                                      bool
}

type preparedMergeResult struct {
	preparedMerge
	derivedResolved *resolvedDerivedMerge
}

func matchDerivedConflictRules(conflicts []string, rules []derivedMergeRule) ([]derivedMergeRule, bool) {
	if len(conflicts) == 0 || len(rules) == 0 {
		return nil, false
	}
	for _, conflict := range conflicts {
		if !slices.ContainsFunc(rules, func(r derivedMergeRule) bool { return pathMatchesScopeList(conflict, r.Paths) }) {
			return nil, false
		}
	}
	var matched []derivedMergeRule
	for _, rule := range rules {
		if anyPathMatchesScope(conflicts, rule.Paths) {
			matched = append(matched, rule)
		}
	}
	return matched, true
}

func derivedTreeTransform(repo gitcheck.Repository, rules []DerivedArtifactRule) gitcheck.TreeTransform {
	if len(rules) == 0 {
		return nil
	}
	return func(tctx context.Context, targetHead, _, mergeTreeOID string) (string, error) {
		return materializeDerivedArtifacts(tctx, repo, targetHead, mergeTreeOID, rules)
	}
}

func planTriggersDerivedRules(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, rules []DerivedArtifactRule) (bool, string, error) {
	if len(rules) == 0 {
		return false, "", nil
	}
	tip := p.SHA
	if p.SyncHead != "" {
		tip = p.SyncHead
	}
	sourceTree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil {
		return false, "", err
	}
	changed, err := repo.TreeDiffPaths(ctx, p.TargetHead, sourceTree)
	if err != nil {
		return false, "", err
	}
	for _, rule := range rules {
		if anyPathMatchesScope(changed, rule.Triggers) {
			return true, sourceTree, nil
		}
	}
	return false, sourceTree, nil
}

func resolveDerivedThreeWayConflict(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, derivedRules []derivedMergeRule, artifactRules []DerivedArtifactRule) (string, string, error) {
	tmpRoot, workDir, scratchGitDir, err := createScratchWorkspace(ctx, repo)
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpRoot)

	mergeIdx := filepath.Join(tmpRoot, "merge.index")
	runMergeGit := func(args ...string) ([]byte, error) {
		return runScratchGitRaw(ctx, scratchGitDir, workDir, mergeIdx, append([]string{"-c", "core.bare=false"}, args...)...)
	}
	for _, step := range [][]string{
		{"update-ref", "--no-deref", "HEAD", plan.TargetHead},
		{"read-tree", plan.TargetHead},
		{"checkout-index", "-a", "-f"},
	} {
		if _, err := runMergeGit(step...); err != nil {
			return "", "", errors.New("не удалось подготовить изолированное дерево слияния")
		}
	}
	if _, mergeErr := runMergeGit("-c", "user.name=Vernier Desk", "-c", "user.email=vrn-desk@local", "merge", "--no-commit", "--no-ff", plan.SHA); mergeErr == nil {
		return "", "", errors.New("ожидался конфликт слияния в derived_paths")
	}
	unmergedRaw, err := runMergeGit("diff", "--name-only", "--diff-filter=U", "-z")
	conflicts := parseNullPaths(unmergedRaw)
	if err != nil || len(conflicts) == 0 {
		return "", "", errors.New("обнаружен конфликт при 3-way слиянии; выполните vrn-agent merge-sync")
	}
	matched, ok := matchDerivedConflictRules(conflicts, derivedRules)
	if !ok {
		return "", "", errors.New("обнаружен конфликт вне derived_paths; выполните vrn-agent merge-sync")
	}
	if _, err := runMergeGit(append([]string{"rm", "-f", "--ignore-unmatch", "--"}, conflicts...)...); err != nil {
		return "", "", errors.New("не удалось отбросить конфликтные derived_paths")
	}
	for _, c := range conflicts {
		if mkErr := os.MkdirAll(filepath.Dir(filepath.Join(workDir, filepath.FromSlash(c))), 0o700); mkErr != nil {
			return "", "", errors.New("не удалось подготовить каталоги для перегенерации derived_paths")
		}
	}
	if remRaw, err := runMergeGit("diff", "--name-only", "--diff-filter=U", "-z"); err != nil || len(parseNullPaths(remRaw)) > 0 {
		return "", "", errors.New("остались неразрешённые конфликты после очистки derived_paths")
	}
	baseRaw, err := runMergeGit("write-tree")
	baseCleanTreeOID := strings.TrimSpace(string(baseRaw))
	if err != nil || baseCleanTreeOID == "" {
		return "", "", errors.New("не удалось зафиксировать чистое дерево перед перегенерацией derived_paths")
	}
	newTreeOID, err := regenerateDerivedConflicts(ctx, scratchGitDir, workDir, tmpRoot, baseCleanTreeOID, conflicts, matched, derivedRules)
	if err != nil {
		return "", "", err
	}
	afterIdx := filepath.Join(tmpRoot, "after.index")
	targetTreeOID, err := repo.CommitTreeSHA(ctx, plan.TargetHead)
	if err != nil || targetTreeOID == "" {
		return "", "", errors.New("не удалось определить tree_sha целевой ветки")
	}
	diffTargetRaw, err := runScratchGitRaw(ctx, scratchGitDir, workDir, afterIdx,
		"diff-tree", "-r", "--no-renames", "--name-only", "-z",
		"--no-ext-diff", "--no-textconv", "--ignore-submodules=none", plan.TargetHead, newTreeOID, "--")
	if err != nil {
		return "", "", errors.New("не удалось вычислить итоговые изменения слияния")
	}
	if err := repo.PublishVerifiedTree(ctx, targetTreeOID, newTreeOID, workDir, parseNullPaths(diffTargetRaw)); err != nil {
		return "", "", err
	}
	finalTreeOID := newTreeOID
	if len(artifactRules) > 0 {
		if finalTreeOID, err = materializeDerivedArtifacts(ctx, repo, plan.TargetHead, newTreeOID, artifactRules); err != nil {
			return "", "", err
		}
	}
	commitSHA, err := createDerivedMergeCommit(ctx, repo, finalTreeOID, plan)
	if err != nil {
		return "", "", err
	}
	return commitSHA, finalTreeOID, nil
}

func regenerateDerivedConflicts(ctx context.Context, gitDir, workDir, tmpRoot, base string, conflicts []string, rules, policy []derivedMergeRule) (string, error) {
	if !schedule.IsBuiltinDerivedRule(rules[0]) {
		return regenerateLegacyConflicts(ctx, gitDir, workDir, tmpRoot, base, rules, policy)
	}
	repeatDir := filepath.Join(tmpRoot, "repeat")
	if err := os.Mkdir(repeatDir, 0700); err != nil {
		return "", err
	}
	repeatIdx := filepath.Join(tmpRoot, "repeat.index")
	if _, err := runScratchGit(ctx, gitDir, repeatDir, repeatIdx, "read-tree", base); err != nil {
		return "", err
	}
	if _, err := runScratchGit(ctx, gitDir, repeatDir, repeatIdx, "checkout-index", "-a", "-f"); err != nil {
		return "", err
	}
	var expected string
	for _, dir := range []string{workDir, repeatDir} {
		tree := base
		for _, rule := range rules {
			if err := runMergeRegen(ctx, dir, rule.Regen); err != nil {
				return "", err
			}
			nextTree, err := verifyBuiltinDerivedOutputs(ctx, gitDir, dir, tree, repeatIdx, rule)
			if err != nil {
				return "", err
			}
			tree = nextTree
		}
		for _, path := range conflicts {
			if err := verifyDerivedWorkFile(dir, path); err != nil {
				return "", err
			}
		}
		if expected != "" && tree != expected {
			return "", errors.New("перегенерация derived_paths невоспроизводима")
		}
		expected = tree
	}
	return expected, nil
}

func runMergeRegen(ctx context.Context, workDir, recipe string) error {
	if err := checkBuiltinRegenInputs(workDir, recipe); err != nil {
		return err
	}
	switch recipe {
	case schedule.DerivedSQL:
		return runDerivedCommand(ctx, workDir, "go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.29.0 generate")
	case schedule.DerivedAPI:
		web := filepath.Join(workDir, "web")
		modules := filepath.Join(web, "node_modules")
		if _, err := os.Lstat(modules); !errors.Is(err, os.ErrNotExist) {
			return errors.New("недопустимый путь web/node_modules в дереве слияния")
		}
		if err := runDerivedCommand(ctx, workDir, "go run -mod=readonly scripts/gen_openapi.go -out web/openapi.json"); err != nil {
			return err
		}
		err := runDerivedCommand(ctx, web, "bun install --frozen-lockfile --ignore-scripts && bun ./node_modules/.bin/orval --config orval.config.ts")
		return errors.Join(err, os.RemoveAll(modules))
	default:
		return errors.New("неподдерживаемая команда перегенерации derived_paths")
	}
}

func parseNullPaths(raw []byte) []string {
	var out []string
	for part := range bytes.SplitSeq(raw, []byte{0}) {
		if len(part) > 0 {
			out = append(out, string(part))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func materializeDerivedArtifacts(ctx context.Context, repo gitcheck.Repository, targetHead, mergeTreeOID string, rules []DerivedArtifactRule) (string, error) {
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
			if !anyPathMatchesScope(changed, rule.Triggers) {
				continue
			}
			nextTree, err := runDerivedArtifactRule(ctx, repo, currentTree, rule)
			if err != nil {
				return "", err
			}
			currentTree = nextTree
		}
	}
	return currentTree, nil
}

func createScratchWorkspace(ctx context.Context, repo gitcheck.Repository) (tmpRoot, workDir, scratchGitDir string, err error) {
	commonDir, err := repo.CommonDir(ctx)
	if err != nil {
		return "", "", "", err
	}
	tmpRoot, err = os.MkdirTemp("", "vrn-derived-*")
	if err != nil {
		return "", "", "", errors.New("не удалось создать изолированный каталог материализации")
	}
	if err := os.Chmod(tmpRoot, 0o700); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", errors.New("не удалось ограничить права каталога материализации")
	}
	workDir = filepath.Join(tmpRoot, "work")
	scratchGitDir = filepath.Join(tmpRoot, "scratch.git")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", errors.New("не удалось подготовить рабочий каталог материализации")
	}
	if err := initScratchGitRepo(ctx, scratchGitDir, filepath.Join(commonDir, "objects")); err != nil {
		os.RemoveAll(tmpRoot)
		return "", "", "", err
	}
	return tmpRoot, workDir, scratchGitDir, nil
}

func stageAndVerifyDerivedTree(ctx context.Context, scratchGitDir, workDir, baseTreeOID, afterIdx string, outputs []string) (string, []string, error) {
	if err := ensureNoNestedGitDir(workDir); err != nil {
		return "", nil, err
	}
	if _, err := runScratchGit(ctx, scratchGitDir, workDir, afterIdx, "read-tree", baseTreeOID); err != nil {
		return "", nil, errors.New("не удалось подготовить индекс проверки материализации")
	}
	if _, err := runScratchGit(ctx, scratchGitDir, workDir, afterIdx, "add", "-A", "--force", "--", "."); err != nil {
		return "", nil, errors.New("не удалось проиндексировать результаты материализации")
	}
	newTreeOID, err := runScratchGit(ctx, scratchGitDir, workDir, afterIdx, "write-tree")
	if err != nil {
		return "", nil, errors.New("не удалось сформировать дерево результатов материализации")
	}
	if newTreeOID == baseTreeOID {
		return baseTreeOID, nil, nil
	}
	diffRaw, err := runScratchGitRaw(ctx, scratchGitDir, workDir, afterIdx,
		"diff-tree", "-r", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--ignore-submodules=none",
		baseTreeOID, newTreeOID, "--",
	)
	if err != nil {
		return "", nil, errors.New("не удалось вычислить дифф материализации")
	}
	changedPaths, err := verifyDerivedDiff(workDir, diffRaw, outputs)
	if err != nil {
		return "", nil, err
	}
	return newTreeOID, changedPaths, nil
}

func runDerivedArtifactRule(ctx context.Context, repo gitcheck.Repository, baseTreeOID string, rule DerivedArtifactRule) (string, error) {
	tmpRoot, workDir, scratchGitDir, err := createScratchWorkspace(ctx, repo)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpRoot)

	beforeIdx := filepath.Join(tmpRoot, "before.index")
	if _, err := runScratchGit(ctx, scratchGitDir, workDir, beforeIdx, "read-tree", baseTreeOID); err != nil {
		return "", errors.New("не удалось развернуть дерево слияния для материализации")
	}
	if _, err := runScratchGit(ctx, scratchGitDir, workDir, beforeIdx, "checkout-index", "-a", "-f"); err != nil {
		return "", errors.New("не удалось выгрузить файлы дерева слияния для материализации")
	}
	if err := runDerivedWithTimeout(ctx, workDir, rule.Command, rule.TimeoutSec.Duration()); err != nil {
		return "", err
	}
	newTreeOID, changedPaths, err := stageAndVerifyDerivedTree(ctx, scratchGitDir, workDir, baseTreeOID, filepath.Join(tmpRoot, "after.index"), rule.Outputs)
	if err != nil {
		return "", err
	}
	if len(changedPaths) == 0 {
		return baseTreeOID, nil
	}
	if rule.VerifyOnly {
		return "", fmt.Errorf("derived_artifacts verify_only: генерация расходится с деревом слияния (%d), первые пути %q", len(changedPaths), changedPaths[:min(5, len(changedPaths))])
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
	cmd.Env = scratchGitEnv("", "", "")
	if _, err := cmd.Output(); err != nil {
		return errors.New("не удалось инициализировать изолированное хранилище Git")
	}
	alternatesPath := filepath.Join(scratchGitDir, "objects", "info", "alternates")
	if err := os.WriteFile(alternatesPath, []byte(mainObjectsDir+"\n"), 0600); err != nil {
		return errors.New("не удалось подключить alternates изолированного хранилища Git")
	}
	return nil
}

func runScratchGit(ctx context.Context, gitDir, workDir, indexFile string, args ...string) (string, error) {
	out, err := runScratchGitRaw(ctx, gitDir, workDir, indexFile, args...)
	return strings.TrimSpace(string(out)), err
}

func runScratchGitRaw(ctx context.Context, gitDir, workDir, indexFile string, args ...string) ([]byte, error) {
	fullArgs := append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = workDir
	cmd.Env = scratchGitEnv(gitDir, workDir, indexFile)
	return cmd.Output()
}

func scratchGitEnv(gitDir, workDir, indexFile string) []string {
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

func runDerivedCommand(ctx context.Context, workDir, command string) error {
	return runDerivedWithTimeout(ctx, workDir, command, derivedCommandTimeout)
}

func runDerivedWithTimeout(ctx context.Context, workDir, command string, timeout time.Duration) error {
	if timeout == 0 {
		timeout = derivedCommandTimeout
	}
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
			return errors.New("материализация derived_artifacts превысила таймаут")
		}
		trimmed := strings.TrimSpace(string(out))
		if len(trimmed) > 512 {
			trimmed = trimmed[:512]
		}
		if trimmed != "" {
			log.Printf("derived regen command failed: %v: %s", err, trimmed)
		}
		return errors.New("команда материализации derived_artifacts завершилась с ошибкой")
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
			return errors.New("не удалось проверить каталог материализации на вложенные .git")
		}
		if path == workDir {
			return nil
		}
		if strings.EqualFold(strings.TrimRight(d.Name(), " ."), ".git") {
			return errors.New("материализация derived_artifacts создала запрещённый путь .git")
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
			return nil, errors.New("не удалось разобрать список изменений материализации")
		}
		newMode := fields[1]
		switch newMode {
		case "000000", "100644", "100755":
		case "120000":
			return nil, fmt.Errorf("материализация derived_artifacts создала запрещённую символическую ссылку %q", name)
		default:
			return nil, fmt.Errorf("материализация derived_artifacts создала неподдерживаемый тип объекта %q", name)
		}
		if _, err := gitcheck.NormalizeScope([]string{name}); err != nil {
			return nil, fmt.Errorf("материализация derived_artifacts затронула недопустимый путь %q", name)
		}
		if !pathMatchesScopeList(name, outputs) {
			return nil, fmt.Errorf("материализация derived_artifacts изменила путь %q вне разрешённых outputs", name)
		}
		if newMode != "000000" {
			if err := verifyDerivedWorkFile(workDir, name); err != nil {
				return nil, err
			}
		}
		changed = append(changed, name)
		rest = next
	}
	slices.Sort(changed)
	return slices.Compact(changed), nil
}

func verifyDerivedWorkFile(workDir, relPath string) error {
	current := workDir
	target := filepath.Join(workDir, filepath.FromSlash(relPath))
	for part := range strings.SplitSeq(relPath, "/") {
		if strings.EqualFold(strings.TrimRight(part, " ."), ".git") {
			return fmt.Errorf("материализация derived_artifacts затронула запрещённый путь %q", relPath)
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("не удалось проверить файл материализации %q", relPath)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("материализация derived_artifacts создала символическую ссылку в пути %q", relPath)
		}
		if current == target {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("результат материализации %q не является обычным файлом", relPath)
			}
			return nil
		}
		if !info.IsDir() {
			return fmt.Errorf("компонент пути материализации %q не является каталогом", relPath)
		}
	}
	return nil
}

func anyPathMatchesScope(paths, scope []string) bool {
	for _, p := range paths {
		if pathMatchesScopeList(p, scope) {
			return true
		}
	}
	return false
}

func pathMatchesScopeList(path string, scope []string) bool {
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

package desk

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/merge"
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

func materializeDerivedArtifacts(ctx context.Context, repo gitcheck.Repository, targetHead, tree string, rules []DerivedArtifactRule) (string, error) {
	return merge.MaterializeDerivedArtifacts(ctx, repo, targetHead, tree, rules, derivedCommandTimeout)
}
func createScratchWorkspace(ctx context.Context, repo gitcheck.Repository) (string, string, string, error) {
	return merge.CreateScratchWorkspace(ctx, repo)
}
func stageAndVerifyDerivedTree(ctx context.Context, gitDir, workDir, base, index string, outputs []string) (string, []string, error) {
	return merge.StageAndVerifyDerivedTree(ctx, gitDir, workDir, base, index, outputs)
}
func runScratchGit(ctx context.Context, gitDir, workDir, index string, args ...string) (string, error) {
	return merge.RunScratchGit(ctx, gitDir, workDir, index, args...)
}
func runScratchGitRaw(ctx context.Context, gitDir, workDir, index string, args ...string) ([]byte, error) {
	return merge.RunScratchGitRaw(ctx, gitDir, workDir, index, args...)
}
func runDerivedCommand(ctx context.Context, workDir, command string) error {
	return merge.RunDerivedWithTimeout(ctx, workDir, command, derivedCommandTimeout)
}
func anyPathMatchesScope(paths, scope []string) bool { return merge.AnyPathMatchesScope(paths, scope) }
func pathMatchesScopeList(path string, scope []string) bool {
	return merge.PathMatchesScopeList(path, scope)
}

func scratchGitEnv(gitDir, workDir, index string) []string {
	return merge.ScratchGitEnv(gitDir, workDir, index)
}
func verifyDerivedWorkFile(workDir, rel string) error {
	return merge.VerifyDerivedWorkFile(workDir, rel)
}
func runDerivedWithTimeout(ctx context.Context, workDir, command string, timeout time.Duration) error {
	if timeout == 0 {
		timeout = derivedCommandTimeout
	}
	return merge.RunDerivedWithTimeout(ctx, workDir, command, timeout)
}

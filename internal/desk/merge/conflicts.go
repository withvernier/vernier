package merge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func MatchDerivedConflictRules(conflicts []string, rules []schedule.DerivedRule) ([]schedule.DerivedRule, bool) {
	if len(conflicts) == 0 || len(rules) == 0 {
		return nil, false
	}
	for _, conflict := range conflicts {
		if !slices.ContainsFunc(rules, func(r schedule.DerivedRule) bool { return PathMatchesScopeList(conflict, r.Paths) }) {
			return nil, false
		}
	}
	var matched []schedule.DerivedRule
	for _, rule := range rules {
		if AnyPathMatchesScope(conflicts, rule.Paths) {
			matched = append(matched, rule)
		}
	}
	return matched, true
}

func DerivedTreeTransform(repo gitcheck.Repository, rules []DerivedArtifactRule, timeout time.Duration) gitcheck.TreeTransform {
	if len(rules) == 0 {
		return nil
	}
	return func(tctx context.Context, targetHead, _, mergeTreeOID string) (string, error) {
		return MaterializeDerivedArtifacts(tctx, repo, targetHead, mergeTreeOID, rules, timeout)
	}
}

func PlanTriggersDerivedRules(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, rules []DerivedArtifactRule) (bool, string, error) {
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
		if AnyPathMatchesScope(changed, rule.Triggers) {
			return true, sourceTree, nil
		}
	}
	return false, sourceTree, nil
}

func ResolveDerivedThreeWayConflict(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, derivedRules []schedule.DerivedRule, artifactRules []DerivedArtifactRule, timeout time.Duration) (string, string, error) {
	tmpRoot, workDir, scratchGitDir, err := CreateScratchWorkspace(ctx, repo)
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpRoot)

	mergeIdx := filepath.Join(tmpRoot, "merge.index")
	runMergeGit := func(args ...string) ([]byte, error) {
		return RunScratchGitRaw(ctx, scratchGitDir, workDir, mergeIdx, append([]string{"-c", "core.bare=false"}, args...)...)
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
	matched, ok := MatchDerivedConflictRules(conflicts, derivedRules)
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
	newTreeOID, err := RegenerateDerivedConflicts(ctx, scratchGitDir, workDir, tmpRoot, baseCleanTreeOID, conflicts, matched, derivedRules, timeout)
	if err != nil {
		return "", "", err
	}
	afterIdx := filepath.Join(tmpRoot, "after.index")
	targetTreeOID, err := repo.CommitTreeSHA(ctx, plan.TargetHead)
	if err != nil || targetTreeOID == "" {
		return "", "", errors.New("не удалось определить tree_sha целевой ветки")
	}
	diffTargetRaw, err := RunScratchGitRaw(ctx, scratchGitDir, workDir, afterIdx,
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
		if finalTreeOID, err = MaterializeDerivedArtifacts(ctx, repo, plan.TargetHead, newTreeOID, artifactRules, timeout); err != nil {
			return "", "", err
		}
	}
	commitSHA, err := createDerivedMergeCommit(ctx, repo, finalTreeOID, plan)
	if err != nil {
		return "", "", err
	}
	return commitSHA, finalTreeOID, nil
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

const (
	derivedCommitterName  = "Vernier Desk"
	derivedCommitterEmail = "vrn-desk@local"
)

func sanitizeDerivedGitIdentity(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, "\r\n\x00<>") {
		return ""
	}
	return v
}

func resolveDerivedMergeIdentity(plan gitcheck.Integration) (authorName, authorEmail, committerName, committerEmail string) {
	committerName = derivedCommitterName
	committerEmail = derivedCommitterEmail

	planName := sanitizeDerivedGitIdentity(plan.AuthorName)
	planEmail := sanitizeDerivedGitIdentity(plan.AuthorEmail)
	if planName != "" || planEmail != "" {
		if planName == "" {
			planName = derivedCommitterName
		}
		if planEmail == "" {
			planEmail = derivedCommitterEmail
		}
		return planName, planEmail, committerName, committerEmail
	}

	authorName = sanitizeDerivedGitIdentity(os.Getenv("GIT_AUTHOR_NAME"))
	if authorName == "" {
		authorName = derivedCommitterName
	}
	authorEmail = sanitizeDerivedGitIdentity(os.Getenv("GIT_AUTHOR_EMAIL"))
	if authorEmail == "" {
		authorEmail = derivedCommitterEmail
	}
	return authorName, authorEmail, committerName, committerEmail
}

func createDerivedMergeCommit(ctx context.Context, repo gitcheck.Repository, treeOID string, plan gitcheck.Integration) (string, error) {
	authorName, authorEmail, committerName, committerEmail := resolveDerivedMergeIdentity(plan)
	cmd := exec.CommandContext(ctx, "git", "-C", repo.Path,
		"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false", "-c", "core.fsmonitor=false",
		"-c", "user.name="+committerName, "-c", "user.email="+committerEmail,
		"commit-tree", treeOID, "-p", plan.TargetHead, "-p", plan.SHA,
		"-m", fmt.Sprintf("Vernier: merge %s into %s", plan.Source, plan.Target),
	)
	cmd.Env = append(ScratchGitEnv("", "", ""),
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
	)
	out, err := cmd.Output()
	commitSHA := strings.TrimSpace(string(out))
	if err != nil || !validSHA(commitSHA) {
		return "", errors.New("не удалось создать merge-коммит для derived_paths")
	}
	return commitSHA, nil
}

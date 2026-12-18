package gitcheck

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"
)

// BatchConflict records a branch that cannot be combined into the contactless batch merge.
type BatchConflict struct {
	Plan      Integration `json:"plan"`
	Conflicts []string    `json:"conflicts,omitempty"`
	Reason    string      `json:"reason,omitempty"`
}

// BatchCompatibility describes the maximal conflict-free subset of accepted merge plans
// computed via contactless git merge-tree chaining without mutating refs or the working tree.
type BatchCompatibility struct {
	TargetHead      string          `json:"targetHead,omitempty"`
	Compatible      []Integration   `json:"compatible"`
	Conflicts       []BatchConflict `json:"conflicts,omitempty"`
	CombinedTreeOID string          `json:"combinedTreeOid,omitempty"`
	CombinedCommit  string          `json:"combinedCommit,omitempty"`
	AppliedCommits  []string        `json:"appliedCommits,omitempty"`
}

// CheckBatchCompatibility chains contactless merge-tree checks across mergeable plans.
// It never touches refs, the index, or the working copy.
func (r Repository) CheckBatchCompatibility(ctx context.Context, targetHead string, plans []Integration) BatchCompatibility {
	res, _, _ := r.checkBatchCompatibility(ctx, targetHead, plans)
	return res
}

func (r Repository) checkBatchCompatibility(ctx context.Context, targetHead string, plans []Integration) (BatchCompatibility, string, string) {
	res := BatchCompatibility{
		TargetHead: targetHead,
		Compatible: []Integration{},
	}
	if !shaPattern.MatchString(targetHead) || len(plans) == 0 {
		return res, "", ""
	}
	ordered := make([]Integration, 0, len(plans))
	for _, p := range plans {
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" || !shaPattern.MatchString(p.SHA) {
			continue
		}
		if p.TargetHead != "" && p.TargetHead != targetHead {
			continue
		}
		ordered = append(ordered, p)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].SHA != ordered[j].SHA {
			return ordered[i].SHA < ordered[j].SHA
		}
		return ordered[i].Source < ordered[j].Source
	})

	curCommit := targetHead
	curTree := ""
	lastParent1 := ""
	lastParent2 := ""
	for _, p := range ordered {
		tip := p.sourceTip()
		if _, err := r.mergeBase(ctx, curCommit, tip); err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:   p,
				Reason: "у целевой и исходной веток нет общего предка для пакетного слияния",
			})
			continue
		}
		treeOID, conflicts, err := r.mergeTreeContactless(ctx, curCommit, tip)
		if err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:      p,
				Conflicts: conflicts,
				Reason:    err.Error(),
			})
			continue
		}
		nextCommit, err := r.createBatchTempCommit(ctx, treeOID, curCommit, tip, batchMergeMessage(p, r.Branch))
		if err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:   p,
				Reason: err.Error(),
			})
			continue
		}
		lastParent1 = curCommit
		lastParent2 = tip
		curCommit = nextCommit
		curTree = treeOID
		res.Compatible = append(res.Compatible, p)
		res.AppliedCommits = append(res.AppliedCommits, nextCommit)
	}
	if len(res.Compatible) > 0 {
		res.CombinedTreeOID = curTree
		res.CombinedCommit = curCommit
	}
	return res, lastParent1, lastParent2
}

// VerifiedBatchIntegration binds one evaluated combined batch commit to the exact plans and policy checked.
type VerifiedBatchIntegration struct {
	repo                     Repository
	targetHead, commit, tree string
	checks                   string
	plans                    []Integration
	appliedCommits           []string
	updateCheckout           bool
}

// CheckBatchIntegration combines compatible plans contactlessly and runs the verification suite ONCE
// against the single combined commit before returning a VerifiedBatchIntegration token.
func (r Repository) CheckBatchIntegration(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	checks string,
	run IntegrationCheck,
) (VerifiedBatchIntegration, BatchCompatibility, error) {
	return r.CheckBatchIntegrationWithTransform(ctx, targetHead, plans, checks, nil, run)
}

// CheckBatchIntegrationWithTransform combines compatible plans contactlessly, optionally transforms
// the combined treeOID (e.g. materializing derived_artifacts), and runs the verification suite ONCE
// against the resulting combined commit before returning a VerifiedBatchIntegration token.
func (r Repository) CheckBatchIntegrationWithTransform(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	checks string,
	transform TreeTransform,
	run IntegrationCheck,
) (VerifiedBatchIntegration, BatchCompatibility, error) {
	var zero VerifiedBatchIntegration
	if strings.TrimSpace(checks) == "" || run == nil {
		return zero, BatchCompatibility{}, errors.New("нет согласованной проверки пакетного слияния")
	}
	compat, lastParent1, lastParent2 := r.checkBatchCompatibility(ctx, targetHead, plans)
	if len(compat.Compatible) == 0 || compat.CombinedCommit == "" || compat.CombinedTreeOID == "" {
		return zero, compat, errors.New("нет совместимых веток для пакетного слияния")
	}
	updateCheckout := false
	for _, p := range compat.Compatible {
		if err := r.validateIntegrationPlan(p); err != nil {
			return zero, compat, err
		}
		if err := r.verifyLockedPlan(ctx, p); err != nil {
			return zero, compat, err
		}
		if p.UpdateCheckout {
			updateCheckout = true
		}
	}
	commit := compat.CombinedCommit
	tree := compat.CombinedTreeOID
	if transform != nil {
		nextTree, err := transform(ctx, targetHead, commit, tree)
		if err != nil {
			return zero, compat, err
		}
		nextTree = strings.TrimSpace(nextTree)
		if nextTree != tree {
			if err := r.VerifyTreeOID(ctx, nextTree); err != nil {
				return zero, compat, err
			}
			lastPlan := compat.Compatible[len(compat.Compatible)-1]
			newCommit, err := r.createBatchTempCommit(ctx, nextTree, lastParent1, lastParent2, batchMergeMessage(lastPlan, r.Branch))
			if err != nil {
				return zero, compat, err
			}
			tree = nextTree
			commit = newCommit
			compat.CombinedTreeOID = tree
			compat.CombinedCommit = commit
			if len(compat.AppliedCommits) > 0 {
				compat.AppliedCommits[len(compat.AppliedCommits)-1] = commit
			}
		}
	}
	proof, err := run(ctx, commit)
	if err != nil {
		return zero, compat, err
	}
	if err = ctx.Err(); err != nil {
		return zero, compat, err
	}
	if !proof.Passed || proof.Tree != tree || proof.Checks != checks {
		return zero, compat, errors.New("нет подтверждения обязательных проверок пакетного дерева")
	}
	return VerifiedBatchIntegration{
		repo:           r,
		targetHead:     targetHead,
		commit:         commit,
		tree:           tree,
		checks:         checks,
		plans:          slices.Clone(compat.Compatible),
		appliedCommits: slices.Clone(compat.AppliedCommits),
		updateCheckout: updateCheckout,
	}, compat, nil
}

// CheckFastForwardWithTransform materializes a TreeTransform for a fast-forward integration
// candidate into a verified two-parent merge commit and runs verification against it.
func (r Repository) CheckFastForwardWithTransform(
	ctx context.Context,
	p Integration,
	checks string,
	transform TreeTransform,
	run IntegrationCheck,
) (VerifiedIntegration, error) {
	var zero VerifiedIntegration
	if err := r.validateIntegrationPlan(p); err != nil {
		return zero, err
	}
	if p.SyncHead != "" || !p.CanMerge || strings.TrimSpace(checks) == "" || transform == nil || run == nil {
		return zero, errors.New("нет согласованной проверки fast-forward слияния с материализацией")
	}
	if err := r.verifyLockedPlan(ctx, p); err != nil {
		return zero, err
	}
	if !r.Contains(ctx, p.TargetHead, p.SHA) {
		return zero, errors.New("ветка не является fast-forward от целевой ветки")
	}
	tree, err := r.CommitTreeSHA(ctx, p.SHA)
	if err != nil {
		return zero, err
	}
	nextTree, err := transform(ctx, p.TargetHead, p.SHA, tree)
	if err != nil {
		return zero, err
	}
	nextTree = strings.TrimSpace(nextTree)
	if nextTree != tree {
		if err := r.VerifyTreeOID(ctx, nextTree); err != nil {
			return zero, err
		}
		tree = nextTree
	}
	commit, err := r.createMergeCommit(ctx, tree, p)
	if err != nil {
		return zero, err
	}
	proof, err := run(ctx, commit)
	if err != nil {
		return zero, err
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	if !proof.Passed || proof.Tree != tree || proof.Checks != checks {
		return zero, errors.New("нет подтверждения обязательных проверок итогового дерева")
	}
	return VerifiedIntegration{
		repo:       r,
		source:     p.Source,
		targetHead: p.TargetHead,
		sha:        p.SHA,
		checkout:   p.UpdateCheckout,
		commit:     commit,
		tree:       tree,
		checks:     checks,
	}, nil
}

// Plans returns a copy of the verified plans bound to this batch token.
func (v VerifiedBatchIntegration) Plans() []Integration { return slices.Clone(v.plans) }

// Commit returns the verified combined commit SHA for this batch token.
func (v VerifiedBatchIntegration) Commit() string { return v.commit }

// Tree returns the verified combined tree OID for this batch token.
func (v VerifiedBatchIntegration) Tree() string { return v.tree }

// TargetHead returns the expected target branch tip for this batch token.
func (v VerifiedBatchIntegration) TargetHead() string { return v.targetHead }

// AppliedCommits returns a copy of every merge commit SHA on the first-parent
// chain created for this batch token, in application order ending with Commit().
func (v VerifiedBatchIntegration) AppliedCommits() []string { return slices.Clone(v.appliedCommits) }

// ApplyVerifiedBatch rechecks live refs under the shared merge lock and advances the target branch
// to the single verified batch merge commit in one atomic ref update.
func (r Repository) ApplyVerifiedBatch(ctx context.Context, v VerifiedBatchIntegration, checks string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if r != v.repo || len(v.plans) == 0 || checks == "" || checks != v.checks {
		return errors.New("изменились данные пакетного слияния или обязательные проверки")
	}
	unlock, err := r.acquireMergeLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, p := range v.plans {
		if p.TargetHead != v.targetHead {
			return errors.New("изменились данные пакетного слияния или обязательные проверки")
		}
		if err := r.validateIntegrationPlan(p); err != nil {
			return err
		}
		if err := r.verifyLockedPlan(ctx, p); err != nil {
			return err
		}
	}
	tree, err := r.CommitTreeSHA(ctx, v.commit)
	if err != nil || tree != v.tree {
		return errors.New("проверенное дерево пакетного слияния недоступно")
	}
	return r.updateTargetBatchTo(ctx, v.plans, v.targetHead, v.commit, v.updateCheckout, "CTX: batch merge")
}

type batchSourceRef struct {
	source string
	tip    string
}

func collectBatchSourceRefs(plans []Integration) ([]batchSourceRef, error) {
	seen := make(map[string]string, len(plans))
	out := make([]batchSourceRef, 0, len(plans))
	for _, p := range plans {
		tip := p.sourceTip()
		if prev, ok := seen[p.Source]; ok {
			if prev != tip {
				return nil, errors.New("конфликтующие вершины исходной ветки в пакетном слиянии")
			}
			continue
		}
		seen[p.Source] = tip
		out = append(out, batchSourceRef{source: p.Source, tip: tip})
	}
	return out, nil
}

func (r Repository) updateTargetBatchTo(ctx context.Context, plans []Integration, targetHead, newHead string, updateCheckout bool, reflogMsg string) (result error) {
	if len(plans) == 0 || !shaPattern.MatchString(targetHead) || !shaPattern.MatchString(newHead) {
		return errors.New("изменились данные пакетного слияния или обязательные проверки")
	}
	refs, err := collectBatchSourceRefs(plans)
	if err != nil {
		return err
	}
	if updateCheckout {
		if !r.Contains(ctx, targetHead, newHead) {
			return errors.New("целевая ветка изменилась")
		}
		for _, p := range plans {
			p.TargetHead = targetHead
			p.UpdateCheckout = true
			if err := r.checkTips(ctx, p); err != nil {
				return err
			}
		}
		targetPlan := plans[0]
		targetPlan.TargetHead = targetHead
		targetPlan.UpdateCheckout = true
		return r.updateCheckout(ctx, targetPlan, newHead)
	}
	// Keep local reference-transaction hooks enabled for the write.
	cmd := r.gitCommand(ctx, "update-ref", "--stdin", "--no-deref", "-m", reflogMsg)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = time.Second
	failed := errors.New("Git отклонил пакетное обновление ветки. Проверьте вершины веток и локальные хуки")
	in, err := cmd.StdinPipe()
	if err != nil {
		return failed
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		in.Close()
		return failed
	}
	unconfirmed := errors.New("Git не подтвердил пакетное обновление ветки. Выполните сверку")
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil && result == nil {
			result = unconfirmed
		}
	}()
	reply := bufio.NewScanner(out)
	var tx strings.Builder
	tx.WriteString("start\n")
	for _, ref := range refs {
		fmt.Fprintf(&tx, "verify refs/heads/%s %s\n", ref.source, ref.tip)
	}
	fmt.Fprintf(&tx, "update refs/heads/%s %s %s\nprepare\n", r.Branch, newHead, targetHead)
	if _, err = fmt.Fprint(in, tx.String()); err != nil || !reply.Scan() || reply.Text() != "start: ok" || !reply.Scan() || reply.Text() != "prepare: ok" {
		return failed
	}
	// All source and target refs are locked. Recheck symbolic refs and worktrees before committing.
	for _, p := range plans {
		p.TargetHead = targetHead
		p.UpdateCheckout = false
		if err := r.checkTips(ctx, p); err != nil {
			fmt.Fprintln(in, "abort")
			return err
		}
	}
	if _, err = fmt.Fprintln(in, "commit"); err != nil || !reply.Scan() || reply.Text() != "commit: ok" {
		return unconfirmed
	}
	return nil
}

func (r Repository) safeMergeTreeArgs(ctx context.Context, leftSHA, rightSHA string) ([]string, error) {
	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	// Disable any local executable merge drivers or content filters (mirrors writeMergeTree).
	keys, err := r.git(ctx, "config", "--name-only", "--null", "--list")
	if err != nil {
		return nil, errors.New("не удалось прочитать конфигурацию Git перед пакетным слиянием")
	}
	for key := range strings.SplitSeq(keys, "\x00") {
		if isExecutableGitConfig(key) {
			args = append(args, "-c", key+"=")
		}
	}
	return append(args, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", leftSHA, rightSHA), nil
}

func (r Repository) mergeTreeContactless(ctx context.Context, leftSHA, rightSHA string) (string, []string, error) {
	args, err := r.safeMergeTreeArgs(ctx, leftSHA, rightSHA)
	if err != nil {
		return "", nil, err
	}
	cmd := r.gitCommand(ctx, args...)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			conflicts := parseMergeTreeConflicts(out)
			return "", conflicts, errors.New("конфликт при пакетной проверке 3-way слияния")
		}
		return "", nil, errors.New("не удалось вычислить дерево пакетного слияния")
	}
	treeOID, _, ok := bytes.Cut(out, []byte{0})
	if !ok || !shaPattern.MatchString(string(treeOID)) {
		return "", nil, errors.New("Git вернул некорректный OID дерева пакетного слияния")
	}
	return string(treeOID), nil, nil
}

func parseMergeTreeConflicts(out []byte) []string {
	parts := bytes.Split(out, []byte{0})
	if len(parts) < 2 {
		return nil
	}
	var paths []string
	for _, raw := range parts[1:] {
		if len(raw) == 0 {
			break
		}
		paths = append(paths, string(raw))
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func batchMergeMessage(plan Integration, defaultTarget string) string {
	source := strings.TrimSpace(plan.Source)
	target := strings.TrimSpace(plan.Target)
	if target == "" {
		target = strings.TrimSpace(defaultTarget)
	}
	if source != "" && target != "" {
		return fmt.Sprintf("merge %s into %s", source, target)
	}
	if source != "" {
		return fmt.Sprintf("merge %s", source)
	}
	if target != "" {
		return fmt.Sprintf("merge into %s", target)
	}
	return "merge batch step"
}

func (r Repository) createBatchTempCommit(ctx context.Context, treeOID, parent1, parent2, message string) (string, error) {
	authorName := strings.TrimSpace(os.Getenv("GIT_AUTHOR_NAME"))
	if authorName == "" {
		authorName = "Vernier Desk"
	}
	authorEmail := strings.TrimSpace(os.Getenv("GIT_AUTHOR_EMAIL"))
	if authorEmail == "" {
		authorEmail = "vrn-desk@local"
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "merge batch step"
	}
	cmd := r.gitCommand(ctx,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
		"-c", "user.name="+authorName,
		"-c", "user.email="+authorEmail,
		"commit-tree", treeOID,
		"-p", parent1, "-p", parent2,
		"-m", message,
	)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("не удалось создать временный коммит пакетной проверки")
	}
	sha := strings.TrimSpace(string(out))
	if !shaPattern.MatchString(sha) {
		return "", errors.New("Git вернул некорректный SHA пакетного коммита")
	}
	return sha, nil
}

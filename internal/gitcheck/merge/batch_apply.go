package merge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

// BatchIntegrationOptions configures optional inputs for CheckBatchIntegrationWithOptions.
type BatchIntegrationOptions struct {
	Transform         TreeTransform
	PrecomputedCompat *BatchCompatibility
}

// VerifiedBatchIntegration binds one evaluated combined batch commit to the exact plans and policy checked.
type VerifiedBatchIntegration struct {
	repo                     Engine
	targetHead, commit, tree string
	checks                   string
	plans                    []Integration
	appliedCommits           []string
	updateCheckout           bool
}

// CheckBatchIntegration combines compatible plans contactlessly and runs the verification suite ONCE
// against the single combined commit before returning a VerifiedBatchIntegration token.
func (r Engine) CheckBatchIntegration(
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
func (r Engine) CheckBatchIntegrationWithTransform(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	checks string,
	transform TreeTransform,
	run IntegrationCheck,
) (VerifiedBatchIntegration, BatchCompatibility, error) {
	return r.CheckBatchIntegrationWithOptions(ctx, targetHead, plans, checks, run, BatchIntegrationOptions{
		Transform: transform,
	})
}

// CheckBatchIntegrationWithCompat combines compatible plans contactlessly, reusing a validated
// precomputed BatchCompatibility when it matches targetHead and plans so git merge-tree is not repeated.
func (r Engine) CheckBatchIntegrationWithCompat(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	checks string,
	transform TreeTransform,
	run IntegrationCheck,
	precomputed *BatchCompatibility,
) (VerifiedBatchIntegration, BatchCompatibility, error) {
	return r.CheckBatchIntegrationWithOptions(ctx, targetHead, plans, checks, run, BatchIntegrationOptions{
		Transform:         transform,
		PrecomputedCompat: precomputed,
	})
}

// CheckBatchIntegrationWithOptions combines compatible plans contactlessly (reusing a validated
// PrecomputedCompat when provided), optionally transforms the combined treeOID, and runs the
// verification suite ONCE against the resulting combined commit.
func (r Engine) CheckBatchIntegrationWithOptions(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	checks string,
	run IntegrationCheck,
	opts BatchIntegrationOptions,
) (VerifiedBatchIntegration, BatchCompatibility, error) {
	var zero VerifiedBatchIntegration
	if strings.TrimSpace(checks) == "" || run == nil {
		return zero, BatchCompatibility{}, errors.New("нет согласованной проверки пакетного слияния")
	}
	compat, lastParent1, lastParent2 := r.resolveBatchCompatibilityForApply(ctx, targetHead, plans, opts.PrecomputedCompat)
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
	if opts.Transform != nil {
		nextTree, err := opts.Transform(ctx, targetHead, commit, tree)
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

func (r Engine) resolveBatchCompatibilityForApply(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	precomputed *BatchCompatibility,
) (BatchCompatibility, string, string) {
	if compat, p1, p2, ok := r.reusePrecomputedBatchCompat(ctx, targetHead, plans, precomputed); ok {
		return compat, p1, p2
	}
	return r.checkBatchCompatibility(ctx, targetHead, plans)
}

func (r Engine) reusePrecomputedBatchCompat(
	ctx context.Context,
	targetHead string,
	plans []Integration,
	precomputed *BatchCompatibility,
) (BatchCompatibility, string, string, bool) {
	if precomputed == nil || !gitcmd.SHAPattern.MatchString(targetHead) || precomputed.TargetHead != targetHead {
		return BatchCompatibility{}, "", "", false
	}
	if !gitcmd.SHAPattern.MatchString(precomputed.CombinedCommit) || !gitcmd.SHAPattern.MatchString(precomputed.CombinedTreeOID) {
		return BatchCompatibility{}, "", "", false
	}
	ordered := sortEligibleBatchPlans(targetHead, plans)
	if len(ordered) == 0 || !batchPlansMatchPrecomputed(ordered, precomputed.Compatible) {
		return BatchCompatibility{}, "", "", false
	}
	tree, err := r.CommitTreeSHA(ctx, precomputed.CombinedCommit)
	if err != nil || tree != precomputed.CombinedTreeOID {
		return BatchCompatibility{}, "", "", false
	}
	applied, lastParent1, lastParent2, ok := r.resolvePrecomputedBatchChain(ctx, targetHead, ordered, precomputed)
	if !ok {
		return BatchCompatibility{}, "", "", false
	}
	compat := BatchCompatibility{
		TargetHead:      targetHead,
		Compatible:      slices.Clone(ordered),
		CombinedTreeOID: precomputed.CombinedTreeOID,
		CombinedCommit:  precomputed.CombinedCommit,
		AppliedCommits:  applied,
	}
	return compat, lastParent1, lastParent2, true
}

func sortEligibleBatchPlans(targetHead string, plans []Integration) []Integration {
	ordered := make([]Integration, 0, len(plans))
	for _, p := range plans {
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" || !gitcmd.SHAPattern.MatchString(p.SHA) {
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
	return ordered
}

func batchPlansMatchPrecomputed(ordered, precomputed []Integration) bool {
	if len(ordered) != len(precomputed) {
		return false
	}
	for i := range ordered {
		a, b := ordered[i], precomputed[i]
		if a.Source != b.Source || a.SHA != b.SHA || a.SyncHead != b.SyncHead || a.TargetHead != b.TargetHead || a.Target != b.Target {
			return false
		}
	}
	return true
}

func (r Engine) resolvePrecomputedBatchChain(
	ctx context.Context,
	targetHead string,
	ordered []Integration,
	precomputed *BatchCompatibility,
) ([]string, string, string, bool) {
	var applied []string
	if len(precomputed.AppliedCommits) == len(ordered) &&
		precomputed.AppliedCommits[len(ordered)-1] == precomputed.CombinedCommit {
		applied = slices.Clone(precomputed.AppliedCommits)
	} else {
		raw, err := r.Run(ctx, "rev-list", "--first-parent", "--reverse", targetHead+".."+precomputed.CombinedCommit)
		if err != nil {
			return nil, "", "", false
		}
		applied = strings.Fields(raw)
		if len(applied) != len(ordered) || applied[len(ordered)-1] != precomputed.CombinedCommit {
			return nil, "", "", false
		}
	}
	lastParent1 := targetHead
	if len(applied) >= 2 {
		lastParent1 = applied[len(applied)-2]
	}
	lastParent2 := ordered[len(ordered)-1].sourceTip()
	parentsRaw, err := r.Run(ctx, "rev-list", "--parents", "-n", "1", precomputed.CombinedCommit)
	fields := strings.Fields(parentsRaw)
	if err != nil || len(fields) != 3 || fields[0] != precomputed.CombinedCommit || fields[1] != lastParent1 || fields[2] != lastParent2 {
		return nil, "", "", false
	}
	return applied, lastParent1, lastParent2, true
}

// CheckFastForwardWithTransform materializes a TreeTransform for a fast-forward integration
// candidate into a verified two-parent merge commit and runs verification against it.
func (r Engine) CheckFastForwardWithTransform(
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
func (r Engine) ApplyVerifiedBatch(ctx context.Context, v VerifiedBatchIntegration, checks string) error {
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
	return r.updateTargetBatchTo(ctx, v.plans, v.targetHead, v.commit, v.updateCheckout, "Vernier: batch merge")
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

func (r Engine) updateTargetBatchTo(ctx context.Context, plans []Integration, targetHead, newHead string, updateCheckout bool, reflogMsg string) (result error) {
	if len(plans) == 0 || !gitcmd.SHAPattern.MatchString(targetHead) || !gitcmd.SHAPattern.MatchString(newHead) {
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
	cmd := r.Command(ctx, "update-ref", "--stdin", "--no-deref", "-m", reflogMsg)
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

// UpdateTargetBatchTo atomically updates target and verifies source branch refs.
func (r Engine) UpdateTargetBatchTo(ctx context.Context, plans []Integration, targetHead, newHead string, updateCheckout bool, reflogMsg string) error {
	return r.updateTargetBatchTo(ctx, plans, targetHead, newHead, updateCheckout, reflogMsg)
}

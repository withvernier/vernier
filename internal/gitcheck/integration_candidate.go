package gitcheck

import (
	"context"
	"errors"
	"strings"
	"time"
)

// IntegrationProof describes the exact tree and policy evaluated by the trusted runner.
type IntegrationProof struct {
	Tree, Checks string
	Passed       bool
}

// VerifiedIntegration is issued only after evaluating a two-parent candidate.
type VerifiedIntegration struct {
	repo                                          Repository
	source, targetHead, sha, commit, tree, checks string
	checkout                                      bool
}

type IntegrationCheck func(ctx context.Context, commit string) (IntegrationProof, error)

func (r Repository) CheckIntegration(ctx context.Context, p Integration, checks string, run IntegrationCheck) (VerifiedIntegration, error) {
	var zero VerifiedIntegration
	if err := r.validateIntegrationPlan(p); err != nil {
		return zero, err
	}
	if p.MergeMode != MergeModeThreeWay || p.SyncHead != "" || !p.CanMerge || strings.TrimSpace(checks) == "" || run == nil {
		return zero, errors.New("нет согласованной проверки трёхстороннего слияния")
	}
	if err := r.verifyLockedPlan(ctx, p); err != nil {
		return zero, err
	}
	base, err := r.mergeBase(ctx, p.TargetHead, p.SHA)
	if err != nil || base == p.TargetHead || base == p.SHA {
		return zero, errors.New("ожидались две разошедшиеся ветки")
	}
	tree, err := r.writeMergeTree(ctx, p.TargetHead, p.SHA)
	if err != nil {
		return zero, err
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
	return VerifiedIntegration{repo: r, source: p.Source, targetHead: p.TargetHead, sha: p.SHA, checkout: p.UpdateCheckout, commit: commit, tree: tree, checks: checks}, nil
}

// ApplyVerified rechecks live refs under the merge lock and publishes only the tested commit.
func (r Repository) ApplyVerified(ctx context.Context, p Integration, checks string, v VerifiedIntegration) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := r.validateIntegrationPlan(p); err != nil {
		return err
	}
	unlock, err := r.acquireMergeLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if r != v.repo || p.Source != v.source || p.TargetHead != v.targetHead || p.SHA != v.sha || p.UpdateCheckout != v.checkout ||
		p.SyncHead != "" || !p.CanMerge || p.MergeMode != MergeModeThreeWay || checks == "" || checks != v.checks {
		return errors.New("изменились данные слияния или обязательные проверки")
	}
	if err = r.verifyLockedPlan(ctx, p); err != nil {
		return err
	}
	tree, err := r.CommitTreeSHA(ctx, v.commit)
	if err != nil || tree != v.tree {
		return errors.New("проверенное дерево слияния недоступно")
	}
	return r.updateTargetTo(ctx, p, v.commit, "CTX: 3-way merge "+p.Source)
}

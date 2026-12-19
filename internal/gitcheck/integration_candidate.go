package gitcheck

import (
	"context"
	"errors"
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
	return r.CheckIntegrationWithTransform(ctx, p, checks, nil, run)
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

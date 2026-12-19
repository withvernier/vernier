package desk

import (
	"context"
	"errors"
	"slices"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func (a *App) tryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish pairFinishResponse, branch, sha string) (bool, error) {
	if resolved, ok := a.repoForBranch(repo.Key, repo.Branch); ok {
		repo = resolved
	}
	data, snap, err := a.mergeSnapshot(ctx, finish.Rev)
	if err != nil {
		return false, err
	}
	var matched *gitcheck.Integration
	for _, plan := range a.integrations(ctx, data) {
		if plan.Repo != repo.Key || plan.SHA != sha || plan.Source != branch || !plan.CanMerge || len(plan.Warnings) != 0 || plan.MergeBlocked != "" {
			continue
		}
		if repo.Branch != "" && plan.Target != "" && plan.Target != repo.Branch {
			continue
		}
		p := plan
		matched = &p
		break
	}
	if matched == nil {
		return false, errors.New("автоматическое fast-forward слияние недоступно; выполните слияние через Почту")
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return false, errors.New("целевая ветка разошлась (требуется 3-way merge в Почте)")
	}
	repo.Branch = firstNonEmptyTrimmed(matched.Target, repo.Branch)
	prep, err := pinMergePlan(snap, finish.Rev, *matched)
	if err != nil {
		return false, err
	}
	if !slices.Contains(prep.expectedReqs, finish.RequestID) {
		return false, stale
	}
	prep.suite, prep.ffProof, err = verifyFastForwardSuite(ctx, repo, *matched, data)
	if err != nil {
		return false, err
	}

	unlock, err := lockRepoMerge(ctx, repo.Path)
	if err != nil {
		return false, err
	}
	defer unlock()
	input := mergeRequest{
		Rev: finish.Rev, Target: matched.Target, Source: branch, SHA: sha,
		TargetHead: matched.TargetHead, SyncHead: matched.SyncHead, UpdateCheckout: matched.UpdateCheckout,
	}
	receipt, err := a.applyPendingMerge(ctx, repo, input, prep)
	if err != nil {
		return false, err
	}
	if err := dbgen.New(a.db).PairInsertMergeLog(ctx, dbgen.PairInsertMergeLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: firstNonEmptyTrimmed(receipt.plan.SyncHead, receipt.plan.SHA),
		SourceSha:  sha,
		TaskID:     finish.TaskID,
		RequestID:  finish.RequestID,
	}); err != nil {
		return false, err
	}
	_ = a.observeGit(ctx)
	return true, nil
}

package integration

import (
	"context"
	"errors"
	"log"
	"slices"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

func (a *Service) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish runtime.PairFinishResponse, branch, sha string) (bool, error) {
	if resolved, ok := a.RepoForBranch(repo.Key, repo.Branch); ok {
		repo = resolved
	}
	data, snap, err := a.mergeSnapshot(ctx, finish.Rev)
	if err != nil {
		return false, err
	}
	var (
		matched     *gitcheck.Integration
		blockedPlan *gitcheck.Integration
	)
	for _, plan := range a.Integrations(ctx, data) {
		if plan.Repo != repo.Key || plan.SHA != sha {
			continue
		}
		if repo.Branch != "" && plan.Target != "" && plan.Target != repo.Branch {
			continue
		}
		if plan.Source == branch && plan.CanMerge && len(plan.Warnings) == 0 && plan.MergeBlocked == "" {
			p := plan
			matched = &p
			break
		}
		if blockedPlan == nil && (plan.Source == branch || plan.Source == "") {
			p := plan
			blockedPlan = &p
		}
	}
	if matched == nil {
		if blockedPlan != nil {
			if len(blockedPlan.Warnings) > 0 {
				return false, errors.New(blockedPlan.Warnings[0])
			}
			if blockedPlan.MergeBlocked != "" {
				return false, errors.New(blockedPlan.MergeBlocked)
			}
		}
		return false, errors.New("автоматическое fast-forward слияние недоступно; выполните слияние через Почту")
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return false, errors.New("целевая ветка разошлась (требуется 3-way merge в Почте)")
	}
	repo.Branch = firstNonEmptyTrimmed(matched.Target, repo.Branch)
	rules, err := merge.ApprovedDerivedArtifactRules(repo)
	if err != nil {
		return false, err
	}
	prep, err := pinMergePlan(snap, finish.Rev, *matched)
	if err != nil {
		return false, err
	}
	prep.stateData = data
	if !slices.Contains(prep.expectedReqs, finish.RequestID) {
		return false, stale
	}
	if err := a.verifyPairDerivedArtifacts(ctx, repo, *matched, rules); err != nil {
		return false, err
	}
	prep.Suite, prep.ffProof, err = verifyFastForwardSuite(ctx, repo, *matched, data)
	if err != nil {
		return false, err
	}

	unlock, err := LockRepoMerge(ctx, repo.Path)
	if err != nil {
		return false, err
	}
	unlocked := false
	release := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer release()
	input := MergeRequest{
		Rev: finish.Rev, Target: matched.Target, Source: branch, SHA: sha,
		TargetHead: matched.TargetHead, SyncHead: matched.SyncHead, UpdateCheckout: matched.UpdateCheckout,
	}
	receipt, err := a.applyPendingMerge(ctx, repo, input, prep)
	if err != nil {
		return false, err
	}
	postCtx, postCancel := postMergeContext(ctx)
	defer postCancel()
	logErr := dbgen.New(a.DB).PairInsertMergeLog(postCtx, dbgen.PairInsertMergeLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: firstNonEmptyTrimmed(receipt.Plan.SyncHead, receipt.Plan.SHA),
		SourceSha:  sha,
		TaskID:     finish.TaskID,
		RequestID:  finish.RequestID,
	})
	release()
	a.observeMergedRepoDetached(ctx, repo, "после pair-слияния")
	if logErr != nil {
		log.Printf("Не удалось записать harness_merge_log после pair-слияния: %v", logErr)
		return true, logErr
	}
	return true, nil
}

func (a *Service) verifyPairDerivedArtifacts(
	ctx context.Context,
	repo gitcheck.Repository,
	plan gitcheck.Integration,
	rules []merge.DerivedArtifactRule,
) error {
	triggered, sourceTree, err := merge.PlanTriggersDerivedRules(ctx, repo, plan, rules)
	if err != nil {
		return problem(err.Error())
	}
	if !triggered {
		return nil
	}
	nextTree, err := merge.MaterializeDerivedArtifacts(ctx, repo, plan.TargetHead, sourceTree, rules, a.Worker.commandTimeout())
	if err != nil {
		return problem(err.Error())
	}
	if nextTree != sourceTree {
		return problem("Материализация derived_artifacts требует слияния через Почту.")
	}
	return nil
}

package integration

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type mergeBatchSkippedItem struct {
	Source string   `json:"source"`
	SHA    string   `json:"sha,omitempty"`
	Tasks  []string `json:"tasks,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

type batchPreparedCandidate struct {
	verified gitcheck.VerifiedBatchIntegration
	compat   gitcheck.BatchCompatibility
	suite    mergeSuite
}

type batchEvalEnv struct {
	repo          gitcheck.Repository
	input         MergeBatchRequest
	targetHead    string
	snap          merge.Snapshot
	data          json.RawMessage
	derivedRules  []schedule.DerivedRule
	derivedErr    error
	artifactRules []merge.DerivedArtifactRule
	transform     gitcheck.TreeTransform
	timeout       time.Duration
}

func (a *Service) promoteLiveBatchPlans(
	ctx context.Context,
	repo gitcheck.Repository,
	livePlans []gitcheck.Integration,
	input MergeBatchRequest,
	items []mergeBatchItem,
	liveTargetHead string,
) ([]gitcheck.Integration, error) {
	targetHead := firstNonEmptyTrimmed(liveTargetHead, input.TargetHead)
	derivedRules, derivedErr := a.loadBatchDerivedRules(ctx, repo, targetHead)
	return promoteDerivedConflictBatchPlans(ctx, repo, livePlans, input, targetHead, items, derivedRules, derivedErr)
}

func (a *Service) prepareBatchPlansWithDerivedAndBisect(
	ctx context.Context,
	repo gitcheck.Repository,
	input MergeBatchRequest,
	effectiveTargetHead string,
	snap merge.Snapshot,
	data json.RawMessage,
	items []mergeBatchItem,
	selected []gitcheck.Integration,
	expectedReqs []int64,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	rules, err := merge.ApprovedDerivedArtifactRules(repo)
	if err != nil {
		return empty, err
	}
	derivedRules, derivedErr := a.loadBatchDerivedRules(ctx, repo, effectiveTargetHead)
	timeout := a.Worker.commandTimeout()
	transform := merge.DerivedTreeTransform(repo, rules, timeout)
	env := batchEvalEnv{
		repo:          repo,
		input:         input,
		targetHead:    effectiveTargetHead,
		snap:          snap,
		data:          data,
		derivedRules:  derivedRules,
		derivedErr:    derivedErr,
		artifactRules: rules,
		transform:     transform,
		timeout:       timeout,
	}
	compat, err := checkBatchCompatWithDerived(ctx, repo, effectiveTargetHead, selected, derivedRules, derivedErr, timeout)
	if err != nil {
		return empty, err
	}
	if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(selected) {
		return a.handleBatchCompatFailure(ctx, env, items, selected, compat)
	}
	suite, err := BatchIntegrationSuite(ctx, repo, effectiveTargetHead, compat.Compatible, data)
	if err != nil {
		return empty, err
	}
	verified, verifiedCompat, err := checkBatchIntegrationWithCompat(
		ctx, repo, effectiveTargetHead, selected, suite.ID, transform, suite.Run(repo), &compat,
	)
	if err != nil {
		return a.handleBatchIntegrationFailure(ctx, env, items, selected, err)
	}
	if len(verifiedCompat.Conflicts) > 0 || len(verifiedCompat.Compatible) != len(selected) {
		return a.handleBatchCompatFailure(ctx, env, items, selected, verifiedCompat)
	}
	return preparedBatchMerge{
		rev:          snap.Rev,
		targetHead:   effectiveTargetHead,
		items:        items,
		plans:        verified.Plans(),
		expectedReqs: expectedReqs,
		Suite:        suite,
		verified:     verified,
		compat:       verifiedCompat,
	}, nil
}

// promoteDerivedConflictBatchPlans converts live plans whose sole conflict against
// targetHead lies inside configured derived_paths into 3-way candidates so
// SelectBatchPlans can include them for derived conflict resolution.
func promoteDerivedConflictBatchPlans(
	ctx context.Context,
	repo gitcheck.Repository,
	livePlans []gitcheck.Integration,
	input MergeBatchRequest,
	targetHead string,
	items []mergeBatchItem,
	derivedRules []schedule.DerivedRule,
	derivedErr error,
) ([]gitcheck.Integration, error) {
	if len(derivedRules) == 0 && derivedErr == nil {
		return livePlans, nil
	}
	wantSources := make(map[string]struct{}, len(items))
	for _, it := range items {
		wantSources[it.Source] = struct{}{}
	}
	var (
		out         []gitcheck.Integration
		checkoutSet bool
		checkout    bool
	)
	for i, p := range livePlans {
		if p.Target != input.Target || (p.TargetHead != targetHead && p.TargetHead != input.TargetHead) {
			continue
		}
		if _, wanted := wantSources[p.Source]; !wanted {
			continue
		}
		if len(p.Conflicts) == 0 || p.SyncHead != "" || p.MergeBlocked != "" ||
			len(p.Warnings) != 1 || len(p.Commits) == 0 || p.Commits[0] != p.SHA {
			continue
		}
		if derivedErr != nil {
			return nil, problem(derivedErr.Error())
		}
		if _, ok := merge.MatchDerivedConflictRules(p.Conflicts, derivedRules); !ok {
			continue
		}
		if !checkoutSet {
			var err error
			checkout, err = repo.CheckoutTarget(ctx)
			if err != nil {
				return nil, problem(err.Error())
			}
			checkoutSet = true
		}
		if out == nil {
			out = slices.Clone(livePlans)
		}
		promoted := applyPrincipalMergeAuthor(ctx, p)
		promoted.Conflicts = nil
		promoted.Warnings = nil
		promoted.MergeMode = gitcheck.MergeModeThreeWay
		promoted.UpdateCheckout = checkout
		promoted.CanMerge = true
		out[i] = promoted
	}
	if out == nil {
		return livePlans, nil
	}
	return out, nil
}

func sortBatchPlansDeterministic(plans []gitcheck.Integration) []gitcheck.Integration {
	ordered := slices.Clone(plans)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].SHA != ordered[j].SHA {
			return ordered[i].SHA < ordered[j].SHA
		}
		return ordered[i].Source < ordered[j].Source
	})
	return ordered
}

// checkBatchCompatWithDerived checks batch compatibility contactlessly and, when
// conflicts occur solely inside configured derived_paths, resolves each conflicting
// step via merge.ResolveDerivedThreeWayConflict in deterministic SHA/Source order.
func checkBatchCompatWithDerived(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
	derivedRules []schedule.DerivedRule,
	derivedErr error,
	timeout time.Duration,
) (gitcheck.BatchCompatibility, error) {
	compat := repo.CheckBatchCompatibility(ctx, targetHead, selected)
	if len(compat.Conflicts) == 0 && len(compat.Compatible) == len(selected) {
		return compat, nil
	}
	if derivedErr != nil {
		return compat, problem(derivedErr.Error())
	}
	if len(derivedRules) == 0 || len(selected) == 0 {
		return compat, nil
	}
	return resolveBatchCompatWithDerived(ctx, repo, targetHead, selected, derivedRules, timeout), nil
}

func resolveBatchCompatWithDerived(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
	derivedRules []schedule.DerivedRule,
	timeout time.Duration,
) gitcheck.BatchCompatibility {
	ordered := sortBatchPlansDeterministic(selected)
	res := gitcheck.BatchCompatibility{
		TargetHead: targetHead,
		Compatible: make([]gitcheck.Integration, 0, len(ordered)),
	}
	curCommit := targetHead
	curTree := ""
	for _, p := range ordered {
		stepPlan := p
		stepPlan.TargetHead = curCommit
		stepCompat := repo.CheckBatchCompatibility(ctx, curCommit, []gitcheck.Integration{stepPlan})
		if len(stepCompat.Conflicts) == 0 && len(stepCompat.Compatible) == 1 {
			curCommit = stepCompat.CombinedCommit
			curTree = stepCompat.CombinedTreeOID
			res.Compatible = append(res.Compatible, p)
			res.AppliedCommits = append(res.AppliedCommits, curCommit)
			continue
		}
		if len(stepCompat.Conflicts) == 0 {
			res.Conflicts = append(res.Conflicts, gitcheck.BatchConflict{
				Plan:   p,
				Reason: "ветка несовместима с пачкой",
			})
			continue
		}
		c := stepCompat.Conflicts[0]
		if _, ok := merge.MatchDerivedConflictRules(c.Conflicts, derivedRules); !ok {
			res.Conflicts = append(res.Conflicts, gitcheck.BatchConflict{
				Plan:      p,
				Conflicts: c.Conflicts,
				Reason:    c.Reason,
			})
			continue
		}
		derivedPlan := applyPrincipalMergeAuthor(ctx, p)
		derivedPlan.TargetHead = curCommit
		if derivedPlan.SyncHead != "" {
			derivedPlan.SHA = derivedPlan.SyncHead
		}
		derivedPlan.Target = firstNonEmptyTrimmed(derivedPlan.Target, repo.Branch)
		commitSHA, treeOID, err := merge.ResolveDerivedThreeWayConflict(ctx, repo, derivedPlan, derivedRules, nil, timeout)
		if err != nil {
			res.Conflicts = append(res.Conflicts, gitcheck.BatchConflict{
				Plan:      p,
				Conflicts: c.Conflicts,
				Reason:    err.Error(),
			})
			continue
		}
		curCommit = commitSHA
		curTree = treeOID
		res.Compatible = append(res.Compatible, p)
		res.AppliedCommits = append(res.AppliedCommits, commitSHA)
	}
	if len(res.Compatible) > 0 {
		res.CombinedCommit = curCommit
		res.CombinedTreeOID = curTree
	}
	return res
}

func (a *Service) loadBatchDerivedRules(ctx context.Context, repo gitcheck.Repository, targetHead string) ([]schedule.DerivedRule, error) {
	return reviewpolicy.LoadDerivedMergeRules(ctx, repo, targetHead)
}

func batchSubsetKey(plans []gitcheck.Integration) string {
	ordered := sortBatchPlansDeterministic(plans)
	parts := make([]string, len(ordered))
	for i, p := range ordered {
		parts[i] = p.Source + "@" + p.SHA + ":" + p.SyncHead
	}
	return strings.Join(parts, "|")
}

func filterBatchItemsForPlans(items []mergeBatchItem, plans []gitcheck.Integration) []mergeBatchItem {
	keep := make(map[string]struct{}, len(plans))
	for _, p := range plans {
		keep[p.Source] = struct{}{}
	}
	out := make([]mergeBatchItem, 0, len(plans))
	for _, it := range items {
		if _, ok := keep[it.Source]; ok {
			out = append(out, it)
		}
	}
	return out
}

func buildSkippedBatchItems(
	selected []gitcheck.Integration,
	merged []gitcheck.Integration,
	culprits []gitcheck.Integration,
) []mergeBatchSkippedItem {
	mergedSet := make(map[string]struct{}, len(merged))
	for _, p := range merged {
		mergedSet[p.Source] = struct{}{}
	}
	culpritSet := make(map[string]struct{}, len(culprits))
	for _, p := range culprits {
		culpritSet[p.Source] = struct{}{}
	}
	var skipped []mergeBatchSkippedItem
	for _, p := range selected {
		if _, ok := mergedSet[p.Source]; ok {
			continue
		}
		reason := "исключена бисекцией пачки"
		if _, isCulprit := culpritSet[p.Source]; isCulprit {
			reason = "вероятная причина падения пачки по бисекции"
		}
		skipped = append(skipped, mergeBatchSkippedItem{
			Source: p.Source,
			SHA:    p.SHA,
			Tasks:  slices.Clone(p.Tasks),
			Reason: reason,
		})
	}
	return skipped
}

func (a *Service) handleBatchCompatFailure(
	ctx context.Context,
	env batchEvalEnv,
	items []mergeBatchItem,
	selected []gitcheck.Integration,
	compat gitcheck.BatchCompatibility,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	if !env.input.SelfHeal || len(selected) < 2 {
		diag := diagnoseBatchCompatFailureWithDerived(ctx, env, selected)
		return empty, formatBatchConflictErrorWithDiagnostic(compat, diag)
	}
	res, bisectErr := bisectBatchCompatWithDerived(ctx, env, selected)
	diag := formatBisectDiagnostic(res, bisectErr)
	if bisectErr != nil || len(res.Passed) == 0 {
		return empty, formatBatchConflictErrorWithDiagnostic(compat, diag)
	}
	return a.prepareSelfHealedSubset(ctx, env, items, selected, res, diag, nil)
}

func (a *Service) handleBatchIntegrationFailure(
	ctx context.Context,
	env batchEvalEnv,
	items []mergeBatchItem,
	selected []gitcheck.Integration,
	baseErr error,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	if !env.input.SelfHeal || len(selected) < 2 {
		diag := diagnoseBatchIntegrationFailureWithDerived(ctx, env, selected)
		return empty, formatBatchFailureWithDiagnostic(baseErr.Error(), diag)
	}
	res, cache, bisectErr := bisectBatchIntegrationWithDerived(ctx, env, selected)
	diag := formatBisectDiagnostic(res, bisectErr)
	if bisectErr != nil || len(res.Passed) == 0 {
		return empty, formatBatchFailureWithDiagnostic(baseErr.Error(), diag)
	}
	return a.prepareSelfHealedSubset(ctx, env, items, selected, res, diag, cache)
}

func (a *Service) prepareSelfHealedSubset(
	ctx context.Context,
	env batchEvalEnv,
	items []mergeBatchItem,
	originalSelected []gitcheck.Integration,
	bisectRes merge.BisectResult[gitcheck.Integration],
	diag string,
	cache map[string]batchPreparedCandidate,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	passed := bisectRes.Passed
	passedReqs, err := env.snap.PendingRequests(env.input.Rev, passed...)
	if err != nil {
		return empty, err
	}

	var cand batchPreparedCandidate
	if cached, ok := cache[batchSubsetKey(passed)]; ok {
		cand = cached
	} else {
		built, evalErr := evaluateBatchCandidate(ctx, env, passed)
		if evalErr != nil {
			if len(passed) >= 2 {
				subRes, subCache, subErr := bisectBatchIntegrationWithDerived(ctx, env, passed)
				subDiag := formatBisectDiagnostic(subRes, subErr)
				if subErr == nil && len(subRes.Passed) > 0 {
					allCulprits := append(slices.Clone(bisectRes.Culprits), subRes.Culprits...)
					subRes.Culprits = allCulprits
					return a.prepareSelfHealedSubset(ctx, env, items, originalSelected, subRes, subDiag, subCache)
				}
				return empty, formatBatchFailureWithDiagnostic(evalErr.Error(), subDiag)
			}
			return empty, formatBatchFailureWithDiagnostic(evalErr.Error(), diag)
		}
		cand = built
	}

	mergedPlans := cand.verified.Plans()
	return preparedBatchMerge{
		rev:          env.snap.Rev,
		targetHead:   env.targetHead,
		items:        filterBatchItemsForPlans(items, mergedPlans),
		plans:        mergedPlans,
		expectedReqs: passedReqs,
		Suite:        cand.suite,
		verified:     cand.verified,
		compat:       cand.compat,
		selfHealed:   true,
		skippedItems: buildSkippedBatchItems(originalSelected, mergedPlans, bisectRes.Culprits),
		diagnostic:   diag,
	}, nil
}

func evaluateBatchCandidate(
	ctx context.Context,
	env batchEvalEnv,
	subset []gitcheck.Integration,
) (batchPreparedCandidate, error) {
	compat, err := checkBatchCompatWithDerived(
		ctx, env.repo, env.targetHead, subset, env.derivedRules, env.derivedErr, env.timeout,
	)
	if err != nil {
		return batchPreparedCandidate{}, err
	}
	if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(subset) {
		return batchPreparedCandidate{}, formatBatchConflictError(compat)
	}
	suite, err := BatchIntegrationSuite(ctx, env.repo, env.targetHead, compat.Compatible, env.data)
	if err != nil {
		return batchPreparedCandidate{}, err
	}
	verified, verifiedCompat, err := checkBatchIntegrationWithCompat(
		ctx, env.repo, env.targetHead, subset, suite.ID, env.transform, suite.Run(env.repo), &compat,
	)
	if err != nil {
		return batchPreparedCandidate{}, err
	}
	if len(verifiedCompat.Conflicts) > 0 || len(verifiedCompat.Compatible) != len(subset) {
		return batchPreparedCandidate{}, formatBatchConflictError(verifiedCompat)
	}
	return batchPreparedCandidate{
		verified: verified,
		compat:   verifiedCompat,
		suite:    suite,
	}, nil
}

func bisectBatchCompatWithDerived(
	ctx context.Context,
	env batchEvalEnv,
	selected []gitcheck.Integration,
) (merge.BisectResult[gitcheck.Integration], error) {
	return diagnoseFailedBatchWithBisect(ctx, selected, func(pCtx context.Context, subset []gitcheck.Integration) (bool, error) {
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		subCompat, err := checkBatchCompatWithDerived(
			pCtx, env.repo, env.targetHead, subset, env.derivedRules, env.derivedErr, env.timeout,
		)
		if err != nil {
			return false, err
		}
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		return len(subCompat.Conflicts) == 0 && len(subCompat.Compatible) == len(subset), nil
	})
}

func diagnoseBatchCompatFailureWithDerived(ctx context.Context, env batchEvalEnv, selected []gitcheck.Integration) string {
	if len(selected) < 2 || ctx.Err() != nil {
		return ""
	}
	res, err := bisectBatchCompatWithDerived(ctx, env, selected)
	return formatBisectDiagnostic(res, err)
}

func bisectBatchIntegrationWithDerived(
	ctx context.Context,
	env batchEvalEnv,
	selected []gitcheck.Integration,
) (merge.BisectResult[gitcheck.Integration], map[string]batchPreparedCandidate, error) {
	cache := make(map[string]batchPreparedCandidate)
	res, err := diagnoseFailedBatchWithBisect(ctx, selected, func(pCtx context.Context, subset []gitcheck.Integration) (bool, error) {
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		cand, evalErr := evaluateBatchCandidate(pCtx, env, subset)
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		if evalErr != nil {
			return false, nil
		}
		cache[batchSubsetKey(subset)] = cand
		return true, nil
	})
	return res, cache, err
}

func diagnoseBatchIntegrationFailureWithDerived(ctx context.Context, env batchEvalEnv, selected []gitcheck.Integration) string {
	if len(selected) < 2 || ctx.Err() != nil {
		return ""
	}
	res, _, err := bisectBatchIntegrationWithDerived(ctx, env, selected)
	return formatBisectDiagnostic(res, err)
}

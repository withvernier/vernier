package integration

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

const (
	// mergeLockApplyTimeout bounds the critical section (LockRepoMerge + revalidation + Git apply).
	// 60s absorbs heavy host load (e.g. parallel worker waves) without falsely timing out valid merges.
	mergeLockApplyTimeout   = 60 * time.Second
	mergeRecordDBTimeout    = 15 * time.Second
	mergeIntPlanTimeout     = 25 * time.Second
	mergeCheckoutTimeout    = 25 * time.Second
	mergeBatchCompatTimeout = 15 * time.Second
)

// PreemptMergePrewarm cancels any currently running background pre-warm pass so
// foreground single or batch merges immediately reclaim eval slots and CPU.
// The background worker loop stays alive for subsequent TriggerMergePrewarm calls.
func (a *Service) PreemptMergePrewarm() {
	if a == nil || a.Worker == nil {
		return
	}
	a.Worker.prewarm.preempt()
}

func (p *mergePrewarmer) beginPassLocked(parent context.Context) (context.Context, context.CancelFunc) {
	passCtx, passCancel := context.WithCancel(parent)
	p.passCancel = passCancel
	return passCtx, passCancel
}

func (p *mergePrewarmer) preempt() {
	p.mu.Lock()
	cancel := p.passCancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// integrationForSingleMerge builds and annotates only the single integration plan
// requested by input on repo.Branch. It preserves the full incoming commit chain
// (including stacked accepted parts) and the full blocked map, while skipping
// unrelated branches (their merge-tree/FindPatchMatch probes) and skipping
// AnnotateBatchCompatibility.
func (a *Service) integrationForSingleMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	input MergeRequest,
	data json.RawMessage,
) (gitcheck.Integration, bool) {
	var view integrationStateView
	if json.Unmarshal(data, &view) != nil {
		return gitcheck.Integration{}, false
	}
	pending, blocked := collectBranchCandidates(repo, view)
	if len(pending) == 0 {
		return gitcheck.Integration{}, false
	}
	scopedPending := scopePendingForSingleMerge(ctx, repo, input, pending)
	if len(scopedPending) == 0 {
		return gitcheck.Integration{}, false
	}
	intCtx, intCancel := context.WithTimeout(ctx, mergeIntPlanTimeout)
	defer intCancel()
	plans := repo.Integrations(intCtx, scopedPending, blocked)
	for i := range plans {
		if !input.matches(plans[i]) {
			continue
		}
		if len(plans[i].Warnings) == 0 && len(plans[i].Conflicts) == 0 {
			checkoutCtx, checkoutCancel := context.WithTimeout(ctx, mergeCheckoutTimeout)
			checkout, checkoutErr := repo.CheckoutTarget(checkoutCtx)
			annotateReadyPlan(checkoutCtx, repo, &plans[i], checkout, checkoutErr, data)
			checkoutCancel()
		}
		return plans[i], true
	}
	return gitcheck.Integration{}, false
}

// revalidatePreparedPlanSingleFast revalidates a single merge under LockRepoMerge
// when desk_meta.rev advanced concurrently (e.g. due to unrelated coordinator/agent writes).
// Unlike revalidatePreparedPlan, it probes only the target merge branch via
// integrationForSingleMerge instead of scanning every unrelated branch in the repo.
func (a *Service) revalidatePreparedPlanSingleFast(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeRequest,
	prep preparedMergeWithPins,
) (gitcheck.Integration, mergeSuite, error) {
	if prep.canFastPathRevalidate(snap.Rev, input) {
		return a.fastPathRevalidatePreparedPlan(ctx, repo, data, input, prep)
	}
	livePlan, ok := a.integrationForSingleMerge(ctx, repo, input, data)
	if !ok {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	return a.verifyRevalidatedSinglePlan(ctx, repo, data, snap, input, prep, livePlan)
}

func (a *Service) verifyRevalidatedSinglePlan(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeRequest,
	prep preparedMergeWithPins,
	livePlan gitcheck.Integration,
) (gitcheck.Integration, mergeSuite, error) {
	liveReqs, err := snap.PendingRequests(input.Rev, livePlan)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if prep.HasPlan && (!slices.Equal(livePlan.Commits, prep.Plan.Commits) || !slices.Equal(livePlan.Tasks, prep.Plan.Tasks)) {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if prep.derivedResolved != nil {
		return verifyDerivedResolvedPlan(ctx, repo, data, input, prep, livePlan)
	}
	if livePlan.UpdateCheckout != input.UpdateCheckout {
		return gitcheck.Integration{}, mergeSuite{}, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	if len(livePlan.Warnings) > 0 {
		return gitcheck.Integration{}, mergeSuite{}, problem(livePlan.Warnings[0])
	}
	if livePlan.MergeBlocked != "" {
		return gitcheck.Integration{}, mergeSuite{}, problem(livePlan.MergeBlocked)
	}
	if !livePlan.CanMerge {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if !prep.HasPlan {
		return livePlan, mergeSuite{}, nil
	}
	modeMatches := livePlan.MergeMode == prep.Plan.MergeMode ||
		(prep.upgradedFFToThreeWay && livePlan.MergeMode == gitcheck.MergeModeFastForward && prep.Plan.MergeMode == gitcheck.MergeModeThreeWay)
	if !modeMatches || livePlan.UpdateCheckout != prep.Plan.UpdateCheckout {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if prep.Suite.ID != "" {
		liveSuite, err := IntegrationSuite(ctx, repo, livePlan, data)
		if err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		if liveSuite.ID != prep.Suite.ID {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
	}
	return prep.Plan, prep.Suite, nil
}

func verifyDerivedResolvedPlan(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	input MergeRequest,
	prep preparedMergeWithPins,
	livePlan gitcheck.Integration,
) (gitcheck.Integration, mergeSuite, error) {
	if livePlan.SyncHead != "" || livePlan.MergeBlocked != "" || len(livePlan.Warnings) != 1 ||
		len(livePlan.Commits) == 0 || livePlan.Commits[0] != livePlan.SHA ||
		!slices.Equal(sortedStringSlice(livePlan.Conflicts), prep.derivedConflicts) {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, problem(err.Error())
	}
	if checkout != input.UpdateCheckout || checkout != prep.derivedResolved.checkout {
		return gitcheck.Integration{}, mergeSuite{}, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	liveSuite, err := IntegrationSuite(ctx, repo, prep.Plan, data)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	return prep.Plan, prep.Suite, nil
}

// scopePendingForSingleMerge narrows pending candidates to commits reachable
// between input.TargetHead and input.SHA (plus input.SyncHead if tracked).
// On any invalid SHA, rev-list error, or oversized range (>4096 commits), it
// fails open to the full pending map so safety checks remain identical.
func scopePendingForSingleMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	input MergeRequest,
	pending map[string]*gitcheck.Candidate,
) map[string]*gitcheck.Candidate {
	if len(pending) <= 1 {
		return pending
	}
	sha := strings.TrimSpace(input.SHA)
	if !isValidHexSHA40(sha) {
		return pending
	}
	if _, ok := pending[sha]; !ok {
		return nil
	}
	targetHead := strings.TrimSpace(input.TargetHead)
	if !isValidHexSHA40(targetHead) {
		return pending
	}
	raw, err := RunReadOnlyGit(ctx, repo.Path, "rev-list", "--topo-order", "--max-count=4097", sha, "^"+targetHead, "--")
	if err != nil {
		return pending
	}
	commits := strings.Fields(raw)
	if len(commits) == 0 || len(commits) > 4096 {
		return pending
	}
	scoped := make(map[string]*gitcheck.Candidate, min(len(commits)+1, len(pending)))
	for _, c := range commits {
		if cand, ok := pending[c]; ok {
			scoped[c] = cand
		}
	}
	if cand, ok := pending[sha]; ok {
		scoped[sha] = cand
	}
	if syncHead := strings.TrimSpace(input.SyncHead); syncHead != "" {
		if cand, ok := pending[syncHead]; ok {
			scoped[syncHead] = cand
		}
	}
	return scoped
}

// revalidateBatchUnderLock avoids re-running the heavy StateQuery JSON snapshot
// under LockRepoMerge when the Desk revision has not advanced since prepareBatchMerge.
func (a *Service) revalidateBatchUnderLock(
	ctx context.Context,
	repo gitcheck.Repository,
	input MergeBatchRequest,
	prep preparedBatchMerge,
) error {
	if prep.rev > 0 && len(prep.stateData) > 0 {
		currentRev, revErr := dbgen.New(a.DB).GetDeskRev(ctx)
		if revErr != nil {
			return mapMergeTimeoutErr(ctx, revErr)
		}
		if err := ValidateMergeRevFloor(input.Rev, currentRev); err != nil {
			return err
		}
		if currentRev == prep.rev {
			liveSuite, err := BatchIntegrationSuite(ctx, repo, input.TargetHead, prep.plans, prep.stateData)
			if err != nil {
				return mapMergeTimeoutErr(ctx, err)
			}
			if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
				return stale
			}
			return nil
		}
	}
	var data json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&data); err != nil {
		return mapMergeTimeoutErr(ctx, err)
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return err
	}
	if err := ValidateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return err
	}
	if snap.Rev != prep.rev {
		if err := a.revalidatePreparedBatchSingleFast(ctx, repo, data, snap, input, prep); err != nil {
			return mapMergeTimeoutErr(ctx, err)
		}
		return nil
	}
	liveSuite, err := BatchIntegrationSuite(ctx, repo, input.TargetHead, prep.plans, data)
	if err != nil {
		return mapMergeTimeoutErr(ctx, err)
	}
	if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
		return stale
	}
	return nil
}

// revalidatePreparedBatchSingleFast revalidates only the batch items under LockRepoMerge
// when desk_meta.rev advanced concurrently, without scanning unrelated branches or
// running AnnotateBatchCompatibility.
func (a *Service) revalidatePreparedBatchSingleFast(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeBatchRequest,
	prep preparedBatchMerge,
) error {
	var view integrationStateView
	if json.Unmarshal(data, &view) != nil {
		return stale
	}
	pending, blocked := collectBranchCandidates(repo, view)
	if len(pending) == 0 {
		return stale
	}
	scoped := make(map[string]*gitcheck.Candidate, len(prep.items))
	for _, item := range prep.items {
		partScope := scopePendingForSingleMerge(ctx, repo, MergeRequest{
			Target:     input.Target,
			TargetHead: input.TargetHead,
			Source:     item.Source,
			SHA:        item.SHA,
			SyncHead:   item.SyncHead,
		}, pending)
		for sha, cand := range partScope {
			scoped[sha] = cand
		}
	}
	intCtx, intCancel := context.WithTimeout(ctx, mergeIntPlanTimeout)
	defer intCancel()
	livePlans := repo.Integrations(intCtx, scoped, blocked)
	if hasReadyIntegrationPlan(livePlans) {
		checkoutCtx, checkoutCancel := context.WithTimeout(ctx, mergeCheckoutTimeout)
		checkout, checkoutErr := repo.CheckoutTarget(checkoutCtx)
		for i := range livePlans {
			if len(livePlans[i].Warnings) > 0 || len(livePlans[i].Conflicts) > 0 {
				continue
			}
			annotateReadyPlan(checkoutCtx, repo, &livePlans[i], checkout, checkoutErr, data)
		}
		checkoutCancel()
	}
	liveSelected, err := selectBatchPlans(livePlans, input, prep.items)
	if err != nil {
		return err
	}
	liveReqs, err := snap.PendingRequests(input.Rev, liveSelected...)
	if err != nil {
		return err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return stale
	}
	if !merge.BatchPlansMatch(liveSelected, prep.plans) {
		return stale
	}
	liveSuite, err := BatchIntegrationSuite(ctx, repo, input.TargetHead, liveSelected, data)
	if err != nil {
		return err
	}
	if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
		return stale
	}
	return nil
}

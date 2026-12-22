package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

type preparedMergeWithPins struct {
	preparedMergeResult
	rev                  int64
	stateData            json.RawMessage
	expectedReqs         []int64
	upgradedFFToThreeWay bool
	derivedConflicts     []string
}

func (prep preparedMergeWithPins) hasFastPathData() bool {
	return prep.rev > 0 && len(prep.stateData) > 0 && prep.HasPlan && prep.Suite.ID != ""
}

func (prep preparedMergeWithPins) canFastPathRevalidate(currentRev int64, input MergeRequest) bool {
	if currentRev != prep.rev || prep.rev <= 0 || !prep.HasPlan || prep.Suite.ID == "" {
		return false
	}
	if !input.matches(prep.Plan) || prep.Plan.UpdateCheckout != input.UpdateCheckout {
		return false
	}
	if !prep.Plan.CanMerge || len(prep.Plan.Warnings) > 0 || prep.Plan.MergeBlocked != "" {
		return false
	}
	return true
}

// The shared command revision guard also accepts unrelated global advances.
func ValidateMergeRevFloor(inputRev, currentRev int64) error {
	return merge.ValidateRevFloor(inputRev, currentRev)
}

func sortedStringSlice(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func (a *Service) mergeSnapshot(ctx context.Context, rev int64) (json.RawMessage, merge.Snapshot, error) {
	var data json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&data); err != nil {
		return nil, merge.Snapshot{}, err
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return nil, merge.Snapshot{}, err
	}
	return data, snap, ValidateMergeRevFloor(rev, snap.Rev)
}

func pinMergePlan(snap merge.Snapshot, rev int64, p gitcheck.Integration) (preparedMergeWithPins, error) {
	reqs, err := snap.PendingRequests(rev, p)
	if err != nil {
		return preparedMergeWithPins{}, err
	}
	prep := preparedMergeWithPins{
		rev:          snap.Rev,
		expectedReqs: reqs,
	}
	prep.Plan, prep.HasPlan = p, true
	return prep, nil
}

func (a *Service) fastPathRevalidatePreparedPlan(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	input MergeRequest,
	prep preparedMergeWithPins,
) (gitcheck.Integration, mergeSuite, error) {
	if targetHead, err := repo.Head(ctx, prep.Plan.Target); err != nil || targetHead != prep.Plan.TargetHead {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	wantSource := prep.Plan.SHA
	if prep.Plan.SyncHead != "" {
		wantSource = prep.Plan.SyncHead
	}
	if sourceHead, err := repo.Head(ctx, prep.Plan.Source); err != nil || sourceHead != wantSource {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, problem(err.Error())
	}
	if checkout != input.UpdateCheckout || checkout != prep.Plan.UpdateCheckout ||
		(prep.derivedResolved != nil && checkout != prep.derivedResolved.checkout) {
		return gitcheck.Integration{}, mergeSuite{}, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	if err := verifyPlanPairRange(ctx, repo, data, prep.Plan); err != nil {
		return gitcheck.Integration{}, mergeSuite{}, problem(err.Error())
	}
	liveSuite, err := IntegrationSuite(ctx, repo, prep.Plan, data)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if liveSuite.ID != prep.Suite.ID {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	return prep.Plan, prep.Suite, nil
}

func (input MergeRequest) matches(p gitcheck.Integration) bool {
	return p.Target == input.Target && p.SHA == input.SHA && p.TargetHead == input.TargetHead &&
		p.Source == input.Source && p.SyncHead == input.SyncHead
}

func verifyPlanPairRange(ctx context.Context, repo gitcheck.Repository, data json.RawMessage, plan gitcheck.Integration) error {
	var view integrationStateView
	if err := json.Unmarshal(data, &view); err != nil {
		return fmt.Errorf("не удалось разобрать снимок состояния для проверки диапазона pair: %w", err)
	}
	for _, t := range view.Tasks {
		if t.Repo != plan.Repo || t.Branch != plan.Target || t.State != "merge_due" {
			continue
		}
		for _, p := range t.Parts {
			if p.State != "accepted" || p.PairRange == nil || !slices.Contains(p.Due, t.Repo) {
				continue
			}
			if p.Commits[t.Repo] != plan.SHA {
				continue
			}
			if p.PairRange.TipSHA != plan.SHA {
				return errors.New("вершина принятого диапазона pair не совпадает с коммитом слияния")
			}
			if err := repo.VerifyPairRangeMatch(ctx, p.PairRange.toCommitRange()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Service) revalidatePreparedPlan(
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
	var livePlan *gitcheck.Integration
	for _, plan := range a.Integrations(ctx, data) {
		if input.matches(plan) {
			p := plan
			livePlan = &p
			break
		}
	}
	if livePlan == nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	liveReqs, err := snap.PendingRequests(input.Rev, *livePlan)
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
		return *livePlan, mergeSuite{}, nil
	}
	modeMatches := livePlan.MergeMode == prep.Plan.MergeMode ||
		(prep.upgradedFFToThreeWay && livePlan.MergeMode == gitcheck.MergeModeFastForward && prep.Plan.MergeMode == gitcheck.MergeModeThreeWay)
	if !modeMatches || livePlan.UpdateCheckout != prep.Plan.UpdateCheckout {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if prep.Suite.ID != "" {
		liveSuite, err := IntegrationSuite(ctx, repo, *livePlan, data)
		if err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		if liveSuite.ID != prep.Suite.ID {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
	}
	return prep.Plan, prep.Suite, nil
}

func (a *Service) revalidatePreparedBatchMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeBatchRequest,
	prep preparedBatchMerge,
) error {
	livePlans := a.Integrations(ctx, data)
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

// Recheck task revisions and accepted requests under a short FOR SHARE transaction.
// This synchronizes with FOR UPDATE mutations without blocking checkWrite or running Git under the database lock.
func (a *Service) pendingMergeRequests(ctx context.Context, repo gitcheck.Repository, expectedRev int64, commits []string, expectedReqs []int64) ([]int64, string, error) {
	var requests []int64
	var primaryTaskID string
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.LockDeskRevForShare(ctx)
		if e != nil {
			return e
		}
		if e := ValidateMergeRevFloor(expectedRev, rev); e != nil {
			return e
		}
		rows, e := q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo:    repo.Key,
			Branch:  repo.Branch,
			Commits: commits,
		})
		if e != nil {
			return e
		}
		requests = requests[:0]
		primaryTaskID = ""
		seenTasks := make(map[string]struct{}, len(rows))
		for _, r := range rows {
			requests = append(requests, r.RequestID)
			if primaryTaskID == "" {
				primaryTaskID = r.TaskID
			}
			if _, seen := seenTasks[r.TaskID]; !seen {
				seenTasks[r.TaskID] = struct{}{}
				itemRev, itemErr := q.GetItemRev(ctx, r.TaskID)
				if itemErr != nil {
					return itemErr
				}
				if itemRev.UpdatedRev > expectedRev {
					return stale
				}
			}
		}
		if len(requests) == 0 {
			return stale
		}
		if len(expectedReqs) > 0 && !slices.Equal(requests, expectedReqs) {
			return stale
		}
		return nil
	})
	return requests, primaryTaskID, err
}

// Single, batch and pair merges all hold the same gate from the last
// snapshot check through the Git write. Never wait for a merge while
// holding a database lock. The losing return must refresh its snapshot.
func (a *Service) GuardMergeReturn(ctx context.Context) (func(), error) {
	repo, ok := a.Repos[a.Project]
	if !ok || repo.Path == "" {
		return nil, stale
	}
	gate := RepoMergeGate(repo.Path)
	select {
	case gate <- struct{}{}:
	default:
		return nil, stale
	}
	unlock := func() { <-gate }
	// A merge may just have published its refs and not yet recorded proofs.
	// Reconcile before opening the return transaction, which rechecks rev.
	if err := a.ObserveGit(ctx); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func (a *Service) ResolveReturnMergeSHATaskIDs(ctx context.Context, q *dbgen.Queries, rawRepo, rawSHA string) []string {
	repoKey := strings.TrimSpace(rawRepo)
	if repoKey == "" {
		repoKey = a.Project
	}
	repo, ok := a.Repos[repoKey]
	if !ok {
		return nil
	}
	sha := strings.TrimSpace(rawSHA)
	targetBranch := a.ActiveBranch()
	if targetBranch == "" {
		targetBranch = repo.Branch
	}
	rows, err := q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
		Repo: repo.Key, Branch: targetBranch, Commits: []string{sha},
	})
	if (err != nil || len(rows) == 0) && repo.Branch != "" && repo.Branch != targetBranch {
		rows, err = q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo: repo.Key, Branch: repo.Branch, Commits: []string{sha},
		})
	}
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.TaskID)
	}
	return out
}

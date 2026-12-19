package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type mergeRevTaskSnapshot struct {
	ID         string `json:"id"`
	Number     int    `json:"number"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	State      string `json:"state"`
	UpdatedRev int64  `json:"updated_rev"`
	Parts      []struct {
		Key     string            `json:"key"`
		State   string            `json:"state"`
		Request int64             `json:"request"`
		Commits map[string]string `json:"commits"`
		Due     []string          `json:"due"`
	} `json:"parts"`
}

type mergeRevSnapshot struct {
	Rev   int64                  `json:"rev"`
	Tasks []mergeRevTaskSnapshot `json:"tasks"`
}

type preparedMergeWithPins struct {
	preparedMergeResult
	expectedReqs         []int64
	upgradedFFToThreeWay bool
	derivedConflicts     []string
}

// validateMergeRevFloor rejects missing or future client revisions while permitting
// unrelated global desk_meta.rev advances when target task revisions and Git pins still match.
func validateMergeRevFloor(inputRev, currentRev int64) error {
	if inputRev <= 0 || inputRev > currentRev {
		return stale
	}
	return nil
}

func parseMergeRevSnapshot(data json.RawMessage) (mergeRevSnapshot, error) {
	var snap mergeRevSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return mergeRevSnapshot{}, stale
	}
	return snap, nil
}

// validatePlanTaskRevs verifies that inputRev is valid against the snapshot global rev,
// that every task participating in plans has updated_rev <= inputRev, and returns the
// sorted pending request IDs bound to the plans' commits.
func validatePlanTaskRevs(snap mergeRevSnapshot, inputRev int64, plans ...gitcheck.Integration) ([]int64, error) {
	if err := validateMergeRevFloor(inputRev, snap.Rev); err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return nil, stale
	}
	type targetKey struct {
		repo, branch string
	}
	expectedCodes := make(map[string]bool)
	commitByTarget := make(map[targetKey]map[string]bool)
	for _, p := range plans {
		if len(p.Tasks) == 0 || len(p.Commits) == 0 {
			return nil, stale
		}
		for _, code := range p.Tasks {
			expectedCodes[code] = true
		}
		key := targetKey{repo: p.Repo, branch: p.Target}
		commits := commitByTarget[key]
		if commits == nil {
			commits = make(map[string]bool, len(p.Commits))
			commitByTarget[key] = commits
		}
		for _, sha := range p.Commits {
			commits[sha] = true
		}
	}

	seenCodes := make(map[string]bool, len(expectedCodes))
	var requestIDs []int64
	for _, task := range snap.Tasks {
		code := fmt.Sprintf("VRN-%d", task.Number)
		byCode := expectedCodes[code]
		byCommit := false
		if commits := commitByTarget[targetKey{repo: task.Repo, branch: task.Branch}]; commits != nil {
			for _, part := range task.Parts {
				sha := part.Commits[task.Repo]
				if sha == "" || !commits[sha] {
					continue
				}
				if task.State != "evidence_complete" {
					byCommit = true
				}
				if task.State == "merge_due" && part.State == "accepted" && part.Request > 0 && slices.Contains(part.Due, task.Repo) {
					requestIDs = append(requestIDs, part.Request)
				}
			}
		}
		if !byCode && !byCommit {
			continue
		}
		if byCode {
			seenCodes[code] = true
		}
		if task.UpdatedRev > inputRev {
			return nil, stale
		}
	}
	if len(seenCodes) != len(expectedCodes) || len(requestIDs) == 0 {
		return nil, stale
	}
	slices.Sort(requestIDs)
	requestIDs = slices.Compact(requestIDs)
	return requestIDs, nil
}

func sortedStringSlice(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func integrationPinsMatch(a, b gitcheck.Integration) bool {
	return a.Repo == b.Repo &&
		a.Target == b.Target &&
		a.TargetHead == b.TargetHead &&
		a.Source == b.Source &&
		a.SHA == b.SHA &&
		a.SyncHead == b.SyncHead &&
		a.UpdateCheckout == b.UpdateCheckout &&
		slices.Equal(a.Commits, b.Commits) &&
		slices.Equal(a.Tasks, b.Tasks)
}

func batchPlansMatch(liveSelected, prepared []gitcheck.Integration) bool {
	if len(liveSelected) != len(prepared) {
		return false
	}
	bySource := make(map[string]gitcheck.Integration, len(prepared))
	for _, p := range prepared {
		bySource[p.Source] = p
	}
	for _, live := range liveSelected {
		prev, ok := bySource[live.Source]
		if !ok || !integrationPinsMatch(live, prev) {
			return false
		}
	}
	return true
}

func (a *App) prepareMergeStandard(ctx context.Context, input mergeRequest, repo gitcheck.Repository) (preparedMergeWithPins, error) {
	var empty preparedMergeWithPins
	var data json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&data); err != nil {
		return empty, err
	}
	snap, err := parseMergeRevSnapshot(data)
	if err != nil {
		return empty, err
	}
	if err := validateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return empty, err
	}
	for _, p := range a.integrations(ctx, data) {
		if p.Target != input.Target || p.SHA != input.SHA || p.TargetHead != input.TargetHead || p.Source != input.Source || p.SyncHead != input.SyncHead {
			continue
		}
		expectedReqs, err := validatePlanTaskRevs(snap, input.Rev, p)
		if err != nil {
			return empty, err
		}
		if p.UpdateCheckout != input.UpdateCheckout {
			return empty, nil
		}
		targetRepo := repo
		if t := strings.TrimSpace(p.Target); t != "" {
			targetRepo.Branch = t
		}
		prep := preparedMergeWithPins{
			preparedMergeResult: preparedMergeResult{
				preparedMerge: preparedMerge{rev: snap.Rev, plan: p, hasPlan: true},
			},
			expectedReqs: expectedReqs,
		}
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" {
			return prep, nil
		}
		if p.MergeMode == gitcheck.MergeModeThreeWay {
			suite, err := integrationSuite(ctx, targetRepo, p, data)
			if err != nil {
				return empty, err
			}
			v, err := targetRepo.CheckIntegration(ctx, p, suite.id, suite.run(targetRepo))
			if err != nil {
				return empty, a.attachMergeFailureArtifact(ctx, targetRepo, p, data, mergeProblem(err))
			}
			prep.suite = suite
			prep.verified = v
			return prep, nil
		}
		suite, proof, err := verifyFastForwardSuite(ctx, targetRepo, p, data)
		if err != nil {
			return empty, a.attachMergeFailureArtifact(ctx, targetRepo, p, data, err)
		}
		prep.suite = suite
		prep.ffProof = proof
		return prep, nil
	}
	return empty, nil
}

func (a *App) revalidatePreparedPlan(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap mergeRevSnapshot,
	input mergeRequest,
	prep preparedMergeWithPins,
) (gitcheck.Integration, mergeSuite, error) {
	var livePlan *gitcheck.Integration
	for _, plan := range a.integrations(ctx, data) {
		if plan.Target == input.Target && plan.SHA == input.SHA && plan.TargetHead == input.TargetHead &&
			plan.Source == input.Source && plan.SyncHead == input.SyncHead {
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
	liveReqs, err := validatePlanTaskRevs(snap, input.Rev, *livePlan)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if !slices.Equal(livePlan.Commits, prep.plan.Commits) || !slices.Equal(livePlan.Tasks, prep.plan.Tasks) {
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
		liveSuite, err := integrationSuite(ctx, repo, prep.plan, data)
		if err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		if prep.suite.id == "" || liveSuite.id != prep.suite.id {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		return prep.plan, prep.suite, nil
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
	modeMatches := livePlan.MergeMode == prep.plan.MergeMode ||
		(prep.upgradedFFToThreeWay && livePlan.MergeMode == gitcheck.MergeModeFastForward && prep.plan.MergeMode == gitcheck.MergeModeThreeWay)
	if !modeMatches || livePlan.UpdateCheckout != prep.plan.UpdateCheckout {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if prep.suite.id != "" {
		liveSuite, err := integrationSuite(ctx, repo, *livePlan, data)
		if err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		if liveSuite.id != prep.suite.id {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
	}
	return prep.plan, prep.suite, nil
}

func (a *App) revalidatePreparedBatchMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap mergeRevSnapshot,
	input mergeBatchRequest,
	prep preparedBatchMerge,
) error {
	livePlans := a.integrations(ctx, data)
	liveSelected, err := selectBatchPlans(livePlans, input, prep.items)
	if err != nil {
		return err
	}
	liveReqs, err := validatePlanTaskRevs(snap, input.Rev, liveSelected...)
	if err != nil {
		return err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return stale
	}
	if !batchPlansMatch(liveSelected, prep.plans) {
		return stale
	}
	liveSuite, err := batchIntegrationSuite(ctx, repo, input.TargetHead, liveSelected, data)
	if err != nil {
		return err
	}
	if prep.suite.id == "" || liveSuite.id != prep.suite.id {
		return stale
	}
	return nil
}

func (a *App) matchReviewedPlan(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap mergeRevSnapshot,
	input mergeRequest,
	prep preparedMergeWithPins,
) (gitcheck.Integration, mergeSuite, error) {
	if prep.hasPlan && prep.plan.Target == input.Target {
		if prep.rev != snap.Rev {
			return a.revalidatePreparedPlan(ctx, repo, data, snap, input, prep)
		}
		p := prep.plan
		if len(p.Warnings) > 0 {
			return gitcheck.Integration{}, mergeSuite{}, problem(p.Warnings[0])
		}
		if p.MergeBlocked != "" {
			return gitcheck.Integration{}, mergeSuite{}, problem(p.MergeBlocked)
		}
		if !p.CanMerge {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		reqs, err := validatePlanTaskRevs(snap, input.Rev, p)
		if err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		if len(prep.expectedReqs) > 0 && !slices.Equal(reqs, prep.expectedReqs) {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		return p, prep.suite, nil
	}
	for _, plan := range a.integrations(ctx, data) {
		if plan.Target != input.Target || plan.SHA != input.SHA || plan.TargetHead != input.TargetHead || plan.Source != input.Source || plan.SyncHead != input.SyncHead {
			continue
		}
		if plan.UpdateCheckout != input.UpdateCheckout {
			return gitcheck.Integration{}, mergeSuite{}, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
		}
		if len(plan.Warnings) > 0 {
			return gitcheck.Integration{}, mergeSuite{}, problem(plan.Warnings[0])
		}
		if plan.MergeBlocked != "" {
			return gitcheck.Integration{}, mergeSuite{}, problem(plan.MergeBlocked)
		}
		if !plan.CanMerge {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		if _, err := validatePlanTaskRevs(snap, input.Rev, plan); err != nil {
			return gitcheck.Integration{}, mergeSuite{}, err
		}
		return plan, mergeSuite{}, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
	}
	return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
}

// Recheck task revisions and accepted requests under a short FOR SHARE transaction.
// This synchronizes with FOR UPDATE mutations without blocking checkWrite or running Git under the database lock.
func (a *App) pendingMergeRequests(ctx context.Context, repo gitcheck.Repository, expectedRev int64, commits []string, expectedReqs []int64) ([]int64, string, error) {
	var requests []int64
	var primaryTaskID string
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.LockDeskRevForShare(ctx)
		if e != nil {
			return e
		}
		if e := validateMergeRevFloor(expectedRev, rev); e != nil {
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

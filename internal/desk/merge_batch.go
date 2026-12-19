package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

type mergeBatchItem struct {
	Source   string `json:"source" required:"false"`
	SHA      string `json:"sha,omitempty" required:"false"`
	SyncHead string `json:"syncHead,omitempty" required:"false"`
}

type mergeBatchRequest struct {
	CommandID       string           `json:"command_id,omitempty" required:"false"`
	Rev             int64            `json:"rev" required:"false"`
	Repo            string           `json:"repo" required:"false"`
	Target          string           `json:"target" required:"false"`
	TargetHead      string           `json:"targetHead" required:"false"`
	Sources         []string         `json:"sources,omitempty" required:"false"`
	Items           []mergeBatchItem `json:"items,omitempty" required:"false"`
	UpdateCheckout  bool             `json:"updateCheckout" required:"false"`
	Confirm         bool             `json:"confirm_l4" required:"false"`
	CleanupWorktree bool             `json:"cleanup_worktree,omitempty" required:"false"`
}

type mergeBatchMergedItem struct {
	Source          string   `json:"source"`
	SHA             string   `json:"sha"`
	Tasks           []string `json:"tasks,omitempty"`
	CleanedWorktree string   `json:"cleaned_worktree,omitempty"`
	CleanedBranch   string   `json:"cleaned_branch,omitempty"`
	CleanupWarning  string   `json:"cleanup_warning,omitempty"`
}

type mergeBatchResponse struct {
	Merged       bool                   `json:"merged"`
	Verified     bool                   `json:"verified"`
	Mode         string                 `json:"mode"`
	Target       string                 `json:"target"`
	TargetHead   string                 `json:"targetHead,omitempty"`
	CombinedTree string                 `json:"combinedTreeOid,omitempty"`
	MergedCount  int                    `json:"mergedCount"`
	RequestCount int                    `json:"requestCount"`
	MergedItems  []mergeBatchMergedItem `json:"mergedItems"`
}

func (input mergeBatchRequest) normalizedItems() ([]mergeBatchItem, error) {
	if !input.Confirm || input.Rev <= 0 || strings.TrimSpace(input.Repo) == "" ||
		strings.TrimSpace(input.Target) == "" || !isValidHexSHA40(strings.TrimSpace(input.TargetHead)) {
		return nil, huma.Error400BadRequest("Подтвердите целевую ветку, версию и список веток для пакетного слияния.")
	}
	if len(input.Items) > 0 && len(input.Sources) > 0 {
		return nil, huma.Error400BadRequest("Укажите либо items, либо sources для пакетного слияния.")
	}
	raw := input.Items
	if len(raw) == 0 {
		raw = make([]mergeBatchItem, 0, len(input.Sources))
		for _, src := range input.Sources {
			raw = append(raw, mergeBatchItem{Source: src})
		}
	}
	if len(raw) == 0 || len(raw) > 24 {
		return nil, huma.Error400BadRequest("Укажите от 1 до 24 веток для пакетного слияния.")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]mergeBatchItem, 0, len(raw))
	for _, it := range raw {
		it.Source = strings.TrimSpace(it.Source)
		it.SHA = strings.TrimSpace(it.SHA)
		it.SyncHead = strings.TrimSpace(it.SyncHead)
		if it.Source == "" {
			return nil, huma.Error400BadRequest("Укажите имя каждой исходной ветки для пакетного слияния.")
		}
		if it.SHA != "" && !isValidHexSHA40(it.SHA) {
			return nil, huma.Error400BadRequest("Некорректный SHA ветки " + it.Source + ".")
		}
		if it.SyncHead != "" && !isValidHexSHA40(it.SyncHead) {
			return nil, huma.Error400BadRequest("Некорректный syncHead ветки " + it.Source + ".")
		}
		if _, dup := seen[it.Source]; dup {
			return nil, huma.Error400BadRequest("Ветка " + it.Source + " указана в пачке более одного раза.")
		}
		seen[it.Source] = struct{}{}
		out = append(out, it)
	}
	return out, nil
}

type preparedBatchMerge struct {
	rev          int64
	items        []mergeBatchItem
	plans        []gitcheck.Integration
	expectedReqs []int64
	suite        mergeSuite
	verified     gitcheck.VerifiedBatchIntegration
	compat       gitcheck.BatchCompatibility
}

type batchPlanRequests struct {
	plan          gitcheck.Integration
	requestIDs    []int64
	primaryTaskID string
}

// mergeBatchFromMail executes an operator-confirmed contactless batch merge:
// 1) validates every candidate branch against live integrations,
// 2) verifies full batch compatibility fail-closed (no partial merge on conflict),
// 3) runs eval.Evaluate ONCE on the combined commit with `git diff --check <targetHead> HEAD --`,
// 4) applies one atomic ref update verifying ALL Source refs + TargetHead,
// 5) observes Git proofs, cleans up worktrees if requested, and triggers event-driven pre-warm.
func (a *App) mergeBatchFromMail(ctx context.Context, input mergeBatchRequest) (mergeBatchResponse, error) {
	items, err := input.normalizedItems()
	if err != nil {
		return mergeBatchResponse{}, err
	}
	ctx, cancel := a.mergeContext(ctx)
	defer cancel()

	repo, err := a.resolveMergeTargetRepo(ctx, input.Repo, input.Target)
	if err != nil {
		return mergeBatchResponse{}, err
	}
	var pins cleanupPins
	if input.CleanupWorktree {
		pins = captureCleanupPins(ctx, repo.Path)
	}
	prep, err := a.prepareBatchMerge(ctx, input, items, repo)
	if err != nil {
		return mergeBatchResponse{}, err
	}
	requests, appliedHead, err := a.applyPreparedBatchMerge(ctx, input, repo, prep)
	if err != nil {
		return mergeBatchResponse{}, err
	}

	verified := false
	obsErr := a.observeGit(ctx)
	if obsErr == nil {
		verified, obsErr = dbgen.New(a.db).MergeVerifyGitProofCount(ctx, dbgen.MergeVerifyGitProofCountParams{
			Repo:          input.Repo,
			Branch:        input.Target,
			ExpectedCount: int64(len(requests)),
			RequestIds:    requests,
		})
	}
	if obsErr != nil {
		log.Printf("Ожидается сверка Git после пакетного слияния: %T", obsErr)
	}

	mergedPlans := prep.verified.Plans()
	resp := mergeBatchResponse{
		Merged:       true,
		Verified:     verified,
		Mode:         "batch",
		Target:       repo.Branch,
		TargetHead:   appliedHead,
		CombinedTree: prep.verified.Tree(),
		MergedCount:  len(mergedPlans),
		RequestCount: len(requests),
		MergedItems:  make([]mergeBatchMergedItem, 0, len(mergedPlans)),
	}
	for _, p := range mergedPlans {
		a.previews.stopBranch(p.Source)
		item := mergeBatchMergedItem{
			Source: p.Source,
			SHA:    p.SHA,
			Tasks:  slices.Clone(p.Tasks),
		}
		if input.CleanupWorktree {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 15*time.Second)
			if unlock, lockErr := lockRepoMerge(cleanCtx, repo.Path); lockErr == nil {
				item.CleanedWorktree, item.CleanedBranch, item.CleanupWarning = a.cleanupMergedWorktree(cleanCtx, repo.Path, p.Source, input.Target, pins.forSource(p.Source, p.SHA, p.SyncHead))
				unlock()
			} else {
				item.CleanupWarning = "Не удалось получить блокировку репозитория для очистки worktree: " + lockErr.Error()
			}
			cleanCancel()
		}
		resp.MergedItems = append(resp.MergedItems, item)
	}
	a.triggerMergePrewarm("merge_batch", "")
	return resp, nil
}

func (a *App) prepareBatchMerge(
	ctx context.Context,
	input mergeBatchRequest,
	items []mergeBatchItem,
	repo gitcheck.Repository,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	var data json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&data); err != nil {
		return empty, err
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return empty, err
	}
	if err := validateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return empty, err
	}

	livePlans := a.integrations(ctx, data)
	selected, err := selectBatchPlans(livePlans, input, items)
	if err != nil {
		return empty, err
	}
	expectedReqs, err := snap.PendingRequests(input.Rev, selected...)
	if err != nil {
		return empty, err
	}

	rules, err := approvedDerivedArtifactRules(repo)
	if err != nil {
		return empty, err
	}
	compat := repo.CheckBatchCompatibility(ctx, input.TargetHead, selected)
	if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(selected) {
		return empty, formatBatchConflictError(compat)
	}
	suite, err := batchIntegrationSuite(ctx, repo, input.TargetHead, compat.Compatible, data)
	if err != nil {
		return empty, err
	}
	transform := derivedTreeTransform(repo, rules)
	verified, verifiedCompat, err := repo.CheckBatchIntegrationWithTransform(ctx, input.TargetHead, selected, suite.id, transform, suite.run(repo))
	if err != nil {
		return empty, problem(err.Error())
	}
	if len(verifiedCompat.Conflicts) > 0 || len(verifiedCompat.Compatible) != len(selected) {
		return empty, formatBatchConflictError(verifiedCompat)
	}
	return preparedBatchMerge{
		rev:          snap.Rev,
		items:        slices.Clone(items),
		plans:        verified.Plans(),
		expectedReqs: expectedReqs,
		suite:        suite,
		verified:     verified,
		compat:       verifiedCompat,
	}, nil
}

func selectBatchPlans(livePlans []gitcheck.Integration, input mergeBatchRequest, items []mergeBatchItem) ([]gitcheck.Integration, error) {
	selected := make([]gitcheck.Integration, 0, len(items))
	for _, it := range items {
		var matched *gitcheck.Integration
		for _, plan := range livePlans {
			if plan.Target != input.Target || plan.Source != it.Source || plan.TargetHead != input.TargetHead {
				continue
			}
			if it.SHA != "" && (plan.SHA != it.SHA || plan.SyncHead != it.SyncHead) {
				continue
			}
			if it.SHA == "" && it.SyncHead != "" && plan.SyncHead != it.SyncHead {
				continue
			}
			if plan.UpdateCheckout != input.UpdateCheckout {
				return nil, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите пакетное слияние.")
			}
			if len(plan.Warnings) > 0 {
				return nil, problem(plan.Warnings[0])
			}
			if plan.MergeBlocked != "" {
				return nil, problem(plan.MergeBlocked)
			}
			if len(plan.Conflicts) > 0 {
				return nil, problem("Ветка " + plan.Source + " конфликтует с целевой веткой. Пакетное слияние отменено.")
			}
			if !plan.CanMerge {
				return nil, stale
			}
			p := plan
			matched = &p
			break
		}
		if matched == nil {
			return nil, problem("Состав пакетного слияния или ветка " + it.Source + " изменились. Обновите письмо и сверьте Git.")
		}
		selected = append(selected, *matched)
	}
	return selected, nil
}

func formatBatchConflictError(compat gitcheck.BatchCompatibility) error {
	if len(compat.Conflicts) > 0 {
		c := compat.Conflicts[0]
		if len(c.Conflicts) > 0 {
			return problem(fmt.Sprintf("Конфликт пакетного слияния в ветке %s (%s). Целевая ветка не изменена.", c.Plan.Source, strings.Join(c.Conflicts, ", ")))
		}
		if c.Reason != "" {
			return problem(fmt.Sprintf("Ветка %s несовместима с пачкой: %s. Целевая ветка не изменена.", c.Plan.Source, c.Reason))
		}
		return problem(fmt.Sprintf("Ветка %s несовместима с пачкой. Целевая ветка не изменена.", c.Plan.Source))
	}
	return problem("Не все ветки пачки совместимы. Целевая ветка не изменена.")
}

func (a *App) applyPreparedBatchMerge(
	ctx context.Context,
	input mergeBatchRequest,
	repo gitcheck.Repository,
	prep preparedBatchMerge,
) ([]int64, string, error) {
	applyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	unlock, err := lockRepoMerge(applyCtx, repo.Path)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", err
	}
	defer unlock()

	var data json.RawMessage
	if err := a.db.QueryRow(applyCtx, stateQuery).Scan(&data); err != nil {
		return nil, "", mapMergeTimeoutErr(applyCtx, err)
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return nil, "", err
	}
	if err := validateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return nil, "", err
	}
	if snap.Rev != prep.rev {
		if err := a.revalidatePreparedBatchMerge(applyCtx, repo, data, snap, input, prep); err != nil {
			return nil, "", mapMergeTimeoutErr(applyCtx, err)
		}
	}

	planReqs, allRequests, err := a.pendingBatchMergeRequests(applyCtx, repo, input.Rev, prep.plans, prep.expectedReqs)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", err
	}

	if err := repo.ApplyVerifiedBatch(applyCtx, prep.verified, prep.suite.id); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(applyCtx.Err(), context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", problem(err.Error())
	}

	appliedHead, headErr := repo.Head(applyCtx, repo.Branch)
	if headErr != nil || appliedHead == "" {
		appliedHead = prep.verified.Commit()
	}
	a.recordReviewedBatchMerge(applyCtx, repo, appliedHead, prep.verified.AppliedCommits(), planReqs)
	return allRequests, appliedHead, nil
}

func (a *App) pendingBatchMergeRequests(
	ctx context.Context,
	repo gitcheck.Repository,
	expectedRev int64,
	plans []gitcheck.Integration,
	expectedReqs []int64,
) ([]batchPlanRequests, []int64, error) {
	var result []batchPlanRequests
	var allRequests []int64
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.LockDeskRevForShare(ctx)
		if e != nil {
			return e
		}
		if e := validateMergeRevFloor(expectedRev, rev); e != nil {
			return e
		}
		result = make([]batchPlanRequests, 0, len(plans))
		allRequests = allRequests[:0]
		seenReq := make(map[int64]struct{})
		seenTasks := make(map[string]struct{})
		for _, p := range plans {
			rows, e := q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
				Repo:    repo.Key,
				Branch:  repo.Branch,
				Commits: p.Commits,
			})
			if e != nil {
				return e
			}
			if len(rows) == 0 {
				return stale
			}
			entry := batchPlanRequests{plan: p}
			for _, r := range rows {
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
				entry.requestIDs = append(entry.requestIDs, r.RequestID)
				if entry.primaryTaskID == "" {
					entry.primaryTaskID = r.TaskID
				}
				if _, dup := seenReq[r.RequestID]; !dup {
					seenReq[r.RequestID] = struct{}{}
					allRequests = append(allRequests, r.RequestID)
				}
			}
			result = append(result, entry)
		}
		if len(allRequests) == 0 {
			return stale
		}
		if len(expectedReqs) > 0 {
			sortedAll := slices.Clone(allRequests)
			slices.Sort(sortedAll)
			if !slices.Equal(sortedAll, expectedReqs) {
				return stale
			}
		}
		return nil
	})
	return result, allRequests, err
}

func (a *App) recordReviewedBatchMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	appliedHead string,
	appliedCommits []string,
	planReqs []batchPlanRequests,
) {
	q := dbgen.New(a.db)
	recorded := make(map[string]bool, len(appliedCommits)+1)
	for i, entry := range planReqs {
		commitSHA := appliedHead
		if i < len(appliedCommits) && strings.TrimSpace(appliedCommits[i]) != "" {
			commitSHA = strings.TrimSpace(appliedCommits[i])
		}
		if commitSHA == "" {
			continue
		}
		sourceSHA := entry.plan.SHA
		if entry.plan.SyncHead != "" {
			sourceSHA = entry.plan.SyncHead
		}
		var taskArg *string
		if entry.primaryTaskID != "" {
			t := entry.primaryTaskID
			taskArg = &t
		}
		var reqArg *int64
		if len(entry.requestIDs) > 0 {
			id := entry.requestIDs[0]
			reqArg = &id
		}
		if logErr := q.MergeInsertHarnessLog(ctx, dbgen.MergeInsertHarnessLogParams{
			Repo:       repo.Key,
			Branch:     repo.Branch,
			AppliedSha: commitSHA,
			SourceSha:  sourceSHA,
			MergeKind:  "three_way",
			TaskID:     taskArg,
			RequestID:  reqArg,
		}); logErr != nil {
			log.Printf("Не удалось записать harness_merge_log для пачки: %v", logErr)
			continue
		}
		recorded[commitSHA] = true
	}
	extraCommits := append(slices.Clone(appliedCommits), appliedHead)
	for _, rawSHA := range extraCommits {
		sha := strings.TrimSpace(rawSHA)
		if sha == "" || recorded[sha] {
			continue
		}
		if logErr := q.MergeInsertHarnessLog(ctx, dbgen.MergeInsertHarnessLogParams{
			Repo:       repo.Key,
			Branch:     repo.Branch,
			AppliedSha: sha,
			SourceSha:  "",
			MergeKind:  "three_way",
		}); logErr != nil {
			log.Printf("Не удалось записать harness_merge_log для промежуточного коммита пачки: %v", logErr)
			continue
		}
		recorded[sha] = true
	}
}

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	gitmerge "vernier/internal/gitcheck/merge"
)

type mergeBatchItem struct {
	Source   string `json:"source" required:"false"`
	SHA      string `json:"sha,omitempty" required:"false"`
	SyncHead string `json:"syncHead,omitempty" required:"false"`
}

type MergeBatchRequest struct {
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
	Background      bool             `json:"background,omitempty" required:"false"`
}

type mergeBatchMergedItem struct {
	Source          string   `json:"source"`
	SHA             string   `json:"sha"`
	Tasks           []string `json:"tasks,omitempty"`
	CleanedWorktree string   `json:"cleaned_worktree,omitempty"`
	CleanedBranch   string   `json:"cleaned_branch,omitempty"`
	CleanupWarning  string   `json:"cleanup_warning,omitempty"`
}

type MergeBatchResponse struct {
	Rev          int64                  `json:"rev,omitempty"`
	Merged       bool                   `json:"merged"`
	Verified     bool                   `json:"verified"`
	Pending      bool                   `json:"pending,omitempty"`
	Mode         string                 `json:"mode"`
	Target       string                 `json:"target"`
	TargetHead   string                 `json:"targetHead,omitempty"`
	CombinedTree string                 `json:"combinedTreeOid,omitempty"`
	MergedCount  int                    `json:"mergedCount"`
	RequestCount int                    `json:"requestCount"`
	MergedItems  []mergeBatchMergedItem `json:"mergedItems"`
}

func (input MergeBatchRequest) normalizedItems() ([]mergeBatchItem, error) {
	if !input.Confirm || input.Rev <= 0 || strings.TrimSpace(input.Repo) == "" ||
		strings.TrimSpace(input.Target) == "" || !isValidHexSHA40(strings.TrimSpace(input.TargetHead)) {
		return nil, deskkit.BadRequest("Подтвердите целевую ветку, версию и список веток для пакетного слияния.")
	}
	return input.normalizeItemsList()
}

func (input MergeBatchRequest) normalizedPlanItems() ([]mergeBatchItem, error) {
	if strings.TrimSpace(input.Repo) == "" || strings.TrimSpace(input.Target) == "" {
		return nil, deskkit.BadRequest("Укажите проект и целевую ветку для планирования пачки.")
	}
	if head := strings.TrimSpace(input.TargetHead); head != "" && !isValidHexSHA40(head) {
		return nil, deskkit.BadRequest("Некорректный SHA целевой ветки для планирования пачки.")
	}
	return input.normalizeItemsList()
}

func (input MergeBatchRequest) normalizeItemsList() ([]mergeBatchItem, error) {
	if len(input.Items) > 0 && len(input.Sources) > 0 {
		return nil, deskkit.BadRequest("Укажите либо items, либо sources для пакетного слияния.")
	}
	raw := input.Items
	if len(raw) == 0 {
		raw = make([]mergeBatchItem, 0, len(input.Sources))
		for _, src := range input.Sources {
			raw = append(raw, mergeBatchItem{Source: src})
		}
	}
	if len(raw) == 0 || len(raw) > 24 {
		return nil, deskkit.BadRequest("Укажите от 1 до 24 веток для пакетного слияния.")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]mergeBatchItem, 0, len(raw))
	for _, it := range raw {
		it.Source = strings.TrimSpace(it.Source)
		it.SHA = strings.TrimSpace(it.SHA)
		it.SyncHead = strings.TrimSpace(it.SyncHead)
		if it.Source == "" {
			return nil, deskkit.BadRequest("Укажите имя каждой исходной ветки для пакетного слияния.")
		}
		if it.SHA != "" && !isValidHexSHA40(it.SHA) {
			return nil, deskkit.BadRequest("Некорректный SHA ветки " + it.Source + ".")
		}
		if it.SyncHead != "" && !isValidHexSHA40(it.SyncHead) {
			return nil, deskkit.BadRequest("Некорректный syncHead ветки " + it.Source + ".")
		}
		if _, dup := seen[it.Source]; dup {
			return nil, deskkit.BadRequest("Ветка " + it.Source + " указана в пачке более одного раза.")
		}
		seen[it.Source] = struct{}{}
		out = append(out, it)
	}
	return out, nil
}

type preparedBatchMerge struct {
	rev           int64
	targetHead    string
	alreadyMerged bool
	items         []mergeBatchItem
	plans         []gitcheck.Integration
	expectedReqs  []int64
	Suite         mergeSuite
	verified      gitcheck.VerifiedBatchIntegration
	compat        gitcheck.BatchCompatibility
}

type batchPlanRequests struct {
	Plan          gitcheck.Integration
	requestIDs    []int64
	primaryTaskID string
}

// MergeBatchFromMail executes an operator-confirmed contactless batch merge:
// 1) validates every candidate branch against live integrations,
// 2) verifies full batch compatibility fail-closed (no partial merge on conflict),
// 3) runs eval.Evaluate ONCE on the combined commit with `git diff --check <targetHead> HEAD --`,
// 4) applies one atomic ref update verifying ALL Source refs + TargetHead,
// 5) observes Git proofs, cleans up worktrees if requested, and triggers event-driven pre-warm.
func (a *Service) MergeBatchFromMail(ctx context.Context, input MergeBatchRequest) (MergeBatchResponse, error) {
	items, err := input.normalizedItems()
	if err != nil {
		return MergeBatchResponse{}, err
	}
	ctx, cancel := a.MergeContext(ctx)
	defer cancel()

	repo, err := a.ResolveMergeTargetRepo(ctx, input.Repo, input.Target)
	if err != nil {
		return MergeBatchResponse{}, err
	}
	var pins merge.CleanupPins
	if input.CleanupWorktree {
		pins = merge.CaptureCleanupPins(ctx, repo.Path)
	}
	prep, err := a.prepareBatchMerge(ctx, input, items, repo)
	if err != nil {
		return MergeBatchResponse{}, err
	}
	if prep.alreadyMerged {
		a.TriggerMergePrewarm("merge_batch", "")
		return MergeBatchResponse{
			Rev:          prep.rev,
			Merged:       true,
			Verified:     true,
			Mode:         "batch",
			Target:       repo.Branch,
			TargetHead:   prep.targetHead,
			MergedCount:  0,
			RequestCount: 0,
			MergedItems:  []mergeBatchMergedItem{},
		}, nil
	}
	effectiveInput := input
	if prep.targetHead != "" {
		effectiveInput.TargetHead = prep.targetHead
	}
	requests, appliedHead, err := a.applyPreparedBatchMerge(ctx, effectiveInput, repo, prep)
	if err != nil {
		return MergeBatchResponse{}, err
	}

	verified, rev := a.finalizeMergedRepo(ctx, repo, requests, "после пакетного слияния")

	mergedPlans := prep.verified.Plans()
	resp := MergeBatchResponse{
		Rev:          rev,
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
	pushWarn := pushOnMergeIfEnabled(ctx, repo.Path, repo.Branch)
	for _, p := range mergedPlans {
		a.StopBranch(p.Source)
		item := mergeBatchMergedItem{
			Source: p.Source,
			SHA:    p.SHA,
			Tasks:  slices.Clone(p.Tasks),
		}
		if input.CleanupWorktree {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 15*time.Second)
			if unlock, lockErr := LockRepoMerge(cleanCtx, repo.Path); lockErr == nil {
				item.CleanedWorktree, item.CleanedBranch, item.CleanupWarning = a.CleanupMergedWorktree(cleanCtx, repo.Path, p.Source, input.Target, pins.ForSource(p.Source, p.SHA, p.SyncHead))
				unlock()
			} else {
				item.CleanupWarning = "Не удалось получить блокировку репозитория для очистки worktree: " + lockErr.Error()
			}
			cleanCancel()
		}
		resp.MergedItems = append(resp.MergedItems, item)
	}
	if pushWarn != "" && len(resp.MergedItems) > 0 {
		resp.MergedItems[0].CleanupWarning = strings.Trim(strings.Join([]string{pushWarn, resp.MergedItems[0].CleanupWarning}, "; "), "; ")
	}
	a.TriggerMergePrewarm("merge_batch", "")
	return resp, nil
}

func (a *Service) prepareBatchMerge(
	ctx context.Context,
	input MergeBatchRequest,
	items []mergeBatchItem,
	repo gitcheck.Repository,
) (preparedBatchMerge, error) {
	var empty preparedBatchMerge
	data, snap, selection, err := a.resolveBatchSelection(ctx, repo, input, items)
	if err != nil {
		return empty, err
	}
	effectiveTargetHead := selection.TargetHead
	if effectiveTargetHead == "" {
		effectiveTargetHead = input.TargetHead
	}
	if selection.TargetAdvanced && len(selection.Plans) == 0 && len(selection.SkippedMerged) > 0 {
		return preparedBatchMerge{
			rev:           snap.Rev,
			targetHead:    effectiveTargetHead,
			alreadyMerged: true,
		}, nil
	}
	selected := selection.Plans
	expectedReqs, err := snap.PendingRequests(input.Rev, selected...)
	if err != nil {
		return empty, err
	}

	rules, err := merge.ApprovedDerivedArtifactRules(repo)
	if err != nil {
		return empty, err
	}
	compat := repo.CheckBatchCompatibility(ctx, effectiveTargetHead, selected)
	if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(selected) {
		diag := diagnoseBatchCompatFailure(ctx, repo, effectiveTargetHead, selected)
		return empty, formatBatchConflictErrorWithDiagnostic(compat, diag)
	}
	suite, err := BatchIntegrationSuite(ctx, repo, effectiveTargetHead, compat.Compatible, data)
	if err != nil {
		return empty, err
	}
	transform := merge.DerivedTreeTransform(repo, rules, a.Worker.commandTimeout())
	verified, verifiedCompat, err := checkBatchIntegrationWithCompat(
		ctx, repo, effectiveTargetHead, selected, suite.ID, transform, suite.Run(repo), &compat,
	)
	if err != nil {
		diag := diagnoseBatchIntegrationFailure(ctx, repo, effectiveTargetHead, selected, data, transform)
		return empty, formatBatchFailureWithDiagnostic(err.Error(), diag)
	}
	if len(verifiedCompat.Conflicts) > 0 || len(verifiedCompat.Compatible) != len(selected) {
		diag := diagnoseBatchCompatFailure(ctx, repo, effectiveTargetHead, selected)
		return empty, formatBatchConflictErrorWithDiagnostic(verifiedCompat, diag)
	}
	return preparedBatchMerge{
		rev:          snap.Rev,
		targetHead:   effectiveTargetHead,
		items:        remainingBatchItems(items, selection.SkippedMerged),
		plans:        verified.Plans(),
		expectedReqs: expectedReqs,
		Suite:        suite,
		verified:     verified,
		compat:       verifiedCompat,
	}, nil
}

func (a *Service) resolveBatchSelection(
	ctx context.Context,
	repo gitcheck.Repository,
	input MergeBatchRequest,
	items []mergeBatchItem,
) (json.RawMessage, merge.Snapshot, merge.BatchSelection, error) {
	liveTargetHead, headErr := repo.Head(ctx, repo.Branch)
	if headErr != nil {
		liveTargetHead = ""
	}
	if liveTargetHead != "" && liveTargetHead != input.TargetHead {
		if !repo.Contains(ctx, input.TargetHead, liveTargetHead) {
			return nil, merge.Snapshot{}, merge.BatchSelection{}, problem("Состав пакетного слияния или ветки изменились. Обновите письмо и сверьте Git.")
		}
		if a.DB != nil {
			_, _ = a.observeGitRepoWithRev(ctx, repo)
		}
	}
	var data json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&data); err != nil {
		return nil, merge.Snapshot{}, merge.BatchSelection{}, err
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return nil, merge.Snapshot{}, merge.BatchSelection{}, err
	}
	if err := ValidateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return nil, merge.Snapshot{}, merge.BatchSelection{}, err
	}

	livePlans := a.Integrations(ctx, data)
	selection, err := selectBatchPlansWithTargetAdvance(ctx, repo, livePlans, input, items, liveTargetHead)
	if err != nil {
		return nil, merge.Snapshot{}, merge.BatchSelection{}, err
	}
	if selection.TargetAdvanced {
		if !repo.Contains(ctx, input.TargetHead, selection.TargetHead) {
			return nil, merge.Snapshot{}, merge.BatchSelection{}, problem("Состав пакетного слияния или ветки изменились. Обновите письмо и сверьте Git.")
		}
		if len(selection.SkippedMerged) == 0 && !a.isHarnessTrackedTargetAdvance(ctx, repo, input.TargetHead, selection.TargetHead) {
			return nil, merge.Snapshot{}, merge.BatchSelection{}, problem("Состав пакетного слияния или ветки изменились. Обновите письмо и сверьте Git.")
		}
	}
	return data, snap, selection, nil
}

func checkBatchIntegrationWithCompat(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	plans []gitcheck.Integration,
	checks string,
	transform gitcheck.TreeTransform,
	run gitcheck.IntegrationCheck,
	precomputed *gitcheck.BatchCompatibility,
) (gitcheck.VerifiedBatchIntegration, gitcheck.BatchCompatibility, error) {
	engine := gitmerge.Engine{
		Repo: gitcmd.Repo{
			Key:     repo.Key,
			Path:    repo.Path,
			Branch:  repo.Branch,
			Timeout: gitcmd.DefaultTimeout,
		},
	}
	return engine.CheckBatchIntegrationWithCompat(ctx, targetHead, plans, checks, transform, run, precomputed)
}

func selectBatchPlans(livePlans []gitcheck.Integration, input MergeBatchRequest, items []mergeBatchItem) ([]gitcheck.Integration, error) {
	return merge.SelectBatchPlans(livePlans, merge.BatchInput{Target: input.Target, TargetHead: input.TargetHead, UpdateCheckout: input.UpdateCheckout}, toMergeBatchItems(items))
}

func selectBatchPlansWithTargetAdvance(
	ctx context.Context,
	repo gitcheck.Repository,
	livePlans []gitcheck.Integration,
	input MergeBatchRequest,
	items []mergeBatchItem,
	liveTargetHead string,
) (merge.BatchSelection, error) {
	return merge.SelectBatchPlansWithTargetAdvance(
		livePlans,
		merge.BatchInput{Target: input.Target, TargetHead: input.TargetHead, UpdateCheckout: input.UpdateCheckout},
		toMergeBatchItems(items),
		liveTargetHead,
		func(item merge.BatchItem, targetHead string) bool {
			return isBatchItemAlreadyMerged(ctx, repo, item, targetHead)
		},
	)
}

func isBatchItemAlreadyMerged(ctx context.Context, repo gitcheck.Repository, item merge.BatchItem, targetHead string) bool {
	if !isValidHexSHA40(targetHead) {
		return false
	}
	if item.SyncHead != "" && repo.Contains(ctx, item.SyncHead, targetHead) {
		return true
	}
	if item.SHA != "" {
		return repo.Contains(ctx, item.SHA, targetHead)
	}
	if item.Source == "" {
		return false
	}
	head, err := repo.Head(ctx, item.Source)
	if err != nil || !isValidHexSHA40(head) {
		return false
	}
	return repo.Contains(ctx, head, targetHead)
}

func (a *Service) isHarnessTrackedTargetAdvance(ctx context.Context, repo gitcheck.Repository, oldHead, newHead string) bool {
	if a == nil || a.DB == nil || !isValidHexSHA40(oldHead) || !isValidHexSHA40(newHead) || oldHead == newHead {
		return false
	}
	raw, err := RunReadOnlyGit(ctx, repo.Path, "rev-list", "--first-parent", "--max-count=65", oldHead+".."+newHead)
	if err != nil {
		return false
	}
	commits := strings.Fields(raw)
	if len(commits) == 0 || len(commits) > 64 {
		return false
	}
	q := dbgen.New(a.DB)
	for _, sha := range commits {
		tracked, err := q.OOBCommitAlreadyTracked(ctx, dbgen.OOBCommitAlreadyTrackedParams{
			Repo:      repo.Key,
			Branch:    repo.Branch,
			CommitSha: sha,
		})
		if err != nil || !tracked {
			return false
		}
	}
	return true
}

func remainingBatchItems(items []mergeBatchItem, skipped []merge.BatchItem) []mergeBatchItem {
	if len(skipped) == 0 {
		return slices.Clone(items)
	}
	skipSources := make(map[string]struct{}, len(skipped))
	for _, it := range skipped {
		skipSources[it.Source] = struct{}{}
	}
	out := make([]mergeBatchItem, 0, len(items))
	for _, it := range items {
		if _, skip := skipSources[it.Source]; !skip {
			out = append(out, it)
		}
	}
	return out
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

func (a *Service) applyPreparedBatchMerge(
	ctx context.Context,
	input MergeBatchRequest,
	repo gitcheck.Repository,
	prep preparedBatchMerge,
) ([]int64, string, error) {
	applyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	unlock, err := LockRepoMerge(applyCtx, repo.Path)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", err
	}
	defer unlock()

	var data json.RawMessage
	if err := a.DB.QueryRow(applyCtx, a.StateQuery).Scan(&data); err != nil {
		return nil, "", mapMergeTimeoutErr(applyCtx, err)
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return nil, "", err
	}
	if err := ValidateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return nil, "", err
	}
	if snap.Rev != prep.rev {
		if err := a.revalidatePreparedBatchLocked(applyCtx, repo, data, snap, input, prep); err != nil {
			return nil, "", mapMergeTimeoutErr(applyCtx, err)
		}
	} else {
		liveSuite, err := BatchIntegrationSuite(applyCtx, repo, input.TargetHead, prep.plans, data)
		if err != nil {
			return nil, "", mapMergeTimeoutErr(applyCtx, err)
		}
		if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
			return nil, "", stale
		}
	}

	planReqs, allRequests, err := a.pendingBatchMergeRequests(applyCtx, repo, input.Rev, prep.plans, prep.expectedReqs)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", err
	}

	if err := applyBatchWithMigrationGuard(applyCtx, repo, prep.verified, prep.Suite.ID); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(applyCtx.Err(), context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", problem(err.Error())
	}

	appliedHead := a.recordVerifiedBatchMerge(applyCtx, repo, prep.verified, planReqs)
	return allRequests, appliedHead, nil
}

func (a *Service) pendingBatchMergeRequests(
	ctx context.Context,
	repo gitcheck.Repository,
	expectedRev int64,
	plans []gitcheck.Integration,
	expectedReqs []int64,
) ([]batchPlanRequests, []int64, error) {
	var result []batchPlanRequests
	var allRequests []int64
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.LockDeskRevForShare(ctx)
		if e != nil {
			return e
		}
		if e := ValidateMergeRevFloor(expectedRev, rev); e != nil {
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
			entry := batchPlanRequests{Plan: p}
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

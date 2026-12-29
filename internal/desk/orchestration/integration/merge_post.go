package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
	"vernier/internal/runtimeconfig"
)

const (
	postMergeTimeout   = 15 * time.Second
	mergeNotifyTimeout = 5 * time.Second
)

// mergeNotifySem caps concurrent asynchronous post-merge callbacks so a slow
// downstream notifier (e.g., Telegram plugin) can never accumulate unbounded goroutines.
var mergeNotifySem = make(chan struct{}, 16)

func postMergeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), postMergeTimeout)
}

func (a *Service) finalizeMergedRepo(ctx context.Context, repo gitcheck.Repository, requests []int64, label string) (bool, int64) {
	postCtx, cancel := postMergeContext(ctx)
	defer cancel()

	verified := false
	rev, err := a.observeGitRepoWithRev(postCtx, repo)
	if err == nil && a.DB != nil {
		verified, err = dbgen.New(a.DB).MergeVerifyGitProofCount(postCtx, dbgen.MergeVerifyGitProofCountParams{
			Repo:          repo.Key,
			Branch:        repo.Branch,
			ExpectedCount: int64(len(requests)),
			RequestIds:    requests,
		})
	}
	if err != nil {
		slog.Warn(fmt.Sprintf("Ожидается сверка Git %s: %T", label, err))
	}
	if rev <= 0 && a.DB != nil {
		if curRev, revErr := dbgen.New(a.DB).GetDeskRev(postCtx); revErr == nil {
			rev = curRev
		}
	}
	a.notifyMergeCompleted(postCtx, repo, requests, verified, rev)
	return verified, rev
}

func (a *Service) notifyMergeCompleted(_ context.Context, repo gitcheck.Repository, requests []int64, verified bool, rev int64) {
	if a == nil || a.OnMergeCompleted == nil || len(requests) == 0 {
		return
	}
	cb := a.OnMergeCompleted
	reqCopy := slices.Clone(requests)
	select {
	case mergeNotifySem <- struct{}{}:
	default:
		slog.Warn(fmt.Sprintf("merge completed notify (%d requests): skipped (outbound queue busy)", len(reqCopy)))
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error(fmt.Sprintf("merge completed notify panic: %v", r))
			}
			<-mergeNotifySem
		}()
		notifyCtx, cancel := context.WithTimeout(context.Background(), mergeNotifyTimeout)
		defer cancel()
		taskKeys, sourceBranch := a.resolveMergedEventMetadata(notifyCtx, reqCopy)
		if len(taskKeys) == 0 {
			return
		}
		mergeSHA := ""
		if head, err := repo.Head(notifyCtx, repo.Branch); err == nil {
			mergeSHA = strings.TrimSpace(head)
		}
		ev := MergeCompletedEvent{
			TaskKeys:     taskKeys,
			TargetBranch: firstNonEmptyTrimmed(repo.Branch, "main"),
			SourceBranch: sourceBranch,
			MergeSHA:     mergeSHA,
			Rev:          rev,
			Verified:     verified,
		}
		cb(notifyCtx, ev)
	}()
}

func (a *Service) resolveMergedEventMetadata(ctx context.Context, requests []int64) ([]string, string) {
	if a == nil || a.DB == nil || len(requests) == 0 {
		return nil, ""
	}
	q := dbgen.New(a.DB)
	raw, err := q.DecisionsGetBatchSnapshot(ctx, requests)
	if err != nil {
		slog.Warn(fmt.Sprintf("Не удалось получить список задач после слияния: %v", err))
		return nil, ""
	}
	var snap struct {
		Tasks []struct {
			Number int `json:"number"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		slog.Warn(fmt.Sprintf("Не удалось разобрать список задач после слияния: %v", err))
		return nil, ""
	}
	taskKeys := make([]string, 0, len(snap.Tasks))
	seen := make(map[int]struct{}, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if t.Number <= 0 {
			continue
		}
		if _, dup := seen[t.Number]; dup {
			continue
		}
		seen[t.Number] = struct{}{}
		taskKeys = append(taskKeys, fmt.Sprintf("VRN-%d", t.Number))
	}
	sourceBranch := ""
	if len(requests) == 1 {
		if detail, detailErr := q.MailGetReviewDetailJSON(ctx, requests[0]); detailErr == nil {
			var revDetail struct {
				Checkout struct {
					Branch string `json:"branch"`
				} `json:"checkout"`
			}
			if json.Unmarshal(detail.Review, &revDetail) == nil {
				sourceBranch = strings.TrimSpace(revDetail.Checkout.Branch)
			}
		}
	}
	return taskKeys, sourceBranch
}

func (a *Service) observeMergedRepoDetached(ctx context.Context, repo gitcheck.Repository, label string) {
	postCtx, cancel := postMergeContext(ctx)
	defer cancel()
	if err := a.observeGitRepo(postCtx, repo); err != nil {
		slog.Warn(fmt.Sprintf("Ожидается сверка Git %s: %T", label, err))
	}
}

func (a *Service) recordReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, mode, primaryTaskID string, requests []int64) string {
	logCtx, cancel := postMergeContext(ctx)
	defer cancel()

	mergeKind := "ff"
	if mode == gitcheck.MergeModeThreeWay {
		mergeKind = "three_way"
	}
	sourceSHA := matched.SHA
	if matched.SyncHead != "" {
		sourceSHA = matched.SyncHead
	}
	appliedSHA, headErr := repo.Head(logCtx, repo.Branch)
	if headErr != nil || appliedSHA == "" {
		appliedSHA = sourceSHA
	}
	var taskArg *string
	if primaryTaskID != "" {
		taskArg = &primaryTaskID
	}
	var reqArg *int64
	if len(requests) > 0 {
		id := requests[0]
		reqArg = &id
	}
	if logErr := dbgen.New(a.DB).MergeInsertHarnessLog(logCtx, dbgen.MergeInsertHarnessLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: appliedSHA,
		SourceSha:  sourceSHA,
		MergeKind:  mergeKind,
		TaskID:     taskArg,
		RequestID:  reqArg,
	}); logErr != nil {
		slog.Warn(fmt.Sprintf("Не удалось записать harness_merge_log: %v", logErr))
	}
	return appliedSHA
}

func (a *Service) recordRevertCommit(ctx context.Context, repo gitcheck.Repository, revertSHA string) {
	if a.DB == nil || revertSHA == "" {
		return
	}
	logCtx, cancel := postMergeContext(ctx)
	defer cancel()
	if logErr := dbgen.New(a.DB).MergeInsertHarnessLog(logCtx, dbgen.MergeInsertHarnessLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: revertSHA,
		SourceSha:  "",
		MergeKind:  "three_way",
	}); logErr != nil {
		slog.Warn(fmt.Sprintf("Не удалось записать revert в harness_merge_log: %v", logErr))
	}
}

func pushOnMergeIfEnabled(ctx context.Context, repoPath, target string) string {
	gitCfg := effectiveGitConfig()
	if !runtimeconfig.BoolValue(gitCfg.PushOnMerge, false) {
		return ""
	}
	target = strings.TrimSpace(target)
	if strings.TrimSpace(repoPath) == "" || target == "" {
		return ""
	}
	remote := strings.TrimSpace(gitCfg.Remote)
	if remote == "" {
		remote = "origin"
	}
	if pushErr := runBestEffortRemoteGit(ctx, repoPath, "push", "--", remote, target); pushErr != nil {
		slog.Warn(fmt.Sprintf("git push %s %s после слияния не выполнен: %v", remote, target, pushErr))
		return fmt.Sprintf("Не удалось выполнить git push %s %s: %v", remote, target, pushErr)
	}
	return ""
}

func validatePreparedPlanBeforeLock(ctx context.Context, input MergeRequest, prep preparedMergeWithPins) error {
	if !prep.HasPlan {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return mapMergeTimeoutErr(ctx, ctx.Err())
		}
		return problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	if prep.derivedResolved != nil {
		return nil
	}
	if prep.Plan.UpdateCheckout != input.UpdateCheckout {
		return problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	if len(prep.Plan.Warnings) > 0 {
		return problem(prep.Plan.Warnings[0])
	}
	if prep.Plan.MergeBlocked != "" {
		return problem(prep.Plan.MergeBlocked)
	}
	if !prep.Plan.CanMerge {
		return stale
	}
	return nil
}

func (a *Service) revalidatePreparedPlanLocked(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeRequest,
	prep preparedMergeWithPins,
) (gitcheck.Integration, mergeSuite, error) {
	if err := validatePreparedPlanBeforeLock(ctx, input, prep); err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if !input.matches(prep.Plan) {
		return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	liveReqs, err := snap.PendingRequests(input.Rev, prep.Plan)
	if err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return gitcheck.Integration{}, mergeSuite{}, stale
	}
	if err := verifyPlansCandidatesFresh(repo, data, prep.Plan); err != nil {
		return gitcheck.Integration{}, mergeSuite{}, err
	}
	return a.fastPathRevalidatePreparedPlan(ctx, repo, data, input, prep)
}

func (a *Service) revalidatePreparedBatchLocked(
	ctx context.Context,
	repo gitcheck.Repository,
	data json.RawMessage,
	snap merge.Snapshot,
	input MergeBatchRequest,
	prep preparedBatchMerge,
) error {
	if targetHead, err := repo.Head(ctx, repo.Branch); err != nil || targetHead != input.TargetHead {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return mapMergeTimeoutErr(ctx, ctx.Err())
		}
		return problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
	}
	for _, p := range prep.plans {
		wantSource := p.SHA
		if p.SyncHead != "" {
			wantSource = p.SyncHead
		}
		if sourceHead, err := repo.Head(ctx, p.Source); err != nil || sourceHead != wantSource {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return mapMergeTimeoutErr(ctx, ctx.Err())
			}
			return problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
		}
	}
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return problem(err.Error())
	}
	if checkout != input.UpdateCheckout {
		return problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	liveReqs, err := snap.PendingRequests(input.Rev, prep.plans...)
	if err != nil {
		return err
	}
	if len(prep.expectedReqs) > 0 && !slices.Equal(liveReqs, prep.expectedReqs) {
		return stale
	}
	if err := verifyPlansCandidatesFresh(repo, data, prep.plans...); err != nil {
		return err
	}
	for _, p := range prep.plans {
		if err := verifyPlanPairRange(ctx, repo, data, p); err != nil {
			return problem(err.Error())
		}
	}
	liveSuite, err := BatchIntegrationSuite(ctx, repo, input.TargetHead, prep.plans, data)
	if err != nil {
		return err
	}
	if prep.Suite.ID == "" || liveSuite.ID != prep.Suite.ID {
		return stale
	}
	return nil
}

func verifyPlansCandidatesFresh(repo gitcheck.Repository, data json.RawMessage, plans ...gitcheck.Integration) error {
	var view integrationStateView
	if err := json.Unmarshal(data, &view); err != nil {
		return fmt.Errorf("не удалось разобрать снимок состояния для сверки слияния: %w", err)
	}
	for _, plan := range plans {
		targetRepo := repo
		if strings.TrimSpace(plan.Target) != "" {
			targetRepo.Branch = strings.TrimSpace(plan.Target)
		}
		pending, blocked := collectBranchCandidates(targetRepo, view)
		if plan.SyncHead != "" {
			if reason := blocked[plan.SyncHead]; reason != "" {
				return problem(reason)
			}
		}
		covered := make(map[string]bool, len(plan.Commits))
		for _, sha := range plan.Commits {
			if reason := blocked[sha]; reason != "" {
				return problem(reason)
			}
			cand := pending[sha]
			if cand == nil {
				continue
			}
			covered[sha] = true
			if cand.AcceptedRange == nil {
				continue
			}
			for _, rc := range cand.AcceptedRange.Commits {
				if reason := blocked[rc]; reason != "" {
					return problem(reason)
				}
				covered[rc] = true
			}
		}
		for _, sha := range plan.Commits {
			if !covered[sha] {
				return stale
			}
		}
	}
	return nil
}

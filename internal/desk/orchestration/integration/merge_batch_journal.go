package integration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

const (
	defaultBatchJournalMaxAttempts    = 5
	defaultBatchJournalAttemptTimeout = 3 * time.Second
	defaultBatchJournalBaseBackoff    = 50 * time.Millisecond
	defaultBatchJournalMaxBackoff     = 400 * time.Millisecond
)

var errBatchJournalPending = errors.New("integration: batch merge journal entries still pending")

type batchJournalInsertFunc func(ctx context.Context, arg dbgen.MergeInsertHarnessLogParams) error

type batchJournalRetryPolicy struct {
	maxAttempts    int
	attemptTimeout time.Duration
	baseBackoff    time.Duration
	maxBackoff     time.Duration
	sleep          func(time.Duration)
}

func defaultBatchJournalRetryPolicy() batchJournalRetryPolicy {
	return batchJournalRetryPolicy{
		maxAttempts:    defaultBatchJournalMaxAttempts,
		attemptTimeout: defaultBatchJournalAttemptTimeout,
		baseBackoff:    defaultBatchJournalBaseBackoff,
		maxBackoff:     defaultBatchJournalMaxBackoff,
	}
}

func (p batchJournalRetryPolicy) normalized() batchJournalRetryPolicy {
	if p.maxAttempts <= 0 {
		p.maxAttempts = defaultBatchJournalMaxAttempts
	}
	if p.attemptTimeout <= 0 {
		p.attemptTimeout = defaultBatchJournalAttemptTimeout
	}
	if p.baseBackoff < 0 {
		p.baseBackoff = 0
	}
	if p.maxBackoff > 0 && p.baseBackoff > p.maxBackoff {
		p.baseBackoff = p.maxBackoff
	}
	return p
}

func (p batchJournalRetryPolicy) newBackOff() backoff.BackOff {
	var bo backoff.BackOff = &backoff.ZeroBackOff{}
	if p.baseBackoff > 0 {
		exp := backoff.NewExponentialBackOff()
		exp.InitialInterval = p.baseBackoff
		exp.Multiplier = 2
		exp.RandomizationFactor = 0
		if p.maxBackoff > 0 {
			exp.MaxInterval = p.maxBackoff
		} else {
			exp.MaxInterval = time.Duration(math.MaxInt64)
		}
		exp.Reset()
		bo = exp
	}
	if p.sleep != nil {
		return &sleepHookBackOff{inner: bo, sleep: p.sleep}
	}
	return bo
}

type sleepHookBackOff struct {
	inner backoff.BackOff
	sleep func(time.Duration)
}

func (b *sleepHookBackOff) Reset() { b.inner.Reset() }

func (b *sleepHookBackOff) NextBackOff() time.Duration {
	delay := b.inner.NextBackOff()
	if delay == backoff.Stop {
		return backoff.Stop
	}
	if delay > 0 {
		b.sleep(delay)
	}
	return 0
}

// authoritativeBatchCommits extracts the verified batch tip and deduplicated
// commit chain from a VerifiedBatchIntegration without reading the live branch HEAD.
func authoritativeBatchCommits(verified gitcheck.VerifiedBatchIntegration) (string, []string) {
	rawCommits := verified.AppliedCommits()
	commits := make([]string, 0, len(rawCommits)+1)
	seen := make(map[string]struct{}, len(rawCommits)+1)
	for _, raw := range rawCommits {
		sha := strings.TrimSpace(raw)
		if sha == "" {
			continue
		}
		if _, dup := seen[sha]; dup {
			continue
		}
		seen[sha] = struct{}{}
		commits = append(commits, sha)
	}
	head := strings.TrimSpace(verified.Commit())
	if head == "" && len(commits) > 0 {
		head = commits[len(commits)-1]
	}
	if head != "" {
		if _, dup := seen[head]; !dup {
			commits = append(commits, head)
		}
	}
	return head, commits
}

func batchEntryLogFields(entry batchPlanRequests) (string, *string, *int64) {
	sourceSHA := strings.TrimSpace(entry.Plan.SHA)
	if syncHead := strings.TrimSpace(entry.Plan.SyncHead); syncHead != "" {
		sourceSHA = syncHead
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
	return sourceSHA, taskArg, reqArg
}

func buildBatchMergeLogEntries(
	repo gitcheck.Repository,
	appliedHead string,
	appliedCommits []string,
	planReqs []batchPlanRequests,
) []dbgen.MergeInsertHarnessLogParams {
	headSHA := strings.TrimSpace(appliedHead)
	entryBySHA := make(map[string]batchPlanRequests, len(appliedCommits)+1)
	commitForPlan := make([]string, len(planReqs))
	for i, entry := range planReqs {
		commitSHA := headSHA
		if i < len(appliedCommits) && strings.TrimSpace(appliedCommits[i]) != "" {
			commitSHA = strings.TrimSpace(appliedCommits[i])
		}
		commitForPlan[i] = commitSHA
		if commitSHA != "" {
			if _, exists := entryBySHA[commitSHA]; !exists {
				entryBySHA[commitSHA] = entry
			}
		}
	}
	var fallbackEntry batchPlanRequests
	hasFallback := len(planReqs) > 0
	if hasFallback {
		fallbackEntry = planReqs[len(planReqs)-1]
		if headSHA != "" {
			if _, exists := entryBySHA[headSHA]; !exists {
				entryBySHA[headSHA] = fallbackEntry
			}
		}
	}

	entries := make([]dbgen.MergeInsertHarnessLogParams, 0, len(appliedCommits)+1)
	seen := make(map[string]bool, len(appliedCommits)+1)
	appendEntry := func(commitSHA string, entry batchPlanRequests, hasEntry bool) {
		if commitSHA == "" || seen[commitSHA] {
			return
		}
		seen[commitSHA] = true
		var (
			sourceSHA string
			taskArg   *string
			reqArg    *int64
		)
		if hasEntry {
			sourceSHA, taskArg, reqArg = batchEntryLogFields(entry)
		}
		entries = append(entries, dbgen.MergeInsertHarnessLogParams{
			Repo:       repo.Key,
			Branch:     repo.Branch,
			AppliedSha: commitSHA,
			SourceSha:  sourceSHA,
			MergeKind:  "three_way",
			TaskID:     taskArg,
			RequestID:  reqArg,
		})
	}

	for i, entry := range planReqs {
		appendEntry(commitForPlan[i], entry, true)
	}
	for _, rawSHA := range appliedCommits {
		sha := strings.TrimSpace(rawSHA)
		if sha == "" || seen[sha] {
			continue
		}
		if entry, ok := entryBySHA[sha]; ok {
			appendEntry(sha, entry, true)
		} else {
			appendEntry(sha, fallbackEntry, hasFallback)
		}
	}
	if headSHA != "" && !seen[headSHA] {
		if entry, ok := entryBySHA[headSHA]; ok {
			appendEntry(headSHA, entry, true)
		} else {
			appendEntry(headSHA, fallbackEntry, hasFallback)
		}
	}
	return entries
}

func (a *Service) recordVerifiedBatchMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	verified gitcheck.VerifiedBatchIntegration,
	planReqs []batchPlanRequests,
) string {
	appliedHead, appliedCommits := authoritativeBatchCommits(verified)
	a.recordReviewedBatchMerge(ctx, repo, appliedHead, appliedCommits, planReqs)
	return appliedHead
}

func recordVerifiedBatchMergeWith(
	ctx context.Context,
	repo gitcheck.Repository,
	verified gitcheck.VerifiedBatchIntegration,
	planReqs []batchPlanRequests,
	insert batchJournalInsertFunc,
	policy batchJournalRetryPolicy,
) string {
	appliedHead, appliedCommits := authoritativeBatchCommits(verified)
	recordReviewedBatchMergeWith(ctx, repo, appliedHead, appliedCommits, planReqs, insert, policy)
	return appliedHead
}

func (a *Service) recordReviewedBatchMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	appliedHead string,
	appliedCommits []string,
	planReqs []batchPlanRequests,
) {
	if a == nil || a.DB == nil {
		return
	}
	q := dbgen.New(a.DB)
	recordReviewedBatchMergeWith(ctx, repo, appliedHead, appliedCommits, planReqs, q.MergeInsertHarnessLog, defaultBatchJournalRetryPolicy())
}

func recordReviewedBatchMergeWith(
	ctx context.Context,
	repo gitcheck.Repository,
	appliedHead string,
	appliedCommits []string,
	planReqs []batchPlanRequests,
	insert batchJournalInsertFunc,
	policy batchJournalRetryPolicy,
) int {
	if insert == nil {
		return 0
	}
	entries := buildBatchMergeLogEntries(repo, appliedHead, appliedCommits, planReqs)
	if len(entries) == 0 {
		return 0
	}
	policy = policy.normalized()
	baseCtx := context.WithoutCancel(ctx)
	pending := entries
	recorded := 0
	attempt := 0

	_, _ = backoff.Retry(baseCtx, func() (struct{}, error) {
		attempt++
		nextPending, succeeded := attemptBatchMergeLogRound(baseCtx, pending, insert, policy.attemptTimeout, attempt, policy.maxAttempts)
		recorded += succeeded
		pending = nextPending
		if len(pending) == 0 {
			return struct{}{}, nil
		}
		return struct{}{}, errBatchJournalPending
	}, backoff.WithBackOff(policy.newBackOff()), backoff.WithMaxTries(uint(policy.maxAttempts)), backoff.WithMaxElapsedTime(0))

	if len(pending) > 0 {
		slog.Warn(fmt.Sprintf("Не удалось записать harness_merge_log для пачки после %d попыток (осталось %d)", policy.maxAttempts, len(pending)))
	}
	return recorded
}

func attemptBatchMergeLogRound(
	baseCtx context.Context,
	pending []dbgen.MergeInsertHarnessLogParams,
	insert batchJournalInsertFunc,
	attemptTimeout time.Duration,
	attemptNum int,
	maxAttempts int,
) ([]dbgen.MergeInsertHarnessLogParams, int) {
	roundDeadline := time.Now().Add(attemptTimeout)
	var (
		failed    []dbgen.MergeInsertHarnessLogParams
		untried   []dbgen.MergeInsertHarnessLogParams
		succeeded int
	)
	for i, entry := range pending {
		remaining := time.Until(roundDeadline)
		if remaining <= 0 {
			untried = pending[i:]
			break
		}
		entryTimeout := remaining / time.Duration(len(pending)-i)
		if entryTimeout <= 0 {
			entryTimeout = remaining
		}
		if err := insertBatchMergeLogEntry(baseCtx, entry, insert, entryTimeout); err != nil {
			slog.Warn(fmt.Sprintf("Не удалось записать harness_merge_log для пачки (попытка %d/%d, sha=%s): %v", attemptNum, maxAttempts, entry.AppliedSha, err))
			failed = append(failed, entry)
			continue
		}
		succeeded++
	}
	if len(untried) == 0 && len(failed) == 0 {
		return nil, succeeded
	}
	nextPending := make([]dbgen.MergeInsertHarnessLogParams, 0, len(untried)+len(failed))
	nextPending = append(nextPending, untried...)
	if len(untried) == 0 && len(failed) > 1 {
		nextPending = append(nextPending, failed[1:]...)
		nextPending = append(nextPending, failed[0])
	} else {
		nextPending = append(nextPending, failed...)
	}
	return nextPending, succeeded
}

func insertBatchMergeLogEntry(
	baseCtx context.Context,
	entry dbgen.MergeInsertHarnessLogParams,
	insert batchJournalInsertFunc,
	timeout time.Duration,
) error {
	entryCtx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()
	return insert(entryCtx, entry)
}

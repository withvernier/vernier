package integration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/gitcheck"
)

func prepareVerifiedBatchForJournalTest(t *testing.T) (gitcheck.Repository, gitcheck.VerifiedBatchIntegration, func(string, string) string) {
	t.Helper()
	ctx := t.Context()
	repo, commitFile := initMergeLogGitRepo(t)
	baseMain := desktest.RunGit(t, repo.Path, "rev-parse", "main")

	desktest.RunGit(t, repo.Path, "switch", "-c", "feat/r04-a", baseMain)
	shaA := commitFile("pkg/a.txt", "alpha\n")

	desktest.RunGit(t, repo.Path, "switch", "-c", "feat/r04-b", baseMain)
	shaB := commitFile("pkg/b.txt", "beta\n")

	desktest.RunGit(t, repo.Path, "switch", "main")
	targetHead := commitFile("main_only.txt", "base-main\n")
	desktest.RunGit(t, repo.Path, "switch", "feat/r04-a")

	plans := []gitcheck.Integration{
		{
			Repo:       repo.Key,
			Source:     "feat/r04-a",
			Target:     "main",
			TargetHead: targetHead,
			SHA:        shaA,
			Commits:    []string{shaA},
			MergeMode:  gitcheck.MergeModeThreeWay,
			CanMerge:   true,
		},
		{
			Repo:       repo.Key,
			Source:     "feat/r04-b",
			Target:     "main",
			TargetHead: targetHead,
			SHA:        shaB,
			Commits:    []string{shaB},
			MergeMode:  gitcheck.MergeModeThreeWay,
			CanMerge:   true,
		},
	}

	const checkID = "r04-check"
	verified, compat, err := repo.CheckBatchIntegration(ctx, targetHead, plans, checkID, func(runCtx context.Context, commit string) (gitcheck.IntegrationProof, error) {
		tree, treeErr := repo.CommitTreeSHA(runCtx, commit)
		if treeErr != nil {
			return gitcheck.IntegrationProof{}, treeErr
		}
		return gitcheck.IntegrationProof{Passed: true, Tree: tree, Checks: checkID}, nil
	})
	if err != nil {
		t.Fatalf("CheckBatchIntegration: %v", err)
	}
	if len(compat.Conflicts) > 0 || len(verified.AppliedCommits()) != 2 {
		t.Fatalf("unexpected verified batch: commits=%v conflicts=%v", verified.AppliedCommits(), compat.Conflicts)
	}
	if err := repo.ApplyVerifiedBatch(ctx, verified, checkID); err != nil {
		t.Fatalf("ApplyVerifiedBatch: %v", err)
	}
	return repo, verified, commitFile
}

func TestRecordVerifiedBatchMergeIgnoresExternalHeadCommit(t *testing.T) {
	ctx := t.Context()
	repo, verified, commitFile := prepareVerifiedBatchForJournalTest(t)

	// Simulate an external commit landing on main immediately after ApplyVerifiedBatch.
	desktest.RunGit(t, repo.Path, "switch", "main")
	externalCommit := commitFile("external.txt", "outside-batch\n")
	liveHead, err := repo.Head(ctx, "main")
	if err != nil || liveHead != externalCommit {
		t.Fatalf("expected live main HEAD=%s, got %q (err=%v)", externalCommit, liveHead, err)
	}
	if externalCommit == verified.Commit() {
		t.Fatalf("external commit unexpectedly matched verified commit %s", externalCommit)
	}

	verifiedPlans := verified.Plans()
	planReqs := []batchPlanRequests{
		{Plan: verifiedPlans[0], requestIDs: []int64{101}, primaryTaskID: "task-1"},
		{Plan: verifiedPlans[1], requestIDs: []int64{102}, primaryTaskID: "task-2"},
	}

	var recorded []dbgen.MergeInsertHarnessLogParams
	appliedHead := recordVerifiedBatchMergeWith(
		ctx,
		repo,
		verified,
		planReqs,
		func(_ context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
			recorded = append(recorded, arg)
			return nil
		},
		batchJournalRetryPolicy{maxAttempts: 3, attemptTimeout: time.Second, baseBackoff: 0},
	)

	if appliedHead != verified.Commit() {
		t.Fatalf("appliedHead = %s, want verified.Commit() = %s (not external %s)", appliedHead, verified.Commit(), externalCommit)
	}
	appliedTree, err := repo.CommitTreeSHA(ctx, appliedHead)
	if err != nil {
		t.Fatalf("CommitTreeSHA(%s): %v", appliedHead, err)
	}
	if appliedTree != verified.Tree() {
		t.Fatalf("appliedHead tree = %s, want verified.Tree() = %s", appliedTree, verified.Tree())
	}
	externalTree, err := repo.CommitTreeSHA(ctx, externalCommit)
	if err != nil {
		t.Fatalf("CommitTreeSHA(%s): %v", externalCommit, err)
	}
	if externalTree == verified.Tree() {
		t.Fatalf("test setup invalid: external commit tree matches verified batch tree")
	}

	wantCommits := verified.AppliedCommits()
	gotCommits := make([]string, 0, len(recorded))
	for _, row := range recorded {
		if row.AppliedSha == externalCommit {
			t.Fatalf("external commit %s was attributed to batch merge log: %+v", externalCommit, row)
		}
		gotCommits = append(gotCommits, row.AppliedSha)
	}
	if !slices.Equal(gotCommits, wantCommits) {
		t.Fatalf("recorded applied_sha = %v, want exact verified.AppliedCommits() = %v", gotCommits, wantCommits)
	}
	if recorded[0].RequestID == nil || *recorded[0].RequestID != 101 || recorded[0].TaskID == nil || *recorded[0].TaskID != "task-1" {
		t.Fatalf("first batch entry attribution mismatch: %+v", recorded[0])
	}
	if recorded[1].RequestID == nil || *recorded[1].RequestID != 102 || recorded[1].TaskID == nil || *recorded[1].TaskID != "task-2" {
		t.Fatalf("second batch entry attribution mismatch: %+v", recorded[1])
	}
}

func TestRecordReviewedBatchMergeFreshTimeoutPerAttempt(t *testing.T) {
	const (
		attemptTimeout = 80 * time.Millisecond
		baseBackoff    = 20 * time.Millisecond
	)
	repo := gitcheck.Repository{Key: "repo-r09", Branch: "main"}
	commitA := strings.Repeat("a", 40)
	commitB := strings.Repeat("b", 40)
	planReqs := []batchPlanRequests{
		{Plan: gitcheck.Integration{SHA: strings.Repeat("1", 40)}, requestIDs: []int64{1}, primaryTaskID: "task-a"},
		{Plan: gitcheck.Integration{SHA: strings.Repeat("2", 40)}, requestIDs: []int64{2}, primaryTaskID: "task-b"},
	}

	var (
		calls         int
		firstDeadline time.Time
		sleepEndedAt  time.Time
		sleepDelays   []time.Duration
		retryChecked  bool
		recorded      []dbgen.MergeInsertHarnessLogParams
	)
	policy := batchJournalRetryPolicy{
		maxAttempts:    5,
		attemptTimeout: attemptTimeout,
		baseBackoff:    baseBackoff,
		maxBackoff:     80 * time.Millisecond,
		sleep: func(d time.Duration) {
			sleepDelays = append(sleepDelays, d)
			time.Sleep(d)
			sleepEndedAt = time.Now()
		},
	}

	count := recordReviewedBatchMergeWith(
		t.Context(),
		repo,
		commitB,
		[]string{commitA, commitB},
		planReqs,
		func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
			calls++
			deadline, ok := callCtx.Deadline()
			if !ok {
				t.Errorf("call %d missing attempt deadline", calls)
				return errors.New("missing deadline")
			}
			if calls == 1 {
				firstDeadline = deadline
				<-callCtx.Done()
				if !errors.Is(callCtx.Err(), context.DeadlineExceeded) {
					t.Errorf("first attempt err = %v, want context.DeadlineExceeded", callCtx.Err())
				}
				return callCtx.Err()
			}
			if err := callCtx.Err(); err != nil {
				t.Errorf("call %d received expired/canceled context: %v", calls, err)
				return err
			}
			if !deadline.After(firstDeadline) {
				t.Errorf("call %d deadline %v is not after first timed-out deadline %v", calls, deadline, firstDeadline)
			}
			if arg.AppliedSha == commitA && !retryChecked {
				retryChecked = true
				if sleepEndedAt.IsZero() {
					t.Errorf("expected backoff sleep before retrying timed-out entry")
				} else if remaining := deadline.Sub(sleepEndedAt); remaining < attemptTimeout/2 {
					t.Errorf("backoff consumed second attempt deadline: remaining=%v, attemptTimeout=%v", remaining, attemptTimeout)
				}
			}
			recorded = append(recorded, arg)
			return nil
		},
		policy,
	)

	if count != 2 || len(recorded) != 2 {
		t.Fatalf("recorded count=%d len=%d, want 2", count, len(recorded))
	}
	if calls != 3 {
		t.Fatalf("total insert calls = %d, want 3 (1 timed out + 1 sibling in round 1 + 1 retried on fresh attempt)", calls)
	}
	if !retryChecked {
		t.Fatalf("expected timed-out entry A to be retried on a fresh attempt after backoff")
	}
	if !slices.Equal(sleepDelays, []time.Duration{baseBackoff}) {
		t.Fatalf("sleep delays = %v, want [%v]", sleepDelays, baseBackoff)
	}
	if recorded[0].AppliedSha != commitB || recorded[1].AppliedSha != commitA {
		t.Fatalf("recorded SHAs = [%s, %s], want [%s, %s]", recorded[0].AppliedSha, recorded[1].AppliedSha, commitB, commitA)
	}
}

func TestRecordReviewedBatchMergeParentIsolationAndPartialRetry(t *testing.T) {
	repo := gitcheck.Repository{Key: "repo-r09-edge", Branch: "main"}
	commitA := strings.Repeat("a", 40)
	commitB := strings.Repeat("b", 40)
	planReqs := []batchPlanRequests{
		{Plan: gitcheck.Integration{SHA: strings.Repeat("1", 40)}, requestIDs: []int64{11}, primaryTaskID: "task-1"},
		{Plan: gitcheck.Integration{SHA: strings.Repeat("2", 40)}, requestIDs: []int64{12}, primaryTaskID: "task-2"},
	}

	t.Run("canceled_and_expired_parent_ctx_still_persists", func(t *testing.T) {
		expiredParent, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		cancel()

		var seen []string
		count := recordReviewedBatchMergeWith(
			expiredParent,
			repo,
			commitB,
			[]string{commitA, commitB},
			planReqs,
			func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
				if err := callCtx.Err(); err != nil {
					return err
				}
				seen = append(seen, arg.AppliedSha)
				return nil
			},
			batchJournalRetryPolicy{maxAttempts: 3, attemptTimeout: time.Second, baseBackoff: 0},
		)
		if count != 2 || !slices.Equal(seen, []string{commitA, commitB}) {
			t.Fatalf("count=%d seen=%v, want 2 [%s %s]", count, seen, commitA, commitB)
		}
	})

	t.Run("partial_timeout_retries_only_unrecorded_entries", func(t *testing.T) {
		var (
			calls    int
			recorded []string
		)
		count := recordReviewedBatchMergeWith(
			t.Context(),
			repo,
			commitB,
			[]string{commitA, commitB},
			planReqs,
			func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
				calls++
				if calls == 2 {
					<-callCtx.Done()
					return callCtx.Err()
				}
				if err := callCtx.Err(); err != nil {
					return err
				}
				recorded = append(recorded, arg.AppliedSha)
				return nil
			},
			batchJournalRetryPolicy{
				maxAttempts:    4,
				attemptTimeout: 60 * time.Millisecond,
				baseBackoff:    10 * time.Millisecond,
				sleep:          func(time.Duration) {},
			},
		)
		if count != 2 || calls != 3 || !slices.Equal(recorded, []string{commitA, commitB}) {
			t.Fatalf("count=%d calls=%d recorded=%v, want count=2 calls=3 recorded=[%s %s]", count, calls, recorded, commitA, commitB)
		}
	})

	t.Run("transient_error_retries_only_failed_entry", func(t *testing.T) {
		var (
			calls    int
			recorded []string
		)
		count := recordReviewedBatchMergeWith(
			t.Context(),
			repo,
			commitB,
			[]string{commitA, commitB},
			planReqs,
			func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
				calls++
				if calls == 1 {
					return errors.New("temporary db error")
				}
				if err := callCtx.Err(); err != nil {
					return err
				}
				recorded = append(recorded, arg.AppliedSha)
				return nil
			},
			batchJournalRetryPolicy{
				maxAttempts:    4,
				attemptTimeout: time.Second,
				baseBackoff:    10 * time.Millisecond,
				sleep:          func(time.Duration) {},
			},
		)
		if count != 2 || calls != 3 || !slices.Equal(recorded, []string{commitB, commitA}) {
			t.Fatalf("count=%d calls=%d recorded=%v, want count=2 calls=3 recorded=[%s %s]", count, calls, recorded, commitB, commitA)
		}
	})
}

func TestRecordReviewedBatchMergeNoStarvationWhenFirstEntryAlwaysHangs(t *testing.T) {
	repo := gitcheck.Repository{Key: "repo-v01", Branch: "main"}
	commitA := strings.Repeat("a", 40)
	commitB := strings.Repeat("b", 40)
	planReqs := []batchPlanRequests{
		{Plan: gitcheck.Integration{SHA: strings.Repeat("1", 40)}, requestIDs: []int64{21}, primaryTaskID: "task-a"},
		{Plan: gitcheck.Integration{SHA: strings.Repeat("2", 40)}, requestIDs: []int64{22}, primaryTaskID: "task-b"},
	}

	for _, tc := range []struct {
		name string
		hang bool
	}{
		{name: "fast_error_on_A_records_B_once", hang: false},
		{name: "timeout_hang_on_A_all_5_attempts_records_B_once", hang: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := map[string]int{}
			var recorded []string
			policy := defaultBatchJournalRetryPolicy()
			policy.attemptTimeout = 20 * time.Millisecond
			policy.baseBackoff = 0
			policy.sleep = func(time.Duration) {}

			start := time.Now()
			count := recordReviewedBatchMergeWith(
				t.Context(),
				repo,
				commitB,
				[]string{commitA, commitB},
				planReqs,
				func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
					counts[arg.AppliedSha]++
					if arg.AppliedSha == commitA {
						if tc.hang {
							<-callCtx.Done()
							return callCtx.Err()
						}
						return errors.New("persistent error")
					}
					if err := callCtx.Err(); err != nil {
						return err
					}
					recorded = append(recorded, arg.AppliedSha)
					return nil
				},
				policy,
			)
			elapsed := time.Since(start)

			if counts[commitA] != defaultBatchJournalMaxAttempts {
				t.Fatalf("attempts(A) = %d, want %d", counts[commitA], defaultBatchJournalMaxAttempts)
			}
			if counts[commitB] != 1 {
				t.Fatalf("attempts(B) = %d, want 1", counts[commitB])
			}
			if count != 1 || !slices.Equal(recorded, []string{commitB}) {
				t.Fatalf("count=%d recorded=%v, want 1 [%s]", count, recorded, commitB)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("retry loop took too long: %v", elapsed)
			}
		})
	}

	t.Run("round_overrun_rotates_untried_entry_first_on_next_round", func(t *testing.T) {
		var order []string
		counts := map[string]int{}
		policy := batchJournalRetryPolicy{
			maxAttempts:    3,
			attemptTimeout: 20 * time.Millisecond,
			baseBackoff:    0,
			sleep:          func(time.Duration) {},
		}

		count := recordReviewedBatchMergeWith(
			t.Context(),
			repo,
			commitB,
			[]string{commitA, commitB},
			planReqs,
			func(callCtx context.Context, arg dbgen.MergeInsertHarnessLogParams) error {
				counts[arg.AppliedSha]++
				order = append(order, arg.AppliedSha)
				if arg.AppliedSha == commitA {
					// Simulate an unresponsive insert that ignores entryCtx and overruns the round deadline.
					time.Sleep(25 * time.Millisecond)
					return context.DeadlineExceeded
				}
				return callCtx.Err()
			},
			policy,
		)

		if count != 1 || counts[commitB] != 1 {
			t.Fatalf("count=%d counts[B]=%d order=%v, want count=1 counts[B]=1", count, counts[commitB], order)
		}
		if len(order) < 2 || order[0] != commitA || order[1] != commitB {
			t.Fatalf("call order = %v, want A first then untried B rotated to start of round 2", order)
		}
	})
}

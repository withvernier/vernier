package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

type retryBatchTestSupervisor struct {
	mu       sync.Mutex
	q        *dbgen.Queries
	startErr error
	started  []coordination.CoordinatorDispatch
	stopped  []int64
}

func (s *retryBatchTestSupervisor) StartDispatch(ctx context.Context, d coordination.CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	s.mu.Lock()
	err := s.startErr
	if err == nil {
		s.started = append(s.started, d)
	}
	q := s.q
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if q != nil {
		if _, mErr := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
			ID: d.ID, Branch: "coord/retry-" + strconv.FormatInt(d.ID, 10), Pid: 42, Pgid: 42,
		}); mErr != nil {
			return mErr
		}
	}
	return nil
}

func (s *retryBatchTestSupervisor) StopDispatch(_ context.Context, dispatchID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = append(s.stopped, dispatchID)
	return nil
}

func (s *retryBatchTestSupervisor) ReadLogTail(int64, int) (string, error) { return "", nil }

func (s *retryBatchTestSupervisor) startedDispatches() []coordination.CoordinatorDispatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]coordination.CoordinatorDispatch(nil), s.started...)
}

func (s *retryBatchTestSupervisor) stoppedIDs() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.stopped...)
}

func createMultiPartApprovedTask(t *testing.T, f *coordTestFixture, title string, rows []Criteria) (string, string) {
	t.Helper()
	var created, planned transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: title, Body: "task body", Repo: f.app.project, Rev: f.currentRev(t),
	}, &created)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "plan", Task: created.Task, Rows: rows, Rev: f.currentRev(t),
	}, &planned)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "approve", ID: planned.Request, Rev: f.currentRev(t),
	}, nil)
	return created.Task, findTaskKeyByID(t, f, created.Task)
}

func findTaskKeyByID(t *testing.T, f *coordTestFixture, taskID string) string {
	t.Helper()
	snap, err := f.app.coordination().CoordinatorEngine().LoadScheduleSnapshot(t.Context())
	if err != nil {
		t.Fatalf("LoadScheduleSnapshot: %v", err)
	}
	for _, tk := range snap.Tasks {
		if tk.ID == taskID {
			return tk.Key()
		}
	}
	t.Fatalf("task %s not found in schedule snapshot", taskID)
	return ""
}

func acceptPartWithCommit(t *testing.T, f *coordTestFixture, taskID, partKey, branch, relPath string, mergeToMain bool) {
	t.Helper()
	repoDir := f.app.repos[f.app.project].Path
	if mergeToMain {
		// Ensure initial pkg files are committed on main before branching.
		status := runExecGit(t, repoDir, "status", "--porcelain")
		if status != "" {
			runExecGit(t, repoDir, "add", ".")
			runExecGit(t, repoDir, "commit", "-m", "chore: commit seeded files")
		}
	}
	baseSHA := runExecGit(t, repoDir, "rev-parse", "main")
	wtDir := filepath.Join(t.TempDir(), "wt-"+partKey)
	runExecGit(t, repoDir, "worktree", "add", "-b", branch, wtDir, baseSHA)
	wtDir = runExecGit(t, wtDir, "rev-parse", "--show-toplevel")
	t.Cleanup(func() { cleanupRunnerWorktree(repoDir, wtDir, branch) })

	var started transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "start", Task: taskID, Part: partKey, Root: wtDir, Branch: branch, SHA: baseSHA, Rev: f.currentRev(t),
	}, &started)

	full := filepath.Join(wtDir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("package pkg\n// "+branch+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runExecGit(t, wtDir, "add", relPath)
	runExecGit(t, wtDir, "commit", "-m", "feat: "+branch)
	sha := runExecGit(t, wtDir, "rev-parse", "HEAD")

	var sub transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "submit", Task: taskID, Part: partKey, Root: wtDir, Branch: branch, Run: started.Run, SHA: sha, Body: "готово", Rev: f.currentRev(t),
	}, &sub)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "approve", ID: sub.Request, Rev: f.currentRev(t),
	}, nil)
	if mergeToMain {
		runExecGit(t, repoDir, "merge", "--ff-only", sha)
		f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
			Action: "verify", Task: taskID, Rev: f.currentRev(t),
		}, nil)
		if got := taskStateByID(readDeskStateJSON(t, f), taskID); got != "evidence_complete" {
			t.Fatalf("expected task %s in evidence_complete after verify, got %q", taskID, got)
		}
	}
}

func seedBatchDispatch(t *testing.T, q *dbgen.Queries, repo, taskID, taskKey, partKey, status string) dbgen.CoordinatorDispatch {
	t.Helper()
	ctx := t.Context()
	var tidPtr *string
	if strings.TrimSpace(taskID) != "" {
		tidCopy := taskID
		tidPtr = &tidCopy
	}
	_ = q.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{
		TaskKey: taskKey, PartKey: partKey,
	})
	row, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskID: tidPtr, TaskKey: taskKey, TaskTitle: taskKey, PartKey: partKey,
		PlanVersion: 1, Repo: repo, Priority: 1, ProfileID: "codex",
		Holder: fmt.Sprintf("coord:codex:%s:%s", taskKey, partKey), BaseRef: "main",
		TriggerEvent: "test_seed", Paths: json.RawMessage(`["pkg/a.go"]`),
	})
	if err != nil {
		t.Fatalf("seed dispatch %s/%s: %v", taskKey, partKey, err)
	}
	switch status {
	case coordinator.DispatchQueued:
		return row
	case coordinator.DispatchRunning, coordinator.DispatchStalled:
		row, err = q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
			ID: row.ID, Branch: "coord/seed-" + strconv.FormatInt(row.ID, 10), Pid: 77, Pgid: 77,
		})
		if err == nil && status == coordinator.DispatchStalled {
			row, err = q.CoordinatorMarkDispatchStalled(ctx, row.ID)
		}
	case coordinator.DispatchFailed, coordinator.DispatchStopped, coordinator.DispatchCompleted:
		exitCode := int32(0)
		if status == coordinator.DispatchFailed {
			exitCode = 1
		}
		row, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: status, ExitCode: &exitCode, ErrorMessage: "seed-" + status,
		})
	default:
		t.Fatalf("unsupported seed status %q", status)
	}
	if err != nil {
		t.Fatalf("transition dispatch %s/%s to %s: %v", taskKey, partKey, status, err)
	}
	return row
}

func assertNoQueuedDispatches(t *testing.T, q *dbgen.Queries) {
	t.Helper()
	rows, err := q.CoordinatorListDispatches(t.Context(), 100)
	if err != nil {
		t.Fatalf("CoordinatorListDispatches: %v", err)
	}
	for _, r := range rows {
		if r.Status == coordinator.DispatchQueued {
			t.Fatalf("found zombie queued dispatch #%d (%s %s): %+v", r.ID, r.TaskKey, r.PartKey, r)
		}
	}
}

func newPausedRetryBatchFixture(t *testing.T) (*coordTestFixture, *dbgen.Queries, *retryBatchTestSupervisor) {
	t.Helper()
	f := newCoordinatorFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)
	sup := &retryBatchTestSupervisor{q: q}
	f.app.coordination().SetCoordinatorSupervisor(sup)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModePaused, MaxParallel: 6, WaveBudget: 20, DefaultProfile: "codex",
	}); err != nil {
		t.Fatal(err)
	}
	return f, q, sup
}

func TestRetryFailedBatchFiltersAcceptedEvidenceCompleteAndClosed(t *testing.T) {
	f, q, sup := newPausedRetryBatchFixture(t)
	ctx := t.Context()

	// Commit seeded pkg/*.go on main so worktree branches stay clean.
	repoDir := f.app.repos[f.app.project].Path
	runExecGit(t, repoDir, "add", ".")
	runExecGit(t, repoDir, "commit", "-m", "chore: commit seeded pkg files")

	// 1. Open results_due task with unfinished R1 -> MUST be retried.
	openID, openKey := createMultiPartApprovedTask(t, f, "P1 · open retryable", []Criteria{
		{Text: "R1", Paths: []string{"pkg/a.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, openID, openKey, "R1", coordinator.DispatchFailed)

	// 2. Open results_due task with R1 accepted and R2 missing -> R1 skipped, R2 retried.
	mixedID, mixedKey := createMultiPartApprovedTask(t, f, "P1 · mixed accepted and open", []Criteria{
		{Text: "R1 accepted", Paths: []string{"pkg/b.go"}},
		{Text: "R2 open", Paths: []string{"pkg/c.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, mixedID, mixedKey, "R1", coordinator.DispatchFailed)
	seedBatchDispatch(t, q, f.app.project, mixedID, mixedKey, "R2", coordinator.DispatchFailed)
	acceptPartWithCommit(t, f, mixedID, "R1", "feat/mixed-r1", "pkg/b.go", false)

	// 3. Task in evidence_complete (all parts accepted & merged) -> MUST be skipped.
	doneID, doneKey := createMultiPartApprovedTask(t, f, "P1 · evidence complete", []Criteria{
		{Text: "R1 done", Paths: []string{"pkg/done.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, doneID, doneKey, "R1", coordinator.DispatchFailed)
	acceptPartWithCommit(t, f, doneID, "R1", "feat/done-r1", "pkg/done.go", true)

	// 4. Closed task (cancelled) -> MUST be skipped.
	closedID, closedKey := createMultiPartApprovedTask(t, f, "P1 · closed task", []Criteria{
		{Text: "R1 closed", Paths: []string{"pkg/closed.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, closedID, closedKey, "R1", coordinator.DispatchFailed)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "close_task", Task: closedID, Status: "cancelled", Rev: f.currentRev(t),
	}, nil)

	// 5. Orphaned/non-existent task dispatch -> MUST be skipped.
	seedBatchDispatch(t, q, f.app.project, "", "VRN-9999", "R1", coordinator.DispatchFailed)

	retried, err := f.app.coordination().CoordinatorEngine().RetryFailedBatch(ctx, "", 5)
	if err != nil {
		t.Fatalf("RetryFailedBatch: %v", err)
	}
	if len(retried) != 2 {
		t.Fatalf("retried count = %d (%+v), want 2 (%s:R1 and %s:R2)", len(retried), retried, openKey, mixedKey)
	}
	gotPairs := map[string]bool{}
	for _, d := range retried {
		if d.TriggerEvent != "retry" {
			t.Fatalf("dispatch #%d TriggerEvent = %q, want retry", d.ID, d.TriggerEvent)
		}
		gotPairs[d.TaskKey+":"+d.PartKey] = true
	}
	for _, want := range []string{openKey + ":R1", mixedKey + ":R2"} {
		if !gotPairs[want] {
			t.Fatalf("missing expected retried part %s in %+v", want, gotPairs)
		}
	}
	for _, forbidden := range []string{mixedKey + ":R1", doneKey + ":R1", closedKey + ":R1", "VRN-9999:R1"} {
		if gotPairs[forbidden] {
			t.Fatalf("unexpectedly retried %s", forbidden)
		}
	}
	if started := sup.startedDispatches(); len(started) != 2 {
		t.Fatalf("supervisor StartDispatch calls = %d, want 2", len(started))
	}
	assertNoQueuedDispatches(t, q)
}

func TestRetryFailedBatchNoZombieQueuedWhenSupervisorFailsOrMissing(t *testing.T) {
	f, q, _ := newPausedRetryBatchFixture(t)
	ctx := t.Context()
	taskID, taskKey := createMultiPartApprovedTask(t, f, "P1 · supervisor failure", []Criteria{
		{Text: "R1", Paths: []string{"pkg/a.go"}},
	})
	failedRow := seedBatchDispatch(t, q, f.app.project, taskID, taskKey, "R1", coordinator.DispatchFailed)

	// Pre-launch failure from supervisor must transition row out of queued.
	f.app.coordination().SetCoordinatorSupervisor(&retryBatchTestSupervisor{
		q:        q,
		startErr: errors.New("runner binary broken"),
	})
	eng := f.app.coordination().CoordinatorEngine()
	retried, err := eng.RetryFailedBatch(ctx, strconv.FormatInt(failedRow.ID, 10), 5)
	if err != nil {
		t.Fatalf("RetryFailedBatch(supervisor err): %v", err)
	}
	if len(retried) != 1 || retried[0].Status != coordinator.DispatchFailed {
		t.Fatalf("expected finalized failed dispatch on supervisor error, got %+v", retried)
	}
	assertNoQueuedDispatches(t, q)

	// Missing (nil) supervisor must also fail closed without leaving queued rows.
	f.app.coordination().SetCoordinatorSupervisor(nil)
	retriedNil, err := eng.RetryFailedBatch(ctx, strconv.FormatInt(failedRow.ID, 10), 5)
	if err != nil {
		t.Fatalf("RetryFailedBatch(nil supervisor): %v", err)
	}
	if len(retriedNil) != 1 || retriedNil[0].Status != coordinator.DispatchFailed {
		t.Fatalf("expected finalized failed dispatch on nil supervisor, got %+v", retriedNil)
	}
	assertNoQueuedDispatches(t, q)
}

func TestRetryFailedBatchDedupStopsStalledSkipsActiveTargetAndLimit(t *testing.T) {
	f, q, sup := newPausedRetryBatchFixture(t)
	ctx := t.Context()

	// Task 1: R1 has older failed + newer stalled -> only stalled retried once; R2 has older failed + running -> skipped.
	t1ID, t1Key := createMultiPartApprovedTask(t, f, "P1 · dedup and active", []Criteria{
		{Text: "R1", Paths: []string{"pkg/a.go"}},
		{Text: "R2", Paths: []string{"pkg/b.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, t1ID, t1Key, "R1", coordinator.DispatchFailed)
	stalledR1 := seedBatchDispatch(t, q, f.app.project, t1ID, t1Key, "R1", coordinator.DispatchStalled)
	seedBatchDispatch(t, q, f.app.project, t1ID, t1Key, "R2", coordinator.DispatchFailed)
	seedBatchDispatch(t, q, f.app.project, t1ID, t1Key, "R2", coordinator.DispatchRunning)

	// Task 2 & Task 3 for target & limit checks.
	t2ID, t2Key := createMultiPartApprovedTask(t, f, "P1 · target task", []Criteria{
		{Text: "R1", Paths: []string{"pkg/c.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, t2ID, t2Key, "R1", coordinator.DispatchFailed)

	t3ID, t3Key := createMultiPartApprovedTask(t, f, "P1 · limit task", []Criteria{
		{Text: "R1", Paths: []string{"pkg/d.go"}},
	})
	seedBatchDispatch(t, q, f.app.project, t3ID, t3Key, "R1", coordinator.DispatchFailed)

	eng := f.app.coordination().CoordinatorEngine()

	// Target by lowercase task key must retry only t2Key.
	targeted, err := eng.RetryFailedBatch(ctx, strings.ToLower(t2Key), 5)
	if err != nil {
		t.Fatalf("RetryFailedBatch(target=%s): %v", t2Key, err)
	}
	if len(targeted) != 1 || targeted[0].TaskKey != t2Key || targeted[0].PartKey != "R1" {
		t.Fatalf("targeted retry = %+v, want only %s:R1", targeted, t2Key)
	}

	// Batch with limit=1 picks stalled t1:R1 (highest priority in list order), stops it, and respects limit.
	limited, err := eng.RetryFailedBatch(ctx, "", 1)
	if err != nil {
		t.Fatalf("RetryFailedBatch(limit=1): %v", err)
	}
	if len(limited) != 1 || limited[0].TaskKey != t1Key || limited[0].PartKey != "R1" {
		t.Fatalf("limited retry = %+v, want %s:R1", limited, t1Key)
	}
	stopped := sup.stoppedIDs()
	if len(stopped) != 1 || stopped[0] != stalledR1.ID {
		t.Fatalf("stopped IDs = %v, want [%d]", stopped, stalledR1.ID)
	}

	// Next batch must retry only t3:R1 (t1:R1 and t2:R1 are now running, t1:R2 is running).
	rest, err := eng.RetryFailedBatch(ctx, "", 5)
	if err != nil {
		t.Fatalf("RetryFailedBatch(rest): %v", err)
	}
	if len(rest) != 1 || rest[0].TaskKey != t3Key || rest[0].PartKey != "R1" {
		t.Fatalf("rest retry = %+v, want only %s:R1", rest, t3Key)
	}
	assertNoQueuedDispatches(t, q)
}

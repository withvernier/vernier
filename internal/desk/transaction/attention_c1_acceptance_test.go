package transaction_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/transaction"
)

func TestAttentionStage5C1Acceptance(t *testing.T) {
	f, devClone, _ := setupRemoteC1Fixture(t, "upstream")
	repo := f.app.repos[f.app.project]
	projectID := attentionProjectID(t, f)
	q := dbgen.New(f.app.db)

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Stage 5 C1 Task Attention"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Part 1", Paths: []string{"reports/"}, RequiredChecks: []string{"unit"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	baseSHA := runC1Git(t, devClone, "rev-parse", "HEAD")
	startCmd := Command{
		Rev:    f.Rev,
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   "/remote/c1/worktree",
		Branch: "feat/c1-attention",
		SHA:    baseSHA,
		Source: "remote",
		Holder: "remote-c1-worker",
	}
	pfStart, err := f.app.transactions().PreflightAction(t.Context(), startCmd)
	if err != nil || pfStart == nil {
		t.Fatalf("PreflightStart failed: pf=%+v err=%v", pfStart, err)
	}
	startRes, err := f.app.change(transaction.WithActionPreflight(t.Context(), pfStart), startCmd)
	if err != nil || startRes.Run <= 0 {
		t.Fatalf("remote C1 start failed: res=%+v err=%v", startRes, err)
	}
	f.read(t)

	// Step 1: Human posts a restart request while SSE delivery is lost (PublishEvent: false).
	// Idempotent replay must preserve exactly one durable obligation in PostgreSQL.
	humanCtx := transaction.WithInteractiveTaskMessage(attentionOperator(t.Context()), projectID, "")
	receiveCmd := Command{
		Action: "receive",
		Task:   task,
		Part:   "R1",
		Rev:    f.Rev,
		Title:  "Restart request during C1 SSE outage",
		Body:   "Execution node lost SSE; please restart the task on a fresh run.",
	}
	var applyCount int
	sendWithoutSSE := func() (transaction.Result, error) {
		return commands.ExecuteIdempotent(humanCtx, f.app.base().Commands(), "attention-author", "action",
			"c1-sse-loss-restart-request", receiveCmd, func() (transaction.Result, bool, error) {
				applyCount++
				res, err := f.app.base().Change(humanCtx, f.app.transactions(), receiveCmd, harness.ChangeOptions{
					PublishEvent: false,
				})
				return res, err == nil, err
			})
	}
	first, err := sendWithoutSSE()
	if err != nil || first.Letter == 0 {
		t.Fatalf("receive without SSE failed: res=%+v err=%v", first, err)
	}
	replay, err := sendWithoutSSE()
	if err != nil || replay.Letter != first.Letter || applyCount != 1 {
		t.Fatalf("idempotent replay failed: res=%+v err=%v applyCount=%d", replay, err, applyCount)
	}

	// Duplicate enqueue of the known letter keeps the single durable obligation intact.
	dup, err := q.EnqueueTaskAttention(t.Context(), dbgen.EnqueueTaskAttentionParams{
		ProjectID: projectID, TaskID: task, SourceLetterID: first.Letter,
		SourceActorID: "attention-author", SourceRole: "member",
	})
	if err != nil {
		t.Fatalf("duplicate enqueue failed: %v", err)
	}
	rows, err := q.ListTaskAttention(t.Context(), dbgen.ListTaskAttentionParams{
		ProjectID: projectID, TaskID: task,
	})
	if err != nil || len(rows) != 1 || rows[0].ID != dup.ID ||
		rows[0].Status != "pending" || rows[0].SourceAuthorship != "human_direct" {
		t.Fatalf("expected single pending durable obligation after SSE loss, got %+v (err=%v)", rows, err)
	}

	// Step 2: Verify no auto-restart in v1. The original remote run remains the only run.
	assertNoC1AutoRestart(t, f, task, startRes.Run)

	// Step 3: Verify obligation survives missed SSE and expired claim lease (reclaimed by fresh generation,
	// while stale claim token is fenced).
	verifyC1AttentionLeaseFencing(t, f, projectID, rows[0].ID)

	// Step 4: Once the old C1 run is stopped/revoked (e.g., after disconnect), stale mutations
	// (remote Stop-gate check-outcome and push-on-submit) from the old run must be rejected,
	// and no automatic restart run is spawned.
	verifyC1StoppedRunRejectsStaleMutations(t, f, devClone, repo.Key, task, startRes.Run)
	assertNoC1AutoRestart(t, f, task, startRes.Run)
}

func assertNoC1AutoRestart(t *testing.T, f *projectFixture, task string, expectedRunID int64) {
	t.Helper()
	var totalRuns int
	var latestID int64
	if err := f.app.db.QueryRow(t.Context(), `
SELECT count(*), coalesce(max(id), 0) FROM work_run WHERE task_id = $1`, task).Scan(&totalRuns, &latestID); err != nil {
		t.Fatal(err)
	}
	if totalRuns != 1 || latestID != expectedRunID {
		t.Fatalf("v1 must not auto-restart runs: totalRuns=%d latestID=%d wantRun=%d", totalRuns, latestID, expectedRunID)
	}
}

func verifyC1AttentionLeaseFencing(t *testing.T, f *projectFixture, projectID string, attentionID int64) {
	t.Helper()
	ctx := t.Context()
	q := dbgen.New(f.app.db)

	claimParams := dbgen.ClaimTaskAttentionParams{ProjectID: projectID, LeaseSeconds: 30}
	claimed, err := q.ClaimTaskAttention(ctx, claimParams)
	if err != nil || claimed.ID != attentionID || claimed.ClaimToken == nil || claimed.AttemptCount != 1 {
		t.Fatalf("initial claim after SSE loss = %+v, %v", claimed, err)
	}
	if _, err := f.app.db.Exec(ctx, "UPDATE task_attention SET claim_until = clock_timestamp() - interval '1 second' WHERE id = $1", attentionID); err != nil {
		t.Fatal(err)
	}
	if released, err := q.ReleaseExpiredTaskAttentionClaims(ctx, projectID); err != nil || released != 1 {
		t.Fatalf("release expired claim = %d, %v", released, err)
	}

	reclaimed, err := q.ClaimTaskAttention(ctx, claimParams)
	if err != nil || reclaimed.ID != attentionID || reclaimed.AttemptCount != 2 ||
		reclaimed.ClaimToken == nil || *reclaimed.ClaimToken == *claimed.ClaimToken {
		t.Fatalf("reclaim after lease expiry = %+v, %v", reclaimed, err)
	}

	// Old claim token from the expired generation must be rejected.
	_, err = q.UpdateTaskAttentionStatus(ctx, dbgen.UpdateTaskAttentionStatusParams{
		ProjectID: projectID, ID: attentionID, ClaimToken: *claimed.ClaimToken,
		ExpectedStatus: "claimed", NextStatus: "routing",
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale claim token mutated attention: err=%v", err)
	}

	// Fresh claim token can transition the durable obligation cleanly.
	nextAvail := time.Now().Add(time.Minute)
	deferred, err := q.UpdateTaskAttentionStatus(ctx, dbgen.UpdateTaskAttentionStatusParams{
		ProjectID: projectID, ID: attentionID, ClaimToken: *reclaimed.ClaimToken,
		ExpectedStatus: "claimed", NextStatus: "deferred", NextAvailableAt: &nextAvail,
	})
	if err != nil || deferred.Status != "deferred" || deferred.AttemptCount != 2 {
		t.Fatalf("fresh claim transition failed: %+v, %v", deferred, err)
	}
}

func verifyC1StoppedRunRejectsStaleMutations(t *testing.T, f *projectFixture, devClone, repoKey, task string, runID int64) {
	t.Helper()
	f.read(t)

	// Prepare a commit and push refs/vernier/runs/<id> on the disconnected remote node.
	runC1Git(t, devClone, "switch", "-c", "feat/c1-attention")
	reportPath := filepath.Join(devClone, "reports", "c1-stale.txt")
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reportPath, []byte("stale-epoch-output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "reports/c1-stale.txt")
	runC1Git(t, devClone, "commit", "-m", "feat: stale remote commit")
	workSHA := runC1Git(t, devClone, "rev-parse", "HEAD")
	workTree := runC1Git(t, devClone, "rev-parse", workSHA+"^{tree}")
	remoteRef := "refs/vernier/runs/" + strconv.FormatInt(runID, 10)
	runC1Git(t, devClone, "push", "origin", "+HEAD:"+remoteRef)

	// Stop the run on Desk (simulating revoked/terminated remote execution).
	if _, err := f.app.change(t.Context(), Command{
		Rev:    f.Rev,
		Action: "stop",
		Task:   task,
		Part:   "R1",
		Run:    runID,
		Body:   "Remote C1 execution stopped after SSE loss",
	}); err != nil {
		t.Fatalf("stop remote run failed: %v", err)
	}
	f.read(t)

	// 1) Remote Stop-gate check-outcome from the stopped run must be rejected.
	if _, err := f.app.transactions().ExecuteRecordCheckOutcome(t.Context(), transaction.CheckOutcomeRequest{
		Rev:          f.Rev,
		Run:          runID,
		Plan:         1,
		Task:         task,
		Part:         "R1",
		Repo:         repoKey,
		Root:         "/remote/c1/worktree",
		Branch:       "feat/c1-attention",
		SHA:          workSHA,
		TreeSHA:      workTree,
		Holder:       "remote-c1-worker",
		RemoteClient: true,
		Checks: []transaction.CheckOutcomeItem{{
			CheckKey:    "unit",
			Passed:      true,
			ExitCode:    0,
			DurationMS:  10,
			EvidenceRef: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		}},
	}); err == nil {
		t.Fatal("expected remote Stop-gate check-outcome from stopped run to be rejected")
	}

	// 2) Push-on-submit from the stopped run must be rejected.
	submitCmd := Command{
		Rev:    f.Rev,
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Run:    runID,
		Root:   "/remote/c1/worktree",
		Branch: "feat/c1-attention",
		SHA:    workSHA,
		Source: "remote",
		Target: remoteRef,
		Holder: "remote-c1-worker",
		Body:   "Stale submit after stop",
	}
	ctx := t.Context()
	pfSubmit, err := f.app.transactions().PreflightAction(ctx, submitCmd)
	if err == nil {
		if pfSubmit != nil {
			ctx = transaction.WithActionPreflight(ctx, pfSubmit)
		}
		_, err = f.app.change(ctx, submitCmd)
	}
	if err == nil {
		t.Fatal("expected remote push-on-submit from stopped run to be rejected")
	}
}

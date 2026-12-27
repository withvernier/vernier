package transaction

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

func (h preflightSeedHelper) createTypedTask(kind, repo, branch, title string) (string, int32) {
	h.t.Helper()
	taskID := uuid.NewString()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO task (id, kind, title, owner_id) VALUES ($1, $2, $3, 'local')`,
		taskID, kind, title,
	)
	var number int32
	if err := h.pool.QueryRow(h.t.Context(),
		`INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, $3) RETURNING number`,
		taskID, repo, branch,
	).Scan(&number); err != nil {
		h.t.Fatalf("insert item: %v", err)
	}
	return taskID, number
}

func (h preflightSeedHelper) submitPart(taskID string, rev int, part, repo, sha string) int64 {
	h.t.Helper()
	commits, err := json.Marshal(map[string]string{repo: sha})
	if err != nil {
		h.t.Fatal(err)
	}
	var reqID int64
	if err := h.pool.QueryRow(h.t.Context(),
		`INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits) VALUES ($1, $2, $3, 'local', 'local', $4, $5) RETURNING id`,
		taskID, rev, part, "result:"+part+":"+sha, commits,
	).Scan(&reqID); err != nil {
		h.t.Fatalf("insert part review_request: %v", err)
	}
	return reqID
}

func (h preflightSeedHelper) insertSubmittedWorkRun(taskID string, planRev int, part, branch string, reqID int64) {
	h.t.Helper()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id)
		 VALUES ($1, $2, $3, '/tmp/wt', $4, 'base000', now(), 'submitted', $5)`,
		taskID, planRev, part, branch, reqID,
	)
}

func (h preflightSeedHelper) attachOpenSpec(planReqID int64, changeName string) {
	h.t.Helper()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO desk_spec (request_id, body) VALUES ($1, 'spec body')`,
		planReqID,
	)
	bundle, err := json.Marshal(map[string]string{"change": changeName})
	if err != nil {
		h.t.Fatal(err)
	}
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO desk_openspec (request_id, bundle) VALUES ($1, $2)`,
		planReqID, bundle,
	)
}

func TestWorkProgressProjectionQueries(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)

	t.Run("sync_mcp_and_branch_counts", func(t *testing.T) {
		testWorkProgressSyncMCPAndBranchCounts(t, &suite)
	})
	t.Run("coordinator_delete_stale_pending", func(t *testing.T) {
		testWorkProgressCoordinatorDeleteStalePending(t, &suite)
	})
	t.Run("gitwatch_merge_and_ops_pending", func(t *testing.T) {
		testWorkProgressGitWatchMergeAndOpsPending(t, &suite)
	})
	t.Run("oob_git_knowledge_refresh", func(t *testing.T) {
		testWorkProgressOOBGitKnowledgeRefresh(t, &suite)
	})
	t.Run("no_work_progress_and_scale_latency", func(t *testing.T) {
		testWorkProgressScaleAndSQLGuard(t, &suite)
	})
}

func testWorkProgressSyncMCPAndBranchCounts(t *testing.T, suite *desktest.Suite) {
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}
	q := dbgen.New(pool)

	type seeded struct {
		id     string
		number int32
		state  string
	}

	needsID, needsNum := seed.createTypedTask("work", "vernier", "main", "Needs plan")

	reviewID, reviewNum := seed.createTypedTask("work", "vernier", "main", "Plan review")
	seed.presentPlan(reviewID, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"a.go"}}})

	returnID, returnNum := seed.createTypedTask("work", "vernier", "main", "Plan return")
	seed.decide(seed.presentPlan(returnID, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"b.go"}}}), "return")

	resultsID, resultsNum := seed.createTypedTask("work", "vernier", "release", "Results due")
	seed.decide(seed.presentPlan(resultsID, 1, "vernier", "release", []preflightSeedPart{{Part: "R1", Paths: []string{"c.go"}}}), "approve")

	checksID, checksNum := seed.createTypedTask("work", "vernier", "release", "Checks due")
	seed.decide(seed.presentPlan(checksID, 1, "vernier", "release", []preflightSeedPart{{Part: "R1", Paths: []string{"d.go"}, RequiredChecks: []string{"chk"}}}), "approve")
	checksReq := seed.submitAndAcceptPart(checksID, 1, "R1", "vernier", "sha-chk")
	seed.recordCheckOutcome(checksReq, "chk", false)

	mergeID, mergeNum := seed.createTypedTask("work", "vernier", "release", "Merge due")
	seed.decide(seed.presentPlan(mergeID, 1, "vernier", "release", []preflightSeedPart{{Part: "R1", Paths: []string{"e.go"}, RequiredChecks: []string{"chk"}}}), "approve")
	mergeReq := seed.submitAndAcceptPart(mergeID, 1, "R1", "vernier", "sha-mrg")
	seed.recordCheckOutcome(mergeReq, "chk", true)

	doneID, doneNum := seed.createTypedTask("work", "vernier", "main", "Evidence complete")
	seed.decide(seed.presentPlan(doneID, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"f.go"}, RequiredChecks: []string{"chk"}}}), "approve")
	doneReq := seed.submitAndAcceptPart(doneID, 1, "R1", "vernier", "sha-done")
	seed.recordCheckOutcome(doneReq, "chk", true)
	seed.recordGitProof(doneReq, "vernier", "main", "sha-done")

	cancelledID, _ := seed.createTypedTask("work", "vernier", "main", "Cancelled")
	seed.closeTask(cancelledID, "cancelled")

	groupID, groupNum := seed.createTypedTask("group", "vernier", "main", "Group task")

	cases := []seeded{
		{id: needsID, number: needsNum, state: "needs_plan"},
		{id: reviewID, number: reviewNum, state: "plan_review"},
		{id: returnID, number: returnNum, state: "plan_return"},
		{id: resultsID, number: resultsNum, state: "results_due"},
		{id: checksID, number: checksNum, state: "checks_due"},
		{id: mergeID, number: mergeNum, state: "merge_due"},
		{id: doneID, number: doneNum, state: "evidence_complete"},
	}
	for _, tc := range cases {
		if wp := seed.workProgressState(tc.id); wp != tc.state {
			t.Fatalf("work_progress(%s)=%q, want %q", tc.id, wp, tc.state)
		}
		num := tc.number
		byNum, err := q.SyncGetTaskByNumber(t.Context(), &num)
		if err != nil || byNum.TaskID != tc.id || byNum.State != tc.state {
			t.Fatalf("SyncGetTaskByNumber(%d) = %+v, err=%v; want state=%q", num, byNum, err, tc.state)
		}
		byID, err := q.SyncGetTaskByID(t.Context(), tc.id)
		if err != nil || byID.State != tc.state {
			t.Fatalf("SyncGetTaskByID(%s) = %+v, err=%v; want state=%q", tc.id, byID, err, tc.state)
		}
	}

	if _, err := q.SyncGetTaskByID(t.Context(), groupID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("SyncGetTaskByID(group) err=%v, want ErrNoRows", err)
	}
	if _, err := q.SyncGetTaskByNumber(t.Context(), &groupNum); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("SyncGetTaskByNumber(group) err=%v, want ErrNoRows", err)
	}

	mcpRows, err := q.MCPListTasks(t.Context())
	if err != nil {
		t.Fatalf("MCPListTasks: %v", err)
	}
	mcpStates := make(map[string]string, len(mcpRows))
	for _, r := range mcpRows {
		mcpStates[r.ID] = r.State
	}
	for _, tc := range cases {
		if mcpStates[tc.id] != tc.state {
			t.Fatalf("MCPListTasks(%s) state=%q, want %q", tc.id, mcpStates[tc.id], tc.state)
		}
	}
	if got, ok := mcpStates[groupID]; !ok || got != "" {
		t.Fatalf("MCPListTasks(group) ok=%v state=%q, want ok=true state=\"\"", ok, got)
	}

	counts, err := q.CountOpenTasksByBranch(t.Context(), "vernier")
	if err != nil {
		t.Fatalf("CountOpenTasksByBranch: %v", err)
	}
	gotCounts := make(map[string]int32, len(counts))
	for _, row := range counts {
		gotCounts[row.Branch] = row.TaskCount
	}
	if gotCounts["main"] != 3 || gotCounts["release"] != 3 || len(gotCounts) != 2 {
		t.Fatalf("CountOpenTasksByBranch = %+v, want main=3 release=3", gotCounts)
	}
}

func testWorkProgressCoordinatorDeleteStalePending(t *testing.T, suite *desktest.Suite) {
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}
	q := dbgen.New(pool)

	desktest.MustExec(t, t.Context(), pool, `
		CREATE TABLE IF NOT EXISTS desk_project (
			repo text PRIMARY KEY,
			project_id uuid NOT NULL DEFAULT gen_random_uuid(),
			repository_id uuid NOT NULL DEFAULT gen_random_uuid(),
			base_branch text NOT NULL DEFAULT '',
			active_branch text NOT NULL DEFAULT ''
		)`)
	desktest.MustExec(t, t.Context(), pool,
		`INSERT INTO desk_project (repo, base_branch, active_branch) VALUES ('vernier', 'main', 'main')
		 ON CONFLICT (repo) DO UPDATE SET base_branch = 'main', active_branch = 'main'`,
	)

	keptMainID := seed.createTask("vernier", "main", "Kept on active branch")
	staleMainID := seed.createTask("vernier", "main", "Stale on active branch")
	openOtherID := seed.createTask("vernier", "release", "Open on other branch")
	doneOtherID := seed.seedCompletedTask("vernier", "release", "Completed on other branch", "a.go", "chk", "sha-done")
	closedOtherID := seed.seedClosedTask("vernier", "release", "Closed on other branch", "b.go", "", "cancelled")

	insertPending := func(taskID, key string) {
		t.Helper()
		id := taskID
		if _, err := q.CoordinatorUpsertPendingDispatch(t.Context(), dbgen.CoordinatorUpsertPendingDispatchParams{
			TaskID:      &id,
			TaskKey:     key,
			TaskTitle:   key,
			PartKey:     "R1",
			PlanVersion: 1,
			Repo:        "vernier",
			Priority:    1,
			Paths:       []byte(`[]`),
		}); err != nil {
			t.Fatalf("upsert dispatch %s: %v", key, err)
		}
	}
	insertPending(keptMainID, "VRN-1")
	insertPending(staleMainID, "VRN-2")
	insertPending(openOtherID, "VRN-3")
	insertPending(doneOtherID, "VRN-4")
	insertPending(closedOtherID, "VRN-5")

	if err := q.CoordinatorDeleteStalePending(t.Context(), []string{"VRN-1:R1"}); err != nil {
		t.Fatalf("CoordinatorDeleteStalePending: %v", err)
	}

	active, err := q.CoordinatorListActiveDispatches(t.Context())
	if err != nil {
		t.Fatalf("CoordinatorListActiveDispatches: %v", err)
	}
	gotKeys := make([]string, 0, len(active))
	for _, d := range active {
		gotKeys = append(gotKeys, d.TaskKey)
	}
	slices.Sort(gotKeys)
	wantKeys := []string{"VRN-1", "VRN-3"}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("surviving pending dispatches = %v, want %v", gotKeys, wantKeys)
	}
}

func testWorkProgressGitWatchMergeAndOpsPending(t *testing.T, suite *desktest.Suite) {
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}
	q := dbgen.New(pool)

	// 2-part merge_due task: R1 already proven, R2 still pending proof.
	mergeTask := seed.createTask("vernier", "main", "Two-part merge due")
	seed.decide(seed.presentPlan(mergeTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"a.go"}, RequiredChecks: []string{"chk-1"}},
		{Part: "R2", Paths: []string{"b.go"}, RequiredChecks: []string{"chk-2"}},
	}), "approve")
	r1Req := seed.submitAndAcceptPart(mergeTask, 1, "R1", "vernier", "sha-r1-proven")
	r2Req := seed.submitAndAcceptPart(mergeTask, 1, "R2", "vernier", "sha-r2-due")
	seed.recordCheckOutcome(r1Req, "chk-1", true)
	seed.recordCheckOutcome(r2Req, "chk-2", true)
	seed.recordGitProof(r1Req, "vernier", "main", "sha-r1-proven")
	seed.insertSubmittedWorkRun(mergeTask, 1, "R2", "feat/r2-due", r2Req)

	// Excluded: sibling part failing check (checks_due), sibling part in review (results_due), replan, completed.
	checksTask := seed.createTask("vernier", "main", "Sibling check failed")
	seed.decide(seed.presentPlan(checksTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"c.go"}, RequiredChecks: []string{"chk-ok"}},
		{Part: "R2", Paths: []string{"d.go"}, RequiredChecks: []string{"chk-fail"}},
	}), "approve")
	c1 := seed.submitAndAcceptPart(checksTask, 1, "R1", "vernier", "sha-checks-r1")
	c2 := seed.submitAndAcceptPart(checksTask, 1, "R2", "vernier", "sha-checks-r2")
	seed.recordCheckOutcome(c1, "chk-ok", true)
	seed.recordCheckOutcome(c2, "chk-fail", false)
	seed.insertSubmittedWorkRun(checksTask, 1, "R1", "feat/checks-r1", c1)

	resultsTask := seed.createTask("vernier", "main", "Sibling in review")
	seed.decide(seed.presentPlan(resultsTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"e.go"}},
		{Part: "R2", Paths: []string{"f.go"}},
	}), "approve")
	seed.submitAndAcceptPart(resultsTask, 1, "R1", "vernier", "sha-res-r1")
	seed.submitPart(resultsTask, 1, "R2", "vernier", "sha-res-r2")

	replanTask := seed.createTask("vernier", "main", "Replan over accepted")
	seed.decide(seed.presentPlan(replanTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"g.go"}}}), "approve")
	seed.submitAndAcceptPart(replanTask, 1, "R1", "vernier", "sha-replan-v1")
	seed.presentPlan(replanTask, 2, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"g.go"}}})

	seed.seedCompletedTask("vernier", "main", "Already complete", "h.go", "chk", "sha-already-done")

	commits, err := q.GitWatchListPendingCommits(t.Context(), dbgen.GitWatchListPendingCommitsParams{
		Repo: "vernier", Branch: "main",
	})
	if err != nil || !slices.Equal(commits, []string{"sha-r2-due"}) {
		t.Fatalf("GitWatchListPendingCommits = %v, err=%v; want [sha-r2-due]", commits, err)
	}

	reqs, err := q.MergeListPendingRequestsByCommits(t.Context(), dbgen.MergeListPendingRequestsByCommitsParams{
		Repo:    "vernier",
		Branch:  "main",
		Commits: []string{"sha-r1-proven", "sha-r2-due", "sha-checks-r1", "sha-res-r1", "sha-replan-v1", "sha-already-done"},
	})
	if err != nil || len(reqs) != 1 || reqs[0].RequestID != r2Req || reqs[0].TaskID != mergeTask {
		t.Fatalf("MergeListPendingRequestsByCommits = %+v, err=%v; want [{RequestID:%d TaskID:%s}]", reqs, err, r2Req, mergeTask)
	}

	branches, err := q.OpsListPendingGitBranchesBySHA(t.Context(), dbgen.OpsListPendingGitBranchesBySHAParams{
		Repo: "vernier", Branch: "main", Commits: json.RawMessage("sha-r2-due"),
	})
	if err != nil || !slices.Equal(branches, []string{"feat/r2-due"}) {
		t.Fatalf("OpsListPendingGitBranchesBySHA(due) = %v, err=%v; want [feat/r2-due]", branches, err)
	}
	if otherBranches, err := q.OpsListPendingGitBranchesBySHA(t.Context(), dbgen.OpsListPendingGitBranchesBySHAParams{
		Repo: "vernier", Branch: "main", Commits: json.RawMessage("sha-checks-r1"),
	}); err != nil || len(otherBranches) != 0 {
		t.Fatalf("OpsListPendingGitBranchesBySHA(checks_due) = %v, err=%v; want []", otherBranches, err)
	}

	conflictBefore, err := q.BranchNoticeCheckConflictState(t.Context(), dbgen.BranchNoticeCheckConflictStateParams{
		Repo: "vernier", Branch: "main", TaskID: mergeTask, WorkBranch: "feat/r2-due", Account: "git", ExternalID: "ext-1",
	})
	if err != nil || !conflictBefore.Active {
		t.Fatalf("BranchNoticeCheckConflictState before proof = %+v, err=%v; want Active=true", conflictBefore, err)
	}
	watched, err := q.BranchNoticeListWatched(t.Context(), dbgen.BranchNoticeListWatchedParams{Repo: "vernier", Branch: "main"})
	if err != nil || len(watched) < 1 {
		t.Fatalf("BranchNoticeListWatched = %+v, err=%v", watched, err)
	}

	inserted, err := q.GitWatchInsertGitProofs(t.Context(), dbgen.GitWatchInsertGitProofsParams{
		Repo: "vernier", Branch: "main",
		Reviewed: []string{"sha-r2-due", "sha-checks-r1"},
		Heads:    []string{"head-main-1", "head-main-1"},
	})
	if err != nil || inserted != 1 {
		t.Fatalf("GitWatchInsertGitProofs = %d, err=%v; want 1", inserted, err)
	}
	if state := seed.workProgressState(mergeTask); state != "evidence_complete" {
		t.Fatalf("mergeTask state after proof = %q, want evidence_complete", state)
	}
	if commitsAfter, err := q.GitWatchListPendingCommits(t.Context(), dbgen.GitWatchListPendingCommitsParams{
		Repo: "vernier", Branch: "main",
	}); err != nil || len(commitsAfter) != 0 {
		t.Fatalf("GitWatchListPendingCommits after proof = %v, err=%v; want []", commitsAfter, err)
	}
	if conflictAfter, err := q.BranchNoticeCheckConflictState(t.Context(), dbgen.BranchNoticeCheckConflictStateParams{
		Repo: "vernier", Branch: "main", TaskID: mergeTask, WorkBranch: "feat/r2-due", Account: "git", ExternalID: "ext-1",
	}); err != nil || conflictAfter.Active {
		t.Fatalf("BranchNoticeCheckConflictState after proof = %+v, err=%v; want Active=false", conflictAfter, err)
	}
}

func testWorkProgressOOBGitKnowledgeRefresh(t *testing.T, suite *desktest.Suite) {
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}
	q := dbgen.New(pool)

	// Completed task with OpenSpec bundle -> eligible for knowledge refresh.
	doneTask := seed.createTask("vernier", "main", "Completed openspec task")
	donePlanReq := seed.presentPlan(doneTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"a.go"}, RequiredChecks: []string{"chk"}},
	})
	seed.attachOpenSpec(donePlanReq, "chg-done")
	seed.decide(donePlanReq, "approve")
	donePartReq := seed.submitAndAcceptPart(doneTask, 1, "R1", "vernier", "sha-spec-done")
	seed.recordCheckOutcome(donePartReq, "chk", true)
	seed.recordGitProof(donePartReq, "vernier", "main", "sha-spec-done")

	// Partial 2-part task: R1 has git_proof, R2 still merge_due -> NOT evidence_complete.
	partialTask := seed.createTask("vernier", "main", "Partial openspec task")
	partialPlanReq := seed.presentPlan(partialTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"b.go"}},
		{Part: "R2", Paths: []string{"c.go"}},
	})
	seed.attachOpenSpec(partialPlanReq, "chg-partial")
	seed.decide(partialPlanReq, "approve")
	partialR1 := seed.submitAndAcceptPart(partialTask, 1, "R1", "vernier", "sha-spec-partial-r1")
	seed.submitAndAcceptPart(partialTask, 1, "R2", "vernier", "sha-spec-partial-r2")
	seed.recordGitProof(partialR1, "vernier", "main", "sha-spec-partial-r1")

	pending, err := q.RefreshListPendingKnowledge(t.Context(), dbgen.RefreshListPendingKnowledgeParams{
		Repo: "vernier", Branch: "main",
	})
	if err != nil || len(pending) != 1 || pending[0].PlanID != donePlanReq || pending[0].ReviewedCommit != "sha-spec-done" {
		t.Fatalf("RefreshListPendingKnowledge = %+v, err=%v; want single planID=%d", pending, err, donePlanReq)
	}

	// Test RefreshFindKnowledgeLetterThread across evidence_complete, closed, group, open work, and unlinked pending.
	insertKnowledgeLetter := func(title, status, commit, change, linkedTaskID string) int64 {
		t.Helper()
		lid, err := q.RefreshInsertKnowledgeLetter(t.Context(), dbgen.RefreshInsertKnowledgeLetterParams{
			Title: title, Body: "body", Status: status,
		})
		if err != nil {
			t.Fatalf("RefreshInsertKnowledgeLetter: %v", err)
		}
		if linkedTaskID != "" {
			if err := q.RefreshInsertMessageTask(t.Context(), dbgen.RefreshInsertMessageTaskParams{
				MessageID: lid, TaskID: linkedTaskID,
			}); err != nil {
				t.Fatalf("RefreshInsertMessageTask: %v", err)
			}
		}
		if err := q.RefreshInsertKnowledgeReviewed(t.Context(), dbgen.RefreshInsertKnowledgeReviewedParams{
			Repo: "vernier", Branch: "main", ReviewedCommit: commit, ChangeName: change, ObservedHead: commit, LetterID: &lid,
		}); err != nil {
			t.Fatalf("RefreshInsertKnowledgeReviewed: %v", err)
		}
		return lid
	}

	closedTask := seed.seedClosedTask("vernier", "main", "Closed task", "x.go", "", "cancelled")
	groupTask, _ := seed.createTypedTask("group", "vernier", "main", "Group task")
	openWorkTask := seed.createTask("vernier", "main", "Open work task")

	insertKnowledgeLetter("Refresh title", "linked", "sha-spec-done", "chg-done", doneTask)
	insertKnowledgeLetter("Refresh title", "linked", "sha-closed", "chg-closed", closedTask)
	insertKnowledgeLetter("Refresh title", "linked", "sha-group", "chg-group", groupTask)

	if _, err := q.RefreshFindKnowledgeLetterThread(t.Context(), dbgen.RefreshFindKnowledgeLetterThreadParams{
		Title: "Refresh title", Repo: "vernier", Branch: "main",
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows when only completed/closed/group letters exist, got err=%v", err)
	}

	if pendingAfter, err := q.RefreshListPendingKnowledge(t.Context(), dbgen.RefreshListPendingKnowledgeParams{
		Repo: "vernier", Branch: "main",
	}); err != nil || len(pendingAfter) != 0 {
		t.Fatalf("RefreshListPendingKnowledge after reviewed = %+v, err=%v; want []", pendingAfter, err)
	}

	openLID := insertKnowledgeLetter("Refresh title", "linked", "sha-open", "chg-open", openWorkTask)
	foundOpen, err := q.RefreshFindKnowledgeLetterThread(t.Context(), dbgen.RefreshFindKnowledgeLetterThreadParams{
		Title: "Refresh title", Repo: "vernier", Branch: "main",
	})
	if err != nil || foundOpen.ID != openLID || foundOpen.TaskID != openWorkTask {
		t.Fatalf("RefreshFindKnowledgeLetterThread(open) = %+v, err=%v; want id=%d task=%s", foundOpen, err, openLID, openWorkTask)
	}

	pendingLID := insertKnowledgeLetter("Pending title", "pending", "sha-pending", "chg-pending", "")
	foundPending, err := q.RefreshFindKnowledgeLetterThread(t.Context(), dbgen.RefreshFindKnowledgeLetterThreadParams{
		Title: "Pending title", Repo: "vernier", Branch: "main",
	})
	if err != nil || foundPending.ID != pendingLID || foundPending.TaskID != "" {
		t.Fatalf("RefreshFindKnowledgeLetterThread(pending) = %+v, err=%v; want id=%d", foundPending, err, pendingLID)
	}
}

func testWorkProgressScaleAndSQLGuard(t *testing.T, suite *desktest.Suite) {
	queryFiles := []string{
		"coordinator.sql",
		"gitwatch.sql",
		"meta.sql",
		"oob_git.sql",
		"ops.sql",
	}
	for _, name := range queryFiles {
		raw, err := os.ReadFile(filepath.Join("..", "sql", "queries", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(raw)
		if strings.Contains(text, "work_progress") || strings.Contains(text, "part_progress") {
			t.Fatalf("query file %s still references legacy work_progress/part_progress view", name)
		}
	}

	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}
	q := dbgen.New(pool)

	for i := range 50 {
		seed.seedCompletedTask("vernier", "main", fmt.Sprintf("Hist done %d", i), fmt.Sprintf("f%d.go", i), "chk", fmt.Sprintf("sha-hist-%d", i))
	}
	for i := range 20 {
		seed.seedClosedTask("vernier", "main", fmt.Sprintf("Hist closed %d", i), fmt.Sprintf("c%d.go", i), "", "cancelled")
	}
	liveTask := seed.createTask("vernier", "main", "Live merge due")
	seed.decide(seed.presentPlan(liveTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"live.go"}, RequiredChecks: []string{"chk"}},
	}), "approve")
	liveReq := seed.submitAndAcceptPart(liveTask, 1, "R1", "vernier", "sha-live-due")
	seed.recordCheckOutcome(liveReq, "chk", true)

	desktest.MustExec(t, t.Context(), pool, `ANALYZE item, task, task_plan_head, part_state_projection, git_proof, check_attempt, check_outcome`)

	start := time.Now()
	commits, err := q.GitWatchListPendingCommits(t.Context(), dbgen.GitWatchListPendingCommitsParams{Repo: "vernier", Branch: "main"})
	if err != nil || !slices.Equal(commits, []string{"sha-live-due"}) {
		t.Fatalf("GitWatchListPendingCommits(scale) = %v, err=%v", commits, err)
	}
	counts, err := q.CountOpenTasksByBranch(t.Context(), "vernier")
	if err != nil || len(counts) != 1 || counts[0].Branch != "main" || counts[0].TaskCount != 1 {
		t.Fatalf("CountOpenTasksByBranch(scale) = %+v, err=%v; want main=1", counts, err)
	}
	if _, err := q.MCPListTasks(t.Context()); err != nil {
		t.Fatalf("MCPListTasks(scale): %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("projection queries took %s on 71 tasks, expected well under 2s", elapsed)
	}
}

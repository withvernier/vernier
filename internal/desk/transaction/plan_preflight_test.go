package transaction

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

type preflightSeedPart struct {
	Part           string
	Paths          []string
	RequiredChecks []string
}

type preflightSeedHelper struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func (h preflightSeedHelper) createTask(repo, branch, title string) string {
	h.t.Helper()
	taskID := uuid.NewString()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', $2, 'local')`,
		taskID, title,
	)
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, $3)`,
		taskID, repo, branch,
	)
	return taskID
}

func (h preflightSeedHelper) presentPlan(taskID string, rev int, repo, branch string, parts []preflightSeedPart) int64 {
	h.t.Helper()
	bodyRef := fmt.Sprintf("plan:%s:v%d", taskID, rev)
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, $2, $3)`,
		taskID, rev, bodyRef,
	)
	targets, err := json.Marshal(map[string]string{repo: branch})
	if err != nil {
		h.t.Fatal(err)
	}
	rows := make([]Criteria, 0, len(parts))
	for _, p := range parts {
		desktest.MustExec(h.t, h.t.Context(), h.pool,
			`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, $2, $3, $4)`,
			taskID, p.Part, rev, "Criterion "+p.Part,
		)
		checks := p.RequiredChecks
		if checks == nil {
			checks = []string{}
		}
		desktest.MustExec(h.t, h.t.Context(), h.pool,
			`INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks) VALUES ($1, $2, $3, $4, $5)`,
			taskID, rev, p.Part, targets, checks,
		)
		desktest.MustExec(h.t, h.t.Context(), h.pool,
			`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, $2, $3, $4, $5)`,
			taskID, rev, p.Part, p.Part, rev,
		)
		rows = append(rows, Criteria{
			Text:           "Criterion " + p.Part,
			Paths:          p.Paths,
			RequiredChecks: p.RequiredChecks,
		})
	}
	var reqID int64
	if err := h.pool.QueryRow(h.t.Context(),
		`INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref) VALUES ($1, $2, 'local', 'local', $3) RETURNING id`,
		taskID, rev, bodyRef,
	).Scan(&reqID); err != nil {
		h.t.Fatalf("insert plan review_request: %v", err)
	}
	bodyJSON, err := json.Marshal(rows)
	if err != nil {
		h.t.Fatal(err)
	}
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO submission (request_id, body) VALUES ($1, $2)`,
		reqID, string(bodyJSON),
	)
	return reqID
}

func (h preflightSeedHelper) decide(reqID int64, verdict string) {
	h.t.Helper()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO decision (request_id, actor_id, verdict) VALUES ($1, 'local', $2)`,
		reqID, verdict,
	)
}

func (h preflightSeedHelper) submitAndAcceptPart(taskID string, rev int, part, repo, sha string) int64 {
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
	h.decide(reqID, "approve")
	return reqID
}

func (h preflightSeedHelper) recordCheckOutcome(reqID int64, checkKey string, passed bool) {
	h.t.Helper()
	var attemptID int64
	if err := h.pool.QueryRow(h.t.Context(),
		`INSERT INTO check_attempt (request_id, check_key) VALUES ($1, $2) RETURNING id`,
		reqID, checkKey,
	).Scan(&attemptID); err != nil {
		h.t.Fatalf("insert check_attempt: %v", err)
	}
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO check_outcome (attempt_id, passed, evidence_ref) VALUES ($1, $2, 'ev')`,
		attemptID, passed,
	)
}

func (h preflightSeedHelper) recordGitProof(reqID int64, repo, branch, sha string) {
	h.t.Helper()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref) VALUES ($1, $2, $3, $4, $4, 'proof')`,
		reqID, repo, branch, sha,
	)
}

func (h preflightSeedHelper) closeTask(taskID, closedStatus string) {
	h.t.Helper()
	desktest.MustExec(h.t, h.t.Context(), h.pool,
		`UPDATE task SET closed_status = $2 WHERE id = $1`,
		taskID, closedStatus,
	)
}

func (h preflightSeedHelper) workProgressState(taskID string) string {
	h.t.Helper()
	var state string
	if err := h.pool.QueryRow(h.t.Context(),
		`SELECT state FROM work_progress WHERE task_id = $1`, taskID,
	).Scan(&state); err != nil {
		h.t.Fatalf("query work_progress(%s): %v", taskID, err)
	}
	return state
}

func (h preflightSeedHelper) seedCompletedTask(repo, branch, title, path, checkKey, sha string) string {
	h.t.Helper()
	taskID := h.createTask(repo, branch, title)
	planReq := h.presentPlan(taskID, 1, repo, branch, []preflightSeedPart{
		{Part: "R1", Paths: []string{path}, RequiredChecks: []string{checkKey}},
	})
	h.decide(planReq, "approve")
	partReq := h.submitAndAcceptPart(taskID, 1, "R1", repo, sha)
	h.recordCheckOutcome(partReq, checkKey, false)
	h.recordCheckOutcome(partReq, checkKey, true)
	h.recordGitProof(partReq, repo, branch, sha)
	return taskID
}

func (h preflightSeedHelper) seedClosedTask(repo, branch, title, path, checkKey, closedStatus string) string {
	h.t.Helper()
	taskID := h.createTask(repo, branch, title)
	var checks []string
	if checkKey != "" {
		checks = []string{checkKey}
	}
	h.presentPlan(taskID, 1, repo, branch, []preflightSeedPart{
		{Part: "R1", Paths: []string{path}, RequiredChecks: checks},
	})
	h.closeTask(taskID, closedStatus)
	return taskID
}

func TestListActiveBranchRequiredChecksExcludesCompletedAndClosed(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}

	var idxExists bool
	if err := pool.QueryRow(t.Context(),
		`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_item_btrim_branch_repo')`,
	).Scan(&idxExists); err != nil || !idxExists {
		t.Fatalf("expected migration 070 index idx_item_btrim_branch_repo: exists=%v err=%v", idxExists, err)
	}

	// Active tasks across all non-terminal work_progress states (including btrim whitespace).
	planReviewTask := seed.createTask(" vernier ", " main ", "Plan review task")
	seed.presentPlan(planReviewTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"a.go"}, RequiredChecks: []string{"chk-plan-review"}},
	})

	planReturnTask := seed.createTask("vernier", "main", "Plan return task")
	seed.decide(seed.presentPlan(planReturnTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"b.go"}, RequiredChecks: []string{"chk-plan-return"}},
	}), "return")

	resultsDueTask := seed.createTask("vernier", "main", "Results due task")
	seed.decide(seed.presentPlan(resultsDueTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"c.go"}, RequiredChecks: []string{"chk-results-due"}},
	}), "approve")

	checksDueTask := seed.createTask("vernier", "main", "Checks due task")
	seed.decide(seed.presentPlan(checksDueTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"d.go"}, RequiredChecks: []string{"chk-checks-due"}},
	}), "approve")
	checksDuePartReq := seed.submitAndAcceptPart(checksDueTask, 1, "R1", "vernier", "sha-checks-due")
	seed.recordCheckOutcome(checksDuePartReq, "chk-checks-due", true)
	seed.recordCheckOutcome(checksDuePartReq, "chk-checks-due", false)

	mergeDueTask := seed.createTask("vernier", "main", "Merge due task")
	seed.decide(seed.presentPlan(mergeDueTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"e.go"}, RequiredChecks: []string{"chk-merge-due"}},
	}), "approve")
	mergeDuePartReq := seed.submitAndAcceptPart(mergeDueTask, 1, "R1", "vernier", "sha-merge-due")
	seed.recordCheckOutcome(mergeDuePartReq, "chk-merge-due", true)

	replanTask := seed.seedCompletedTask("vernier", "main", "Replan over completed", "f.go", "chk-replan-v1", "sha-replan")
	seed.presentPlan(replanTask, 2, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"f.go"}, RequiredChecks: []string{"chk-replan-v2"}},
	})

	// Excluded tasks: evidence_complete, cancelled, superseded, self, other branch/repo, empty checks.
	completedTask := seed.seedCompletedTask("vernier", "main", "Completed", "g.go", "chk-completed", "sha-completed")
	cancelledTask := seed.seedClosedTask("vernier", "main", "Cancelled", "h.go", "chk-cancelled", "cancelled")
	supersededTask := seed.seedClosedTask("vernier", "main", "Superseded", "i.go", "chk-superseded", "superseded")
	selfTask := seed.createTask("vernier", "main", "Self")
	seed.presentPlan(selfTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"j.go"}, RequiredChecks: []string{"chk-self"}}})
	otherBranchTask := seed.createTask("vernier", "release", "Other branch")
	seed.presentPlan(otherBranchTask, 1, "vernier", "release", []preflightSeedPart{{Part: "R1", Paths: []string{"k.go"}, RequiredChecks: []string{"chk-other-branch"}}})
	otherRepoTask := seed.createTask("other", "main", "Other repo")
	seed.presentPlan(otherRepoTask, 1, "other", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"l.go"}, RequiredChecks: []string{"chk-other-repo"}}})
	emptyChecksTask := seed.createTask("vernier", "main", "Empty checks")
	seed.presentPlan(emptyChecksTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{"m.go"}}})

	rows, err := dbgen.New(pool).ListActiveBranchRequiredChecks(t.Context(), dbgen.ListActiveBranchRequiredChecksParams{
		Branch:        "main",
		Repo:          "vernier",
		ExcludeTaskID: selfTask,
	})
	if err != nil {
		t.Fatalf("ListActiveBranchRequiredChecks: %v", err)
	}

	gotByTask := make(map[string]dbgen.ListActiveBranchRequiredChecksRow, len(rows))
	for _, row := range rows {
		gotByTask[row.TaskID] = row
	}
	wantActive := map[string]struct{ state, check string }{
		planReviewTask: {state: "plan_review", check: "chk-plan-review"},
		planReturnTask: {state: "plan_return", check: "chk-plan-return"},
		resultsDueTask: {state: "results_due", check: "chk-results-due"},
		checksDueTask:  {state: "checks_due", check: "chk-checks-due"},
		mergeDueTask:   {state: "merge_due", check: "chk-merge-due"},
		replanTask:     {state: "plan_review", check: "chk-replan-v2"},
	}
	if len(gotByTask) != len(wantActive) {
		t.Fatalf("got %d rows (%+v), want %d", len(gotByTask), rows, len(wantActive))
	}
	for taskID, want := range wantActive {
		row, ok := gotByTask[taskID]
		if !ok || row.State != want.state || !slices.Equal(row.RequiredChecks, []string{want.check}) {
			t.Fatalf("task %s got=%+v (ok=%v), want state=%q check=%q", taskID, row, ok, want.state, want.check)
		}
		if wpState := seed.workProgressState(taskID); row.State != wpState {
			t.Fatalf("task %s state=%q disagrees with work_progress=%q", taskID, row.State, wpState)
		}
	}
	if wpCompleted := seed.workProgressState(completedTask); wpCompleted != "evidence_complete" {
		t.Fatalf("completedTask work_progress=%q, want evidence_complete", wpCompleted)
	}
	for _, excluded := range []string{completedTask, cancelledTask, supersededTask, selfTask, otherBranchTask, otherRepoTask, emptyChecksTask} {
		if _, found := gotByTask[excluded]; found {
			t.Fatalf("excluded task %s unexpectedly returned", excluded)
		}
	}
}

func TestLoadMigrationReservationsExcludesCompletedAndClosed(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}

	const migPrefix = "internal/desk/sql/migrations/extra/"

	// Active reservations: pending, approved (results_due/checks_due/merge_due), and replan variants.
	pendingTask := seed.createTask("vernier", "main", "Pending migration")
	seed.presentPlan(pendingTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "071_pending.sql"}}})

	resultsDueTask := seed.createTask("vernier", "main", "Approved migration")
	seed.decide(seed.presentPlan(resultsDueTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "072_results_due.sql"}}}), "approve")

	checksDueTask := seed.createTask("vernier", "main", "Checks due migration")
	seed.decide(seed.presentPlan(checksDueTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "073_checks_due.sql"}, RequiredChecks: []string{"mig-check"}}}), "approve")
	seed.submitAndAcceptPart(checksDueTask, 1, "R1", "vernier", "sha-mig-checks")

	mergeDueTask := seed.createTask("vernier", "main", "Merge due migration")
	seed.decide(seed.presentPlan(mergeDueTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "074_merge_due.sql"}, RequiredChecks: []string{"mig-merge"}}}), "approve")
	seed.recordCheckOutcome(seed.submitAndAcceptPart(mergeDueTask, 1, "R1", "vernier", "sha-mig-merge"), "mig-merge", true)

	replanPendingTask := seed.createTask("vernier", "main", "Approved plus pending replacement")
	seed.decide(seed.presentPlan(replanPendingTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "075_base.sql"}}}), "approve")
	seed.presentPlan(replanPendingTask, 2, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "076_pending_replace.sql"}}})

	replanReturnedTask := seed.createTask("vernier", "main", "Approved plus returned replacement")
	seed.decide(seed.presentPlan(replanReturnedTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "077_base_kept.sql"}}}), "approve")
	seed.decide(seed.presentPlan(replanReturnedTask, 2, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "078_returned_ignored.sql"}}}), "return")

	// Excluded: returned-only, evidence_complete, cancelled, superseded, self, other repo.
	returnedOnlyTask := seed.createTask("vernier", "main", "Returned only")
	seed.decide(seed.presentPlan(returnedOnlyTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "079_returned_only.sql"}}}), "return")
	seed.seedCompletedTask("vernier", "main", "Completed migration", migPrefix+"080_completed.sql", "mig-done", "sha-mig-done")
	seed.seedClosedTask("vernier", "main", "Cancelled migration", migPrefix+"081_cancelled.sql", "", "cancelled")
	seed.seedClosedTask("vernier", "main", "Superseded migration", migPrefix+"082_superseded.sql", "", "superseded")
	selfTask := seed.createTask("vernier", "main", "Self task")
	seed.presentPlan(selfTask, 1, "vernier", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "083_self.sql"}}})
	otherRepoTask := seed.createTask("other", "main", "Other repo task")
	seed.presentPlan(otherRepoTask, 1, "other", "main", []preflightSeedPart{{Part: "R1", Paths: []string{migPrefix + "084_other_repo.sql"}}})

	rows, err := dbgen.New(pool).LoadMigrationReservations(t.Context(), dbgen.LoadMigrationReservationsParams{
		Repo:          "vernier",
		ExcludeTaskID: selfTask,
	})
	if err != nil {
		t.Fatalf("LoadMigrationReservations: %v", err)
	}

	gotPaths := make([]string, 0, len(rows))
	for _, row := range rows {
		var paths []string
		if err := json.Unmarshal(row.Paths, &paths); err != nil {
			t.Fatalf("unmarshal paths: %v", err)
		}
		gotPaths = append(gotPaths, paths...)
	}
	slices.Sort(gotPaths)

	wantPaths := []string{
		migPrefix + "071_pending.sql",
		migPrefix + "072_results_due.sql",
		migPrefix + "073_checks_due.sql",
		migPrefix + "074_merge_due.sql",
		migPrefix + "075_base.sql",
		migPrefix + "076_pending_replace.sql",
		migPrefix + "077_base_kept.sql",
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("got reserved migration paths:\n  %v\nwant:\n  %v", gotPaths, wantPaths)
	}
}

func TestPlanPreflightLoadActiveChecksDoesNotPoisonTx(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	seed := preflightSeedHelper{t: t, pool: pool}

	activeTask := seed.createTask("vernier", "main", "Committed active task")
	seed.presentPlan(activeTask, 1, "vernier", "main", []preflightSeedPart{
		{Part: "R1", Paths: []string{"internal/desk/sql/migrations/extra/090_active.sql"}, RequiredChecks: []string{"shared-check"}},
	})

	t.Run("tx_fallback_savepoint_prevents_25P02_on_sql_error", func(t *testing.T) {
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(t.Context()) }()

		var originalSearchPath string
		if err := tx.QueryRow(t.Context(), `SHOW search_path`).Scan(&originalSearchPath); err != nil {
			t.Fatalf("show search_path: %v", err)
		}
		if _, err := tx.Exec(t.Context(), `SET LOCAL search_path = pg_catalog`); err != nil {
			t.Fatalf("set search_path: %v", err)
		}

		w := Work{Context: t.Context(), Tx: tx}
		if got := w.loadActiveBranchCheckScenarios("vernier", "main", ""); got != nil {
			t.Fatalf("expected nil on best-effort SQL error, got %+v", got)
		}

		var probe int
		if err := tx.QueryRow(t.Context(), `SELECT 1`).Scan(&probe); err != nil || probe != 1 {
			t.Fatalf("w.Tx was poisoned after loadActiveBranchCheckScenarios error: probe=%d err=%v", probe, err)
		}

		if _, err := tx.Exec(t.Context(), `SELECT set_config('search_path', $1, true)`, originalSearchPath); err != nil {
			t.Fatalf("restore search_path: %v", err)
		}
		reservations, err := w.loadMigrationReservations("vernier", "")
		if err != nil {
			t.Fatalf("subsequent loadMigrationReservations on same w.Tx failed: %v", err)
		}
		if len(reservations) != 1 {
			t.Fatalf("expected 1 reservation on healthy w.Tx, got %+v", reservations)
		}
	})

	t.Run("services_db_runs_outside_w_tx", func(t *testing.T) {
		err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `SET LOCAL search_path = pg_catalog`); err != nil {
				return err
			}
			w := Work{
				Context:  t.Context(),
				Tx:       tx,
				Services: &Services{DB: pool},
			}
			got := w.loadActiveBranchCheckScenarios("vernier", "main", "")
			if len(got) != 1 || got[0].TaskID != activeTask || !slices.Equal(got[0].Checks, []string{"shared-check"}) {
				t.Fatalf("expected Services.DB read to succeed outside w.Tx, got %+v", got)
			}
			var probe int
			if err := tx.QueryRow(t.Context(), `SELECT 1`).Scan(&probe); err != nil || probe != 1 {
				t.Fatalf("tx probe failed: probe=%d err=%v", probe, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("tx failed: %v", err)
		}
	})
}

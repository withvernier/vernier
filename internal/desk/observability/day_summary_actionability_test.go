package observability_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/projection"
)

func TestDaySummaryActionabilityParity(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	ctx := t.Context()
	var version int
	if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", version, err)
	}

	planned := seedDaySummaryPlan(t, db, "Pending plan", []string{"R1"})
	results := seedDaySummaryPlan(t, db, "Pending results", []string{"R1", "R2", "R3"})
	closed := seedDaySummaryPlan(t, db, "Cancelled plan", []string{"R1"})
	desktest.MustExec(t, ctx, db, `UPDATE task SET closed_status = 'cancelled' WHERE id = $1`, closed.taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'ok')`, results.requestID)
	first := seedDaySummaryResult(t, db, results.taskID, "R1")
	second := seedDaySummaryResult(t, db, results.taskID, "R2")
	seedDaySummaryResult(t, db, results.taskID, "R3")
	seedDaySummaryCriticalGate(t, db, results.taskID)
	// Put the review fixtures beyond the store's default page size.
	desktest.MustExec(t, ctx, db, `
		WITH tasks AS (
			INSERT INTO task (id, kind, title, owner_id)
			SELECT gen_random_uuid(), 'work', 'Needs plan', 'local' FROM generate_series(1, 50)
			RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM tasks`)

	page, err := projection.LoadTaskActionability(ctx, db, projection.ActionabilityListOptions{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	reviewCount := 0
	countReview := func(step projection.Actionability) {
		if step.Phase == projection.PhaseReview && (step.Reason == "plan_review_due" || step.Reason == "result_review_due") {
			reviewCount++
		}
	}
	for _, task := range page.Tasks {
		countReview(task.Actionability)
		for _, part := range task.SecondaryParts {
			countReview(part.Actionability)
		}
	}
	if reviewCount != 3 {
		t.Fatalf("projection has %d plan and result reviews, want 3", reviewCount)
	}

	metrics := &observability.Metrics{DB: db}
	summary, err := metrics.DaySummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type priority struct {
		kind, task, part, title, url string
	}
	var reviews []priority
	criticalCount := 0
	for _, p := range summary.Priorities {
		switch p.Level {
		case "A2":
			reviews = append(reviews, priority{p.Kind, p.Task, p.Part, p.Title, p.URL})
		case "A3":
			criticalCount++
		}
	}
	if len(reviews) != reviewCount || criticalCount != 1 {
		t.Fatalf("DaySummary has %d A2 and %d A3 entries, want %d projected reviews and one critical gate", len(reviews), criticalCount, reviewCount)
	}
	want := []priority{
		{"plan", planned.key, "", "Pending plan", fmt.Sprintf("#review-%d", planned.requestID)},
		{"result", results.key, "R1", "Pending results", fmt.Sprintf("#review-%d", first)},
		{"result", results.key, "R2", "Pending results", fmt.Sprintf("#review-%d", second)},
	}
	if !slices.Equal(reviews, want) {
		t.Fatalf("DaySummary A2 entries = %+v, want %+v", reviews, want)
	}
}

type daySummaryPlan struct {
	taskID, key string
	requestID   int64
}

func seedDaySummaryPlan(t *testing.T, db *pgxpool.Pool, title string, parts []string) daySummaryPlan {
	t.Helper()
	ctx := t.Context()
	var plan daySummaryPlan
	var number int
	if err := db.QueryRow(ctx, `
		WITH task_row AS (
			INSERT INTO task (id, kind, title, owner_id) VALUES (gen_random_uuid(), 'work', $1, 'local') RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM task_row RETURNING task_id::text, number`, title,
	).Scan(&plan.taskID, &number); err != nil {
		t.Fatal(err)
	}
	plan.key = fmt.Sprintf("VRN-%d", number)
	desktest.MustExec(t, ctx, db, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')`, plan.taskID)
	for _, part := range parts {
		desktest.MustExec(t, ctx, db, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, $2, 1, 'criterion')`, plan.taskID, part)
		desktest.MustExec(t, ctx, db, `INSERT INTO plan_part (task_id, plan_rev, part, target_branches) VALUES ($1, 1, $2, '{}')`, plan.taskID, part)
		desktest.MustExec(t, ctx, db, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, $2, $2, 1)`, plan.taskID, part)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'local', 'agent', 'plan') RETURNING id`, plan.taskID,
	).Scan(&plan.requestID); err != nil {
		t.Fatal(err)
	}
	return plan
}

func seedDaySummaryResult(t *testing.T, db *pgxpool.Pool, taskID, part string) int64 {
	t.Helper()
	var requestID int64
	if err := db.QueryRow(t.Context(), `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, $2, 'local', 'agent', 'result', '{}') RETURNING id`, taskID, part,
	).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	return requestID
}

func seedDaySummaryCriticalGate(t *testing.T, db *pgxpool.Pool, taskID string) {
	t.Helper()
	ctx := t.Context()
	var letterID int64
	if err := db.QueryRow(ctx, `
		INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'critical', 'day-summary-critical')
		RETURNING id`,
	).Scan(&letterID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, db, `INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'local', 'Critical', 'Review', false)`, letterID)
	desktest.MustExec(t, ctx, db, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, letterID, taskID)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO critical_request (letter_id, task_id, plan_rev, part, baseline, change_text, page_sha256)
		VALUES ($1, $2, 1, 'R3', 'baseline', 'change', $3)`, letterID, taskID, strings.Repeat("a", 64))
}

func seedLifecycleTaskFixture(t *testing.T, db *pgxpool.Pool, base time.Time, title, sha, returnReason string) {
	t.Helper()
	ctx := t.Context()
	var taskID string
	if err := db.QueryRow(ctx, `
		WITH task_row AS (
			INSERT INTO task (id, kind, title, owner_id) VALUES (gen_random_uuid(), 'work', $1, 'local') RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM task_row RETURNING task_id::text`, title,
	).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, db, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')`, taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'criterion')`, taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO plan_part (task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{"repo":"main"}')`, taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`, taskID)
	var planReq int64
	if err := db.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'local', 'agent', 'plan', $2) RETURNING id`, taskID, base,
	).Scan(&planReq); err != nil {
		t.Fatal(err)
	}
	approvedAt := base.Add(10 * time.Second)
	submittedAt := approvedAt.Add(20 * time.Second)
	decidedAt := submittedAt.Add(30 * time.Second)
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, planReq, approvedAt)
	var resReq int64
	if err := db.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at)
		VALUES ($1, 1, 'R1', 'local', 'agent', 'result', $2::jsonb, $3) RETURNING id`,
		taskID, fmt.Sprintf(`{"repo":%q}`, sha), submittedAt,
	).Scan(&resReq); err != nil {
		t.Fatal(err)
	}
	if returnReason != "" {
		desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', $2, $3)`, resReq, returnReason, decidedAt)
		return
	}
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, resReq, decidedAt)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref, observed_at)
		VALUES ($1, 'repo', 'main', $2, $2, 'ev', $3)`, resReq, sha, decidedAt.Add(40*time.Second))
}

func TestDaySummaryLifecycleTargetedSQLAndRevCache(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	ctx := t.Context()

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	seedLifecycleTaskFixture(t, db, base, "Merged task", "sha-ok", "")
	seedLifecycleTaskFixture(t, db, base, "Returned task", "sha-ret", "[l4_check_failed: exit_code=1]")

	codes := observability.L4Codes{
		MissingCmd:  "l4_missing_cmd",
		CheckFailed: "l4_check_failed",
		DirtyEval:   "l4_dirty_eval",
	}
	metrics := &observability.Metrics{
		DB: db,
		Reports: observability.NewReports(db, func(context.Context) (json.RawMessage, error) {
			t.Fatal("Reports.Lifecycle must not read full state.sql when DB is attached")
			return nil, nil
		}, codes),
	}

	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleOperator})
	first, err := metrics.DaySummary(opCtx)
	if err != nil {
		t.Fatalf("first DaySummary: %v", err)
	}
	if first.ReturnCodes.Total != 1 || first.ReturnCodes.L4CheckFailed != 1 {
		t.Fatalf("ReturnCodes = %+v, want total=1 l4_check_failed=1", first.ReturnCodes)
	}
	if first.StageLatencies.CreatedToApproved.Samples != 2 ||
		first.StageLatencies.ApprovedToSubmitted.Samples != 2 ||
		first.StageLatencies.SubmittedToDecided.Samples != 2 ||
		first.StageLatencies.DecidedToMerged.Samples != 1 ||
		first.StageLatencies.DecidedToMerged.P50MS != 40000 {
		t.Fatalf("StageLatencies = %+v", first.StageLatencies)
	}

	// Mutating returned slice must not corrupt cached response.
	first.Priorities = append(first.Priorities, struct {
		Level string `json:"level"`
		Kind  string `json:"kind"`
		Task  string `json:"task,omitempty"`
		Part  string `json:"part,omitempty"`
		Title string `json:"title"`
		URL   string `json:"url"`
	}{Level: "A1", Kind: "mutated"})

	// Insert another returned task WITHOUT bumping desk_meta.rev: cache at same rev returns previous snapshot.
	seedLifecycleTaskFixture(t, db, base, "Uncached until rev bump", "sha-ret-2", "regular review return")
	cached, err := metrics.DaySummary(opCtx)
	if err != nil {
		t.Fatalf("cached DaySummary: %v", err)
	}
	if cached.ReturnCodes.Total != 1 || len(cached.Priorities) != 0 {
		t.Fatalf("expected rev-cached DaySummary (total=1, priorities=0), got total=%d priorities=%d", cached.ReturnCodes.Total, len(cached.Priorities))
	}

	// Bump desk_meta.rev: cache must invalidate and load the newly seeded return.
	desktest.MustExec(t, ctx, db, `UPDATE desk_meta SET rev = rev + 1`)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	results := make([]observability.DaySummaryResponse, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = metrics.DaySummary(opCtx)
		}(i)
	}
	wg.Wait()
	for i, callErr := range errs {
		if callErr != nil {
			t.Fatalf("concurrent DaySummary[%d]: %v", i, callErr)
		}
		if results[i].Rev != first.Rev+1 || results[i].ReturnCodes.Total != 2 || results[i].ReturnCodes.ReviewReturn != 1 {
			t.Fatalf("concurrent DaySummary[%d] = rev:%d rc:%+v", i, results[i].Rev, results[i].ReturnCodes)
		}
	}
}

func TestStateSummarySQLEarlyArchiveAndLetterRestriction(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	ctx := t.Context()

	sqlBytes, err := os.ReadFile(filepath.Join("..", "state_summary.sql"))
	if err != nil {
		t.Fatalf("read state_summary.sql: %v", err)
	}
	summarySQL := string(sqlBytes)

	active := seedDaySummaryPlan(t, db, "Active task", []string{"R1"})
	cancelled := seedDaySummaryPlan(t, db, "Cancelled task", []string{"R1"})
	desktest.MustExec(t, ctx, db, `UPDATE task SET closed_status = 'cancelled' WHERE id = $1`, cancelled.taskID)
	desktest.MustExec(t, ctx, db, `UPDATE item SET updated_rev = 10 WHERE task_id = $1`, cancelled.taskID)

	completed := seedDaySummaryPlan(t, db, "Completed task", []string{"R1"})
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'ok')`, completed.requestID)
	completedRes := seedDaySummaryResult(t, db, completed.taskID, "R1")
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'ok')`, completedRes)
	desktest.MustExec(t, ctx, db, `UPDATE item SET updated_rev = 20 WHERE task_id = $1`, completed.taskID)

	insertLetter := func(extID, title, status, taskID string) int64 {
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO message (account, thread_key, external_id) VALUES ('local', $1, $1) RETURNING id`, extID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		desktest.MustExec(t, ctx, db, `INSERT INTO letter (id, sender, title, body, private, status) VALUES ($1, 'local', $2, 'body', false, $3)`, id, title, status)
		if taskID != "" {
			desktest.MustExec(t, ctx, db, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, id, taskID)
		}
		return id
	}
	activeLetter := insertLetter("ext-active", "Active letter", "linked", active.taskID)
	cancelledLinked := insertLetter("ext-cancel-linked", "Cancelled linked", "linked", cancelled.taskID)
	cancelledPending := insertLetter("ext-cancel-pending", "Cancelled pending", "pending", cancelled.taskID)
	completedLinked := insertLetter("ext-done-linked", "Completed linked", "linked", completed.taskID)
	unlinkedLetter := insertLetter("ext-unlinked", "Unlinked inbox", "pending", "")

	runSummary := func(closedLimit int) (taskIDs map[string]bool, letterIDs map[int64]bool) {
		var raw []byte
		if err := db.QueryRow(ctx, summarySQL, closedLimit, false).Scan(&raw); err != nil {
			t.Fatalf("query state_summary.sql (closed_limit=%d): %v", closedLimit, err)
		}
		var doc struct {
			Tasks   []struct{ ID string } `json:"tasks"`
			Letters []struct{ ID int64 }  `json:"letters"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal state_summary (closed_limit=%d): %v", closedLimit, err)
		}
		taskIDs = make(map[string]bool, len(doc.Tasks))
		for _, tk := range doc.Tasks {
			taskIDs[tk.ID] = true
		}
		letterIDs = make(map[int64]bool, len(doc.Letters))
		for _, l := range doc.Letters {
			letterIDs[l.ID] = true
		}
		return taskIDs, letterIDs
	}

	// closed_limit=0: only active task; letters omit linked letters of omitted closed tasks, keeping active/pending/unlinked.
	t0, l0 := runSummary(0)
	if len(t0) != 1 || !t0[active.taskID] {
		t.Fatalf("closed_limit=0 tasks = %+v, want only active %s", t0, active.taskID)
	}
	if !l0[activeLetter] || !l0[cancelledPending] || !l0[unlinkedLetter] || l0[cancelledLinked] || l0[completedLinked] {
		t.Fatalf("closed_limit=0 letters = %+v, want active/pending/unlinked only", l0)
	}

	// closed_limit=1: active + newest closed (completed, updated_rev=20); cancelled's linked letter stays omitted.
	t1, l1 := runSummary(1)
	if len(t1) != 2 || !t1[active.taskID] || !t1[completed.taskID] {
		t.Fatalf("closed_limit=1 tasks = %+v, want active + completed", t1)
	}
	if !l1[activeLetter] || !l1[completedLinked] || !l1[cancelledPending] || !l1[unlinkedLetter] || l1[cancelledLinked] {
		t.Fatalf("closed_limit=1 letters = %+v, want active/completed/pending/unlinked", l1)
	}

	// closed_limit=-1: all tasks and all letters.
	tAll, lAll := runSummary(-1)
	if len(tAll) != 3 || len(lAll) != 5 {
		t.Fatalf("closed_limit=-1 tasks=%d letters=%d, want 3 tasks and 5 letters", len(tAll), len(lAll))
	}
}

func seedDaySummaryQuestion(t *testing.T, db *pgxpool.Pool, taskID string, planRev int, extID, title string, private bool, answer string) int64 {
	t.Helper()
	ctx := t.Context()
	var letterID int64
	if err := db.QueryRow(ctx, `
		INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'question', $1) RETURNING id`, extID,
	).Scan(&letterID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, db, `INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'worker', $2, 'Clarify?', $3)`, letterID, title, private)
	desktest.MustExec(t, ctx, db, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, letterID, taskID)
	if answer != "" {
		desktest.MustExec(t, ctx, db, `
			INSERT INTO question (letter_id, plan_rev, options, answer, answered_at)
			VALUES ($1, $2, ARRAY['Yes', 'No'], $3, clock_timestamp())`, letterID, planRev, answer)
		return letterID
	}
	desktest.MustExec(t, ctx, db, `INSERT INTO question (letter_id, plan_rev, options) VALUES ($1, $2, ARRAY['Yes', 'No'])`, letterID, planRev)
	return letterID
}

func TestDayListQuestionPrioritiesPlanRevAndPrivacy(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	ctx := t.Context()

	var unplannedTaskID, closedTaskID string
	if err := db.QueryRow(ctx, `
		WITH task_row AS (
			INSERT INTO task (id, kind, title, owner_id) VALUES (gen_random_uuid(), 'work', 'Unplanned', 'local') RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM task_row RETURNING task_id::text`,
	).Scan(&unplannedTaskID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `
		WITH task_row AS (
			INSERT INTO task (id, kind, title, owner_id, closed_status) VALUES (gen_random_uuid(), 'work', 'Closed', 'local', 'cancelled') RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM task_row RETURNING task_id::text`,
	).Scan(&closedTaskID); err != nil {
		t.Fatal(err)
	}

	planV1 := seedDaySummaryPlan(t, db, "Plan v1", []string{"R1"})
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'ok')`, planV1.requestID)

	planV2 := seedDaySummaryPlan(t, db, "Plan v2", []string{"R1"})
	desktest.MustExec(t, ctx, db, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'return', 'revise')`, planV2.requestID)
	desktest.MustExec(t, ctx, db, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 2, 'plan-2')`, planV2.taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 2, 'criterion')`, planV2.taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO plan_part (task_id, plan_rev, part, target_branches) VALUES ($1, 2, 'R1', '{}')`, planV2.taskID)
	desktest.MustExec(t, ctx, db, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 2, 'R1', 'R1', 2)`, planV2.taskID)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 2, 'local', 'agent', 'plan-2')`, planV2.taskID)

	unplannedPub := seedDaySummaryQuestion(t, db, unplannedTaskID, 0, "q-unplanned-pub", "Unplanned public", false, "")
	unplannedPriv := seedDaySummaryQuestion(t, db, unplannedTaskID, 0, "q-unplanned-priv", "Unplanned private", true, "")
	seedDaySummaryQuestion(t, db, closedTaskID, 0, "q-closed", "Closed task question", false, "")
	seedDaySummaryQuestion(t, db, planV1.taskID, 0, "q-v1-stale-pub", "Stale rev0 public", false, "")
	seedDaySummaryQuestion(t, db, planV1.taskID, 0, "q-v1-stale-priv", "Stale rev0 private", true, "")
	v1Pub := seedDaySummaryQuestion(t, db, planV1.taskID, 1, "q-v1-cur-pub", "Current rev1 public", false, "")
	v1Priv := seedDaySummaryQuestion(t, db, planV1.taskID, 1, "q-v1-cur-priv", "Current rev1 private", true, "")
	seedDaySummaryQuestion(t, db, planV1.taskID, 1, "q-v1-answered", "Answered rev1", false, "Yes")
	seedDaySummaryQuestion(t, db, planV2.taskID, 1, "q-v2-stale-rev1", "Stale rev1 on plan v2", false, "")
	v2Pub := seedDaySummaryQuestion(t, db, planV2.taskID, 2, "q-v2-cur-pub", "Current rev2 public", false, "")

	q := dbgen.New(db)
	allRows, err := q.DayListQuestionPriorities(ctx, false)
	if err != nil {
		t.Fatalf("DayListQuestionPriorities(excludePrivate=false): %v", err)
	}
	var gotAll []int64
	for _, r := range allRows {
		gotAll = append(gotAll, r.LetterID)
	}
	wantAll := []int64{unplannedPub, unplannedPriv, v1Pub, v1Priv, v2Pub}
	if !slices.Equal(gotAll, wantAll) {
		t.Fatalf("DayListQuestionPriorities(false) = %v, want %v", gotAll, wantAll)
	}

	pubRows, err := q.DayListQuestionPriorities(ctx, true)
	if err != nil {
		t.Fatalf("DayListQuestionPriorities(excludePrivate=true): %v", err)
	}
	var gotPub []int64
	for _, r := range pubRows {
		gotPub = append(gotPub, r.LetterID)
	}
	wantPub := []int64{unplannedPub, v1Pub, v2Pub}
	if !slices.Equal(gotPub, wantPub) {
		t.Fatalf("DayListQuestionPriorities(true) = %v, want %v", gotPub, wantPub)
	}

	metrics := &observability.Metrics{DB: db}
	collectA1 := func(summary observability.DaySummaryResponse) []string {
		var urls []string
		for _, p := range summary.Priorities {
			if p.Level == "A1" && p.Kind == "question" {
				urls = append(urls, p.URL)
			}
		}
		return urls
	}
	opSummary, err := metrics.DaySummary(deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleOperator}))
	if err != nil {
		t.Fatalf("DaySummary(operator): %v", err)
	}
	wantOpURLs := []string{
		fmt.Sprintf("#msg-%d", unplannedPub),
		fmt.Sprintf("#msg-%d", unplannedPriv),
		fmt.Sprintf("#msg-%d", v1Pub),
		fmt.Sprintf("#msg-%d", v1Priv),
		fmt.Sprintf("#msg-%d", v2Pub),
	}
	if got := collectA1(opSummary); !slices.Equal(got, wantOpURLs) {
		t.Fatalf("DaySummary(operator) A1 URLs = %v, want %v", got, wantOpURLs)
	}
	agentSummary, err := metrics.DaySummary(ctx)
	if err != nil {
		t.Fatalf("DaySummary(default): %v", err)
	}
	wantPubURLs := []string{
		fmt.Sprintf("#msg-%d", unplannedPub),
		fmt.Sprintf("#msg-%d", v1Pub),
		fmt.Sprintf("#msg-%d", v2Pub),
	}
	if got := collectA1(agentSummary); !slices.Equal(got, wantPubURLs) {
		t.Fatalf("DaySummary(default) A1 URLs = %v, want %v", got, wantPubURLs)
	}
}

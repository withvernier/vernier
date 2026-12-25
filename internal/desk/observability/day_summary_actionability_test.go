package observability_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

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

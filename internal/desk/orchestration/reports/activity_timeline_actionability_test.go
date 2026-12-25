package reports_test

import (
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/orchestration/reports"
	"vernier/internal/desk/projection"
)

func TestActivityActionabilityParity(t *testing.T) {
	requestBase := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		open        int
		closed      int
		multiPart   bool
		wantReviews int
	}{
		{name: "one open and fifty newer closed tasks", open: 1, closed: 50, wantReviews: 1},
		{name: "fifty-one open tasks", open: 51, wantReviews: 51},
		{name: "two reviews on secondary parts", multiPart: true, wantReviews: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool, _ := initTempPGPool(t, "")
			var version int
			if err := pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil {
				t.Fatal(err)
			}
			if version/10000 != 17 {
				t.Fatalf("server version %d, want PostgreSQL 17", version)
			}

			if tc.multiPart {
				seedActivityMultipartReviews(t, pool, requestBase)
			} else {
				seedActivityPendingReviews(t, pool, tc.open, tc.closed, requestBase)
			}

			const prefix = "APP"
			expected := projectedActivityReviewItems(t, pool, prefix)
			if len(expected) != tc.wantReviews {
				t.Fatalf("projection has %d review requests, want %d", len(expected), tc.wantReviews)
			}
			timeline, err := reports.ReadActivityTimelineWithOptions(ctx, pool, "", "6h", reports.ActivityTimelineOptions{TaskPrefix: prefix})
			if err != nil {
				t.Fatal(err)
			}
			friction := timeline.Friction
			if friction.PendingReviews != len(expected) || friction.TotalEvents != len(expected) {
				t.Errorf("pending reviews = %d, total events = %d, want %d for both",
					friction.PendingReviews, friction.TotalEvents, len(expected))
			}
			expected = expected[:min(len(expected), 25)]
			if !slices.Equal(friction.Items, expected) {
				t.Errorf("friction items = %+v, want %+v", friction.Items, expected)
			}
		})
	}
}

func projectedActivityReviewItems(t *testing.T, pool *pgxpool.Pool, prefix string) []reports.ActivityFrictionItem {
	t.Helper()
	ctx := t.Context()
	page, err := projection.LoadTaskActionability(ctx, pool, projection.ActionabilityListOptions{
		Limit:         100,
		IncludeClosed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	type reviewKey struct {
		taskID string
		part   string
	}
	projected := make(map[reviewKey]bool)
	isPendingReview := func(step projection.Actionability) bool {
		return step.Phase == projection.PhaseReview && (step.Reason == "plan_review_due" || step.Reason == "result_review_due")
	}
	for _, task := range page.Tasks {
		if isPendingReview(task.Actionability) {
			projected[reviewKey{task.TaskID, task.PrimaryPart}] = true
		}
		for _, part := range task.SecondaryParts {
			if isPendingReview(part.Actionability) {
				projected[reviewKey{task.TaskID, part.Part}] = true
			}
		}
	}

	// Match fixture request metadata to the steps exposed by the projection.
	rows, err := pool.Query(ctx, `
		SELECT task_id::text, COALESCE(part, ''), number, requested_at
		FROM review_request JOIN item USING (task_id)
		ORDER BY requested_at DESC
	`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	expected := make([]reports.ActivityFrictionItem, 0, len(projected))
	for rows.Next() {
		var key reviewKey
		var number int32
		var requestedAt time.Time
		if err := rows.Scan(&key.taskID, &key.part, &number, &requestedAt); err != nil {
			t.Fatal(err)
		}
		if projected[key] {
			expected = append(expected, reports.ActivityFrictionItem{
				Kind:    "pending_review",
				Task:    reports.FormatActivityTaskKey(prefix, number),
				Part:    key.part,
				Summary: "pending_review",
				TS:      requestedAt.Unix(),
			})
			delete(projected, key)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(projected) != 0 {
		t.Fatalf("projected reviews without fixture metadata: %v", projected)
	}
	return expected
}

func seedActivityMultipartReviews(t *testing.T, pool *pgxpool.Pool, requestBase time.Time) {
	t.Helper()
	ctx := t.Context()
	mustExec(t, ctx, pool, "INSERT INTO task (id, kind, title, owner_id) VALUES (gen_random_uuid(), 'work', 'Multipart review', 'local')")
	mustExec(t, ctx, pool, "INSERT INTO item (task_id) SELECT id FROM task")
	mustExec(t, ctx, pool, "INSERT INTO plan (task_id, rev, body_ref) SELECT id, 1, 'plan' FROM task")
	mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning)
		SELECT id, 'R' || n, 1, 'Review criterion' FROM task CROSS JOIN generate_series(1, 3) AS n`)
	mustExec(t, ctx, pool, "INSERT INTO plan_part (task_id, plan_rev, part) SELECT task_id, 1, code FROM criterion")
	mustExec(t, ctx, pool, "INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) SELECT task_id, 1, code, code, 1 FROM criterion")
	mustExec(t, ctx, pool, `INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		SELECT id, 1, 'local', 'agent', 'plan', $1 FROM task`, requestBase)
	mustExec(t, ctx, pool, `INSERT INTO decision (request_id, actor_id, verdict, reason, decided_at)
		SELECT id, 'local', 'approve', 'ok', requested_at FROM review_request`)
	// R1 remains ready to start while R2 and R3 await separate decisions.
	mustExec(t, ctx, pool, `INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at)
		SELECT task_id, plan_rev, part, 'local', 'agent', 'result',
		       $1::timestamptz + row_number() OVER (ORDER BY part) * interval '1 second'
		FROM plan_part WHERE part IN ('R2', 'R3')`, requestBase)
}

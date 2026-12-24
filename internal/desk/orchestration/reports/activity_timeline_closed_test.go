package reports_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/reports"
)

func TestActivityPendingReviewsClosed(t *testing.T) {
	const closed = 51
	requestBase := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		open int
	}{
		{name: "older open review survives newer closed reviews", open: 1},
		{name: "open count exceeds list limit", open: 55},
		{name: "all requests are for closed tasks", open: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool, _ := initTempPGPool(t, "")
			seedActivityPendingReviews(t, pool, tc.open, closed, requestBase)

			pending, err := dbgen.New(pool).ActivityListPendingReviews(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if want := min(tc.open, 50); len(pending) != want {
				t.Fatalf("pending review rows = %d, want %d", len(pending), want)
			}
			for idx, row := range pending {
				want := requestBase.Add(time.Duration(tc.open-idx) * time.Second)
				if !row.RequestedAt.Equal(want) {
					t.Errorf("pending review row %d requested at %v, want %v", idx, row.RequestedAt, want)
				}
			}

			resp, err := reports.ReadActivityTimeline(ctx, pool, "", "6h")
			if err != nil {
				t.Fatal(err)
			}
			friction := resp.Friction
			if friction.PendingReviews != tc.open || friction.TotalEvents != tc.open {
				t.Errorf("pending reviews = %d, total events = %d, want %d for both", friction.PendingReviews, friction.TotalEvents, tc.open)
			}
			if want := min(tc.open, 25); len(friction.Items) != want {
				t.Fatalf("friction items = %d, want %d", len(friction.Items), want)
			}
			for idx, item := range friction.Items {
				wantTS := requestBase.Unix() + int64(tc.open-idx)
				if item.Kind != "pending_review" || item.TS != wantTS {
					t.Errorf("friction item %d = %+v, want pending_review at %d", idx, item, wantTS)
				}
			}
		})
	}
}

func seedActivityPendingReviews(t *testing.T, pool *pgxpool.Pool, open, closed int, requestBase time.Time) {
	t.Helper()
	ctx := t.Context()
	mustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id)
		SELECT gen_random_uuid(), 'work', 'Pending review', 'agent' FROM generate_series(1, $1::integer)`, open+closed)
	mustExec(t, ctx, pool, `INSERT INTO item (task_id) SELECT id FROM task`)
	mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning)
		SELECT id, 'R1', 1, 'Review criterion' FROM task`)
	mustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) SELECT id, 1, 'plan' FROM task`)
	mustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part) SELECT id, 1, 'R1' FROM task`)
	mustExec(t, ctx, pool, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
		SELECT id, 1, 'R1', 'R1', 1 FROM task`)
	mustExec(t, ctx, pool, `INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		SELECT task_id, 1, 'operator', 'agent', 'plan',
		       $1::timestamptz + row_number() OVER (ORDER BY number) * interval '1 second'
		FROM item`, requestBase)
	// Close the newest tasks after their requests enter the inbox.
	mustExec(t, ctx, pool, `UPDATE task
		SET closed_status = CASE WHEN recent.number % 2 = 0 THEN 'cancelled' ELSE 'superseded' END
		FROM (SELECT task_id, number FROM item ORDER BY number DESC LIMIT $1) recent
		WHERE task.id = recent.task_id`, closed)
}

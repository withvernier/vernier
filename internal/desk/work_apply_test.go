package desk

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
)

const workApplyInsertFailure = "forced late write failure"

func rejectWorkApplyInsert(t *testing.T, app *App, table string) func() {
	t.Helper()
	ctx := t.Context()
	name := pgx.Identifier{table}.Sanitize()
	if _, err := app.db.Exec(ctx, `
CREATE FUNCTION test_work_apply_reject_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'forced late write failure';
END
$$;
CREATE TRIGGER test_work_apply_reject_insert BEFORE INSERT ON `+name+`
FOR EACH ROW EXECUTE FUNCTION test_work_apply_reject_insert();
`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := app.db.Exec(ctx, "DROP TRIGGER test_work_apply_reject_insert ON "+name); err != nil {
			t.Fatal(err)
		}
	}
}

func requireWorkApplyInsertFailure(t *testing.T, err error) {
	t.Helper()
	var sqlErr *pgconn.PgError
	if !errors.As(err, &sqlErr) || sqlErr.Message != workApplyInsertFailure {
		t.Fatalf("expected injected database failure, got %v", err)
	}
}

func TestWorkApplyCloseRollsBackWhenNoticeLinkFails(t *testing.T) {
	f := newMergeFixture(t)
	ctx := t.Context()
	taskID := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Close rolls back"}, 200)
	rev, beforeState := f.Rev, f.Tasks[0].State
	var before int
	if err := f.app.db.QueryRow(ctx, "SELECT count(*) FROM message").Scan(&before); err != nil {
		t.Fatal(err)
	}
	removeFailure := rejectWorkApplyInsert(t, f.app, "message_task")
	cmd := Command{Action: "close_task", Task: taskID, Rev: rev, Reason: "Fixture task is no longer needed"}
	_, err := f.app.change(ctx, cmd)
	requireWorkApplyInsertFailure(t, err)

	var after int
	if err := f.app.db.QueryRow(ctx, "SELECT count(*) FROM message").Scan(&after); err != nil || after != before {
		t.Fatalf("failed close left a message: before=%d after=%d err=%v", before, after, err)
	}
	f.read(t)
	if f.Rev != rev || f.Tasks[0].State != beforeState {
		t.Fatalf("failed close changed the revision or task: rev=%d task=%+v", f.Rev, f.Tasks[0])
	}
	removeFailure()
	res, err := f.app.change(ctx, cmd)
	if err != nil || res.Task != taskID || res.Letter == 0 {
		t.Fatalf("closing again at the same revision failed: result=%+v err=%v", res, err)
	}
	q := dbgen.New(f.app.db)
	if next, err := q.GetDeskRev(ctx); err != nil || next != rev+1 {
		t.Fatalf("successful close must add one revision: rev=%d err=%v", next, err)
	}
}

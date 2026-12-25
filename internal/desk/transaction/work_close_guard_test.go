package transaction_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

func assertClosedWorkCommands(t *testing.T, f *projectFixture, taskID, status string, commands ...Command) {
	t.Helper()
	ctx := t.Context()
	q := dbgen.New(f.app.db)
	itemRev, err := q.GetItemRev(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range commands {
		cmd.Rev = f.Rev
		rec := postFeature(f.handler, cmd)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Задача закрыта ("+status+")") {
			t.Fatalf("%s: expected closed-task error, got %d: %s", cmd.Action, rec.Code, rec.Body)
		}
		deskRev, err := q.GetDeskRev(ctx)
		if err != nil || deskRev != cmd.Rev {
			t.Fatalf("%s: desk revision got %d, want %d (error %v)", cmd.Action, deskRev, cmd.Rev, err)
		}
		got, err := q.GetItemRev(ctx, taskID)
		if err != nil || got != itemRev {
			t.Fatalf("%s: item revision got %+v, want %+v (error %v)", cmd.Action, got, itemRev, err)
		}
	}
}

func awaitTaskLock(t *testing.T, ctx context.Context, tx pgx.Tx, blocker, waiter uint32, result <-chan error) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err := tx.QueryRow(ctx, "SELECT $1::integer = ANY(pg_blocking_pids($2::integer))", blocker, waiter).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case err := <-result:
			t.Fatalf("concurrent operation finished before acquiring the task lock: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}

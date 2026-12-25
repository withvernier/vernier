package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/reports"
	"vernier/internal/desk/transaction"
)

func TestClosedTaskRejectsNewWork(t *testing.T) {
	for _, status := range []string{"cancelled", "superseded"} {
		t.Run(status, func(t *testing.T) { testClosedTaskWork(t, status) })
	}
	t.Run("close_wins", func(t *testing.T) { testCloseStartRace(t, true) })
	t.Run("start_wins", func(t *testing.T) { testCloseStartRace(t, false) })
}

func testClosedTaskWork(t *testing.T, status string) {
	f := newMergeFixture(t)
	target := f.post(t, Command{Action: "create", Title: "Replacement"}, http.StatusOK)
	closeTask := func(taskID string) {
		cmd := Command{Action: "close_task", Task: taskID, Status: status}
		if status == "superseded" {
			cmd.SupersededBy = target
		}
		f.post(t, cmd, http.StatusOK)
	}
	day, api := harness.NewHumaRouter("Day summary", "")
	reports.New(f.app.db, f.app.project, f.app.base().ReadRawState, observability.L4Codes{}, nil).RegisterDaySummary(api)

	plan := makeCloseGuardPlan(t, f.projectFixture)
	assertDayTask(t, day, plan.Number, true)
	closeTask(plan.ID)
	assertClosedWorkCommands(t, f.projectFixture, plan.ID, status,
		Command{Action: "plan", Task: plan.ID, Replace: true, Rows: []Criteria{{Text: "Replacement plan"}}},
		Command{Action: "approve", ID: plan.Request},
	)
	assertDayTask(t, day, plan.Number, false)

	resultPlan := makeCloseGuardPlan(t, f.projectFixture)
	f.post(t, Command{Action: "approve", ID: resultPlan.Request}, http.StatusOK)
	f.git("switch", "-c", "feat/closed-result")
	start := closeGuardStart(f.projectFixture, resultPlan.ID)
	start.Branch = "feat/closed-result"
	start.Rev = f.Rev
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	f.git("commit", "--allow-empty", "-m", "test: result awaiting review")
	submit := Command{Action: "submit", Task: start.Task, Part: start.Part, Root: start.Root,
		Branch: start.Branch, Run: run, SHA: f.git("rev-parse", "HEAD"), Body: "Tested"}
	f.post(t, submit, http.StatusOK)
	resultReq := f.task(t, resultPlan.Number).Parts[0].Request
	assertDayTask(t, day, resultPlan.Number, true)
	closeTask(resultPlan.ID)
	start.SHA = submit.SHA
	decisions := []PartDecision{{ID: resultReq, Verdict: "approve"}}
	assertClosedWorkCommands(t, f.projectFixture, resultPlan.ID, status, start, submit,
		Command{Action: "approve", ID: resultReq},
		Command{Action: "decide", Task: resultPlan.ID, Decisions: decisions},
		Command{Action: "decide", Decisions: decisions},
	)
	assertDayTask(t, day, resultPlan.Number, false)
	f.read(t)
	foundResult := false
	for _, entry := range f.task(t, resultPlan.Number).History {
		foundResult = foundResult || entry.ID == resultReq && entry.Decision == ""
	}
	if !foundResult {
		t.Fatalf("pending result %d missing from history", resultReq)
	}

	f.git("switch", "feat/one")
	f.accept(t, "Accepted result awaiting merge")
	mergeTask := f.Tasks[len(f.Tasks)-1].ID
	assertMergeDue(t, f.projectFixture, mergeTask, 1)
	closeTask(mergeTask)
	assertMergeDue(t, f.projectFixture, mergeTask, 0)
}

type closeGuardAppBase struct {
	ReadRawState func(context.Context) (json.RawMessage, error)
}

func (a *App) base() closeGuardAppBase {
	return closeGuardAppBase{ReadRawState: readState(a)}
}

func (f *mergeFixture) accept(t *testing.T, title string) string {
	t.Helper()
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title}}}, http.StatusOK)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, http.StatusOK)
	start := Command{
		Rev: f.Rev, Action: "start", Task: id, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD"),
	}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if run == 0 {
		t.Fatal("missing run")
	}
	f.git("commit", "--allow-empty", "-m", "test: "+title)
	sha := f.git("rev-parse", "HEAD")
	f.post(t, Command{
		Action: "submit", Task: id, Part: start.Part, Root: start.Root,
		Branch: start.Branch, Run: run, SHA: sha, Body: "tested",
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, http.StatusOK)
	if current().State != "merge_due" {
		t.Fatalf("not waiting for merge: %+v", current())
	}
	return sha
}

func makeCloseGuardPlan(t *testing.T, f *projectFixture) card {
	t.Helper()
	taskID := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Work to close"}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Deliver change"}}}, http.StatusOK)
	return f.Tasks[len(f.Tasks)-1]
}

func closeGuardStart(f *projectFixture, taskID string) Command {
	return Command{Action: "start", Task: taskID, Part: "R1",
		Root: f.app.repos[f.app.project].Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
}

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

func assertDayTask(t *testing.T, handler http.Handler, number int64, want bool) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/day", nil))
	var day observability.DaySummaryResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &day) != nil {
		t.Fatalf("GET /api/day: %d %s", rec.Code, rec.Body)
	}
	key := fmt.Sprintf("VRN-%d", number)
	found := false
	for _, priority := range day.Priorities {
		found = found || priority.Task == key
	}
	if found != want {
		t.Fatalf("GET /api/day: priority for %s present = %t, want %t", key, found, want)
	}
	for _, run := range day.ActiveRuns {
		if run.Task == key {
			t.Fatalf("GET /api/day: unexpected active run for %s: %+v", key, run)
		}
	}
}

func assertMergeDue(t *testing.T, f *projectFixture, taskID string, want int) {
	t.Helper()
	items, err := dbgen.New(f.app.db).WorkListMergeDueItems(t.Context(), taskID)
	if err != nil || len(items) != want {
		t.Fatalf("merge due for %s: got %d items, want %d (error %v)", taskID, len(items), want, err)
	}
}

func testCloseStartRace(t *testing.T, closeWins bool) {
	f := newProjectFixture(t)
	plan := makeCloseGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan.Request}, http.StatusOK)
	start := closeGuardStart(f, plan.ID)
	closeTask := Command{Action: "close_task", Task: plan.ID}
	winner, loser := closeTask, start
	wantError := "Задача закрыта (cancelled)"
	if !closeWins {
		winner, loser = start, closeTask
		wantError = "Нельзя закрыть задачу с активным запуском"
	}

	// Bypass item and desk revision locks to exercise the shared task-row lock.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(ctx) }()
	second, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc := f.app.transactions()
	if _, err := svc.NewWork(ctx, first).Apply(winner, &transaction.Result{}, nil); err != nil {
		_ = second.Rollback(ctx)
		t.Fatalf("%s: %v", winner.Action, err)
	}
	firstPID, secondPID := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
	result := make(chan error, 1)
	go func() {
		_, err := svc.NewWork(ctx, second).Apply(loser, &transaction.Result{}, nil)
		_ = second.Rollback(ctx)
		result <- err
	}()
	awaitTaskLock(t, ctx, first, firstPID, secondPID, result)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), wantError) {
			t.Fatalf("%s: got %v, want %q", loser.Action, err, wantError)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	row, err := dbgen.New(f.app.db).WorkGetTaskForCloseByID(ctx, plan.ID)
	if err != nil || (row.ClosedStatus == "cancelled") != closeWins {
		t.Fatalf("unexpected final task status %q (error %v)", row.ClosedStatus, err)
	}
	runs, err := dbgen.New(f.app.db).WorkCountActiveRunsForTask(ctx, plan.ID)
	if err != nil || closeWins && runs != 0 || !closeWins && runs != 1 {
		t.Fatalf("unexpected active run count %d (error %v)", runs, err)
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

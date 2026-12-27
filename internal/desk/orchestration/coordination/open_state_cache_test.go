package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
)

type openStateSnapshot struct {
	Rev     int64             `json:"rev"`
	Tasks   []openStateTask   `json:"tasks"`
	Sources []json.RawMessage `json:"sources"`
}

type openStateTask struct {
	ID     string `json:"id"`
	Number int64  `json:"number"`
	Title  string `json:"title"`
}

func probeSequenceValue(t *testing.T, ctx context.Context, db *pgxpool.Pool, seqName string) int64 {
	t.Helper()
	var (
		lastVal  int64
		isCalled bool
	)
	if err := db.QueryRow(ctx, "SELECT last_value, is_called FROM "+seqName).Scan(&lastVal, &isCalled); err != nil {
		t.Fatalf("read sequence %s: %v", seqName, err)
	}
	if !isCalled {
		return 0
	}
	return lastVal
}

func decodeOpenStateSnapshot(t *testing.T, raw json.RawMessage) openStateSnapshot {
	t.Helper()
	var snap openStateSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal open state: %v (raw=%s)", err, string(raw))
	}
	return snap
}

func snapshotTaskIDs(snap openStateSnapshot) map[string]bool {
	out := make(map[string]bool, len(snap.Tasks))
	for _, tk := range snap.Tasks {
		out[tk.ID] = true
	}
	return out
}

func currentDeskRev(t *testing.T, ctx context.Context, db *pgxpool.Pool) int64 {
	t.Helper()
	rev, err := dbgen.New(db).GetDeskRev(ctx)
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	return rev
}

func createTaskAndNumber(t *testing.T, ctx context.Context, app *App, title string) (string, int64) {
	t.Helper()
	res, err := app.change(ctx, Command{
		Action: "create",
		Rev:    currentDeskRev(t, ctx, app.db),
		Repo:   app.project,
		Title:  title,
		Body:   "body for " + title,
	})
	if err != nil {
		t.Fatalf("create task %q: %v", title, err)
	}
	var number int64
	if err := app.db.QueryRow(ctx, "SELECT number FROM item WHERE task_id = $1", res.Task).Scan(&number); err != nil {
		t.Fatalf("lookup task number for %s: %v", res.Task, err)
	}
	return res.Task, number
}

func closeTaskForCacheTest(t *testing.T, ctx context.Context, app *App, taskID, reason string) {
	t.Helper()
	if _, err := app.change(ctx, Command{
		Action: "close_task",
		Rev:    currentDeskRev(t, ctx, app.db),
		Task:   taskID,
		Status: "cancelled",
		Reason: reason,
	}); err != nil {
		t.Fatalf("close task %s: %v", taskID, err)
	}
}

func newOpenStateTestApp(t *testing.T, prefix string) *App {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	root := newTempDeskDir(t, prefix+"-")
	repo := initTestGitRepo(t)
	app, err := OpenProject(t.Context(), root, repo, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}

func seedOpenStateCacheTasks(t *testing.T, ctx context.Context, app *App) (openID, closedDepID, closedUnrelatedID string) {
	t.Helper()
	closedDepID, closedDepNum := createTaskAndNumber(t, ctx, app, "Closed dependency task")
	closeTaskForCacheTest(t, ctx, app, closedDepID, "done dependency")

	closedUnrelatedID, _ = createTaskAndNumber(t, ctx, app, "Unrelated closed task")
	closeTaskForCacheTest(t, ctx, app, closedUnrelatedID, "unrelated closed")

	openID, _ = createTaskAndNumber(t, ctx, app, "Open consumer task")
	planRes, err := app.change(ctx, Command{
		Action: "plan",
		Rev:    currentDeskRev(t, ctx, app.db),
		Task:   openID,
		Rows: []Criteria{{
			Text:    "Implement consumer",
			Paths:   []string{"pkg/consumer.go"},
			Depends: []string{fmt.Sprintf("VRN-%d", closedDepNum)},
		}},
	})
	if err != nil {
		t.Fatalf("plan open task: %v", err)
	}
	if _, err := app.change(ctx, Command{
		Action: "approve",
		Rev:    currentDeskRev(t, ctx, app.db),
		ID:     planRes.Request,
	}); err != nil {
		t.Fatalf("approve open task plan: %v", err)
	}
	return openID, closedDepID, closedUnrelatedID
}

func acquireAdvisoryLock(t *testing.T, ctx context.Context, db *pgxpool.Pool, lockKey int64) func() {
	t.Helper()
	lockConn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire lock conn: %v", err)
	}
	if _, err := lockConn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		lockConn.Release()
		t.Fatalf("pg_advisory_lock: %v", err)
	}
	var once sync.Once
	unlock := func() {
		once.Do(func() {
			_, _ = lockConn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey)
			lockConn.Release()
		})
	}
	t.Cleanup(unlock)
	return unlock
}

func waitForAdvisoryLockWaiter(t *testing.T, ctx context.Context, db *pgxpool.Pool, lockKey int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		err := db.QueryRow(
			ctx,
			"SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND objid = $1",
			lockKey,
		).Scan(&waiting)
		if err != nil {
			t.Fatalf("check pg_locks: %v", err)
		}
		if waiting == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for leader flight query to block on advisory lock %d", lockKey)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenStateCacheHitsSameRevAndInvalidatesOnRevBump(t *testing.T) {
	app := newOpenStateTestApp(t, "open-state-cache")
	ctx := t.Context()
	openTaskID, closedDepID, closedUnrelatedID := seedOpenStateCacheTasks(t, ctx, app)

	const seqName = "open_state_summary_probe_seq"
	mustExec(t, ctx, app.db, "CREATE SEQUENCE "+seqName)
	summarySQL := desktest.ReadDeskSQL(t, "state_summary.sql")
	wrappedSummarySQL := fmt.Sprintf(
		"SELECT payload FROM (%s) AS summary_result(payload), (SELECT nextval('%s')) AS probe",
		summarySQL, seqName,
	)
	svc := &coordination.Services{
		Workspace: coordination.Workspace{
			DB:                app.db,
			StateQuery:        stateQuery,
			StateSummaryQuery: wrappedSummarySQL,
		},
	}

	revBefore := currentDeskRev(t, ctx, app.db)
	firstRaw, err := svc.ReadOpenState(ctx)
	if err != nil {
		t.Fatalf("first ReadOpenState: %v", err)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected 1 SQL execution after first call, got %d", got)
	}

	snap := decodeOpenStateSnapshot(t, firstRaw)
	if snap.Rev != revBefore || len(snap.Sources) != 0 {
		t.Fatalf("unexpected rev/sources: rev=%d (want %d), sources=%d", snap.Rev, revBefore, len(snap.Sources))
	}
	ids := snapshotTaskIDs(snap)
	if !ids[openTaskID] || !ids[closedDepID] || ids[closedUnrelatedID] {
		t.Fatalf("unexpected task set: want open=%s & dep=%s without closed=%s, got %v",
			openTaskID, closedDepID, closedUnrelatedID, ids)
	}

	// Mutating caller's slice must not corrupt cached bytes.
	firstRaw[0] = 'X'
	for i := range 4 {
		cachedRaw, err := svc.ReadOpenState(ctx)
		if err != nil {
			t.Fatalf("cached ReadOpenState #%d: %v", i, err)
		}
		if got := decodeOpenStateSnapshot(t, cachedRaw).Rev; got != revBefore {
			t.Fatalf("cached rev = %d, want %d", got, revBefore)
		}
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected cache hits with 1 total SQL execution at same rev, got %d", got)
	}

	// Bump desk_meta.rev by creating a new open task; cache must invalidate and reload.
	secondOpenID, _ := createTaskAndNumber(t, ctx, app, "Second open task after rev bump")
	revAfter := currentDeskRev(t, ctx, app.db)
	if revAfter <= revBefore {
		t.Fatalf("expected rev to increase: before=%d after=%d", revBefore, revAfter)
	}

	refreshedRaw, err := svc.ReadOpenState(ctx)
	if err != nil {
		t.Fatalf("refreshed ReadOpenState: %v", err)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 2 {
		t.Fatalf("expected 2 SQL executions after rev bump, got %d", got)
	}
	refreshedSnap := decodeOpenStateSnapshot(t, refreshedRaw)
	refreshedIDs := snapshotTaskIDs(refreshedSnap)
	if refreshedSnap.Rev != revAfter || !refreshedIDs[secondOpenID] || !refreshedIDs[openTaskID] || !refreshedIDs[closedDepID] || refreshedIDs[closedUnrelatedID] {
		t.Fatalf("unexpected refreshed state: rev=%d (want %d), ids=%v", refreshedSnap.Rev, revAfter, refreshedIDs)
	}
}

func TestOpenStateCacheSingleflightCoalescesConcurrentCallers(t *testing.T) {
	app := newOpenStateTestApp(t, "open-state-singleflight")
	ctx := t.Context()

	const (
		seqName         = "open_state_sf_probe_seq"
		advisoryLockKey = int64(90421303)
		waiterCount     = 7
	)
	mustExec(t, ctx, app.db, "CREATE SEQUENCE "+seqName)
	unlock := acquireAdvisoryLock(t, ctx, app.db, advisoryLockKey)

	gatedSummarySQL := fmt.Sprintf(`
WITH gate AS MATERIALIZED (
	SELECT pg_advisory_lock_shared(%d) AS locked,
	       pg_advisory_unlock_shared(%d) AS unlocked,
	       nextval('%s') AS hit
)
SELECT jsonb_build_object(
	'rev', (SELECT rev FROM desk_meta),
	'hit', (SELECT hit FROM gate),
	'closed_limit', $1::integer,
	'include_sources', $2::boolean
)`, advisoryLockKey, advisoryLockKey, seqName)

	svc := &coordination.Services{
		Workspace: coordination.Workspace{DB: app.db, StateSummaryQuery: gatedSummarySQL},
	}

	leaderCtx, cancelLeader := context.WithCancel(ctx)
	defer cancelLeader()
	leaderErrCh := make(chan error, 1)
	go func() {
		_, err := svc.ReadOpenState(leaderCtx)
		leaderErrCh <- err
	}()
	waitForAdvisoryLockWaiter(t, ctx, app.db, advisoryLockKey)

	type waiterResult struct {
		raw json.RawMessage
		err error
	}
	results := make([]waiterResult, waiterCount)
	var wg sync.WaitGroup
	for i := range waiterCount {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			raw, err := svc.ReadOpenState(ctx)
			results[idx] = waiterResult{raw: raw, err: err}
		}(i)
	}

	time.Sleep(50 * time.Millisecond)
	cancelLeader()
	select {
	case err := <-leaderErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leader err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled leader did not return promptly")
	}

	unlock()
	wg.Wait()

	wantRev := currentDeskRev(t, ctx, app.db)
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("waiter %d failed after leader cancel: %v", i, res.err)
		}
		var payload struct {
			Rev            int64 `json:"rev"`
			Hit            int64 `json:"hit"`
			ClosedLimit    int   `json:"closed_limit"`
			IncludeSources bool  `json:"include_sources"`
		}
		if err := json.Unmarshal(res.raw, &payload); err != nil {
			t.Fatalf("unmarshal waiter %d payload: %v", i, err)
		}
		if payload.Rev != wantRev || payload.Hit != 1 || payload.ClosedLimit != 0 || payload.IncludeSources {
			t.Fatalf("waiter %d unexpected payload: %+v", i, payload)
		}
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected exactly 1 coalesced SQL execution, got %d", got)
	}
	if _, err := svc.ReadOpenState(ctx); err != nil {
		t.Fatalf("post-flight cached ReadOpenState: %v", err)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected cache hit after flight, got %d executions", got)
	}
}

func TestOpenStateCacheFallsBackToStateQueryWhenSummaryUnset(t *testing.T) {
	app := newOpenStateTestApp(t, "open-state-fallback")
	ctx := t.Context()

	var nilServices *coordination.Services
	if _, err := nilServices.ReadOpenState(ctx); err == nil {
		t.Fatal("expected error for nil Services")
	}
	if _, err := (&coordination.Services{}).ReadOpenState(ctx); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := (&coordination.Services{Workspace: coordination.Workspace{DB: app.db}}).ReadOpenState(ctx); err == nil {
		t.Fatal("expected error when both StateSummaryQuery and StateQuery are empty")
	}

	closedID, _ := createTaskAndNumber(t, ctx, app, "Closed task visible in full fallback")
	closeTaskForCacheTest(t, ctx, app, closedID, "fallback test")
	openID, _ := createTaskAndNumber(t, ctx, app, "Open task in fallback")

	const seqName = "open_state_fallback_probe_seq"
	mustExec(t, ctx, app.db, "CREATE SEQUENCE "+seqName)
	wrappedFallbackSQL := fmt.Sprintf(
		"SELECT payload FROM (%s) AS full_result(payload), (SELECT nextval('%s')) AS probe",
		stateQuery, seqName,
	)

	svc := &coordination.Services{
		Workspace: coordination.Workspace{
			DB:                app.db,
			StateQuery:        wrappedFallbackSQL,
			StateSummaryQuery: "",
		},
	}

	raw1, err := svc.ReadOpenState(ctx)
	if err != nil {
		t.Fatalf("first fallback ReadOpenState: %v", err)
	}
	ids := snapshotTaskIDs(decodeOpenStateSnapshot(t, raw1))
	if !ids[openID] || !ids[closedID] {
		t.Fatalf("expected full fallback StateQuery to include both open (%s) and closed (%s) tasks, got %v", openID, closedID, ids)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected 1 fallback execution, got %d", got)
	}

	if _, err := svc.ReadOpenState(ctx); err != nil {
		t.Fatalf("second fallback ReadOpenState: %v", err)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 1 {
		t.Fatalf("expected cached fallback hit (1 execution), got %d", got)
	}

	_, _ = createTaskAndNumber(t, ctx, app, "Another open task")
	if _, err := svc.ReadOpenState(ctx); err != nil {
		t.Fatalf("post-bump fallback ReadOpenState: %v", err)
	}
	if got := probeSequenceValue(t, ctx, app.db, seqName); got != 2 {
		t.Fatalf("expected 2 fallback executions after rev bump, got %d", got)
	}
}

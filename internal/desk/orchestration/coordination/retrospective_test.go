package coordination_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/gitcheck"
)

const retrospectiveTestRepo = "retrospective"

type retrospectiveFixture struct {
	t               *testing.T
	pool            *pgxpool.Pool
	app             *coordination.Services
	journal         coord.Journal
	dir, base, head string
}

func newRetrospectiveFixture(t *testing.T) *retrospectiveFixture {
	t.Helper()
	_, pool := pgSuite.Database(t, desktest.Project)
	ctx := t.Context()
	mustExec(t, ctx, pool, "CREATE TABLE IF NOT EXISTS desk_project (repo text PRIMARY KEY)")
	mustExec(t, ctx, pool, desktest.LoadMigrationSQL(t, "014_alter_desk_project_ids.sql"))
	mustExec(t, ctx, pool, "INSERT INTO desk_project(repo) VALUES ($1) ON CONFLICT DO NOTHING", retrospectiveTestRepo)
	dir := desktest.InitGitRepo(t)
	desktest.WriteAndCommit(t, dir, "go.mod", "module fixture\n", "Add manifest")
	desktest.WriteAndCommit(t, dir, "openspec/architecture.yaml", "components:\n  - id: sample\n    code: [src]\n", "Add architecture")
	desktest.WriteAndCommit(t, dir, "src/hot.go", "package src\nconst Value = 1\n", "Add hot path")
	desktest.WriteAndCommit(t, dir, "src/other.go", "package src\n", "Add other code")
	base := desktest.WriteAndCommit(t, dir, "src/stale.go", "package src\n", "Add path to change later")
	app := &coordination.Services{Workspace: coordination.Workspace{
		DB: pool, Project: retrospectiveTestRepo,
		Repos: map[string]gitcheck.Repository{retrospectiveTestRepo: {Key: retrospectiveTestRepo, Path: dir, Branch: "main"}},
	}}
	return &retrospectiveFixture{
		t: t, pool: pool, app: app, dir: dir, base: base,
		journal: coord.Journal{Queries: dbgen.New(pool), Project: retrospectiveTestRepo, WorkDir: dir},
	}
}

func (f *retrospectiveFixture) seedRun(n int, repo, target, base, commit string) (int64, int64) {
	f.t.Helper()
	t, ctx := f.t, f.t.Context()
	id := fmt.Sprintf("30000000-0000-0000-0000-%012d", n)
	mustExec(t, ctx, f.pool, "INSERT INTO task(id, kind, title, owner_id) VALUES ($1, 'work', 'Fixture', 'local')", id)
	mustExec(t, ctx, f.pool, "INSERT INTO item(task_id, repo, branch) VALUES ($1, $2, $3)", id, repo, target)
	mustExec(t, ctx, f.pool, "INSERT INTO criterion(task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'criterion')", id)
	mustExec(t, ctx, f.pool, "INSERT INTO plan(task_id, rev, body_ref) VALUES ($1, 1, 'plan:1')", id)
	mustExec(t, ctx, f.pool, "INSERT INTO plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', jsonb_build_object($2::text, $3::text))", id, repo, target)
	mustExec(t, ctx, f.pool, "INSERT INTO part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)", id)
	var plan, request, run int64
	if err := f.pool.QueryRow(ctx, `INSERT INTO review_request(task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'local', 'agent:fixture', 'plan:1') RETURNING id`, id).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, f.pool, "INSERT INTO decision(request_id, actor_id, verdict) VALUES ($1, 'local', 'approve')", plan)
	if err := f.pool.QueryRow(ctx, `INSERT INTO review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R1', 'local', 'agent:fixture', 'result:1', jsonb_build_object($2::text, $3::text))
		RETURNING id`, id, repo, commit).Scan(&request); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, `INSERT INTO work_run(task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id)
		VALUES ($1, 1, 'R1', '/fixture', 'worker', $2, now(), 'submitted', $3) RETURNING id`,
		id, base, request).Scan(&run); err != nil {
		t.Fatal(err)
	}
	return run, request
}

func (f *retrospectiveFixture) seedEpisode(run int64, name string) {
	f.t.Helper()
	ledger := fmt.Sprintf(`{"episode_retrospective":{"schema_version":1,"base_sha":%q,"head_sha":%q,
		"turning_points":[{"id":"tp-1","kind":"explicit_revert","paths":[%q]}]}}`, f.base, f.base, name)
	mustExec(f.t, f.t.Context(), f.pool, "INSERT INTO run_telemetry(run_id, part, ledger) VALUES ($1, 'R1', $2)", run, ledger)
}

func (f *retrospectiveFixture) seedUndo(request int64, before, merged, reverted string) {
	f.t.Helper()
	mustExec(f.t, f.t.Context(), f.pool, `INSERT INTO autonomy_audit_log
		(task_id, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode,
		 source_branch, target_branch, commit_sha, pre_merge_sha, merged_sha, reverted_sha, status)
		SELECT task_id, part, plan_rev, id, 'A4', 'reverted', 'local', 'auto', 'worker', 'main', $3, $2, $3, $4, 'reverted'
		FROM review_request WHERE id = $1`, request, before, merged, reverted)
}

func (f *retrospectiveFixture) seedHistory() (int64, int64) {
	f.t.Helper()
	t, dir := f.t, f.dir
	bad := desktest.WriteAndCommit(t, dir, "src/hot.go", "package src\nconst Value = 2\n", "First bad edit")
	_, review := f.seedRun(1, retrospectiveTestRepo, "main", f.base, bad)
	desktest.RunGit(t, dir, "revert", "--no-edit", bad)
	before := desktest.RunGit(t, dir, "rev-parse", "HEAD")
	merged := desktest.WriteAndCommit(t, dir, "src/hot.go", "package src\nconst Value = 3\n", "Second bad edit")
	_, undo := f.seedRun(2, retrospectiveTestRepo, "main", before, merged)
	f.head = desktest.WriteAndCommit(t, dir, "src/hot.go", "package src\nconst Value = 1\n", "Restore previous value")
	f.seedUndo(undo, before, merged, f.head)
	ordinary := desktest.WriteAndCommit(t, dir, "src/other.go", "package src\nconst Other = 1\n", "Revert is a word in this ordinary subject")
	_, unrelated := f.seedRun(3, retrospectiveTestRepo, "main", f.head, ordinary)
	for _, request := range []int64{review, unrelated} {
		mustExec(t, t.Context(), f.pool, "INSERT INTO decision(request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'return', 'private review')", request)
	}
	mustExec(t, t.Context(), f.pool, `INSERT INTO review_diff_comment(request_id, file_path, line_number, commit_sha, body)
		VALUES ($1, 'src/hot.go', 1, $3, 'related private prose'),
		       ($1, 'src/other.go', 1, $3, 'unrelated path'),
		       ($2, 'src/hot.go', 1, $4, 'unrelated request')`, review, unrelated, bad, ordinary)
	for n, kind := range []struct{ repo, branch, file string }{
		{retrospectiveTestRepo, "main", "src/hot.go"},
		{retrospectiveTestRepo, "foreign-branch", "src/hot.go"},
		{"foreign-repository", "main", "src/hot.go"},
		{retrospectiveTestRepo, "main", "src/stale.go"},
		{retrospectiveTestRepo, "main", "src/stale.go"},
		{retrospectiveTestRepo, "main", "src/hot.go"},
	} {
		run, _ := f.seedRun(10+n, kind.repo, kind.branch, f.base, f.base)
		f.seedEpisode(run, kind.file)
		if n == 5 {
			mustExec(t, t.Context(), f.pool, "UPDATE work_run SET tainted = true, tainted_at = now() WHERE id = $1", run)
		}
	}
	f.head = desktest.WriteAndCommit(t, dir, "src/stale.go", "package src\nconst Current = true\n", "Change previously observed path")
	return review, unrelated
}

func (f *retrospectiveFixture) refresh() {
	f.t.Helper()
	if err := f.app.RefreshRetrospective(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *retrospectiveFixture) candidates() []coord.CoordinatorJournalEntryView {
	f.t.Helper()
	got, err := f.journal.List(f.t.Context(), coord.JournalListFilter{Query: coord.JournalRetrospectiveQuery})
	if err != nil {
		f.t.Fatal(err)
	}
	return got.Entries
}

func TestRetrospectiveRefreshRanksScopedCurrentEvidence(t *testing.T) {
	f := newRetrospectiveFixture(t)
	review, unrelated := f.seedHistory()
	// The configured target is main even while the worktree is on a side branch.
	desktest.RunGit(t, f.dir, "switch", "-c", "side")
	desktest.RunGit(t, f.dir, "commit", "--allow-empty", "-m", "Unrelated branch head")
	f.refresh()
	first := f.candidates()
	if len(first) != 1 || first[0].FactsJSON["score"] != int32(3) ||
		first[0].FactsJSON["follow_up"] != "holdout" || first[0].FactsJSON["commit_sha"] != f.base {
		t.Fatalf("wanted one three-incident holdout from main: %+v", first)
	}
	refs := first[0].RefsJSON
	if strings.Contains(first[0].BodyMarkdown, "private") ||
		!slices.Contains(refs, "review:"+strconv.FormatInt(review, 10)) ||
		slices.Contains(refs, "review:"+strconv.FormatInt(unrelated, 10)) || len(refs) != 6 {
		t.Fatalf("unexpected public evidence: %+v", first[0])
	}
	desktest.RunGit(t, f.dir, "switch", "main")
	desktest.RunGit(t, f.dir, "commit", "--allow-empty", "-m", "Unrelated target commit")
	f.refresh()
	if rerun := f.candidates(); !reflect.DeepEqual(first, rerun) {
		t.Fatalf("rerun changed candidate: before=%+v, after=%+v", first, rerun)
	}
	desktest.WriteAndCommit(t, f.dir, "src/hot.go", "package src\nconst Value = 4\n", "Replace observed code")
	f.refresh()
	if stale := f.candidates(); len(stale) != 0 {
		t.Fatalf("published stale evidence: %+v", stale)
	}
}

type retrospectiveReconciler struct{ coordination.ActionExecutor }

func (retrospectiveReconciler) ReconcileReservedCommands(context.Context) error { return nil }

func TestRetrospectiveRefreshReadFailureRetryAndCancellation(t *testing.T) {
	f := newRetrospectiveFixture(t)
	f.seedHistory()
	f.refresh()
	before := f.candidates()
	if len(before) != 1 {
		t.Fatalf("missing initial journal candidate: %+v", before)
	}
	mustExec(t, t.Context(), f.pool, "ALTER TABLE autonomy_audit_log RENAME TO retrospective_unavailable")
	if err := f.app.RefreshRetrospective(t.Context()); err == nil {
		t.Fatal("wanted a failed Undo evidence read")
	}
	if after := f.candidates(); !reflect.DeepEqual(before, after) {
		t.Fatalf("failed refresh changed journal: %+v", after)
	}
	mustExec(t, t.Context(), f.pool, "ALTER TABLE retrospective_unavailable RENAME TO autonomy_audit_log")

	f.refresh()
	if after := f.candidates(); !reflect.DeepEqual(before, after) {
		t.Fatalf("retry changed journal: %+v", after)
	}
	mustExec(t, t.Context(), f.pool, "TRUNCATE coordinator_journal")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	f.app.ActionExecutor = retrospectiveReconciler{}
	f.app.RunBackground = func(run func(context.Context)) {
		go func() {
			defer close(done)
			run(t.Context())
		}()
	}
	if err := f.app.ReconcileReservedCommands(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for len(f.candidates()) == 0 {
		select {
		case <-deadline:
			t.Fatal("startup refresh did not publish a candidate")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retrospective worker did not stop after cancellation")
	}
}

package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func TestWorkspaceBindingUsesPartTargetBranch(t *testing.T) {
	run := dbgen.WorkspaceRunsRow{
		ID: 1, Part: "R1", Branch: "task/r1", Root: "/repo/copy", Target: "release/v1",
	}
	entries := []gitcheck.WorktreeEntry{
		{Main: true, Branch: "main", Path: "/repo/main", Head: "main-head"},
		{Branch: "release/v1", Path: "/repo/release", Head: "release-head"},
		{Branch: run.Branch, Path: run.Root, Head: "run-head"},
	}
	row, targetRoot := Binding(gitcheck.Repository{Branch: "release/v1"}, entries, run)
	want := workspaceRow{
		Run: run.ID, Part: run.Part, Branch: run.Branch, Head: "run-head",
		Target: "release/v1", TargetHead: "release-head",
	}
	if row != want || targetRoot != "/repo/release" {
		t.Fatalf("Binding = (%+v, %q), want (%+v, %q)", row, targetRoot, want, "/repo/release")
	}
}

func TestWorkspaceExecuteListsRunOnPartTargetBranch(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(dir, "copy")
	repo := gitcheck.Repository{Key: "project", Path: filepath.Join(dir, "repo"), Branch: "release/v1"}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--template=", "-b", "main", repo.Path)
	git("-C", repo.Path, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "initial")
	git("-C", repo.Path, "worktree", "add", "-b", repo.Branch, filepath.Join(dir, "release"))
	targetHead := git("-C", repo.Path, "rev-parse", repo.Branch)
	git("-C", repo.Path, "worktree", "add", "-b", "task/r1", runRoot, repo.Branch)
	git("-C", runRoot, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "work")
	runHead := git("-C", runRoot, "rev-parse", "HEAD")

	db := &workspaceRunsDB{run: dbgen.WorkspaceRunsRow{
		ID: 1, Part: "R1", Root: runRoot, Branch: "task/r1", Repo: repo.Key, Target: "release/v1", Active: true,
	}}
	project := ProjectContext{Queries: dbgen.New(db), Project: repo.Key, ConfigDir: dir}
	var svc Service
	t.Cleanup(svc.Close)
	ctx := WithRemoteMode(t.Context(), true)
	action := Action{Task: 1044, Action: "list"}
	out, err := svc.Execute(ctx, project, repo, action)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 1 {
		t.Fatalf("release/v1 workspace rows = %+v, want one run", out.Rows)
	}
	row := out.Rows[0]
	if row.Run != db.run.ID || row.Part != db.run.Part || row.Branch != db.run.Branch ||
		row.Head != runHead || row.Target != "release/v1" || row.TargetHead != targetHead {
		t.Fatalf("release/v1 workspace row = %+v, want run %d with head %s and target head %s", row, db.run.ID, runHead, targetHead)
	}

	repo.Branch = "main"
	out, err = svc.Execute(ctx, project, repo, action)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 0 {
		t.Fatalf("main workspace rows = %+v, want no runs", out.Rows)
	}
}

func TestWorkspaceRunsSQLUsesPartTargetBranchWithFallback(t *testing.T) {
	db := &workspaceRunsDB{}
	task := int32(1044)
	if _, err := dbgen.New(db).WorkspaceRuns(t.Context(), &task); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("../sql/queries/workspace.sql")
	if err != nil {
		t.Fatal(err)
	}
	// sqlc removes the trailing semicolon from the source query.
	wantSQL := strings.TrimSuffix(strings.TrimSpace(string(source)), ";") + "\n"
	if db.query != wantSQL {
		t.Fatalf("WorkspaceRuns SQL differs from its source\ngot:\n%s\nwant:\n%s", db.query, wantSQL)
	}
	query := strings.Join(strings.Fields(db.query), " ")
	for _, clause := range []string{
		"JOIN plan_part pp ON pp.task_id = u.task_id AND pp.plan_rev = u.plan_rev AND pp.part = u.part",
		"COALESCE(NULLIF(pp.target_branches ->> i.repo, ''), i.branch)::text AS target",
	} {
		if !strings.Contains(query, clause) {
			t.Errorf("WorkspaceRuns SQL is missing %q", clause)
		}
	}
}

type workspaceRunsDB struct {
	dbgen.DBTX
	run   dbgen.WorkspaceRunsRow
	query string
}

func (db *workspaceRunsDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	db.query = query
	return &workspaceRunRows{run: db.run, remaining: db.run.ID != 0}, nil
}

type workspaceRunRows struct {
	pgx.Rows
	run       dbgen.WorkspaceRunsRow
	remaining bool
}

func (r *workspaceRunRows) Close()     {}
func (r *workspaceRunRows) Err() error { return nil }

func (r *workspaceRunRows) Next() bool {
	remaining := r.remaining
	r.remaining = false
	return remaining
}

func (r *workspaceRunRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.run.ID
	*dest[1].(*string) = r.run.Part
	*dest[2].(*string) = r.run.Root
	*dest[3].(*string) = r.run.Branch
	*dest[4].(*string) = r.run.Repo
	*dest[5].(*string) = r.run.Target
	*dest[6].(*bool) = r.run.Active
	*dest[7].(*bool) = r.run.Blocked
	return nil
}

package integration_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWatchGit(t *testing.T) {
	a := featureProject(t, "")
	r := a.repos[a.project]
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", r.Path, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("commit", "--allow-empty", "-m", "test: baseline")
	base := git("rev-parse", "HEAD")
	git("switch", "-c", "feat/one")
	git("commit", "--allow-empty", "-m", "test: review")
	sha := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "test: target")
	target := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "test: later")
	later := git("rev-parse", "HEAD")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	prepare := func(commit string, approve bool) {
		t.Helper()
		id := c.post(t, Command{Action: "create", Repo: a.project, Title: "code"}, 200)
		c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "first"}}}, 200)
		current := func() card { return c.Tasks[len(c.Tasks)-1] }
		c.post(t, Command{Action: "approve", ID: current().Request}, 200)
		start := git("rev-parse", "main")
		git("switch", "-C", "review-fixture", start)
		cmd := Command{Action: "start", Task: id, Part: "R1", SHA: start, Branch: "review-fixture", Root: r.Path}
		cmd.Run = criticalAccept(t, &c, cmd).Run
		git("switch", "-C", "review-fixture", commit)
		cmd.SHA = commit
		cmd.Action, cmd.Body = "submit", "tested"
		c.post(t, cmd, 200)
		if approve {
			c.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
		}
	}
	prepare(sha, true)
	prepare(sha, true)
	// Review the descendant against its real parent, then simulate an older local target.
	git("branch", "-f", "main", target)
	prepare(later, true)
	git("branch", "-f", "main", base)
	prepare(sha, false)
	prepare(sha, true)
	git("switch", "feat/one")
	c.post(t, Command{Action: "plan", Task: c.Tasks[4].ID, Rows: []Criteria{{Text: "changed"}}}, 200)
	rev := c.Rev
	if err := a.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.read(t)
	if c.Rev != rev || git("rev-parse", "main") != base {
		t.Fatal("waiting for Git changed state")
	}

	// Simulate an external update of the isolated target ref.
	git("branch", "-f", "main", target)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.WatchGit(ctx)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for c.Rev == rev && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		c.read(t)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("watcher did not stop")
	}
	if c.Rev != rev+1 {
		t.Fatalf("expected one change on startup, revision %d after %d", c.Rev, rev)
	}
	for i, want := range []string{"evidence_complete", "evidence_complete", "merge_due", "results_due", "plan_review"} {
		row := c.Tasks[i]
		if row.State != want || (i < 2 && row.History[0].Proof != target) {
			t.Fatalf("task %d: unexpected state or proof %+v", row.Number, row)
		}
	}
	if err := a.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.read(t)
	var count int
	if err := a.db.QueryRow(t.Context(), "select count(*) from git_proof").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 || c.Rev != rev+1 || git("rev-parse", "main") != target || git("rev-parse", "HEAD") != later {
		t.Fatalf("unexpected effects: proofs %d, revision %d", count, c.Rev)
	}
}

func TestWatchGitSkipsDemo(t *testing.T) {
	(&App{}).WatchGit(t.Context())
}

func TestGitWatchObserveGitContinuesAfterAuxiliaryBranchError(t *testing.T) {
	f := newMergeFixture(t)
	ctx := t.Context()

	shaMain := f.accept(t, "main branch task")
	mainTaskID := f.Tasks[0].ID

	// Switch active branch to aux/broken so watchedRepos checks aux/broken first and main second.
	f.git("branch", "aux/broken", "main")
	if _, err := f.app.db.Exec(ctx,
		`INSERT INTO desk_project (repo, base_branch, active_branch)
		 VALUES ($1, 'main', 'aux/broken')
		 ON CONFLICT (repo) DO UPDATE SET base_branch = 'main', active_branch = 'aux/broken'`,
		f.app.project,
	); err != nil {
		t.Fatalf("set active branch: %v", err)
	}
	f.app.base().SetBranchMirror("main", "aux/broken")
	f.git("switch", "-C", "feat/one", "aux/broken")

	shaAux := f.accept(t, "aux branch task")
	auxTaskID := f.Tasks[1].ID

	f.git("branch", "-f", "aux/broken", shaAux)
	f.git("branch", "-f", "main", shaMain)

	if _, err := f.app.db.Exec(ctx, `ALTER TABLE git_proof ADD CONSTRAINT fail_aux_branch CHECK (branch <> 'aux/broken')`); err != nil {
		t.Fatalf("add aux constraint: %v", err)
	}

	// First branch fails git_proof insert, yet ObserveGit must continue and record main's proof.
	obsErr := f.app.mergeService().ObserveGit(ctx)
	if obsErr == nil {
		t.Fatal("expected ObserveGit to report auxiliary branch error")
	}
	f.read(t)
	if f.Tasks[0].ID != mainTaskID || f.Tasks[0].State != "evidence_complete" || f.Tasks[0].History[0].Proof != shaMain {
		t.Fatalf("main task did not receive proof after aux branch error: %+v", f.Tasks[0])
	}
	if f.Tasks[1].ID != auxTaskID || f.Tasks[1].State != "merge_due" {
		t.Fatalf("aux task unexpectedly closed despite constraint: %+v", f.Tasks[1])
	}

	if _, err := f.app.db.Exec(ctx, `ALTER TABLE git_proof DROP CONSTRAINT fail_aux_branch`); err != nil {
		t.Fatalf("drop aux constraint: %v", err)
	}
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatalf("ObserveGit after clearing aux constraint: %v", err)
	}
	f.read(t)
	if f.Tasks[1].State != "evidence_complete" || f.Tasks[1].History[0].Proof != shaAux {
		t.Fatalf("aux task did not recover proof: %+v", f.Tasks[1])
	}
}

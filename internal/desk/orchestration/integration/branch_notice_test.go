package integration_test

import (
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/orchestration/integration"
)

func TestBranchNoticeGroupsRechecksAndIgnoresStalePairs(t *testing.T) {
	f := newProjectFixture(t)
	r := f.app.repos[f.app.project]
	ctx := t.Context()
	c := f.candidateStart(t, "report", "report.txt")
	c.Run = criticalAccept(t, &f.client, c).Run
	commit := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.Path, "report.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "--", "report.txt")
		f.git("commit", "-m", text)
	}
	commit("work")
	c.Action, c.Body, c.SHA = "submit", "review", f.git("rev-parse", "HEAD")
	f.git("switch", "main")
	commit("main")
	stalePair := r.CheckDivergence(ctx, "", c.Branch, "")
	f.git("commit", "--allow-empty", "-m", "next")
	f.git("switch", c.Branch)
	if err := f.app.mergeService().RecordConflict(ctx, integration.WatchedBranch{Task: c.Task, Branch: c.Branch}, stalePair); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	if len(f.Letters) != 0 {
		t.Fatal("obsolete warning")
	}
	seen := map[integration.WatchedBranch]integration.BranchPair{}
	poll := func() {
		t.Helper()
		if err := f.app.mergeService().CheckBranches(ctx, seen); err != nil {
			t.Fatal(err)
		}
		f.read(t)
	}
	rev := f.Rev
	poll()
	poll()
	clear(seen)
	poll()
	if len(f.Letters) != 1 || f.Rev != rev+1 || f.Letters[0].Task != c.Task {
		t.Fatalf("expected one warning: %+v", f.Letters)
	}
	f.blockedCandidate(t, c, "report.txt")
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "advanced")
	f.git("switch", c.Branch)
	poll()
	if len(f.Letters) != 2 || f.Letters[0].Thread != f.Letters[1].Thread {
		t.Fatalf("expected one thread: %+v", f.Letters)
	}
	var replies int
	if err := f.app.db.QueryRow(ctx, "select count(*) from reply").Scan(&replies); err != nil || replies != 1 {
		t.Fatalf("replies=%d %v", replies, err)
	}
	f.post(t, Command{Action: "stop", Task: c.Task, Run: c.Run}, 200)
	poll()
	if len(seen) != 0 {
		t.Fatal("stopped run still watched")
	}
}

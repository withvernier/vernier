package transaction_test

import (
	"testing"
)

func TestRevFloorRejectsOldPlanDespiteActiveSibling(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	wt1, head1 := addTestWorktree(t, repo.Path, "feat/r1")
	wt2, head2 := addTestWorktree(t, repo.Path, "feat/r2")
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "audit"}, 200)
	plan := func(path string) {
		f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
			{Text: "stable", Paths: []string{"a.go"}},
			{Text: path, Paths: []string{path}},
		}}, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	}
	plan("old.go")
	oldRev := f.Rev
	plan("new.go")
	start := Command{Action: "start", Rev: oldRev, Task: task, Part: "R2", Root: wt2, Branch: "feat/r2", SHA: head2, Holder: "agent-b"}
	if got := postFeature(f.handler, start); got.Code != 409 {
		t.Fatalf("before sibling %d", got.Code)
	}
	f.post(t, Command{Action: "start", Task: task, Part: "R1", Root: wt1, Branch: "feat/r1", SHA: head1, Holder: "agent-a"}, 200)
	pinned := start
	pinned.Plan = 1
	if got := postFeature(f.handler, pinned); got.Code != 409 {
		t.Fatalf("pinned %d", got.Code)
	}
	if got := postFeature(f.handler, start); got.Code != 409 {
		t.Fatalf("old rev %d, now %d, after sibling got %d %s want 409", oldRev, f.Rev, got.Code, got.Body.String())
	}
}

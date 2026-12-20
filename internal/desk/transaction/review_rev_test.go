package transaction_test

import (
	"testing"
)

func TestReviewRevOnlyUnrelatedChangesAreAllowed(t *testing.T) {
	f := newProjectFixture(t)
	for _, action := range []string{"approve", "return"} {
		id := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Plan for " + action}, 200)
		beforePlan := f.Rev
		f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "review", Paths: []string{"review.go"}}}}, 200)
		target := f.Tasks[len(f.Tasks)-1]
		request := target.Request
		snapshotRev := f.Rev
		other := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Another task"}, 200)

		check := func(c Command, want int) {
			t.Helper()
			rec := postFeature(f.handler, c)
			if rec.Code != want {
				t.Fatalf("%s request %d at rev %d: HTTP %d %s, want %d", c.Action, c.ID, c.Rev, rec.Code, rec.Body.String(), want)
			}
		}
		for _, invalid := range []int64{0, beforePlan, f.Rev + 1} {
			check(Command{Action: action, ID: request, Rev: invalid, Body: "review"}, 409)
		}
		check(Command{Action: action, ID: request, Rev: snapshotRev, Task: other, Body: "review"}, 409)
		check(Command{Action: action, ID: request, Rev: snapshotRev, Publish: true, Body: "review"}, 409)
		cmd := Command{Action: action, ID: request, Rev: snapshotRev, Body: "review"}
		check(cmd, 200)
		check(cmd, 409)
		f.read(t)
		history := f.task(t, target.Number).History
		if len(history) != 1 || history[0].ID != request || history[0].Decision != action {
			t.Fatalf("want exactly one %s for request %d, got %+v", action, request, history)
		}
	}
}

func TestReviewRevChangedTaskKeepsPendingRequest(t *testing.T) {
	f := newProjectFixture(t)
	id := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Review"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "initial plan"}}}, 200)
	request := f.Tasks[len(f.Tasks)-1].Request
	old := f.Rev
	f.post(t, Command{Action: "receive", Task: id, Sender: "agent", Title: "New context", Body: "Please review"}, 200)
	if rec := postFeature(f.handler, Command{Action: "approve", ID: request, Rev: old}); rec.Code != 409 {
		t.Fatalf("changed task: HTTP %d %s, want 409", rec.Code, rec.Body.String())
	}
	f.post(t, Command{Action: "approve", ID: request}, 200)
}

package acceptance

import (
	"fmt"
	"slices"
	"testing"
)

func baseline() Task {
	t := Task{Criteria: map[string]int64{"R1": 1, "R2": 1, "R3": 1}, Plan: "p", Draft: "p", PlanReviewed: true}
	for i, keys := range [][]string{{"R1"}, {"R2"}, {"R1", "R2"}, {"R3"}} {
		id := string(rune('A' + i))
		r := Result{ID: id, Plan: "p", Requirements: keys, Coverage: map[string]int64{}, Submission: id + "1", Verdict: "accept", ReviewedBy: "alex"}
		for _, key := range keys {
			r.Coverage[key] = 1
		}
		t.Results = append(t.Results, r)
	}
	return t
}

func TestIndependentResults(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		t.Run(fmt.Sprintf("%03b", mask), func(t *testing.T) {
			task := baseline()
			for i, key := range []string{"R1", "R2", "R3"} {
				if mask&(1<<i) != 0 {
					task.Criteria[key]++
				}
			}
			c := Project(task)
			if c.DecisionsComplete != (mask == 0) {
				t.Fatalf("%+v", c)
			}
			for i, depends := range []int{1, 2, 3, 4} {
				want := Accepted
				if mask&depends != 0 {
					want = Stale
				}
				if c.Parts[i].State != want {
					t.Fatalf("part %d: %+v", i, c)
				}
			}
		})
	}
}

func TestNoImplicitApproval(t *testing.T) {
	for name, change := range map[string]func(*Task){
		"duplicate result":              func(x *Task) { x.Results[0].ID = "B" },
		"unknown coverage":              func(x *Task) { x.Results[0].Coverage = nil },
		"unset criterion":               func(x *Task) { x.Criteria["R1"] = 0 },
		"extra criterion":               func(x *Task) { x.Criteria["R4"] = 1 },
		"removed and reintroduced":      func(x *Task) { x.Criteria["R2"] = 2 },
		"open question":                 func(x *Task) { x.Questions++ },
		"unapproved plan":               func(x *Task) { x.PlanReviewed = false },
		"ambiguous withdrawal":          func(x *Task) { x.Results[0].Withdrawn = true },
		"unapproved draft":              func(x *Task) { x.Draft = "p2" },
		"missing reviewer":              func(x *Task) { x.Results[1].ReviewedBy = " " },
		"answered question":             func(x *Task) { x.Results[1].Verdict = "answered" },
		"shared requirement incomplete": func(x *Task) { x.Results[2].Verdict = "return" },
	} {
		t.Run(name, func(t *testing.T) {
			task := baseline()
			change(&task)
			if c := Project(task); c.DecisionsComplete || len(c.Blockers) == 0 {
				t.Fatal(c)
			}
		})
	}
	if Project(Task{}).DecisionsComplete {
		t.Fatal("empty task")
	}
}

func TestWithdrawnAndNewDraft(t *testing.T) {
	task := baseline()
	delete(task.Criteria, "R3")
	task.Results[3].Withdrawn = true
	c := Project(task)
	if c.Required != 3 || !c.DecisionsComplete || c.Parts[3].State != Withdrawn {
		t.Fatal(c)
	}
	task.Draft = "new"
	task.Requests = []Review{{Subject: "plan", Action: "approve", Plan: "new", Reviewer: "reviewer"}}
	c = Project(task)
	if c.Accepted != 3 || c.DecisionsComplete || len(c.Inbox) != 1 {
		t.Fatal(c)
	}
}

func TestInboxTracksCurrentSubmissions(t *testing.T) {
	task := baseline()
	for i := range 2 {
		r := &task.Results[i]
		r.Verdict = ""
		r.ReviewedBy = ""
		task.Requests = append(task.Requests, Review{Subject: "result", Action: "accept", Reviewer: "reviewer", Plan: r.Plan, Result: r.ID, Submission: r.Submission})
	}
	if c := Project(task); len(c.Inbox) != 2 || c.DecisionsComplete {
		t.Fatal(c)
	}
	task.Results[1].Submission = "B2"
	c := Project(task)
	if len(c.Inbox) != 1 || c.Inbox[0].Result != "A" || !slices.Contains(c.Blockers, "invalid_request") {
		t.Fatal(c)
	}
}

func FuzzNonCurrentReview(f *testing.F) {
	f.Add("A", "A1", "p")
	f.Add("A", "old", "p")
	f.Add("", "", "")
	f.Fuzz(func(t *testing.T, result, submission, plan string) {
		task := baseline()
		task.Results[0].Verdict = ""
		task.Requests = []Review{{Subject: "result", Action: "accept", Reviewer: "r", Result: result, Submission: submission, Plan: plan}}
		c := Project(task)
		if c.DecisionsComplete || (len(c.Inbox) == 1) != (result == "A" && submission == "A1" && plan == "p") {
			t.Fatal(c)
		}
	})
}

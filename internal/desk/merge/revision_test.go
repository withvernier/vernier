package merge

import (
	"encoding/json"
	"slices"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestValidateRevFloor(t *testing.T) {
	for _, rev := range []int64{-1, 0, 13} {
		if err := ValidateRevFloor(rev, 12); err != deskkit.Stale {
			t.Fatalf("rev %d: error %v, want stale", rev, err)
		}
	}
	for _, rev := range []int64{1, 12} {
		if err := ValidateRevFloor(rev, 12); err != nil {
			t.Fatalf("rev %d: %v", rev, err)
		}
	}
	if _, err := ParseSnapshot(json.RawMessage(`{"rev":"bad"}`)); err != deskkit.Stale {
		t.Fatalf("malformed projection: error %v, want stale", err)
	}
}

func TestPendingRequestsScopeAndOrder(t *testing.T) {
	snap, err := ParseSnapshot(json.RawMessage(`{"rev":12,"tasks":[
  {"number":1,"updated_rev":7,"repo":"r","branch":"main","state":"merge_due","parts":[
   {"state":"accepted","request":41,"commits":{"r":"a"},"due":["r"]},
   {"state":"accepted","request":41,"commits":{"r":"a"},"due":["r"]},
   {"state":"accepted","request":42,"commits":{"r":"a"},"due":["other"]},
   {"state":"submitted","request":43,"commits":{"r":"a"},"due":["r"]}]},
  {"number":2,"updated_rev":6,"repo":"r","branch":"main","state":"merge_due","parts":[
   {"state":"accepted","request":17,"commits":{"r":"b"},"due":["r"]}]},
  {"number":3,"updated_rev":11,"repo":"r","branch":"other","state":"merge_due","parts":[
   {"state":"accepted","request":44,"commits":{"r":"a"},"due":["r"]}]},
  {"number":4,"updated_rev":11,"repo":"other","branch":"main","state":"merge_due","parts":[
   {"state":"accepted","request":45,"commits":{"other":"a"},"due":["other"]}]},
  {"number":5,"updated_rev":11,"repo":"r","branch":"main","state":"evidence_complete","parts":[
   {"state":"accepted","request":46,"commits":{"r":"a"},"due":["r"]}]}
 ]}`))
	if err != nil {
		t.Fatal(err)
	}
	first := gitcheck.Integration{Repo: "r", Target: "main", Source: "feat/a", Tasks: []string{"VRN-1"}, Commits: []string{"a"}}
	second := gitcheck.Integration{Repo: "r", Target: "main", Source: "feat/b", Tasks: []string{"VRN-2"}, Commits: []string{"b"}}
	ids, err := snap.PendingRequests(7, first, second)
	if err != nil || !slices.Equal(ids, []int64{17, 41}) {
		t.Fatalf("batch got %v, %v", ids, err)
	}
	ids, err = snap.PendingRequests(7, first)
	if err != nil || !slices.Equal(ids, []int64{41}) {
		t.Fatalf("single got %v, %v", ids, err)
	}

	for _, tc := range []struct {
		name  string
		rev   int64
		plans []gitcheck.Integration
	}{
		{"outdated task", 6, []gitcheck.Integration{first}},
		{"future revision", 13, []gitcheck.Integration{first}},
		{"no plans", 7, nil},
		{"missing task", 7, []gitcheck.Integration{{Repo: "r", Target: "main", Tasks: []string{"VRN-9"}, Commits: []string{"a"}}}},
		{"no accepted request", 7, []gitcheck.Integration{{Repo: "r", Target: "main", Tasks: first.Tasks, Commits: []string{"z"}}}},
		{"missing commits in batch", 7, []gitcheck.Integration{first, {Tasks: second.Tasks}}},
		{"missing tasks in batch", 7, []gitcheck.Integration{first, {Commits: second.Commits}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := snap.PendingRequests(tc.rev, tc.plans...); err != deskkit.Stale || len(got) != 0 {
				t.Fatalf("got %v, %v, want no IDs and stale", got, err)
			}
		})
	}

	// A still-pending task can share a commit without being named in the current plan.
	snap.Tasks[4].State = "merge_due"
	if got, err := snap.PendingRequests(7, first); err != deskkit.Stale || len(got) != 0 {
		t.Fatalf("newer task linked by commit: got %v, %v, want stale", got, err)
	}
}

func TestBatchPlansMatchPins(t *testing.T) {
	a := gitcheck.Integration{Repo: "r", Source: "feat/a", Target: "main", TargetHead: "base", SHA: "a", SyncHead: "sync", Commits: []string{"a", "b"}, Tasks: []string{"VRN-1", "VRN-2"}}
	b := gitcheck.Integration{Repo: "r", Source: "feat/b", Target: "main", TargetHead: "base", SHA: "c", Commits: []string{"c"}, Tasks: []string{"VRN-3"}}
	prepared := []gitcheck.Integration{a, b}
	if !BatchPlansMatch([]gitcheck.Integration{b, a}, prepared) {
		t.Fatal("source order changed the result")
	}
	if BatchPlansMatch([]gitcheck.Integration{a}, prepared) {
		t.Fatal("missing source matched")
	}
	for name, change := range map[string]func(*gitcheck.Integration){
		"repo":         func(p *gitcheck.Integration) { p.Repo = "other" },
		"source":       func(p *gitcheck.Integration) { p.Source = "other" },
		"target":       func(p *gitcheck.Integration) { p.Target = "other" },
		"target head":  func(p *gitcheck.Integration) { p.TargetHead = "other" },
		"head":         func(p *gitcheck.Integration) { p.SHA = "other" },
		"sync":         func(p *gitcheck.Integration) { p.SyncHead = "other" },
		"checkout":     func(p *gitcheck.Integration) { p.UpdateCheckout = true },
		"commit order": func(p *gitcheck.Integration) { p.Commits = []string{"b", "a"} },
		"task order":   func(p *gitcheck.Integration) { p.Tasks = []string{"VRN-2", "VRN-1"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := a
			change(&changed)
			if BatchPlansMatch([]gitcheck.Integration{b, changed}, prepared) {
				t.Fatal("changed pin matched")
			}
		})
	}
}

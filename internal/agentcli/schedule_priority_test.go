package agentcli

import (
	"slices"
	"testing"
)

func queueTask(n int64, title, path string) task {
	return task{Number: n, Title: title, Kind: "work", Repo: "project", Branch: "main",
		State: "results_due", Plan: 1, Verdict: "approve",
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{path}}}}
}

func TestSchedulePriorityBeforeAge(t *testing.T) {
	older := queueTask(299, "P1 · Browser", "internal/desk/ui/")
	urgent := queueTask(307, "P0 · Quarantine", "internal/desk/ui/app.js")
	independent := queueTask(326, "P1 · CLI", "cli.go")
	var s state
	s.Data.Tasks = []task{independent, older, urgent}
	for range 2 {
		r := buildSchedule(s, "")
		if len(r.Compatible) != 2 || r.Compatible[0].Task != "VRN-307" || r.Compatible[1].Task != "VRN-326" ||
			len(r.Waiting) != 1 || r.Waiting[0].Task != "VRN-299" {
			t.Fatalf("priority lost or independent work displaced: %+v", r)
		}
		reason := r.Waiting[0].Reasons[0]
		if reason.Owner == nil || reason.Owner.Kind != "compatible_part" || reason.Owner.Task != "VRN-307" {
			t.Fatalf("wrong conflict owner: %+v", reason)
		}
		slices.Reverse(s.Data.Tasks)
	}
}

func TestScheduleDependencyCount(t *testing.T) {
	a := queueTask(1, "P1 · A", "shared")
	b := queueTask(2, "P1 · B", "shared")
	b.Parts = append(b.Parts, part{Key: "R2", State: "missing", Depends: []string{"R1"}})
	c := queueTask(3, "C", "c")
	c.Parts[0].Depends = []string{"VRN-1:R1"}
	d := queueTask(4, "D", "d")
	d.Parts[0].Depends = []string{"VRN-2:R1"}
	var s state
	s.Data.Tasks = []task{a, b, c, d}
	if r := buildSchedule(s, ""); len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-2" {
		t.Fatalf("two direct dependents should win over one: %+v", r)
	}
	s.Data.Tasks[3].Parts[0].Depends = append(d.Parts[0].Depends, "VRN-99")
	if r := buildSchedule(s, ""); len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-1" {
		t.Fatalf("multiple unresolved dependencies should not change tie order: %+v", r)
	}
}

func TestScheduleFinishesTaskWithPendingOverlap(t *testing.T) {
	s, _, _ := pendingFixture(t)
	owner := &s.Data.Tasks[0]
	owner.State = "results_due"
	owner.Parts = append(owner.Parts, part{Key: "R2", State: "missing", Paths: []string{"bundle"}})
	s.Data.Tasks = append(s.Data.Tasks, queueTask(10, "Other", "bundle"))
	s.Data.Tasks[3].Repo = s.Project
	r := buildSchedule(s, "")
	if len(r.Compatible) != 2 || r.Compatible[0].Task != "VRN-216" || r.Compatible[0].Part != "R2" {
		t.Fatalf("expected the last part of the task blocking docs: %+v", r)
	}
	for _, p := range r.Compatible {
		if p.Task == "VRN-197" {
			t.Fatal("unmerged result must still block docs")
		}
	}
}

func TestSchedulePriorityRespectsActiveAndCritical(t *testing.T) {
	a := queueTask(1, "P2 · Active", "dir/")
	a.Runs = []binding{{ID: 7, Plan: 1, Part: "R1", Holder: "alice"}}
	b := queueTask(2, "P0 · Busy", "dir/b")
	c := queueTask(3, "P0 · Critical", "free")
	c.Parts[0].Critical = &criticalRef{Status: "pending", Letter: 8}
	var s state
	s.Data.Tasks = []task{a, b, c, queueTask(4, "P1 · Ready", "free")}
	r := buildSchedule(s, "")
	if len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-4" || len(r.Waiting) != 2 ||
		r.Waiting[0].Reasons[0].Owner == nil || r.Waiting[0].Reasons[0].Owner.Kind != "active_run" ||
		r.Waiting[1].Reasons[0].Code != "critical_l3" {
		t.Fatalf("priority bypassed a gate: %+v", r)
	}
	if busy := buildSchedule(s, "alice"); len(busy.Compatible) != 0 {
		t.Fatalf("busy executor: %+v", busy)
	}
}

func TestScheduleWholeTaskWaitsForFinalPart(t *testing.T) {
	a := queueTask(1, "P1 · A", "shared")
	b := queueTask(2, "A title mentioning P0", "shared")
	c := queueTask(3, "P0 · Dependent", "c")
	c.Parts[0].Depends = []string{"VRN-2"}
	b.Parts = append(b.Parts, part{Key: "R2", State: "review"})
	var s state
	s.Data.Tasks = []task{a, b, c}
	if r := buildSchedule(s, ""); len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-1" {
		t.Fatalf("unfinished review or embedded priority changed order: %+v", r)
	}
	s.Data.Tasks[1].Parts[1].State = "accepted"
	if r := buildSchedule(s, ""); len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-2" {
		t.Fatalf("expected last outstanding part of a task with a dependent: %+v", r)
	}
}

func TestSchedulePriorityTiers(t *testing.T) {
	var s state
	s.Data.Tasks = []task{queueTask(1, "P2 · Low", "a"), queueTask(2, "P01 · No tier", "b"), queueTask(3, "P1 · Normal", "c"), queueTask(4, " P0 · Urgent", "d")}
	var got []string
	for _, p := range buildSchedule(s, "").Compatible {
		got = append(got, p.Task)
	}
	if !slices.Equal(got, []string{"VRN-4", "VRN-2", "VRN-3", "VRN-1"}) {
		t.Fatalf("unexpected order %v", got)
	}
}

func TestSchedulePriorityParserNormalization(t *testing.T) {
	cases := []struct {
		title string
		want  int
	}{
		{"[P0] Urgent bug", 0},
		{"P0: Critical fix", 0},
		{"P0 · Blocker", 0},
		{"-P1- Standard", 1},
		{"[P2]: Minor cleanup", 2},
		{"P3 · Backlog", 3},
		{"[P3] Nice to have", 3},
		{"Unlabelled task", 1},
		{"A title mentioning P0", 1},
	}
	for _, tc := range cases {
		if got := schedulePriority(tc.title); got != tc.want {
			t.Errorf("schedulePriority(%q) = %d, want %d", tc.title, got, tc.want)
		}
	}
}

func TestScheduleMWISThreeNarrowBeatOneWide(t *testing.T) {
	// Even though the wide task has a lower task number (VRN-100), 3 non-overlapping narrow
	// P1 tasks have total weight 3*105 = 315 > 105 and MUST win over the wide P1 task.
	wide := queueTask(100, "P1 · Wide refactor", "internal/desk/")
	n1 := queueTask(101, "P1 · Narrow A", "internal/desk/a.go")
	n2 := queueTask(102, "P1 · Narrow B", "internal/desk/b.go")
	n3 := queueTask(103, "P1 · Narrow C", "internal/desk/c.go")
	var s state
	s.Data.Rev = 500
	s.Data.Tasks = []task{wide, n1, n2, n3}

	r := buildSchedule(s, "")
	var got []string
	for _, p := range r.Compatible {
		got = append(got, p.Task)
	}
	if !slices.Equal(got, []string{"VRN-101", "VRN-102", "VRN-103"}) {
		t.Fatalf("expected 3 narrow tasks to beat 1 wide task, got compatible=%v waiting=%+v", got, r.Waiting)
	}
	if len(r.Waiting) != 1 || r.Waiting[0].Task != "VRN-100" {
		t.Fatalf("expected wide VRN-100 waiting, got %+v", r.Waiting)
	}
	if r.Waiting[0].Unblock == nil || r.Waiting[0].Unblock.Action != "narrow_scope" {
		t.Fatalf("expected narrow_scope structured unblock hint for wide VRN-100, got %+v", r.Waiting[0].Unblock)
	}

	// However, a P0 wide task (weight 1005) MUST still beat 3 P1 narrow tasks (3*105 = 315).
	s.Data.Tasks[0].Title = "[P0] Urgent wide security fix"
	rP0 := buildSchedule(s, "")
	if len(rP0.Compatible) != 1 || rP0.Compatible[0].Task != "VRN-100" {
		t.Fatalf("expected P0 wide task to beat 3 P1 narrow tasks, got compatible=%+v", rP0.Compatible)
	}
	if len(rP0.Waiting) != 3 {
		t.Fatalf("expected 3 P1 narrow tasks waiting behind P0, got %+v", rP0.Waiting)
	}
}

func TestScheduleMWISLargeComponentGreedyFallback(t *testing.T) {
	// Build a star conflict graph with 1 wide hub + 27 narrow leaves (28 nodes > 24 exact limit).
	var s state
	s.Data.Tasks = append(s.Data.Tasks, queueTask(1, "P1 · Wide hub", "pkg/"))
	for i := int64(2); i <= 28; i++ {
		s.Data.Tasks = append(s.Data.Tasks, queueTask(i, "P1 · Leaf", "pkg/f"+string(rune('a'+(i%26)))+string(rune('0'+(i/26)))+".go"))
	}
	r := buildSchedule(s, "")
	if len(r.Compatible) != 27 {
		t.Fatalf("expected greedy MWIS fallback to pick all 27 narrow leaves, got %d compatible", len(r.Compatible))
	}
	if len(r.Waiting) != 1 || r.Waiting[0].Task != "VRN-1" {
		t.Fatalf("expected hub VRN-1 waiting, got %+v", r.Waiting)
	}
}

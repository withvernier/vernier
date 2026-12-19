package schedule

import (
	"slices"
	"testing"
)

func TestPriorityAndTierWeight(t *testing.T) {
	t.Parallel()

	priorityCases := []struct {
		title string
		want  int
	}{
		{"P0 · critical outage", 0},
		{"p0: lowercase", 0},
		{"[P1] standard work", 1},
		{"-P2- normal", 2},
		{"P3· minor cleanup", 3},
		{"No priority prefix", 1},
		{"later P0 token is ignored", 1},
		{"   ", 1},
		{"", 1},
	}
	for _, tc := range priorityCases {
		if got := Priority(tc.title); got != tc.want {
			t.Errorf("Priority(%q) = %d, want %d", tc.title, got, tc.want)
		}
	}

	weightCases := []struct {
		prio int
		want int
	}{
		{0, 1000},
		{1, 100},
		{2, 10},
		{3, 1},
		{-1, 100},
		{99, 100},
	}
	for _, tc := range weightCases {
		if got := TierWeight(tc.prio); got != tc.want {
			t.Errorf("TierWeight(%d) = %d, want %d", tc.prio, got, tc.want)
		}
	}
}

func TestDemandCountsDirectWaiters(t *testing.T) {
	t.Parallel()

	byKey := map[string]Task{
		"VRN-1": {
			Number: 1, State: "results_due",
			Parts: []PartSpec{
				{Key: "R1", State: "accepted"},
				{Key: "R2", State: "missing"},
			},
		},
		"VRN-2": {
			Number: 2, State: "results_due",
			Parts: []PartSpec{
				{Key: "R1", State: "missing"},
				{Key: "R2", State: "missing"},
			},
		},
		"VRN-3": {
			Number: 3, State: "evidence_complete",
			Parts: []PartSpec{{Key: "R1", State: "missing"}},
		},
		"VRN-4": {
			Number: 4, State: "results_due",
			Parts: []PartSpec{{Key: "R1", State: "accepted"}},
		},
	}

	waiting := []Waiting{
		{Task: "VRN-10", Part: "R2", Reasons: []Reason{{Code: "dependency", Depends: []string{"R1"}}}},
		{Task: "VRN-11", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-10:R1"}}}},
		{Task: "VRN-12", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-1"}}}},
		{Task: "VRN-13", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-2"}}}},
		{Task: "VRN-14", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-3"}}}},
		{Task: "VRN-15", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-4"}}}},
		{Task: "VRN-16", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"R1", "R2"}}}},
		{Task: "VRN-17", Part: "R1", Reasons: []Reason{
			{Code: "pending_result", Status: "accepted", Owner: &Owner{Task: "VRN-1", Part: "R1"}},
		}},
		{Task: "VRN-18", Part: "R1", Reasons: []Reason{
			{Code: "pending_result", Status: "review", Owner: &Owner{Task: "VRN-1", Part: "R1"}},
		}},
		{Task: "VRN-19", Part: "R1", Reasons: []Reason{{Code: "path_conflict"}}},
		{Task: "VRN-20", Part: "R1", Reasons: []Reason{
			{Code: "dependency", Depends: []string{"VRN-10:R1"}},
			{Code: "critical_l3"},
		}},
	}

	got := Demand(waiting, byKey)
	if got["VRN-10:R1"] != 2 {
		t.Fatalf("expected VRN-10:R1 demand=2, got %v", got)
	}
	if got["VRN-1:R2"] != 2 {
		t.Fatalf("expected VRN-1:R2 demand=2 (task dep + accepted pending_result), got %v", got)
	}
	if len(got) != 2 {
		t.Fatalf("expected only 2 demand entries, got %v", got)
	}
}

func TestBuildConflictGraph(t *testing.T) {
	t.Parallel()

	ready := []Part{
		{Task: "VRN-1", Part: "R1", Repo: "r1", Paths: []string{"pkg/"}},
		{Task: "VRN-2", Part: "R1", Repo: "r1", Paths: []string{"pkg/a.go"}},
		{Task: "VRN-3", Part: "R1", Repo: "r2", Paths: []string{"pkg/a.go"}},
		{Task: "VRN-4", Part: "R1", Repo: "r1", Paths: []string{"cmd/main.go"}},
		{Task: "VRN-5", Part: "R1", Repo: "", Paths: []string{"pkg/a.go"}},
		{Task: "VRN-6", Part: "R1", Repo: "r1", Paths: nil},
	}

	adj := BuildConflictGraph(ready)
	if !slices.Equal(adj[0], []int{1}) || !slices.Equal(adj[1], []int{0}) {
		t.Fatalf("expected symmetric conflict edge between 0 and 1, got %v", adj)
	}
	for _, i := range []int{2, 3, 4, 5} {
		if len(adj[i]) != 0 {
			t.Fatalf("expected node %d to have no edges, got %v", i, adj[i])
		}
	}
}

func TestMaskLexBetter(t *testing.T) {
	t.Parallel()

	if maskLexBetter(0b101, 0b101) {
		t.Fatal("equal masks must not be better")
	}
	if !maskLexBetter(0b001, 0b010) {
		t.Fatal("mask containing bit 0 must beat mask starting at bit 1")
	}
	if maskLexBetter(0b110, 0b001) {
		t.Fatal("mask missing bit 0 must lose to mask containing bit 0")
	}
	if !maskLexBetter(0b101, 0b100) {
		t.Fatal("mask with extra lower bit must win")
	}
}

func TestSolveMWISExactCases(t *testing.T) {
	t.Parallel()

	if got := SolveMWIS(nil, nil); len(got) != 0 {
		t.Fatalf("expected empty result for empty graph, got %v", got)
	}

	t.Run("isolated and disconnected components", func(t *testing.T) {
		t.Parallel()
		weights := []int{10, 100, 100, 50, 60}
		adj := [][]int{
			nil,
			{2},
			{1},
			{4},
			{3},
		}
		got := SolveMWIS(weights, adj)
		want := []bool{true, true, false, false, true}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("P0 center beats two P1 leaves", func(t *testing.T) {
		t.Parallel()
		weights := []int{1000, 100, 100}
		adj := [][]int{{1, 2}, {0}, {0}}
		got := SolveMWIS(weights, adj)
		want := []bool{true, false, false}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("equal-weight path tie-breaks lexicographically", func(t *testing.T) {
		t.Parallel()
		// 4-node path: {0,2}, {0,3}, {1,3} all have weight 20; {0,2} is lex-best.
		weights := []int{10, 10, 10, 10}
		adj := [][]int{{1}, {0, 2}, {1, 3}, {2}}
		got := SolveMWIS(weights, adj)
		want := []bool{true, false, true, false}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("cycle pruning finds exact optimum", func(t *testing.T) {
		t.Parallel()
		// 5-cycle: max weight is {1, 4} = 90 + 80 = 170.
		weights := []int{50, 90, 40, 60, 80}
		adj := [][]int{{1, 4}, {0, 2}, {1, 3}, {2, 4}, {3, 0}}
		got := SolveMWIS(weights, adj)
		want := []bool{false, true, false, false, true}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}

func TestSolveMWISGreedyFallbackAboveExactLimit(t *testing.T) {
	t.Parallel()

	n := mwisExactLimit + 4 // 28-node connected path triggers mwisGreedy
	weights := make([]int, n)
	adj := make([][]int, n)
	for i := range n {
		weights[i] = 10
		if i%2 == 0 {
			weights[i] = 100
		}
		if i > 0 {
			adj[i] = append(adj[i], i-1)
			adj[i-1] = append(adj[i-1], i)
		}
	}

	got := SolveMWIS(weights, adj)
	selectedCount := 0
	for i := range n {
		if !got[i] {
			continue
		}
		selectedCount++
		for _, v := range adj[i] {
			if got[v] {
				t.Fatalf("invalid independent set: adjacent nodes %d and %d both selected", i, v)
			}
		}
	}
	if selectedCount != n/2 {
		t.Fatalf("expected %d even-indexed heavy nodes selected, got %d (%v)", n/2, selectedCount, got)
	}
	for i := 0; i < n; i += 2 {
		if !got[i] {
			t.Fatalf("expected heavy node %d to be selected", i)
		}
	}
}

func TestSelectPartsOrderingDemandFinalBonusAndWaiting(t *testing.T) {
	t.Parallel()

	t.Run("single compatible part is untouched", func(t *testing.T) {
		t.Parallel()
		rep := Report{Compatible: []Part{{Task: "VRN-1", Part: "R1"}}}
		SelectParts(Snapshot{Rev: 1}, &rep, map[string]Task{})
		if len(rep.Compatible) != 1 || len(rep.Waiting) != 0 {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("demand and final bonus break conflicts deterministically", func(t *testing.T) {
		t.Parallel()
		byKey := map[string]Task{
			"VRN-1": {
				Number: 1, Title: "P1 · multi-part", State: "results_due", Verdict: "approve", Repo: "r",
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"shared.go"}},
					{Key: "R2", State: "missing", Paths: []string{"other.go"}},
				},
			},
			"VRN-2": {
				Number: 2, Title: "P1 · final-part", State: "results_due", Verdict: "approve", Repo: "r",
				Parts: []PartSpec{
					{Key: "R1", State: "accepted", Paths: []string{"done.go"}},
					{Key: "R2", State: "missing", Paths: []string{"shared.go"}},
				},
			},
			"VRN-3": {
				Number: 3, Title: "P1 · demanded", State: "results_due", Verdict: "approve", Repo: "r",
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"shared.go"}},
					{Key: "R2", State: "missing", Paths: []string{"x.go"}},
				},
			},
		}
		rep := Report{
			Compatible: []Part{
				{Task: "VRN-1", Title: "P1 · multi-part", Part: "R1", Repo: "r", Paths: []string{"shared.go"}},
				{Task: "VRN-2", Title: "P1 · final-part", Part: "R2", Repo: "r", Paths: []string{"shared.go"}},
				{Task: "VRN-3", Title: "P1 · demanded", Part: "R1", Repo: "r", Paths: []string{"shared.go"}},
			},
			Waiting: []Waiting{
				{Task: "VRN-4", Part: "R1", Reasons: []Reason{{Code: "dependency", Depends: []string{"VRN-3:R1"}}}},
			},
		}
		SelectParts(Snapshot{Rev: 5}, &rep, byKey)
		if len(rep.Compatible) != 1 || rep.Compatible[0].Task != "VRN-3" {
			t.Fatalf("expected demanded VRN-3:R1 to win (weight 120 vs 105 vs 100), got %+v", rep.Compatible)
		}
		// 1 pre-existing waiter + 2 displaced candidates
		if len(rep.Waiting) != 3 {
			t.Fatalf("expected 3 waiting entries, got %+v", rep.Waiting)
		}
		for _, w := range rep.Waiting[1:] {
			if len(w.Reasons) != 1 || w.Reasons[0].Code != "path_conflict" || w.Reasons[0].Owner == nil || w.Reasons[0].Owner.Kind != "compatible_part" {
				t.Fatalf("unexpected conflict reason on %s: %+v", w.Task, w.Reasons)
			}
			if w.Unblock == nil || w.Unblock.Action != "narrow_scope" || w.UnblockHint == "" {
				t.Fatalf("expected structured unblock on %s, got %+v", w.Task, w)
			}
		}
	})

	t.Run("final bonus beats non-final when demand is equal", func(t *testing.T) {
		t.Parallel()
		byKey := map[string]Task{
			"VRN-1": {
				Number: 1, Title: "P1 · two left", State: "results_due", Verdict: "approve", Repo: "r",
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"a.go"}},
					{Key: "R2", State: "missing", Paths: []string{"b.go"}},
				},
			},
			"VRN-2": {
				Number: 2, Title: "P1 · one left", State: "results_due", Verdict: "approve", Repo: "r",
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"a.go"}},
				},
			},
		}
		rep := Report{
			Compatible: []Part{
				{Task: "VRN-1", Title: "P1 · two left", Part: "R1", Repo: "r", Paths: []string{"a.go"}},
				{Task: "VRN-2", Title: "P1 · one left", Part: "R1", Repo: "r", Paths: []string{"a.go"}},
			},
		}
		SelectParts(Snapshot{Rev: 2}, &rep, byKey)
		if len(rep.Compatible) != 1 || rep.Compatible[0].Task != "VRN-2" {
			t.Fatalf("expected final part VRN-2 (weight 105) to beat VRN-1 (weight 100), got %+v", rep.Compatible)
		}
	})

	t.Run("deterministic sort order across priority, task number, part order, and key", func(t *testing.T) {
		t.Parallel()
		byKey := map[string]Task{
			"VRN-1": {Number: 1},
			"VRN-2": {Number: 2},
		}
		parts := []Part{
			{Task: "VRN-2", Title: "P2 · low", Part: "R1", Repo: "r", Paths: []string{"p1.go"}},
			{Task: "VRN-1", Title: "P1 · mid", Part: "RB", Repo: "r", Paths: []string{"p2.go"}},
			{Task: "VRN-1", Title: "P1 · mid", Part: "RA", Repo: "r", Paths: []string{"p3.go"}},
			{Task: "VRN-1", Title: "P1 · mid", Part: "R2", Repo: "r", Paths: []string{"p4.go"}},
			{Task: "VRN-1", Title: "P1 · mid", Part: "R1", Repo: "r", Paths: []string{"p5.go"}},
			{Task: "VRN-2", Title: "P0 · top", Part: "R1", Repo: "r", Paths: []string{"p6.go"}},
		}
		rep := Report{Compatible: parts}
		SelectParts(Snapshot{Rev: 1}, &rep, byKey)
		gotKeys := make([]string, len(rep.Compatible))
		for i, p := range rep.Compatible {
			gotKeys[i] = p.Task + ":" + p.Part
		}
		wantKeys := []string{"VRN-2:R1", "VRN-1:R1", "VRN-1:R2", "VRN-1:RA", "VRN-1:RB", "VRN-2:R1"}
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("got order %v, want %v", gotKeys, wantKeys)
		}
	})
}

func TestExplicitPrioritySelectsOnlyCompatibleParts(t *testing.T) {
	tasks := []Task{
		{Number: 1, Title: "P0 · legacy", State: "results_due", Verdict: "approve"},
		{Number: 2, Title: "P3 · override", Priority: "P0", State: "results_due", Verdict: "approve"},
		{Number: 3, Title: "P1 · independent", State: "results_due", Verdict: "approve"},
	}
	tasks[0].Priority = "P3"
	for i := range tasks {
		tasks[i].Repo = "r1"
		path := "shared.go"
		if i == 2 {
			path = "other.go"
		}
		tasks[i].Parts = []PartSpec{{Key: "R1", State: "missing", Paths: []string{path}}}
	}
	report := Build(t.Context(), Snapshot{Tasks: tasks}, "", Options{})
	if report.Failure != nil || len(report.Compatible) != 2 || report.Compatible[0].Task != "VRN-2" || report.Compatible[1].Task != "VRN-3" {
		t.Fatalf("unexpected compatible parts: %+v", report)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-1" {
		t.Fatalf("path conflict admission changed: %+v", report.Waiting)
	}
}

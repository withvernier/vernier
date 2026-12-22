package schedule

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func naiveConflictGraph(ready []Part, derived func(string) []string) [][]int {
	n := len(ready)
	adj := make([][]int, n)
	for i := range n {
		if ready[i].Repo == "" || len(ready[i].Paths) == 0 {
			continue
		}
		for j := i + 1; j < n; j++ {
			if ready[j].Repo != ready[i].Repo || len(ready[j].Paths) == 0 {
				continue
			}
			if len(NonDerivedOverlappingPaths(ready[i].Paths, ready[j].Paths, derived(ready[i].Repo))) > 0 {
				adj[i] = append(adj[i], j)
				adj[j] = append(adj[j], i)
			}
		}
	}
	return adj
}

func naiveCandidateConflicts(p Part, compatible []Part, derived []string) []Reason {
	var reasons []Reason
	if p.Repo == "" || len(p.Paths) == 0 {
		return nil
	}
	for _, sel := range compatible {
		if sel.Repo != p.Repo || len(sel.Paths) == 0 {
			continue
		}
		if overlap := NonDerivedOverlappingPaths(p.Paths, sel.Paths, derived); len(overlap) > 0 {
			reasons = append(reasons, Reason{
				Code:    "path_conflict",
				Message: fmt.Sprintf("общий путь %s с предложенной частью %s %s (ещё не запущена)", strings.Join(overlap, ", "), sel.Task, sel.Part),
				Paths:   overlap,
				Owner: &Owner{
					Kind: "compatible_part",
					Task: sel.Task,
					Part: sel.Part,
				},
			})
		}
	}
	return reasons
}

func TestOverlapPreparedDetailsEquivalence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a, b []string
	}{
		{
			name: "empty and nil scopes",
			a:    nil,
			b:    []string{"pkg/a.go"},
		},
		{
			name: "both empty",
			a:    []string{},
			b:    []string{},
		},
		{
			name: "empty string entries",
			a:    []string{""},
			b:    []string{""},
		},
		{
			name: "exact match and duplicates",
			a:    []string{"pkg/a.go", "pkg/a.go", "pkg/b.go"},
			b:    []string{"pkg/b.go", "pkg/a.go"},
		},
		{
			name: "ascii case folding",
			a:    []string{"SRC/Pkg/File.go", "reports/csv"},
			b:    []string{"src/pkg/file.go", "REPORTS/CSV"},
		},
		{
			name: "unicode NFC vs NFD and case folding",
			a:    []string{"отчёты/", "café/main.go", "Straße/run.go"},
			b:    []string{"ОТЧЕ\u0308ТЫ/csv", "CAFE\u0301/MAIN.GO", "STRASSE/RUN.GO"},
		},
		{
			name: "directory covers file and nested dir",
			a:    []string{"dir/", "a/b/"},
			b:    []string{"dir/file.go", "dir/sub/", "dir-old/file.go", "a/b/c/d.go"},
		},
		{
			name: "directory collides with same-name file",
			a:    []string{"reports/csv/", "reports/csv"},
			b:    []string{"REPORTS/CSV", "reports/csv/one.csv"},
		},
		{
			name: "disjoint siblings",
			a:    []string{"reports/csv/", "a/b"},
			b:    []string{"reports/csv-old/x.csv", "a/bc"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pa := gitcheck.PrepareScope(tc.a)
			pb := gitcheck.PrepareScope(tc.b)

			gotDetails := gitcheck.OverlapPreparedDetails(pa, pb)
			wantDetails := gitcheck.OverlapDetails(tc.a, tc.b)
			if !slices.Equal(gotDetails, wantDetails) {
				t.Fatalf("OverlapPreparedDetails(a, b) = %+v, want %+v", gotDetails, wantDetails)
			}

			gotRev := gitcheck.OverlapPreparedDetails(pb, pa)
			wantRev := gitcheck.OverlapDetails(tc.b, tc.a)
			if !slices.Equal(gotRev, wantRev) {
				t.Fatalf("OverlapPreparedDetails(b, a) = %+v, want %+v", gotRev, wantRev)
			}

			gotPaths := gitcheck.OverlappingPreparedPaths(pa, pb)
			wantPaths := gitcheck.OverlappingPaths(tc.a, tc.b)
			if !slices.Equal(gotPaths, wantPaths) {
				t.Fatalf("OverlappingPreparedPaths(a, b) = %q, want %q", gotPaths, wantPaths)
			}
		})
	}
}

func TestConflictGraphEquivalenceWithDerivedUnicodeCaseAndDirs(t *testing.T) {
	t.Parallel()

	ready := []Part{
		{Task: "VRN-1", Part: "R1", Repo: "r1", Paths: []string{"dir/", "gen/proto/orders.pb.go"}},
		{Task: "VRN-2", Part: "R1", Repo: "r1", Paths: []string{"DIR/file.go", "gen/proto/orders.pb.go"}},
		{Task: "VRN-3", Part: "R1", Repo: "r1", Paths: []string{"dir-old/file.go", "gen/proto/orders.pb.go"}},
		{Task: "VRN-4", Part: "R1", Repo: "r1", Paths: []string{"отчёты/"}},
		{Task: "VRN-5", Part: "R1", Repo: "r1", Paths: []string{"ОТЧЕ\u0308ТЫ/csv", "отчёты/a.csv"}},
		{Task: "VRN-6", Part: "R1", Repo: "r1", Paths: []string{"internal/desk/"}},
		{Task: "VRN-7", Part: "R1", Repo: "r1", Paths: []string{"internal/desk/dbgen/q.go"}},
		{Task: "VRN-8", Part: "R1", Repo: "r1", Paths: []string{"INTERNAL/DESK/DBGEN/q.go"}},
		{Task: "VRN-9", Part: "R1", Repo: "r1", Paths: []string{"INTERNAL/DESK/"}},
		{Task: "VRN-10", Part: "R1", Repo: "r1", Paths: []string{"reports/csv/"}},
		{Task: "VRN-11", Part: "R1", Repo: "r1", Paths: []string{"reports/csv"}},
		{Task: "VRN-12", Part: "R1", Repo: "r1", Paths: []string{"gen/proto/orders.pb.go", "pkg/a.go"}},
		{Task: "VRN-13", Part: "R1", Repo: "r1", Paths: []string{"gen/proto/orders.pb.go", "pkg/b.go"}},
		{Task: "VRN-14", Part: "R1", Repo: "r1", Paths: []string{"dir/sub/deep.go", "dir/file.go"}},
		{Task: "VRN-15", Part: "R1", Repo: "r2", Paths: []string{"dir/file.go", "gen/proto/orders.pb.go"}},
		{Task: "VRN-16", Part: "R1", Repo: "r2", Paths: []string{"dir/file.go"}},
		{Task: "VRN-17", Part: "R1", Repo: "", Paths: []string{"dir/file.go"}},
		{Task: "VRN-18", Part: "R1", Repo: "r1", Paths: nil},
		{Task: "VRN-19", Part: "R1", Repo: "r1", Paths: []string{""}},
		{Task: "VRN-20", Part: "R1", Repo: "r1", Paths: []string{""}},
	}

	derivedByRepo := map[string][]string{
		"r1": {"gen/proto/", "internal/desk/dbgen/q.go"},
		"r2": nil,
	}
	derivedFn := func(repo string) []string { return derivedByRepo[repo] }

	gotAdj := buildConflictGraph(ready, derivedFn)
	wantAdj := naiveConflictGraph(ready, derivedFn)

	if len(gotAdj) != len(wantAdj) {
		t.Fatalf("adj length = %d, want %d", len(gotAdj), len(wantAdj))
	}
	for i := range wantAdj {
		if !slices.Equal(gotAdj[i], wantAdj[i]) {
			t.Errorf("adj[%d] (%s) = %v, want %v", i, ready[i].Task, gotAdj[i], wantAdj[i])
		}
	}

	// Verify derived exclusion actually prevented pure-derived conflict (VRN-12 vs VRN-13)
	// while preserving case-alias derived conflicts (VRN-6 vs VRN-8, VRN-7 vs VRN-9).
	if slices.Contains(gotAdj[11], 12) {
		t.Fatalf("VRN-12 and VRN-13 share only derived path and must not conflict: %v", gotAdj[11])
	}
	if !slices.Contains(gotAdj[5], 7) {
		t.Fatalf("VRN-6 and VRN-8 case-mismatch on derived path must conflict: %v", gotAdj[5])
	}
	if !slices.Contains(gotAdj[6], 8) {
		t.Fatalf("VRN-7 and VRN-9 case-mismatch dir on derived path must conflict: %v", gotAdj[6])
	}
	if slices.Contains(gotAdj[5], 6) {
		t.Fatalf("VRN-6 and VRN-7 literal derived file under literal dir must not conflict: %v", gotAdj[5])
	}

	// Verify candidateConflicts matches naiveCandidateConflicts in exact order and reasons.
	state := buildConflictGraphState(ready, derivedFn)
	weights := make([]int, len(ready))
	for i := range weights {
		weights[i] = 100
	}
	selected := SolveMWIS(weights, state.adj)
	var compatible []Part
	for i, p := range ready {
		if selected[i] {
			compatible = append(compatible, p)
		}
	}
	for i, p := range ready {
		if selected[i] {
			continue
		}
		gotReasons := state.candidateConflicts(i, ready, selected)
		wantReasons := naiveCandidateConflicts(p, compatible, derivedFn(p.Repo))
		if len(gotReasons) != len(wantReasons) {
			t.Fatalf("node %d (%s) reasons count = %d, want %d\ngot:  %+v\nwant: %+v", i, p.Task, len(gotReasons), len(wantReasons), gotReasons, wantReasons)
		}
		for k := range wantReasons {
			if gotReasons[k].Code != wantReasons[k].Code ||
				gotReasons[k].Message != wantReasons[k].Message ||
				!slices.Equal(gotReasons[k].Paths, wantReasons[k].Paths) ||
				*gotReasons[k].Owner != *wantReasons[k].Owner {
				t.Errorf("node %d (%s) reason[%d] = %+v, want %+v", i, p.Task, k, gotReasons[k], wantReasons[k])
			}
		}
	}
}

func TestBuildWaitingReasonsPreservedAcrossCaseUnicodeDirsAndDerived(t *testing.T) {
	t.Parallel()

	s := Snapshot{
		Tasks: []Task{
			{
				Number: 1, Title: "P0 · dir owner", Repo: "r1", Branch: "main", State: "results_due", Verdict: "approve",
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"отчёты/", "gen/out.go"}}},
			},
			{
				Number: 2, Title: "P1 · nfd conflict", Repo: "r1", Branch: "main", State: "results_due", Verdict: "approve",
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"ОТЧЕ\u0308ТЫ/csv", "gen/out.go"}}},
			},
			{
				Number: 3, Title: "P1 · derived only", Repo: "r1", Branch: "main", State: "results_due", Verdict: "approve",
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"gen/out.go", "pkg/free.go"}}},
			},
		},
	}

	report := Build(t.Context(), s, "", Options{DerivedPaths: []string{"gen/out.go"}})
	if report.Failure != nil {
		t.Fatalf("Build failure: %v", report.Failure)
	}
	if len(report.Compatible) != 2 || report.Compatible[0].Task != "VRN-1" || report.Compatible[1].Task != "VRN-3" {
		t.Fatalf("unexpected compatible: %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-2" {
		t.Fatalf("unexpected waiting: %+v", report.Waiting)
	}
	reasons := report.Waiting[0].Reasons
	if len(reasons) != 1 || reasons[0].Code != "path_conflict" || !slices.Equal(reasons[0].Paths, []string{"ОТЧЕ\u0308ТЫ/csv"}) {
		t.Fatalf("unexpected waiting reasons: %+v", reasons)
	}
	if reasons[0].Owner == nil || reasons[0].Owner.Task != "VRN-1" || reasons[0].Owner.Part != "R1" {
		t.Fatalf("unexpected conflict owner: %+v", reasons[0].Owner)
	}
}

func makeIndependentSingleRepoSnapshot(n int) Snapshot {
	s := Snapshot{Tasks: make([]Task, 0, n)}
	for i := range n {
		s.Tasks = append(s.Tasks, Task{
			Number:  int64(i + 1),
			Plan:    1,
			Repo:    "r",
			Branch:  "main",
			State:   "results_due",
			Verdict: "approve",
			Parts: []PartSpec{{
				Key:   "R1",
				State: "missing",
				Paths: []string{fmt.Sprintf("src/pkg%d/add.go", i)},
			}},
		})
	}
	return s
}

func TestBuildIndependentSingleRepoAllocations(t *testing.T) {
	ctx := t.Context()

	for _, tc := range []struct {
		n          int
		maxBytesOp int64
	}{
		{n: 256, maxBytesOp: 4 << 20},
		{n: 1024, maxBytesOp: 16 << 20}, // Baseline was ~337 MB/op (>20x reduction required).
	} {
		t.Run(fmt.Sprintf("n=%d", tc.n), func(t *testing.T) {
			snap := makeIndependentSingleRepoSnapshot(tc.n)
			res := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					rep := Build(ctx, snap, "", Options{})
					if rep.Failure != nil || len(rep.Compatible) != tc.n || len(rep.Waiting) != 0 {
						b.Fatalf("unexpected build result: err=%v compatible=%d waiting=%d", rep.Failure, len(rep.Compatible), len(rep.Waiting))
					}
				}
			})
			bytesPerOp := res.AllocedBytesPerOp()
			if bytesPerOp > tc.maxBytesOp {
				t.Fatalf("Build(%d independent parts) allocated %d B/op (%.2f MB), want <= %d B/op (%.2f MB)",
					tc.n, bytesPerOp, float64(bytesPerOp)/(1<<20), tc.maxBytesOp, float64(tc.maxBytesOp)/(1<<20))
			}
		})
	}
}

func BenchmarkBuildIndependentSingleRepo(b *testing.B) {
	ctx := b.Context()
	for _, n := range []int{256, 1024} {
		b.Run(fmt.Sprintf("%04d", n), func(b *testing.B) {
			snap := makeIndependentSingleRepoSnapshot(n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rep := Build(ctx, snap, "", Options{})
				if rep.Failure != nil || len(rep.Compatible) != n || len(rep.Waiting) != 0 {
					b.Fatal(rep.Failure, len(rep.Compatible), len(rep.Waiting))
				}
			}
		})
	}
}

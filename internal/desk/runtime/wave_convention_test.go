package runtime

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func TestBuildSharedConventionBlockDeterministicAndOrderIndependent(t *testing.T) {
	specA := WaveConventionSpec{
		Task:             "VRN-806",
		Part:             "R1",
		ParentScope:      []string{"internal/desk/transaction/", "internal/desk/runtime/"},
		SharedBoundaries: []string{"web/openapi.json (read-only)", "internal/desk/runtime/api_wave.go (read-only)"},
		Workers: []WaveWorkerSpec{
			{
				Holder:       "worker-b",
				Root:         "/wt/b",
				Branch:       "wave/b",
				AllowedPaths: []string{"internal/desk/transaction/wave_test.go", "internal/desk/transaction/wave.go"},
			},
			{
				Holder:       "worker-a",
				Root:         "/wt/a",
				Branch:       "wave/a",
				AllowedPaths: []string{"internal/desk/runtime/wave_convention.go", "internal/desk/runtime/wave.go", "internal/desk/runtime/wave.go"},
			},
			{
				Holder:       "spoke-ro",
				Root:         "/wt/ro",
				Branch:       "wave/ro",
				Role:         "quarantine_spoke",
				AllowedPaths: nil,
			},
		},
	}

	specB := WaveConventionSpec{
		Task:             " VRN-806 ",
		Part:             " R1 ",
		ParentScope:      []string{"./internal/desk/runtime/", "internal/desk/transaction/", "internal/desk/runtime/"},
		SharedBoundaries: []string{"internal/desk/runtime/api_wave.go (read-only)", "web/openapi.json (read-only)"},
		Workers: []WaveWorkerSpec{
			specA.Workers[2],
			{
				Holder:       " worker-a ",
				Root:         "/wt/a",
				Branch:       "wave/a",
				AllowedPaths: []string{"./internal/desk/runtime/wave.go", "internal/desk/runtime/wave_convention.go"},
			},
			{
				Holder:       "worker-b",
				Root:         "/wt/b",
				Branch:       "wave/b",
				AllowedPaths: []string{"internal/desk/transaction/wave.go", "internal/desk/transaction/wave_test.go"},
			},
		},
	}

	first := BuildSharedConventionBlock(specA)
	second := BuildSharedConventionBlock(specA)
	reordered := BuildSharedConventionBlock(specB)

	if first != second {
		t.Fatalf("BuildSharedConventionBlock not deterministic across repeated calls:\n---1---\n%s\n---2---\n%s", first, second)
	}
	if first != reordered {
		t.Fatalf("BuildSharedConventionBlock differs for reordered inputs:\n---A---\n%s\n---B---\n%s", first, reordered)
	}

	for _, want := range []string{
		"## Wave Shared Convention Block",
		"- Task: VRN-806",
		"- Part: R1",
		"- Workers: 3",
		"| Worker | Role | Branch | Worktree | Allowed Paths |",
		"| spoke-ro | quarantine_spoke | wave/ro | /wt/ro | (read-only) |",
		"| worker-a | wave_worker | wave/a | /wt/a | internal/desk/runtime/wave.go, internal/desk/runtime/wave_convention.go |",
		"| worker-b | wave_worker | wave/b | /wt/b | internal/desk/transaction/wave.go, internal/desk/transaction/wave_test.go |",
		"Parent write scope (ADR-0011 monotonic narrowing ceiling): internal/desk/runtime/, internal/desk/transaction/",
		"Shared read-only contracts and boundaries: internal/desk/runtime/api_wave.go (read-only); web/openapi.json (read-only)",
		"Read-only quarantine spokes (no file writes): spoke-ro",
		"No cross-worker path intrusion",
		"dedicated sequential step",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("convention block missing %q:\n%s", want, first)
		}
	}
}

func TestDiagnoseWaveParallelismOverlaps(t *testing.T) {
	tests := []struct {
		name     string
		left     []string
		right    []string
		wantKind WaveOverlapKind
	}{
		{"exact file overlap", []string{"internal/a/foo.go"}, []string{"internal/a/foo.go"}, WaveOverlapExact},
		{"case-insensitive alias exact overlap", []string{"internal/a/Foo.go"}, []string{"internal/a/foo.go"}, WaveOverlapExact},
		{"nested directory and file overlap", []string{"internal/a/"}, []string{"internal/a/sub/foo.go"}, WaveOverlapNested},
		{"nested directory and subdirectory overlap", []string{"internal/a/sub/"}, []string{"internal/a/"}, WaveOverlapNested},
		{"glob matches concrete file", []string{"internal/a/*.go"}, []string{"internal/a/foo.go"}, WaveOverlapGlob},
		{"recursive glob matches nested file", []string{"internal/a/**/*.go"}, []string{"internal/a/sub/deep/foo.go"}, WaveOverlapGlob},
		{"glob matches directory", []string{"internal/a/*"}, []string{"internal/a/"}, WaveOverlapGlob},
		{"overlapping glob prefixes", []string{"internal/a/*.go"}, []string{"internal/a/wave_*.go"}, WaveOverlapGlob},
		{"recursive glob overlaps nested glob", []string{"internal/a/**"}, []string{"internal/a/sub/*.go"}, WaveOverlapGlob},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diag := DiagnoseWaveParallelism([]WaveWorkerSpec{
				{Holder: "w1", AllowedPaths: tc.left},
				{Holder: "w2", AllowedPaths: tc.right},
			})
			if len(diag.Overlaps) == 0 {
				t.Fatalf("expected overlap for %v vs %v, got none", tc.left, tc.right)
			}
			if diag.Overlaps[0].Kind != tc.wantKind {
				t.Fatalf("overlap kind = %q, want %q (%+v)", diag.Overlaps[0].Kind, tc.wantKind, diag.Overlaps[0])
			}
			if !diag.RecommendSequential || diag.Reason == "" {
				t.Fatalf("expected RecommendSequential with reason on overlap: %+v", diag)
			}
			if len(diag.SuggestedLayers) != 2 {
				t.Fatalf("expected 2 sequential layers for conflicting pair, got %v", diag.SuggestedLayers)
			}
		})
	}
}

func TestDiagnoseWaveParallelismNoFalsePositives(t *testing.T) {
	tests := []struct {
		name  string
		left  []string
		right []string
	}{
		{"disjoint packages", []string{"internal/a/foo.go"}, []string{"internal/b/bar.go"}},
		{"prefix trap without slash", []string{"internal/a"}, []string{"internal/ab"}},
		{"glob extension mismatch", []string{"internal/a/*.go"}, []string{"internal/a/*.md"}},
		{"glob vs concrete wrong extension", []string{"internal/a/*.go"}, []string{"internal/a/readme.md"}},
		{"glob disjoint filename prefixes", []string{"internal/a/foo_*.go"}, []string{"internal/a/bar_*.go"}},
		{"single star glob does not cross subdir", []string{"internal/a/*.go"}, []string{"internal/a/sub/foo.go"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diag := DiagnoseWaveParallelism([]WaveWorkerSpec{
				{Holder: "w1", AllowedPaths: tc.left},
				{Holder: "w2", AllowedPaths: tc.right},
			})
			if len(diag.Overlaps) != 0 {
				t.Fatalf("unexpected overlap for %v vs %v: %+v", tc.left, tc.right, diag.Overlaps)
			}
		})
	}
}

func TestDiagnoseWaveParallelismRecommendSequentialForSmallCoupledTasks(t *testing.T) {
	t.Run("small workers in same package", func(t *testing.T) {
		diag := DiagnoseWaveParallelism([]WaveWorkerSpec{
			{Holder: "w2", AllowedPaths: []string{"internal/desk/runtime/b.go"}},
			{Holder: "w1", AllowedPaths: []string{"internal/desk/runtime/a.go"}},
		})
		if len(diag.Overlaps) != 0 {
			t.Fatalf("expected no hard overlaps, got %+v", diag.Overlaps)
		}
		if !diag.RecommendSequential {
			t.Fatalf("expected RecommendSequential=true for small tasks in same package: %+v", diag)
		}
		if diag.Reason == "" {
			t.Fatalf("expected non-empty Reason: %+v", diag)
		}
		if diag.PackageCoupling != 1.0 {
			t.Fatalf("PackageCoupling = %v, want 1.0", diag.PackageCoupling)
		}
		wantLayers := [][]string{{"w1"}, {"w2"}}
		if !layersEqual(diag.SuggestedLayers, wantLayers) {
			t.Fatalf("SuggestedLayers = %v, want %v", diag.SuggestedLayers, wantLayers)
		}
	})

	t.Run("high package coupling isolates coupled workers while keeping independent parallel", func(t *testing.T) {
		diag := DiagnoseWaveParallelism([]WaveWorkerSpec{
			{Holder: "w1", AllowedPaths: []string{"internal/pkg/a.go"}},
			{Holder: "w2", AllowedPaths: []string{"internal/pkg/b.go"}},
			{Holder: "w3", AllowedPaths: []string{"internal/pkg/c.go"}},
			{Holder: "w4", AllowedPaths: []string{"internal/other/d.go"}},
		})
		if len(diag.Overlaps) != 0 {
			t.Fatalf("expected no hard overlaps, got %+v", diag.Overlaps)
		}
		if !diag.RecommendSequential || diag.PackageCoupling != 0.5 {
			t.Fatalf("expected RecommendSequential=true and coupling=0.5, got %+v", diag)
		}
		wantLayers := [][]string{{"w1", "w4"}, {"w2"}, {"w3"}}
		if !layersEqual(diag.SuggestedLayers, wantLayers) {
			t.Fatalf("SuggestedLayers = %v, want %v", diag.SuggestedLayers, wantLayers)
		}
	})

	t.Run("disjoint packages remain parallel", func(t *testing.T) {
		diag := DiagnoseWaveParallelism([]WaveWorkerSpec{
			{Holder: "w1", AllowedPaths: []string{"internal/a/one.go"}},
			{Holder: "w2", AllowedPaths: []string{"internal/b/two.go"}},
			{Holder: "spoke", Role: "quarantine_spoke"},
		})
		if len(diag.Overlaps) != 0 || diag.RecommendSequential || diag.Reason != "" || diag.PackageCoupling != 0 {
			t.Fatalf("expected clean parallel wave, got %+v", diag)
		}
		wantLayers := [][]string{{"spoke", "w1", "w2"}}
		if !layersEqual(diag.SuggestedLayers, wantLayers) {
			t.Fatalf("SuggestedLayers = %v, want %v", diag.SuggestedLayers, wantLayers)
		}
	})
}

func TestDiagnoseWaveParallelismDAGLayersDeterministic(t *testing.T) {
	specsA := []WaveWorkerSpec{
		{Holder: "w3", AllowedPaths: []string{"internal/b/clean.go"}},
		{Holder: "w2", AllowedPaths: []string{"internal/a/"}},
		{Holder: "w1", AllowedPaths: []string{"internal/a/shared.go"}},
	}
	specsB := []WaveWorkerSpec{specsA[2], specsA[0], specsA[1]}

	diagA := DiagnoseWaveParallelism(specsA)
	diagB := DiagnoseWaveParallelism(specsB)

	wantLayers := [][]string{{"w1", "w3"}, {"w2"}}
	if !layersEqual(diagA.SuggestedLayers, wantLayers) {
		t.Fatalf("SuggestedLayers = %v, want %v", diagA.SuggestedLayers, wantLayers)
	}
	if !layersEqual(diagA.SuggestedLayers, diagB.SuggestedLayers) {
		t.Fatalf("SuggestedLayers order-dependent: A=%v B=%v", diagA.SuggestedLayers, diagB.SuggestedLayers)
	}
	if !slices.Equal(diagA.Overlaps, diagB.Overlaps) {
		t.Fatalf("Overlaps order-dependent: A=%+v B=%+v", diagA.Overlaps, diagB.Overlaps)
	}
	if formatted := FormatSuggestedLayers(diagA.SuggestedLayers); formatted != "L1: [w1, w3] -> L2: [w2]" {
		t.Fatalf("FormatSuggestedLayers = %q, want %q", formatted, "L1: [w1, w3] -> L2: [w2]")
	}

	clique := DiagnoseWaveParallelism([]WaveWorkerSpec{
		{Holder: "c", AllowedPaths: []string{"internal/shared/x.go"}},
		{Holder: "a", AllowedPaths: []string{"internal/shared/"}},
		{Holder: "b", AllowedPaths: []string{"internal/shared/x.go"}},
	})
	wantClique := [][]string{{"a"}, {"b"}, {"c"}}
	if !layersEqual(clique.SuggestedLayers, wantClique) {
		t.Fatalf("clique SuggestedLayers = %v, want %v", clique.SuggestedLayers, wantClique)
	}
}

func TestPrepareWaveConventionBlockAndHelpers(t *testing.T) {
	num := int32(806)
	parent := dbgen.RunGetActiveParentForWaveRow{
		TaskID:       "task-806",
		Number:       &num,
		Part:         "R1",
		AllowedPaths: []byte(`["internal/a/","internal/b/"]`),
	}
	noRepo := func(string, string) (gitcheck.Repository, bool) { return gitcheck.Repository{}, false }
	specs := []WaveWorkerSpec{
		{Holder: "w1", Root: "/wt/1", Branch: "wave/1", AllowedPaths: []string{"internal/a/foo.go"}},
		{Holder: "w2", Root: "/wt/2", Branch: "wave/2", AllowedPaths: []string{"internal/b/bar.go"}},
		{Holder: "spoke", Root: "/wt/s", Branch: "wave/s", Role: "quarantine_spoke"},
	}

	prepared, err := PrepareWave(t.Context(), parent, specs, noRepo)
	if err != nil {
		t.Fatalf("PrepareWave: %v", err)
	}
	if len(prepared) != 3 {
		t.Fatalf("prepared len = %d, want 3", len(prepared))
	}
	for i := 1; i < len(prepared); i++ {
		if prepared[i].ConventionBlock == "" || prepared[i].ConventionBlock != prepared[0].ConventionBlock {
			t.Fatalf("worker %d ConventionBlock differs from worker 0 (not cache-friendly shared prefix)", i)
		}
	}

	ctx1 := prepared[0].FormatWorkerContext("Implement foo.")
	ctx2 := prepared[1].FormatWorkerContext("Implement bar.")
	if !strings.HasPrefix(ctx1, prepared[0].ConventionBlock) || !strings.HasPrefix(ctx2, prepared[0].ConventionBlock) {
		t.Fatalf("worker contexts must share identical ConventionBlock prefix")
	}
	if !strings.Contains(ctx1, "- Worker: w1") || !strings.Contains(ctx1, "Implement foo.") {
		t.Fatalf("unexpected worker context:\n%s", ctx1)
	}

	req := WaveSpawnRequest{ParentRunID: 1, Workers: specs}
	if diag := req.DiagnoseParallelism(); len(diag.Overlaps) != 0 || diag.RecommendSequential {
		t.Fatalf("req.DiagnoseParallelism = %+v", diag)
	}
	fromReq := req.SharedConventionBlock("VRN-806", "R1", []string{"internal/a/", "internal/b/"}, nil)
	if fromReq != prepared[0].ConventionBlock {
		t.Fatalf("WaveSpawnRequest.SharedConventionBlock differs from PrepareWave ConventionBlock")
	}
	fromParent, err := WaveConventionForParent(parent, specs)
	if err != nil || fromParent != prepared[0].ConventionBlock {
		t.Fatalf("WaveConventionForParent = (%q, %v), want match", fromParent, err)
	}
	summary := AnalyzeWaveSpec(WaveConventionSpec{
		Task:        "VRN-806",
		Part:        "R1",
		ParentScope: []string{"internal/a/", "internal/b/"},
		Workers:     specs,
	})
	if summary.ConventionBlock != prepared[0].ConventionBlock || len(summary.Diagnostic.Overlaps) != 0 {
		t.Fatalf("AnalyzeWaveSpec mismatch: %+v", summary)
	}

	// Overlapping PrepareWave error reports unified overlap diagnostics with DAG layers.
	_, err = PrepareWave(t.Context(), parent, []WaveWorkerSpec{
		{Holder: "w1", Root: "/wt/1", Branch: "wave/1", AllowedPaths: []string{"internal/a/"}},
		{Holder: "w2", Root: "/wt/2", Branch: "wave/2", AllowedPaths: []string{"internal/a/sub.go"}},
	}, noRepo)
	if err == nil || !strings.Contains(err.Error(), "L1: [w1] -> L2: [w2]") {
		t.Fatalf("expected overlap error with DAG layers, got: %v", err)
	}
}

func TestDiagnoseWaveParallelismCollidingLabels(t *testing.T) {
	t.Run("overlapping alice, alice, alice#2 get unique labels and separate DAG layers", func(t *testing.T) {
		specsA := []WaveWorkerSpec{
			{Holder: "alice", Root: "/wt/1", Branch: "wave/1", AllowedPaths: []string{"internal/shared/a.go"}},
			{Holder: "alice", Root: "/wt/2", Branch: "wave/2", AllowedPaths: []string{"internal/shared/a.go"}},
			{Holder: "alice#2", Root: "/wt/3", Branch: "wave/3", AllowedPaths: []string{"internal/shared/"}},
		}
		specsB := []WaveWorkerSpec{specsA[2], specsA[0], specsA[1]}

		diagA := DiagnoseWaveParallelism(specsA)
		diagB := DiagnoseWaveParallelism(specsB)

		if !diagA.RecommendSequential || len(diagA.Overlaps) != 3 {
			t.Fatalf("expected 3 pairwise overlaps and RecommendSequential=true, got %+v", diagA)
		}
		if len(diagA.SuggestedLayers) != 3 {
			t.Fatalf("expected 3 distinct DAG layers for 3 mutually overlapping workers, got %v", diagA.SuggestedLayers)
		}
		if !layersEqual(diagA.SuggestedLayers, diagB.SuggestedLayers) {
			t.Fatalf("colliding-label layers must be order-independent: A=%v B=%v", diagA.SuggestedLayers, diagB.SuggestedLayers)
		}

		seen := make(map[string]bool)
		for _, layer := range diagA.SuggestedLayers {
			if len(layer) != 1 {
				t.Fatalf("each layer in 3-clique must have 1 worker, got %v", diagA.SuggestedLayers)
			}
			if seen[layer[0]] {
				t.Fatalf("duplicate worker label %q in DAG layers %v", layer[0], diagA.SuggestedLayers)
			}
			seen[layer[0]] = true
		}
		if len(seen) != 3 {
			t.Fatalf("expected 3 unique labels across layers, got %v", seen)
		}

		block := BuildSharedConventionBlock(WaveConventionSpec{Task: "VRN-827", Part: "R1", Workers: specsA})
		for label := range seen {
			if !strings.Contains(block, "| "+label+" |") {
				t.Fatalf("convention block missing unique label %q:\n%s", label, block)
			}
		}
	})

	t.Run("package coupling and empty or active holders keep unique labels", func(t *testing.T) {
		specs := []WaveWorkerSpec{
			{Holder: "", Root: "/wt/e1", Branch: "wave/e1", AllowedPaths: []string{"internal/pkg/a.go"}},
			{Holder: "worker-1", Root: "/wt/w1", Branch: "wave/w1", AllowedPaths: []string{"internal/pkg/b.go"}},
			{Holder: "active#7 (alice)", Root: "/wt/a1", Branch: "wave/a1", AllowedPaths: []string{"internal/pkg/c.go"}},
			{Holder: "active#7 (alice)", Root: "/wt/a2", Branch: "wave/a2", AllowedPaths: []string{"internal/pkg/d.go"}},
		}
		workers := canonicalizeWorkers(specs)
		unique := make(map[string]bool, len(workers))
		for _, w := range workers {
			unique[w.label] = true
		}
		if len(unique) != len(workers) {
			t.Fatalf("canonicalizeWorkers produced duplicate labels: %+v", workers)
		}
		diag := DiagnoseWaveParallelism(specs)
		if !diag.RecommendSequential || len(diag.SuggestedLayers) != 4 {
			t.Fatalf("expected 4 sequential layers for 4 small coupled workers, got %+v", diag)
		}
	})
}

func layersEqual(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !slices.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

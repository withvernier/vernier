package coord

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestAggregateHedwigReliabilityDeterministic(t *testing.T) {
	asOf := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	future := asOf.Add(time.Second)
	work := ClassifyReliabilityWorkload([]string{"internal/desk/coord/hedwig.go"}, "[fix] calibrate", new(10))
	observations := []ReliabilityObservation{
		{ID: "complete", RecordedAt: asOf, Workload: work, RunnerProfile: "codex",
			FirstDecision: &ReliabilityDecision{At: asOf, Approved: true},
			RecordedTurns: new(4), Retry: new(false), Loop: new(true),
			Tools: &ReliabilityTools{Calls: 9, Errors: 2}, WallTimeMS: new(int64(800))},
		{ID: "partial", RecordedAt: asOf, Workload: work, RunnerProfile: "codex",
			RecordedTurns: new(0), Retry: new(true), WallTimeMS: new(int64(0))},
		{ID: "missing", RecordedAt: asOf, Workload: work, RunnerProfile: "codex"},
		{ID: "pending", RecordedAt: asOf, Workload: work, RunnerProfile: "codex",
			FirstDecision: &ReliabilityDecision{At: future, Approved: true}, Loop: new(false)},
		{ID: "invalid", RecordedAt: asOf, Workload: work, RunnerProfile: "codex",
			RecordedTurns: new(-1), WallTimeMS: new(int64(-1)), Tools: &ReliabilityTools{Calls: 2, Errors: 3}},
		{ID: "future", RecordedAt: future, Workload: work, RunnerProfile: "future-runner"},
		{ID: "zero-time", Workload: work},
		{RecordedAt: asOf, Workload: work, RunnerProfile: "missing-id"},
		{ID: "conflict", RecordedAt: asOf, Workload: work, RunnerProfile: "codex", RecordedTurns: new(10)},
		{ID: "conflict", RecordedAt: asOf, Workload: work, RunnerProfile: "codex", RecordedTurns: new(20)},
		{ID: "other-profile", RecordedAt: asOf, Workload: work, RunnerProfile: "claude",
			Tools: &ReliabilityTools{Calls: 1}},
		{ID: "unknown", RecordedAt: asOf},
	}
	want := []ReliabilityCohort{
		{Workload: work, RunnerProfile: "claude", ToolErrorRate: ReliabilityMetric{0, 1, 1}},
		{Workload: work, RunnerProfile: "codex",
			FirstPassYield: ReliabilityMetric{1, 1, 1},
			MeanTurns:      ReliabilityMetric{2, 2, 2},
			RetryIncidence: ReliabilityMetric{0.5, 2, 2},
			LoopIncidence:  ReliabilityMetric{0.5, 2, 2},
			ToolErrorRate:  ReliabilityMetric{2.0 / 9, 9, 9},
			MedianWallMS:   ReliabilityMetric{400, 2, 2}},
		{Workload: (ReliabilityWorkload{}).normalized()},
	}
	if got := AggregateHedwigReliability(asOf, observations); !reflect.DeepEqual(got, want) {
		t.Fatalf("cohorts = %+v, want %+v", got, want)
	}
	duplicate := observations[0]
	duplicate.RecordedAt = duplicate.RecordedAt.In(time.FixedZone("other", -3*60*60))
	duplicate.FirstDecision = &ReliabilityDecision{At: duplicate.RecordedAt, Approved: true}
	shuffled := append(slices.Clone(observations), observations...)
	shuffled = append(shuffled, duplicate)
	rng := rand.New(rand.NewSource(42))
	for range 20 {
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := AggregateHedwigReliability(asOf, shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffled cohorts = %+v, want %+v", got, want)
		}
	}
	if got := AggregateHedwigReliability(time.Time{}, observations); len(got) != 0 {
		t.Fatalf("cohorts with no as-of time = %+v", got)
	}
}

func TestHedwigReliabilityGoldenCohorts(t *testing.T) {
	asOf := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	old := asOf.Add(-30 * 24 * time.Hour)
	older := asOf.Add(-60 * 24 * time.Hour)
	work := ClassifyReliabilityWorkload([]string{"web/src/app.tsx"}, "feat: profile picker", new(100))
	otherWork := work
	otherWork.DiffSize = ReliabilityDiffLarge
	var history []ReliabilityObservation
	addDecisions := func(profile string, workload ReliabilityWorkload, at time.Time, passes, returns int) {
		for i := range passes + returns {
			history = append(history, ReliabilityObservation{
				ID: fmt.Sprintf("run-%03d", len(history)), RecordedAt: at,
				Workload: workload, RunnerProfile: profile,
				FirstDecision: &ReliabilityDecision{At: at, Approved: i < passes},
			})
		}
	}
	addDecisions("codex", work, asOf, 1, 0)
	addDecisions("codex", work, old, 10, 4)
	history[0].WallTimeMS, history[0].RecordedTurns = new(int64(100)), new(3)
	history[0].Tools, history[0].Retry = &ReliabilityTools{Calls: 2, Errors: 2}, new(false)
	history[1].WallTimeMS, history[1].RecordedTurns = new(int64(10)), new(9)
	history[1].Tools, history[1].Retry = &ReliabilityTools{Calls: 8}, new(true)
	history[2].WallTimeMS, history[2].Tools = new(int64(20)), &ReliabilityTools{}
	addDecisions("claude", work, asOf, 6, 2)
	addDecisions("best", work, asOf, 7, 1)
	addDecisions("sparse", work, older, 28, 0)
	addDecisions("wrong-bucket", otherWork, asOf, 8, 0)
	addDecisions("ineligible", work, asOf, 8, 0)

	cohorts := AggregateHedwigReliability(asOf, history)
	for _, c := range cohorts {
		switch c.RunnerProfile {
		case "codex":
			want := ReliabilityCohort{
				Workload: work, RunnerProfile: "codex",
				FirstPassYield: ReliabilityMetric{0.75, 15, 8},
				MeanTurns:      ReliabilityMetric{5, 2, 1.5},
				RetryIncidence: ReliabilityMetric{1.0 / 3, 2, 1.5},
				ToolErrorRate:  ReliabilityMetric{1.0 / 3, 10, 6},
				MedianWallMS:   ReliabilityMetric{60, 3, 2},
			}
			if c != want {
				t.Fatalf("codex cohort = %+v, want %+v", c, want)
			}
		case "sparse":
			if want := (ReliabilityMetric{1, 28, 7}); c.FirstPassYield != want {
				t.Fatalf("sparse yield = %+v, want %+v", c.FirstPassYield, want)
			}
		}
	}

	defaults := []string{"sparse", "codex", "wrong-bucket", "claude", "best"}
	want := []string{"best", "codex", "claude", "sparse", "wrong-bucket"}
	if got := RankHedwigProfiles(work, cohorts, defaults); !slices.Equal(got, want) {
		t.Fatalf("ranking = %v, want %v", got, want)
	}
	slices.Reverse(cohorts)
	if got := RankHedwigProfiles(work, cohorts, defaults); !slices.Equal(got, want) {
		t.Fatalf("reversed cohort ranking = %v, want %v", got, want)
	}
	sparse := AggregateHedwigReliability(asOf.Add(time.Second), history)
	if defaultOrder := []string{"sparse", "claude", "codex", "best"}; !slices.Equal(RankHedwigProfiles(work, sparse, defaultOrder), defaultOrder) {
		t.Fatalf("ranking should use the default order below eight recent-equivalent decisions")
	}
	if got := RankHedwigProfiles(work, nil, defaults); !slices.Equal(got, defaults) {
		t.Fatalf("ranking with no history = %v, want %v", got, defaults)
	}
}

func TestClassifyReliabilityWorkload(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
		title string
		lines *int
		want  ReliabilityWorkload
	}{
		{"missing", nil, "Fix the broken test", nil, ReliabilityWorkload{"unknown", "unknown", "unknown", "unknown"}},
		{"zero", []string{"README.md"}, "[docs] explain", new(0), ReliabilityWorkload{"unknown", "markdown", "docs", "small"}},
		{"normalized", []string{" ./web/src/app.tsx ", "web\\src\\app.ts", "web/src/app.ts"}, "[FEAT] feat(ui)!: upgrade", new(50), ReliabilityWorkload{"web", "ts", "feature", "small"}},
		{"mixed kinds", []string{"internal/desk/a.go", "internal/desk/b.go"}, "[fix] [tests] improve", new(51), ReliabilityWorkload{"internal/desk", "go", "mixed", "medium"}},
		{"mixed scope", []string{"web/index.html", "internal/desk/a.go"}, "[repo] fix(core): update", new(200), ReliabilityWorkload{"mixed", "mixed", "fix", "medium"}},
		{"unknown path", []string{"web/src/app.ts", "asset"}, "words [test]", new(201), ReliabilityWorkload{"mixed", "mixed", "unknown", "large"}},
		{"unmeasured", []string{"docs/a.md", "docs-site/b.mdx"}, "docs: explain", new(-1), ReliabilityWorkload{"docs", "markdown", "docs", "unknown"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyReliabilityWorkload(tt.paths, tt.title, tt.lines); got != tt.want {
				t.Fatalf("workload = %+v, want %+v", got, tt.want)
			}
			paths := slices.Clone(tt.paths)
			slices.Reverse(paths)
			if got := ClassifyReliabilityWorkload(paths, tt.title, tt.lines); got != tt.want {
				t.Fatalf("workload with reversed paths = %+v, want %+v", got, tt.want)
			}
		})
	}
}

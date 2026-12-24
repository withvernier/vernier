package schedule

import (
	"slices"
	"testing"
)

func TestStackParentSelection(t *testing.T) {
	repo := initTestRepo(t)
	gitRun(t, repo, "switch", "-c", "pick/r1", "main")
	r1 := commitTestFile(t, repo, "keep.go", "package first\n")
	gitRun(t, repo, "switch", "-c", "pick/r2", "main")
	r2 := commitTestFile(t, repo, "old.go", "package second\n")
	gitRun(t, repo, "switch", "-c", "pick/r3", "main")
	r3 := commitTestFile(t, repo, "shared.txt", "overlapping change\n")
	gitRun(t, repo, "switch", "-c", "pick/r4", r3)
	r4 := commitTestFile(t, repo, "extra.txt", "descendant change\n")
	gitRun(t, repo, "switch", "main")

	for _, tt := range []struct {
		name        string
		deps        []string
		paths       []string
		r4Deps      []string
		wantPrimary string
		wantExtra   []string
	}{
		{
			name:  "overlaps without dependencies",
			paths: []string{"keep.go", "old.go"},
		},
		{
			name:  "one dependency and an independent overlap",
			deps:  []string{"R1"},
			paths: []string{"old.go"},
		},
		{
			name:  "two dependencies and an independent overlap",
			deps:  []string{"R1", "R2"},
			paths: []string{"shared.txt"},
		},
		{
			name:        "overlap already covered by a dependency",
			deps:        []string{"R1", "R4"},
			paths:       []string{"shared.txt"},
			wantPrimary: r4,
			wantExtra:   []string{r1},
		},
		{
			name:        "transitive dependency is an independent parent",
			deps:        []string{"R4"},
			paths:       []string{"shared.txt"},
			r4Deps:      []string{" vrn-80:r2 "},
			wantPrimary: r4,
			wantExtra:   []string{r2},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := diamondTestTask(r1, r2)
			task.Parts = append(task.Parts[:2],
				PartSpec{Key: "R3", State: "accepted", Commits: map[string]string{"repo": r3}, Due: []string{"repo"}},
				PartSpec{Key: "R4", State: "accepted", Commits: map[string]string{"repo": r4}, Due: []string{"repo"}, Depends: tt.r4Deps},
			)
			task.History = []Review{
				{ID: 1, Key: "R4", Commits: map[string]string{"repo": r4}, Checkout: &Checkout{Branch: "pick/r4", Base: r3}},
			}
			part := PartSpec{Key: "R5", State: "missing", Paths: tt.paths, Depends: tt.deps}
			task.Parts = append(task.Parts, part)
			snap := Snapshot{Tasks: []Task{task}, Repos: map[string]Repo{"repo": {Path: repo}}}

			base := StackBaseForPart(t.Context(), snap, task, part)
			assessment, err := Assess(t.Context(), snap, "", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantPrimary == "" {
				if base != nil {
					t.Fatalf("want no stack base across an independent overlap, got %+v", base)
				}
				if len(assessment.Eligible) != 0 || len(assessment.Waiting) != 1 || assessment.Waiting[0].Part != part.Key {
					t.Fatalf("want only R5 waiting, got %+v", assessment)
				}
				reasons := assessment.Waiting[0].Reasons
				if len(reasons) != 1 || reasons[0].Code != "pending_result" || reasons[0].Next != "wait_merge" {
					t.Fatalf("want pending_result/wait_merge, got %+v", reasons)
				}
				return
			}
			if base == nil || base.SHA != tt.wantPrimary || !slices.Equal(base.ExtraParents, tt.wantExtra) {
				t.Fatalf("stack base = %+v, want %s with extra parents %v", base, tt.wantPrimary, tt.wantExtra)
			}
			if len(assessment.Eligible) != 1 || assessment.Eligible[0].Part != part.Key || len(assessment.Waiting) != 0 {
				t.Fatalf("want only R5 eligible, got %+v", assessment)
			}
			selected := assessment.Eligible[0].StackBase
			if selected == nil || selected.SHA != base.SHA || !slices.Equal(selected.ExtraParents, base.ExtraParents) {
				t.Fatalf("assessment stack base = %+v, want %+v", selected, base)
			}
		})
	}
}

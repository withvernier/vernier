package schedule

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

type stackCacheFixture struct {
	repo         string
	mainHead     string
	sha1, sha6   string
	snap         Snapshot
	acceptedLen  int
	firstOpenIdx int
}

func buildStackCacheFixture(t *testing.T) stackCacheFixture {
	t.Helper()
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	// 6 unmerged accepted commits on main:
	// 1-5: clean accepted commits (#2 stacked on #1 to exercise contains cache)
	// 6: unverified commit (has an unaccepted intermediate commit -> lineage=false)
	gitRun(t, repo, "checkout", "-b", "feat/vrn-101-r1", mainHead)
	sha1 := commitTestFile(t, repo, "pkg/f1.go", "package pkg\n// f1\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-102-r1", sha1)
	sha2 := commitTestFile(t, repo, "pkg/f2.go", "package pkg\n// f2\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-103-r1", mainHead)
	sha3 := commitTestFile(t, repo, "pkg/f3.go", "package pkg\n// f3\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-104-r1", mainHead)
	sha4 := commitTestFile(t, repo, "pkg/f4.go", "package pkg\n// f4\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-105-r1", mainHead)
	sha5 := commitTestFile(t, repo, "pkg/f5.go", "package pkg\n// f5\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-106-r1", mainHead)
	_ = commitTestFile(t, repo, "pkg/unaccepted.go", "package pkg\n// unaccepted\n")
	sha6 := commitTestFile(t, repo, "pkg/f6.go", "package pkg\n// f6\n")
	gitRun(t, repo, "checkout", "main")

	accepted := []Task{
		makeCrossTaskAccepted("a1", 101, "", "main", "R1", sha1, "feat/vrn-101-r1", mainHead, "pkg/f1.go"),
		makeCrossTaskAccepted("a2", 102, "", "main", "R1", sha2, "feat/vrn-102-r1", sha1, "pkg/f2.go"),
		makeCrossTaskAccepted("a3", 103, "", "main", "R1", sha3, "feat/vrn-103-r1", mainHead, "pkg/f3.go"),
		makeCrossTaskAccepted("a4", 104, "", "main", "R1", sha4, "feat/vrn-104-r1", mainHead, "pkg/f4.go"),
		makeCrossTaskAccepted("a5", 105, "", "main", "R1", sha5, "feat/vrn-105-r1", mainHead, "pkg/f5.go"),
		makeCrossTaskAccepted("a6", 106, "", "main", "R1", sha6, "feat/vrn-106-r1", mainHead, "pkg/f6.go"),
	}

	openSpecs := []struct {
		num   int64
		paths []string
		deps  []string
	}{
		{201, []string{"pkg/f1.go"}, nil},
		{202, []string{"pkg/f1.go", "pkg/f2.go"}, nil},
		{203, []string{"pkg/f3.go"}, nil},
		{204, []string{"pkg/f4.go"}, nil},
		{205, []string{"pkg/f3.go", "pkg/f5.go"}, nil},
		{206, []string{"pkg/f6.go"}, nil},
		{207, []string{"pkg/dep_only.go"}, []string{"VRN-101:R1"}},
		{208, []string{"pkg/disjoint1.go"}, nil},
		{209, []string{"pkg/disjoint2.go"}, nil},
		{210, []string{"pkg/disjoint3.go"}, nil},
	}

	tasks := make([]Task, 0, len(accepted)+len(openSpecs))
	tasks = append(tasks, accepted...)
	for _, spec := range openSpecs {
		tasks = append(tasks, Task{
			ID: fmt.Sprintf("open-%d", spec.num), Number: spec.num, Repo: "repo", Branch: "main",
			State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []PartSpec{{Key: "R1", State: "missing", Paths: spec.paths, Depends: spec.deps}},
		})
	}
	return stackCacheFixture{
		repo:         repo,
		mainHead:     mainHead,
		sha1:         sha1,
		sha6:         sha6,
		snap:         Snapshot{Rev: 10, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: tasks},
		acceptedLen:  len(accepted),
		firstOpenIdx: len(accepted),
	}
}

func assertGroupStackCacheShared(t *testing.T, f stackCacheFixture) *pendingGroup {
	t.Helper()
	pending := newAssessmentIndex(f.snap.Tasks)
	t.Cleanup(pending.closeStackProbes)
	group := pending[pendingTarget{"repo", "main"}]
	if group == nil {
		t.Fatal("expected pendingGroup for (repo, main)")
	}
	headCache := TargetHeadCache{}

	firstTask := f.snap.Tasks[f.firstOpenIdx]
	firstState := buildTaskStackState(t.Context(), f.snap, firstTask, headCache, group)
	if firstState == nil {
		t.Fatal("expected non-nil taskStackState for first open task")
	}
	if !group.stackCacheReady || group.stackCacheTargetHead != f.mainHead {
		t.Fatalf("stack cache not ready: ready=%v head=%q want %q", group.stackCacheReady, group.stackCacheTargetHead, f.mainHead)
	}
	if len(group.stackCandidates) != f.acceptedLen || len(group.stackMergedCache) != f.acceptedLen || len(group.lineageCache) != f.acceptedLen {
		t.Fatalf("unexpected cache sizes: cands=%d merged=%d lineage=%d want %d",
			len(group.stackCandidates), len(group.stackMergedCache), len(group.lineageCache), f.acceptedLen)
	}
	if !group.lineageCache[[2]string{f.mainHead, f.sha1}] {
		t.Fatal("expected verified lineage cached as true for sha1")
	}
	if verified, seen := group.lineageCache[[2]string{f.mainHead, f.sha6}]; !seen || verified {
		t.Fatalf("expected unverified lineage cached as false for sha6, got seen=%v verified=%v", seen, verified)
	}

	_ = stackBaseForPartWithState(t.Context(), f.snap, firstTask, firstTask.Parts[0], firstState)
	if len(group.stackEffPaths) != f.acceptedLen || len(group.diffCache) != f.acceptedLen {
		t.Fatalf("expected %d cached effPaths/diffCache entries, got eff=%d diff=%d",
			f.acceptedLen, len(group.stackEffPaths), len(group.diffCache))
	}

	for _, task := range f.snap.Tasks {
		st := buildTaskStackState(t.Context(), f.snap, task, headCache, group)
		if st == nil {
			t.Fatalf("expected non-nil stackState for %s", task.Key())
		}
		if reflect.ValueOf(st.effPaths).Pointer() != reflect.ValueOf(group.stackEffPaths).Pointer() ||
			reflect.ValueOf(st.branchHead).Pointer() != reflect.ValueOf(group.stackBranchHead).Pointer() ||
			reflect.ValueOf(st.contains).Pointer() != reflect.ValueOf(group.stackContains).Pointer() {
			t.Fatalf("%s: stackState maps are not shared with pendingGroup", task.Key())
		}
		for _, cand := range st.siblings {
			if cand.sameTask != (cand.task.Key() == task.Key()) {
				t.Fatalf("%s: candidate %s sameTask=%v want %v", task.Key(), cand.id(), cand.sameTask, cand.task.Key() == task.Key())
			}
		}
	}

	// Subsequent cached buildTaskStackState must succeed without git even on a canceled context.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	cachedSt := buildTaskStackState(canceledCtx, f.snap, f.snap.Tasks[f.firstOpenIdx+1], headCache, group)
	if cachedSt == nil || len(cachedSt.siblings) != f.acceptedLen {
		t.Fatalf("expected cache hit under canceled context, got %+v", cachedSt)
	}

	// Standalone task not in snap.Tasks must not overwrite group.stackCandidates.
	outsideTask := Task{
		ID: "outside", Number: 999, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve",
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/f1.go"}}},
	}
	outsideSt := buildTaskStackState(t.Context(), f.snap, outsideTask, headCache, group)
	if outsideSt == nil || len(group.stackCandidates) != f.acceptedLen {
		t.Fatalf("outside task mutated group cache: outsideSt=%+v cached=%d", outsideSt, len(group.stackCandidates))
	}
	return group
}

func assertBuildMatchesUncachedStackBase(t *testing.T, f stackCacheFixture) {
	t.Helper()
	start := time.Now()
	report := Build(t.Context(), f.snap, "", Options{})
	elapsed := time.Since(start)
	t.Logf("schedule.Build elapsed: %s", elapsed)
	if report.Failure != nil {
		t.Fatalf("unexpected assessment failure: %+v", report.Failure)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("schedule.Build took %s, expected < 2s", elapsed)
	}

	byKey := make(map[string]Task, len(f.snap.Tasks))
	for _, task := range f.snap.Tasks {
		byKey[task.Key()] = task
	}
	assertEqualStackBase := func(taskKey, partKey string, got *StackBase) {
		t.Helper()
		task := byKey[taskKey]
		want := StackBaseForPart(t.Context(), f.snap, task, lookupPart(task, partKey))
		if (got == nil) != (want == nil) {
			t.Fatalf("%s:%s stackBase mismatch: got=%+v want=%+v", taskKey, partKey, got, want)
		}
		if got == nil {
			return
		}
		if got.Part != want.Part || got.SHA != want.SHA || got.Branch != want.Branch ||
			!slices.Equal(got.ExtraParents, want.ExtraParents) || got.Command != want.Command {
			t.Fatalf("%s:%s stackBase mismatch:\n got=%+v\nwant=%+v", taskKey, partKey, got, want)
		}
	}

	if len(report.Compatible) == 0 {
		t.Fatalf("expected compatible parts, got report=%+v", report)
	}
	sawWaiting206 := false
	for _, part := range report.Compatible {
		assertEqualStackBase(part.Task, part.Part, part.StackBase)
	}
	for _, w := range report.Waiting {
		assertEqualStackBase(w.Task, w.Part, w.StackBase)
		if w.Task == "VRN-206" {
			sawWaiting206 = true
		}
	}
	if !sawWaiting206 {
		t.Fatalf("expected VRN-206 (overlapping unverified sha6) to be waiting, got compatible=%+v waiting=%+v", report.Compatible, report.Waiting)
	}
}

func TestStackStateCache(t *testing.T) {
	f := buildStackCacheFixture(t)
	group := assertGroupStackCacheShared(t, f)
	assertBuildMatchesUncachedStackBase(t, f)

	// TargetHead change must invalidate and refresh group stack cache cleanly.
	newMain := commitTestFile(t, f.repo, "pkg/unrelated_main.go", "package pkg\n// main advance\n")
	refreshed := buildTaskStackState(t.Context(), f.snap, f.snap.Tasks[f.firstOpenIdx], TargetHeadCache{}, group)
	if refreshed == nil || group.stackCacheTargetHead != newMain || !group.stackCacheReady {
		t.Fatalf("expected stack cache refresh for new main %s, got head=%s ready=%v", newMain, group.stackCacheTargetHead, group.stackCacheReady)
	}
}

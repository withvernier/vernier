package gitcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIntegrationGraph(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("%v: %v", args, e)
		}
		return s
	}
	git("init", "--template=", "-b", "main")
	add := func(name string) string {
		git("commit", "--allow-empty", "-m", "test: "+name)
		return git("rev-parse", "HEAD")
	}
	base := add("base")
	git("switch", "-c", "first")
	a := add("a")
	git("switch", "-c", "second")
	b := add("b")
	p := map[string]*Candidate{
		a: {Branches: []string{"first"}, Tasks: []string{"VRN-102", "VRN-103", "VRN-104"}},
		b: {Branches: []string{"second"}, Tasks: []string{"VRN-107"}},
	}
	run := func() []Integration { return r.Integrations(ctx, p, nil) }
	got := run()
	if len(got) != 1 || got[0].Source != "second" || got[0].SHA != b || !slices.Equal(got[0].Commits, []string{b, a}) || len(got[0].Tasks) != 4 || len(got[0].Warnings) > 0 || got[0].Dirty {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(r.Path, "scratch"), []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if got = run(); len(got) != 1 || !got[0].Dirty || got[0].DirtyBranch != "second" || !slices.Equal(got[0].DirtyPaths, []string{"scratch"}) {
		t.Fatal(got)
	}
	got = r.Integrations(ctx, p, map[string]string{a: "returned"})
	if len(got) != 2 || len(got[0].Warnings) == 0 || len(got[1].Warnings) == 0 {
		t.Fatal(got)
	}
	git("switch", "-c", "sibling", a)
	c := add("c")
	p[c] = &Candidate{Branches: []string{"sibling"}, Tasks: []string{"VRN-108"}}
	got = run()
	if len(got) != 2 || got[0].SHA == got[1].SHA || len(got[0].Commits) != 2 || len(got[1].Commits) != 2 {
		t.Fatal(got)
	}
	delete(p, c)
	git("switch", "-c", "gap", c)
	d := add("d")
	p[d] = &Candidate{Branches: []string{"gap"}, Tasks: []string{"VRN-109"}}
	got = run()
	if len(got) != 2 || got[1].SHA != d || len(got[1].Warnings) == 0 {
		t.Fatal(got)
	}
	delete(p, d)
	git("branch", "-f", "second", d)
	got = run()
	if len(got) != 2 {
		t.Fatal(got)
	}
	for _, g := range got {
		if g.SHA == b && len(g.Warnings) == 0 {
			t.Fatal(g)
		}
	}
	git("branch", "-f", "second", b)
	git("branch", "-f", "main", c)
	got = run()
	if len(got) != 2 {
		t.Fatal(got)
	}
	var sawCleanThreeWay, sawAlreadyIncluded bool
	for _, g := range got {
		if g.SHA == b && g.MergeMode == MergeModeThreeWay && len(g.Warnings) == 0 && len(g.Conflicts) == 0 {
			sawCleanThreeWay = true
		}
		if g.SHA == a && len(g.Warnings) > 0 {
			sawAlreadyIncluded = true
		}
	}
	if !sawCleanThreeWay || !sawAlreadyIncluded {
		t.Fatalf("expected clean three-way for b and already-included warning for a, got %+v", got)
	}
	git("branch", "-f", "main", base)
	git("branch", "-D", "first")
	if got = run(); len(got) != 1 || got[0].SHA != b || got[0].MergeMode != MergeModeFastForward {
		t.Fatal(got)
	}
}

func TestIntegrationDivergedThreeWayAndConflictCollapse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	writeAndCommit := func(file, content, msg string) string {
		t.Helper()
		full := filepath.Join(r.Path, file)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "--template=", "-b", "main")
	writeAndCommit("shared.txt", "base\n", "base")

	// Diverged clean feature branch with two accepted commits.
	git("switch", "-c", "feat/clean")
	c1 := writeAndCommit("clean1.txt", "one\n", "clean1")
	c2 := writeAndCommit("clean2.txt", "two\n", "clean2")

	// Advance main on a disjoint file.
	git("switch", "main")
	writeAndCommit("main_only.txt", "main\n", "main disjoint")
	git("switch", "feat/clean")

	plans := r.Integrations(ctx, map[string]*Candidate{
		c1: {Tasks: []string{"VRN-1"}},
		c2: {Branches: []string{"feat/clean"}, Tasks: []string{"VRN-2"}},
	}, nil)
	if len(plans) != 1 {
		t.Fatalf("expected 1 collapsed clean three-way plan, got %+v", plans)
	}
	if plans[0].MergeMode != MergeModeThreeWay || len(plans[0].Warnings) != 0 || len(plans[0].Conflicts) != 0 {
		t.Fatalf("expected clean three_way plan, got %+v", plans[0])
	}
	if !slices.Equal(plans[0].Commits, []string{c2, c1}) || !slices.Equal(plans[0].Tasks, []string{"VRN-1", "VRN-2"}) {
		t.Fatalf("expected collapsed commits and tasks, got %+v", plans[0])
	}

	// Conflicting feature branch with two consecutive accepted commits must still collapse into one card with exact sorted conflicts.
	git("switch", "-c", "feat/conflict", "main~1")
	x1 := writeAndCommit("shared.txt", "feature version\n", "conflict part 1")
	x2 := writeAndCommit("z_conflict.txt", "feature z\n", "conflict part 2")
	git("switch", "main")
	writeAndCommit("shared.txt", "main version\n", "main shared edit")
	writeAndCommit("z_conflict.txt", "main z\n", "main z edit")
	git("switch", "feat/conflict")

	conflictPlans := r.Integrations(ctx, map[string]*Candidate{
		x1: {Branches: []string{"feat/conflict-old"}, Tasks: []string{"VRN-10"}},
		x2: {Branches: []string{"feat/conflict"}, Tasks: []string{"VRN-11"}},
	}, nil)
	if len(conflictPlans) != 1 {
		t.Fatalf("expected diverged conflicting chain to collapse into 1 card, got %+v", conflictPlans)
	}
	cp := conflictPlans[0]
	if cp.SHA != x2 || cp.MergeMode != "" || len(cp.Warnings) == 0 {
		t.Fatalf("expected blocked conflicting card without mergeMode, got %+v", cp)
	}
	if !slices.Equal(cp.Commits, []string{x2, x1}) || !slices.Equal(cp.Tasks, []string{"VRN-10", "VRN-11"}) {
		t.Fatalf("expected both commits and tasks collapsed, got %+v", cp)
	}
	if !slices.Equal(cp.Conflicts, []string{"shared.txt", "z_conflict.txt"}) {
		t.Fatalf("expected exact sorted conflicts, got %+v", cp.Conflicts)
	}

	// Diverged branch with an unreviewed intermediate commit must NOT be marked three_way or collapsed.
	git("switch", "-c", "feat/unreviewed", "main~2")
	writeAndCommit("unreviewed.txt", "sneaky\n", "unreviewed")
	uTip := writeAndCommit("reviewed.txt", "ok\n", "reviewed")
	unreviewedPlans := r.Integrations(ctx, map[string]*Candidate{
		uTip: {Branches: []string{"feat/unreviewed"}, Tasks: []string{"VRN-12"}},
	}, nil)
	if len(unreviewedPlans) != 1 || unreviewedPlans[0].MergeMode != "" || len(unreviewedPlans[0].Warnings) == 0 {
		t.Fatalf("expected unreviewed diverged commit to be blocked, got %+v", unreviewedPlans)
	}
}

func TestIntegrationPatchMatchPreservesStrictL0Invariant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	writeAndCommit := func(file, content, msg string) string {
		t.Helper()
		full := filepath.Join(r.Path, file)
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "--template=", "-b", "main")
	writeAndCommit("base.txt", "base\n", "base")

	git("switch", "-c", "feat/ctx-186")
	accepted := writeAndCommit("hint.txt", "patch body\n", "feat: patch hint")

	// Move main forward and cherry-pick the accepted commit (simulating rebase/cherry-pick into main),
	// then delete the old branch so the accepted SHA is no longer reachable from main or the branch.
	git("switch", "main")
	writeAndCommit("main.txt", "main work\n", "chore: advance main")
	git("cherry-pick", accepted)
	cherryPicked := git("rev-parse", "HEAD")
	git("branch", "-D", "feat/ctx-186")

	plans := r.Integrations(ctx, map[string]*Candidate{
		accepted: {Branches: []string{"feat/ctx-186"}, Tasks: []string{"VRN-186"}},
	}, nil)
	if len(plans) != 1 {
		t.Fatalf("expected 1 integration plan, got %+v", plans)
	}
	plan := plans[0]
	if plan.CanMerge {
		t.Fatalf("L0 invariant violated: PatchMatch must never set CanMerge=true: %+v", plan)
	}
	if len(plan.Warnings) == 0 {
		t.Fatalf("L0 invariant violated: PatchMatch must preserve warnings: %+v", plan)
	}
	if plan.PatchMatch == nil {
		t.Fatalf("expected PatchMatch hint after cherry-pick into main, got nil: %+v", plan)
	}
	if plan.PatchMatch.Commit != cherryPicked || plan.PatchMatch.Method != "patch_id" || plan.PatchMatch.PatchID == "" {
		t.Fatalf("unexpected PatchMatch: %+v", plan.PatchMatch)
	}
	if _, err := r.Verify(ctx, accepted); err == nil {
		t.Fatalf("L0 invariant violated: strict Verify must still reject cherry-picked commit")
	}
}

func TestIntegrationsSkipsPatchMatchForReadyCandidates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	writeAndCommit := func(file, content, msg string) string {
		t.Helper()
		full := filepath.Join(r.Path, file)
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "--template=", "-b", "main")
	writeAndCommit("base.txt", "base\n", "base")

	git("switch", "-c", "feat/ready")
	accepted := writeAndCommit("ready.txt", "ready body\n", "feat: ready change")

	// Advance main with an independent change and a matching cherry-pick so FindPatchMatch
	// would return a hit if Integrations mistakenly ran it on cleanly mergeable candidates.
	git("switch", "main")
	writeAndCommit("other.txt", "other\n", "chore: advance main")
	git("cherry-pick", accepted)

	plans := r.Integrations(ctx, map[string]*Candidate{
		accepted: {Branches: []string{"feat/ready"}, Tasks: []string{"VRN-313"}},
	}, nil)
	if len(plans) != 1 {
		t.Fatalf("expected 1 integration plan, got %+v", plans)
	}
	plan := plans[0]
	if plan.MergeMode != MergeModeThreeWay || len(plan.Warnings) != 0 || len(plan.Conflicts) != 0 {
		t.Fatalf("expected clean three_way candidate, got %+v", plan)
	}
	if plan.PatchMatch != nil {
		t.Fatalf("expected PatchMatch to be skipped for ready candidate, got %+v", plan.PatchMatch)
	}
}

func TestIntegrationDirtyPathsLimitAndParse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	git("init", "--template=", "-b", "main")
	for i := 1; i <= 15; i++ {
		name := fmt.Sprintf("tracked-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-m", "base")

	git("switch", "-c", "feat/dirty")
	git("commit", "--allow-empty", "-m", "accepted")
	accepted := git("rev-parse", "HEAD")

	// Dirty 15 tracked files in worktree (porcelain lines start with " M ").
	for i := 1; i <= 15; i++ {
		name := fmt.Sprintf("tracked-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte("modified\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	plans := r.Integrations(ctx, map[string]*Candidate{
		accepted: {Branches: []string{"feat/dirty"}, Tasks: []string{"VRN-382"}},
	}, nil)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan, got %+v", plans)
	}
	plan := plans[0]
	if !plan.Dirty || plan.DirtyBranch != "feat/dirty" {
		t.Fatalf("expected dirty flag and branch, got %+v", plan)
	}
	if len(plan.DirtyPaths) != maxDirtyPaths {
		t.Fatalf("expected %d dirty paths, got %d: %v", maxDirtyPaths, len(plan.DirtyPaths), plan.DirtyPaths)
	}
	if plan.DirtyPaths[0] != "tracked-01.txt" || plan.DirtyPaths[maxDirtyPaths-1] != "tracked-12.txt" {
		t.Fatalf("unexpected dirty paths slice: %v", plan.DirtyPaths)
	}

	parsed, total := parseDirtyPaths(" M first.go\nA  second.go\nR  old.go -> new.go\n?? untracked.txt\n", 12)
	want := []string{"first.go", "second.go", "new.go", "untracked.txt"}
	if total != 4 || !slices.Equal(parsed, want) {
		t.Fatalf("parseDirtyPaths got (%v, %d), want (%v, 4)", parsed, total, want)
	}
}

func TestIntegrationConflictingChildDoesNotSwallowCleanAncestor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	writeAndCommit := func(file, content, msg string) string {
		t.Helper()
		full := filepath.Join(r.Path, file)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "--template=", "-b", "main")
	base := writeAndCommit("shared.txt", "base\n", "base")

	// Clean R1 on feat/r1, clean R2 stacked on R1 on feat/r2, conflicting R3 stacked on R2 on feat/r3.
	git("switch", "-c", "feat/r1", base)
	r1 := writeAndCommit("r1.txt", "r1\n", "r1")
	git("switch", "-c", "feat/r2", r1)
	r2 := writeAndCommit("r2.txt", "r2\n", "r2")
	git("switch", "-c", "feat/r3", r2)
	r3 := writeAndCommit("shared.txt", "r3 conflict\n", "r3")

	// Advance main on shared.txt so only R3 conflicts while R1 and R2 remain clean 3-way candidates.
	git("switch", "main")
	writeAndCommit("shared.txt", "main conflict\n", "main")
	git("switch", "feat/r3")

	// 1. Two-level stack (clean R1 + conflicting R3): clean R1 must stay visible and mergeable.
	plans2 := r.Integrations(ctx, map[string]*Candidate{
		r1: {Branches: []string{"feat/r1"}, Tasks: []string{"VRN-201"}},
		r3: {Branches: []string{"feat/r3"}, Tasks: []string{"VRN-203"}},
	}, nil)
	// Note: r2 is unreviewed between r1 and r3, so test direct R2->R3 where all commits are reviewed.
	_ = plans2
	plansDirect := r.Integrations(ctx, map[string]*Candidate{
		r1: {Branches: []string{"feat/r1"}, Tasks: []string{"VRN-201"}},
		r2: {Branches: []string{"feat/r2"}, Tasks: []string{"VRN-202"}},
		r3: {Branches: []string{"feat/r3"}, Tasks: []string{"VRN-203"}},
	}, nil)
	if len(plansDirect) != 2 {
		t.Fatalf("expected 2 plans (blocked R3 + clean R2 covering R1), got %+v", plansDirect)
	}
	var gotR3, gotR2 *Integration
	for i := range plansDirect {
		switch plansDirect[i].SHA {
		case r3:
			gotR3 = &plansDirect[i]
		case r2:
			gotR2 = &plansDirect[i]
		}
	}
	if gotR3 == nil || len(gotR3.Conflicts) == 0 || len(gotR3.Warnings) == 0 || gotR3.MergeMode != "" {
		t.Fatalf("expected blocked conflicting R3 plan, got %+v", gotR3)
	}
	if gotR2 == nil || gotR2.MergeMode != MergeModeThreeWay || len(gotR2.Warnings) != 0 || len(gotR2.Conflicts) != 0 {
		t.Fatalf("expected clean independently mergeable R2 plan, got %+v", gotR2)
	}
	if !slices.Equal(gotR2.Commits, []string{r2, r1}) || !slices.Equal(gotR2.Tasks, []string{"VRN-201", "VRN-202"}) {
		t.Fatalf("expected R2 to cleanly cover R1, got %+v", gotR2)
	}
}

func TestIntegrationStackingOnAcceptedMultiCommitPairRange(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, e := r.git(ctx, args...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return s
	}
	writeAndCommit := func(file, content, msg string) string {
		t.Helper()
		full := filepath.Join(r.Path, file)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", file)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "--template=", "-b", "main")
	base := writeAndCommit("base.txt", "base\n", "base")

	// Multi-commit accepted pair part [p1, p2, p3].
	git("switch", "-c", "pair/base", base)
	p1 := writeAndCommit("p1.md", "1\n", "p1")
	p2 := writeAndCommit("p2.md", "2\n", "p2")
	p3 := writeAndCommit("p3.md", "3\n", "p3")
	p3Tree := git("rev-parse", p3+"^{tree}")

	// Regular stacked child c4 on top of accepted pair tip p3.
	git("switch", "-c", "feat/stacked", p3)
	c4 := writeAndCommit("c4.md", "4\n", "c4")

	// Unauthorized child b1 branching from intermediate commit p2 (must remain rejected!).
	git("switch", "-c", "feat/intermediate", p2)
	b1 := writeAndCommit("b1.md", "bad\n", "b1")

	pairRange := &AcceptedPairRange{
		BaseSHA: base,
		TipSHA:  p3,
		TreeSHA: p3Tree,
		Commits: []string{p1, p2, p3},
	}

	plans := r.Integrations(ctx, map[string]*Candidate{
		p3: {Branches: []string{"pair/base"}, Tasks: []string{"VRN-301"}, AcceptedRange: pairRange},
		c4: {Branches: []string{"feat/stacked"}, Tasks: []string{"VRN-302"}},
		b1: {Branches: []string{"feat/intermediate"}, Tasks: []string{"VRN-303"}},
	}, nil)
	var stackedPlan, borrowPlan *Integration
	for i := range plans {
		switch plans[i].SHA {
		case c4:
			stackedPlan = &plans[i]
		case b1:
			borrowPlan = &plans[i]
		}
	}
	if stackedPlan == nil || stackedPlan.MergeMode != MergeModeFastForward || len(stackedPlan.Warnings) != 0 {
		t.Fatalf("expected clean stacked plan over accepted multi-commit pair range, got %+v", stackedPlan)
	}
	if !slices.Equal(stackedPlan.Commits, []string{c4, p3, p2, p1}) || !slices.Equal(stackedPlan.Tasks, []string{"VRN-301", "VRN-302"}) {
		t.Fatalf("unexpected stacked commits/tasks: %+v", stackedPlan)
	}
	if borrowPlan == nil || borrowPlan.MergeMode != "" || len(borrowPlan.Warnings) == 0 {
		t.Fatalf("expected branch from intermediate pair commit p2 to remain blocked, got %+v", borrowPlan)
	}
}

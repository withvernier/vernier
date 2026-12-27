package gitcheck

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func testStackObject(t *testing.T, r Repository, tree, a, b, subject string) string {
	t.Helper()
	stamp := runPairGit(t, r.Path, "show", "-s", "--format=%ct", a, "--")
	cmd := exec.CommandContext(t.Context(), "git", "-C", r.Path, "commit-tree", tree, "-p", a, "-p", b, "-m", subject)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		prefix := "GIT_" + role + "_"
		cmd.Env = append(cmd.Env, prefix+"NAME=Vernier Stack", prefix+"EMAIL=stack@vernier.local", prefix+"DATE=@"+stamp+" +0000")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("commit-tree: %v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestStackVerifiedAcrossLifecycle(t *testing.T) {
	ctx := t.Context()
	r, base := initPairRangeRepo(t)
	runPairGit(t, r.Path, "switch", "-c", "left")
	a := commitInRepo(t, r.Path, "a", "a", "A")
	runPairGit(t, r.Path, "switch", "-c", "right", base)
	b := commitInRepo(t, r.Path, "b", "b", "B")
	tree := runPairGit(t, r.Path, "merge-tree", "--write-tree", a, b)
	stack := testStackObject(t, r, tree, a, b, "Vernier stack v1")
	runPairGit(t, r.Path, "switch", "-c", "child", stack)
	approved := map[string]bool{a: true, b: true}
	if _, err := r.CheckCandidate(ctx, "child", stack, approved, false); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := r.VerifyAcceptedLineage(ctx, base, stack, approved); err != nil {
		t.Fatalf("lineage: %v", err)
	}
	for _, bad := range []map[string]bool{{a: true}, {a: true, b: false}, {a: true, b: true, stack: false}, {}} {
		if _, err := r.CheckCandidate(ctx, "child", stack, bad, false); err == nil {
			t.Fatalf("accepted partial or blocked set %v", bad)
		}
	}
	for _, bad := range []string{
		testStackObject(t, r, runPairGit(t, r.Path, "rev-parse", a+"^{tree}"), a, b, "Vernier stack v1"),
		testStackObject(t, r, tree, a, b, "manual merge"),
	} {
		if err := r.VerifyAcceptedLineage(ctx, base, bad, approved); err == nil {
			t.Fatal("unreviewed merge accepted")
		}
	}
	child := commitInRepo(t, r.Path, "c", "c", "C")
	if _, err := r.CheckCandidate(ctx, "child", child, approved, true); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := r.CheckCandidate(ctx, "child", child, approved, false); err == nil {
		t.Fatal("unreviewed child accepted")
	}
	pending := map[string]*Candidate{a: {Branches: []string{"left"}}, b: {Branches: []string{"right"}}, child: {Branches: []string{"child"}}}
	for _, blocked := range []map[string]string{nil, {b: "blocked"}, {stack: "blocked"}} {
		found := false
		for _, p := range r.Integrations(ctx, pending, blocked) {
			if p.SHA == child {
				found = true
				if (len(p.Warnings) == 0) != (blocked == nil) {
					t.Fatalf("blocked=%v plan=%+v", blocked, p)
				}
			}
		}
		if !found {
			t.Fatal("no integration for child")
		}
	}
	if runPairGit(t, r.Path, "rev-parse", "main") != base {
		t.Fatal("target branch moved")
	}
}

func TestStackConflictCannotBeRecordedAsJoin(t *testing.T) {
	r, base := initPairRangeRepo(t)
	runPairGit(t, r.Path, "switch", "-c", "left")
	a := commitInRepo(t, r.Path, "same", "a", "A")
	runPairGit(t, r.Path, "switch", "-c", "right", base)
	b := commitInRepo(t, r.Path, "same", "b", "B")
	forged := testStackObject(t, r, runPairGit(t, r.Path, "rev-parse", b+"^{tree}"), a, b, "Vernier stack v1")
	if err := r.VerifyAcceptedLineage(t.Context(), base, forged, map[string]bool{a: true, b: true}); err == nil {
		t.Fatal("conflict resolution must have an explicit review")
	}
}

func TestStackVerifiedWhenAllParentsMergedIntoTarget(t *testing.T) {
	ctx := t.Context()
	r, base := initPairRangeRepo(t)
	runPairGit(t, r.Path, "switch", "-c", "left")
	a := commitInRepo(t, r.Path, "a", "a", "A")
	runPairGit(t, r.Path, "switch", "-c", "right", base)
	b := commitInRepo(t, r.Path, "b", "b", "B")
	tree := runPairGit(t, r.Path, "merge-tree", "--write-tree", a, b)
	stack := testStackObject(t, r, tree, a, b, "Vernier stack v1")
	runPairGit(t, r.Path, "switch", "-c", "child", stack)

	// Merge both stack parents into main before verifying and integrating child.
	runPairGit(t, r.Path, "switch", "main")
	runPairGit(t, r.Path, "merge", "--ff-only", a)
	runPairGit(t, r.Path, "merge", "--no-ff", "-m", "merge right", b)
	mainHead := runPairGit(t, r.Path, "rev-parse", "main")

	if _, err := r.CheckCandidate(ctx, "child", stack, map[string]bool{}, false); err != nil {
		t.Fatalf("start on stack after parents merged: %v", err)
	}
	if err := r.VerifyAcceptedLineage(ctx, mainHead, stack, map[string]bool{}); err != nil {
		t.Fatalf("lineage after parents merged: %v", err)
	}
	for _, bad := range []map[string]bool{{b: false}, {stack: false}} {
		if _, err := r.CheckCandidate(ctx, "child", stack, bad, false); err == nil {
			t.Fatalf("accepted explicitly refused set %v", bad)
		}
	}
	for _, forged := range []string{
		testStackObject(t, r, runPairGit(t, r.Path, "rev-parse", a+"^{tree}"), a, b, "Vernier stack v1"),
		testStackObject(t, r, tree, a, b, "manual merge"),
	} {
		if err := r.VerifyAcceptedLineage(ctx, mainHead, forged, map[string]bool{}); err == nil {
			t.Fatal("forged merge with merged parents accepted")
		}
	}

	runPairGit(t, r.Path, "switch", "child")
	child := commitInRepo(t, r.Path, "c", "c", "C")
	if _, err := r.CheckCandidate(ctx, "child", child, map[string]bool{}, true); err != nil {
		t.Fatalf("submit child after parents merged: %v", err)
	}
	if _, err := r.CheckCandidate(ctx, "child", child, map[string]bool{}, false); err == nil {
		t.Fatal("unreviewed child accepted")
	}

	pending := map[string]*Candidate{child: {Branches: []string{"child"}}}
	for _, blocked := range []map[string]string{nil, {b: "blocked"}, {stack: "blocked"}} {
		found := false
		for _, p := range r.Integrations(ctx, pending, blocked) {
			if p.SHA != child {
				continue
			}
			found = true
			if blocked == nil {
				if len(p.Warnings) != 0 || len(p.Conflicts) != 0 || p.MergeMode != MergeModeThreeWay {
					t.Fatalf("expected clean three-way integration, got plan=%+v", p)
				}
			} else if len(p.Warnings) == 0 {
				t.Fatalf("expected warning for blocked=%v, got plan=%+v", blocked, p)
			}
		}
		if !found {
			t.Fatal("no integration for child")
		}
	}
	if runPairGit(t, r.Path, "rev-parse", "main") != mainHead {
		t.Fatal("target branch moved")
	}
}

package gitcheck

import (
	"strings"
	"testing"
)

func TestCandidateHistoryAndChangedTips(t *testing.T) {
	t.Parallel()
	r, git, write := newDivergenceFixture(t)
	ctx := t.Context()
	git("branch", "outdated")
	git("switch", "-c", "feature")
	git("commit", "--allow-empty", "-m", "returned")
	parent := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "proposed")
	tip := git("rev-parse", "HEAD")
	git("switch", "main")
	write("other.txt", "main\n")
	git("add", "other.txt")
	git("commit", "-m", "unrelated")
	before := snapshotRepo(t, r)
	if _, err := r.CheckCandidate(ctx, "outdated", git("rev-parse", "outdated"), nil, false); err == nil || !strings.Contains(err.Error(), "база устарела") {
		t.Fatalf("outdated base allowed: %v", err)
	}
	if _, err := r.CheckCandidate(ctx, "feature", tip, nil, true); err == nil || !strings.Contains(err.Error(), parent[:7]) {
		t.Fatalf("missing ancestor allowed: %v", err)
	}
	accepted := map[string]bool{parent: true}
	if _, err := r.CheckCandidate(ctx, "feature", tip, accepted, false); err == nil || !strings.Contains(err.Error(), tip[:7]) {
		t.Fatalf("unreviewed start allowed: %v", err)
	}
	d, err := r.CheckCandidate(ctx, "feature", tip, accepted, true)
	if err != nil || d.Status != DivergenceNonFastForward {
		t.Fatalf("independent change: %+v %v", d, err)
	}
	assertSnapshotEqual(t, before, snapshotRepo(t, r))
	git("commit", "--allow-empty", "-m", "new main")
	if r.StillCurrent(ctx, d) {
		t.Fatal("moved target ignored")
	}
	git("switch", "feature")
	git("commit", "--allow-empty", "-m", "new tip")
	if _, err := r.CheckCandidate(ctx, "feature", tip, accepted, true); err == nil {
		t.Fatal("moved branch ignored")
	}
}

func TestCandidateConflictingPaths(t *testing.T) {
	t.Parallel()
	r, git, write := newDivergenceFixture(t)
	git("switch", "-c", "feature")
	write("shared.txt", "feature\n")
	git("commit", "-am", "work")
	tip := git("rev-parse", "HEAD")
	git("switch", "main")
	write("shared.txt", "main\n")
	git("commit", "-am", "main")
	before := snapshotRepo(t, r)
	if _, err := r.CheckCandidate(t.Context(), "feature", tip, nil, true); err == nil || !strings.Contains(err.Error(), "shared.txt") {
		t.Fatal(err)
	}
	assertSnapshotEqual(t, before, snapshotRepo(t, r))
}

func TestCandidateChecksSecondParent(t *testing.T) {
	t.Parallel()
	r, git, _ := newDivergenceFixture(t)
	git("switch", "-c", "side")
	git("commit", "--allow-empty", "-m", "unreviewed")
	side := git("rev-parse", "HEAD")
	git("switch", "-c", "work", "main")
	git("commit", "--allow-empty", "-m", "reviewed")
	approved := git("rev-parse", "HEAD")
	git("merge", "--no-ff", "side", "-m", "join")
	tip := git("rev-parse", "HEAD")
	if _, err := r.CheckCandidate(t.Context(), "work", tip, map[string]bool{approved: true}, true); err == nil || !strings.Contains(err.Error(), side[:7]) {
		t.Fatalf("unreviewed second parent: %v", err)
	}
}

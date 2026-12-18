package gitcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindPatchMatchCherryPickAndRebase(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeCommit := func(file, content, msg string) string {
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
	writeCommit("app.txt", "line1\nline2\nline3\n", "init: base")

	git("switch", "-c", "feat/patch")
	accepted := writeCommit("feature.txt", "alpha\nbeta\n", "feat: original patch")

	// Advance main on a disjoint file, then cherry-pick the accepted commit onto main (new SHA, same patch-id).
	git("switch", "main")
	writeCommit("other.txt", "unrelated change\n", "chore: move main")
	git("cherry-pick", accepted)
	cherryPicked := git("rev-parse", "HEAD")
	if cherryPicked == accepted {
		t.Fatalf("expected cherry-pick to create a distinct SHA")
	}

	wantPatchID, err := r.CommitPatchID(ctx, accepted)
	if err != nil || wantPatchID == "" {
		t.Fatalf("expected non-empty patch-id for accepted commit, got %q err=%v", wantPatchID, err)
	}
	gotPatchID, err := r.CommitPatchID(ctx, cherryPicked)
	if err != nil || gotPatchID != wantPatchID {
		t.Fatalf("expected matching patch-id %q, got %q err=%v", wantPatchID, gotPatchID, err)
	}

	hint := r.FindPatchMatch(ctx, accepted, cherryPicked, 50)
	if hint == nil {
		t.Fatalf("expected PatchHint for cherry-picked commit, got nil")
	}
	if hint.Commit != cherryPicked || hint.PatchID != wantPatchID || hint.Method != "patch_id" {
		t.Fatalf("unexpected PatchHint: %+v", hint)
	}
	if hint.Subject != "feat: original patch" {
		t.Fatalf("expected subject %q, got %q", "feat: original patch", hint.Subject)
	}
	if !strings.Contains(hint.Note, "patch-id") || !strings.Contains(hint.Note, "L0") {
		t.Fatalf("expected Russian L0 note in PatchHint, got %q", hint.Note)
	}

	// Rebased commit with a different commit message and shifted context still matches by patch-id.
	git("switch", "-c", "feat/shift", "main~2")
	shiftedAccepted := writeCommit("shift.txt", "one\ntwo\n", "feat: shift original")
	git("switch", "-c", "rebased", "main")
	git("cherry-pick", "--no-commit", shiftedAccepted)
	git("commit", "-m", "feat: rebased with edited message")
	rebasedHead := git("rev-parse", "HEAD")

	rebasedHint := r.FindPatchMatch(ctx, shiftedAccepted, rebasedHead, 0)
	if rebasedHint == nil || rebasedHint.Commit != rebasedHead || rebasedHint.Subject != "feat: rebased with edited message" {
		t.Fatalf("expected PatchHint for rebased commit, got %+v", rebasedHint)
	}
}

func TestFindPatchMatchIgnoresAncestorAndUnrelatedCommits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeCommit := func(file, content, msg string) string {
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
	base := writeCommit("base.txt", "base\n", "base")
	merged := writeCommit("merged.txt", "already merged\n", "feat: already in main")
	mainHead := writeCommit("later.txt", "later\n", "chore: later on main")

	// Already-included ancestor commit must return nil (no heuristic needed when strict L0 holds).
	if hint := r.FindPatchMatch(ctx, merged, mainHead, 50); hint != nil {
		t.Fatalf("expected nil PatchHint for already-merged ancestor, got %+v", hint)
	}
	if hint := r.FindPatchMatch(ctx, mainHead, mainHead, 50); hint != nil {
		t.Fatalf("expected nil PatchHint when acceptedSHA == targetHead, got %+v", hint)
	}

	// Unrelated commit on a side branch must not match anything on main.
	git("switch", "-c", "feat/unrelated", base)
	unrelated := writeCommit("unrelated.txt", "totally different\n", "feat: unrelated")
	if hint := r.FindPatchMatch(ctx, unrelated, mainHead, 50); hint != nil {
		t.Fatalf("expected nil PatchHint for unrelated commit, got %+v", hint)
	}

	// Empty commit must produce empty patch-id and nil hint.
	git("commit", "--allow-empty", "-m", "empty")
	emptySHA := git("rev-parse", "HEAD")
	if pid, err := r.CommitPatchID(ctx, emptySHA); err != nil || pid != "" {
		t.Fatalf("expected empty patch-id for empty commit, got %q err=%v", pid, err)
	}
	if hint := r.FindPatchMatch(ctx, emptySHA, mainHead, 50); hint != nil {
		t.Fatalf("expected nil PatchHint for empty commit, got %+v", hint)
	}

	// Invalid SHA must be rejected safely.
	if _, err := r.CommitPatchID(ctx, "--not-a-sha"); err == nil {
		t.Fatalf("expected error for invalid SHA")
	}
	if hint := r.FindPatchMatch(ctx, "bad", mainHead, 50); hint != nil {
		t.Fatalf("expected nil PatchHint for invalid SHA, got %+v", hint)
	}
}

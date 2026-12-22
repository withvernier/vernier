package coordination_test

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/coordination"
)

func TestRevertAutoMergeGitReturnsNewRevertSHAWhenHeadAdvanced(t *testing.T) {
	r := newUndoTestRepo(t)
	r.write("base.txt", "base")
	pre := r.commit("base")

	r.git("switch", "-c", "feat")
	r.write("feature.txt", "feat")
	merged := r.commit("feat")

	r.git("switch", "main")
	r.git("merge", "--ff-only", "feat")
	r.write("later.txt", "later")
	headBefore := r.commit("later")

	revertSHA, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
	if err != nil {
		t.Fatalf("RevertAutoMergeGit failed: %v", err)
	}
	actualHead := r.git("rev-parse", "HEAD")
	if revertSHA != actualHead {
		t.Fatalf("returned revertSHA=%q, actual HEAD=%q", revertSHA, actualHead)
	}
	if revertSHA == "" || revertSHA == pre || revertSHA == merged || revertSHA == headBefore {
		t.Fatalf("expected distinct new revert commit SHA, got %q (pre=%q merged=%q head=%q)", revertSHA, pre, merged, headBefore)
	}
	if parent := r.git("rev-parse", "HEAD^"); parent != headBefore {
		t.Fatalf("revert commit parent = %q, want %q", parent, headBefore)
	}
	files := strings.Fields(r.git("ls-files"))
	slices.Sort(files)
	if !slices.Equal(files, []string{"base.txt", "later.txt"}) {
		t.Fatalf("files after revert = %v, want [base.txt later.txt]", files)
	}
	if status := r.git("status", "--porcelain"); status != "" {
		t.Fatalf("expected clean working tree after revert, got %q", status)
	}
}

func TestRevertAutoMergeGitSafetyWhenHeadAdvanced(t *testing.T) {
	t.Run("rejects_non_ancestor_merged_sha", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base.txt", "base")
		pre := r.commit("base")

		r.git("switch", "-c", "side")
		r.write("side.txt", "side")
		mergedOnSide := r.commit("side")

		r.git("switch", "main")
		r.write("later.txt", "later")
		headBefore := r.commit("later")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, mergedOnSide); err == nil {
			t.Fatal("expected error when mergedSHA is not an ancestor of head")
		}
		if head := r.git("rev-parse", "HEAD"); head != headBefore {
			t.Fatalf("HEAD changed to %q, want %q", head, headBefore)
		}
	})

	t.Run("rejects_non_checkout_branch_when_head_advanced", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base.txt", "base")
		pre := r.commit("base")

		r.write("feat.txt", "feat")
		merged := r.commit("feat")

		r.write("later.txt", "later")
		headBefore := r.commit("later")

		r.git("switch", "-c", "other")
		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged); err == nil {
			t.Fatal("expected error when target branch is not checked out and head != mergedSHA")
		}
		if mainHead := r.git("rev-parse", "main"); mainHead != headBefore {
			t.Fatalf("main ref changed to %q, want %q", mainHead, headBefore)
		}
	})

	t.Run("rejects_empty_range_when_head_advanced", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base.txt", "base")
		pre := r.commit("base")

		r.write("later.txt", "later")
		headBefore := r.commit("later")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, pre); err == nil {
			t.Fatal("expected error for empty preMergeSHA..mergedSHA range")
		}
		if head := r.git("rev-parse", "HEAD"); head != headBefore {
			t.Fatalf("HEAD changed to %q, want %q", head, headBefore)
		}
	})

	t.Run("update_ref_resets_non_checkout_branch_when_head_matches_merged", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base.txt", "base")
		pre := r.commit("base")

		r.write("feat.txt", "feat")
		merged := r.commit("feat")

		r.git("switch", "-c", "other", pre)
		reverted, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), merged, pre, merged)
		if err != nil {
			t.Fatalf("expected non-checkout reset to succeed: %v", err)
		}
		if reverted != pre {
			t.Fatalf("reverted=%q, want %q", reverted, pre)
		}
		if mainHead := r.git("rev-parse", "main"); mainHead != pre {
			t.Fatalf("main ref=%q, want %q", mainHead, pre)
		}
	})
}

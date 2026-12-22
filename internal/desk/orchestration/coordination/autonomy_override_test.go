package coordination_test

import (
	"os"
	"path/filepath"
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

func TestRevertAutoMergeGitIgnoredCollisions(t *testing.T) {
	t.Run("blocks_reset_when_deleted_file_is_gitignored_and_recreated_locally", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "base")
		r.write(".gitignore", "base\n")
		merged := r.commit("remove base and ignore it")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("base", "user local content")

		sha, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), merged, pre, merged)
		if err == nil {
			t.Fatalf("expected collision error for gitignored local file, got sha=%s", sha)
		}
		if !strings.Contains(err.Error(), "неотслеживаемый") {
			t.Fatalf("expected explicit untracked/ignored collision error, got: %v", err)
		}
		assertLocalFileContent(t, r.dir, "base", "user local content")
		if head := r.git("rev-parse", "HEAD"); head != merged {
			t.Fatalf("HEAD changed to %q, want %q", head, merged)
		}
	})

	t.Run("blocks_revert_when_head_advanced_and_deleted_file_is_gitignored", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "base")
		r.write(".gitignore", "base\n")
		merged := r.commit("remove base and ignore it")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("later.txt", "later")
		headBefore := r.commit("later")
		r.write("base", "user local content")

		sha, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
		if err == nil {
			t.Fatalf("expected collision error for gitignored local file on revert, got sha=%s", sha)
		}
		assertLocalFileContent(t, r.dir, "base", "user local content")
		if head := r.git("rev-parse", "HEAD"); head != headBefore {
			t.Fatalf("HEAD changed to %q, want %q", head, headBefore)
		}
	})

	t.Run("blocks_when_ignored_dir_pattern_covers_restored_file", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("dir/a.txt", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "dir/a.txt")
		r.write(".gitignore", "dir/\n")
		merged := r.commit("remove dir/a.txt and ignore dir")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("dir/a.txt", "user local dir content")

		sha, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), merged, pre, merged)
		if err == nil {
			t.Fatalf("expected collision error for file inside ignored dir, got sha=%s", sha)
		}
		assertLocalFileContent(t, r.dir, "dir/a.txt", "user local dir content")
		if head := r.git("rev-parse", "HEAD"); head != merged {
			t.Fatalf("HEAD changed to %q, want %q", head, merged)
		}
	})

	t.Run("blocks_when_ignored_nested_file_collides_with_restored_file_path", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("generated", "original file")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "generated")
		r.write(".gitignore", "generated/local.txt\n")
		merged := r.commit("remove generated file and ignore nested path")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("generated/local.txt", "user local nested content")

		sha, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), merged, pre, merged)
		if err == nil {
			t.Fatalf("expected collision error for nested ignored file under restored path, got sha=%s", sha)
		}
		assertLocalFileContent(t, r.dir, "generated/local.txt", "user local nested content")
		if head := r.git("rev-parse", "HEAD"); head != merged {
			t.Fatalf("HEAD changed to %q, want %q", head, merged)
		}
	})
}

func TestRevertAutoMergeGitUnrelatedIgnoredAllowed(t *testing.T) {
	t.Run("allows_reset_with_unrelated_ignored_file_and_dir", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		r.write(".gitignore", "unrelated.tmp\nbuild/\n")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("added.txt", "added")
		merged := r.commit("add file")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("unrelated.tmp", "keep tmp")
		r.write("build/tmp.log", "keep log")

		reverted, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), merged, pre, merged)
		if err != nil {
			t.Fatalf("expected unrelated ignored files not to block reset, got: %v", err)
		}
		if reverted != pre {
			t.Fatalf("reverted=%q, want %q", reverted, pre)
		}
		if head := r.git("rev-parse", "HEAD"); head != pre {
			t.Fatalf("HEAD=%q, want %q", head, pre)
		}
		assertLocalFileContent(t, r.dir, "unrelated.tmp", "keep tmp")
		assertLocalFileContent(t, r.dir, "build/tmp.log", "keep log")
	})

	t.Run("allows_revert_when_head_advanced_with_unrelated_ignored_file", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		r.write(".gitignore", "unrelated.tmp\n")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("added.txt", "added")
		merged := r.commit("add file")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("later.txt", "later")
		headBefore := r.commit("later")
		r.write("unrelated.tmp", "keep tmp")

		revertSHA, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
		if err != nil {
			t.Fatalf("expected unrelated ignored file not to block revert, got: %v", err)
		}
		if revertSHA == "" || revertSHA == headBefore {
			t.Fatalf("expected new revert commit SHA, got %q (headBefore=%q)", revertSHA, headBefore)
		}
		assertLocalFileContent(t, r.dir, "unrelated.tmp", "keep tmp")
	})
}

func assertLocalFileContent(t *testing.T, dir, rel, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	if string(data) != want {
		t.Fatalf("%s content = %q, want %q", rel, string(data), want)
	}
}

package coordination_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestRevertAutoMergeGitCleanupOnContextCancel(t *testing.T) {
	t.Run("cancels_context_between_revert_no_commit_and_commit", func(t *testing.T) {
		r, pre, merged, headBefore := newRangeRevertRepo(t)
		r.write("keep.tmp", "keep-untracked")

		tmp := t.TempDir()
		marker := filepath.Join(tmp, "commit-reached")
		stagedSnap := filepath.Join(tmp, "staged-status")
		installGitShim(t, fmt.Sprintf(`
if [ "$subcmd" = "commit" ]; then
  "$REAL_GIT" -C %q status --porcelain --untracked-files=no > %q
  : > %q
  mv %q %q
  exec sleep 30
fi
`, r.dir, stagedSnap, marker+".tmp", marker+".tmp", marker))

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopWatcher := cancelOnMarkerFile(t, marker, cancel)

		_, err := coordination.RevertAutoMergeGit(ctx, r.repo(), headBefore, pre, merged)
		stopWatcher()

		if err == nil {
			t.Fatal("expected error when context is canceled between revert --no-commit and commit")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled error, got: %v", err)
		}
		snapBytes, readErr := os.ReadFile(stagedSnap)
		if readErr != nil {
			t.Fatalf("read staged snapshot: %v", readErr)
		}
		snap := string(snapBytes)
		if !strings.Contains(snap, "D  a") || !strings.Contains(snap, "D  b") {
			t.Fatalf("expected staged deletions before cancel, got %q", snap)
		}
		assertCleanRepoAfterFailedRevert(t, r, headBefore, "keep.tmp", "keep-untracked")
		assertLocalFileContent(t, r.dir, "a", "A")
		assertLocalFileContent(t, r.dir, "b", "B")
	})

	t.Run("single_commit_revert_conflict_cleans_up_under_canceled_context", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "base")
		pre := r.commit("base")
		r.write("a", "A")
		merged := r.commit("A")
		r.write("a", "C")
		headBefore := r.commit("C")
		r.write("keep.tmp", "keep-untracked")

		marker := filepath.Join(t.TempDir(), "conflict-reached")
		installGitShim(t, fmt.Sprintf(`
if [ "$subcmd" = "revert" ]; then
  is_abort=0
  for arg in "$@"; do
    if [ "$arg" = "--abort" ]; then
      is_abort=1
      break
    fi
  done
  if [ "$is_abort" -eq 0 ]; then
    set +e
    "$REAL_GIT" "$@"
    rc=$?
    set -e
    if [ "$rc" -ne 0 ]; then
      : > %q
      mv %q %q
      exec sleep 30
    fi
    exit 0
  fi
fi
`, marker+".tmp", marker+".tmp", marker))

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopWatcher := cancelOnMarkerFile(t, marker, cancel)

		_, err := coordination.RevertAutoMergeGit(ctx, r.repo(), headBefore, pre, merged)
		stopWatcher()

		if err == nil {
			t.Fatal("expected error on conflicting single-commit revert")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled error, got: %v", err)
		}
		assertCleanRepoAfterFailedRevert(t, r, headBefore, "keep.tmp", "keep-untracked")
		assertLocalFileContent(t, r.dir, "a", "C")
	})
}

func TestRevertAutoMergeGitCleanupFallbacksAndErrors(t *testing.T) {
	t.Run("resets_staged_changes_via_reset_merge_when_revert_head_missing", func(t *testing.T) {
		r, pre, merged, headBefore := newRangeRevertRepo(t)
		r.write("keep.tmp", "keep-untracked")

		installGitShim(t, fmt.Sprintf(`
if [ "$subcmd" = "commit" ]; then
  rm -f %q %q %q
  echo "simulated commit failure without REVERT_HEAD" >&2
  exit 1
fi
`, filepath.Join(r.dir, ".git", "REVERT_HEAD"), filepath.Join(r.dir, ".git", "MERGE_MSG"), filepath.Join(r.dir, ".git", "AUTO_MERGE")))

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged); err == nil {
			t.Fatal("expected error on simulated commit failure")
		}
		assertCleanRepoAfterFailedRevert(t, r, headBefore, "keep.tmp", "keep-untracked")
		assertLocalFileContent(t, r.dir, "a", "A")
		assertLocalFileContent(t, r.dir, "b", "B")
	})

	t.Run("reports_cleanup_error_when_revert_abort_fails", func(t *testing.T) {
		r, pre, merged, headBefore := newRangeRevertRepo(t)

		installGitShim(t, `
if [ "$subcmd" = "commit" ]; then
  echo "simulated commit failure" >&2
  exit 1
fi
if [ "$subcmd" = "revert" ]; then
  for arg in "$@"; do
    if [ "$arg" = "--abort" ]; then
      echo "simulated abort failure" >&2
      exit 1
    fi
  done
fi
`)

		_, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
		if err == nil {
			t.Fatal("expected error when commit and revert --abort both fail")
		}
		if !strings.Contains(err.Error(), "ручное восстановление") {
			t.Fatalf("expected manual recovery notice in error, got: %v", err)
		}
		if !strings.Contains(err.Error(), "simulated abort failure") {
			t.Fatalf("expected abort failure details in error, got: %v", err)
		}
		if head := r.git("rev-parse", "HEAD"); head != headBefore {
			t.Fatalf("HEAD changed to %q, want %q", head, headBefore)
		}
	})
}

func newRangeRevertRepo(t *testing.T) (r *undoTestRepo, pre, merged, headBefore string) {
	t.Helper()
	r = newUndoTestRepo(t)
	r.write("base", "base")
	pre = r.commit("base")
	r.write("a", "A")
	r.commit("A")
	r.write("b", "B")
	merged = r.commit("B")
	r.write("c", "C")
	headBefore = r.commit("C")
	return r, pre, merged, headBefore
}

func installGitShim(t *testing.T, hook string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	shimDir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
set -eu
REAL_GIT=%q
subcmd=""
next_is_optval=0
for arg in "$@"; do
  if [ "$next_is_optval" -eq 1 ]; then
    next_is_optval=0
    continue
  fi
  case "$arg" in
    -C|-c) next_is_optval=1 ;;
    -*) ;;
    *) subcmd="$arg"; break ;;
  esac
done
%s
exec "$REAL_GIT" "$@"
`, realGit, hook)
	shimPath := filepath.Join(shimDir, "git")
	if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write git shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func cancelOnMarkerFile(t *testing.T, marker string, cancel context.CancelFunc) func() {
	t.Helper()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			if _, err := os.Stat(marker); err == nil {
				cancel()
				return
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func assertCleanRepoAfterFailedRevert(t *testing.T, r *undoTestRepo, wantHead, untrackedRel, untrackedWant string) {
	t.Helper()
	if head := r.git("rev-parse", "HEAD"); head != wantHead {
		t.Fatalf("HEAD changed to %q, want %q", head, wantHead)
	}
	if status := r.git("status", "--porcelain", "--untracked-files=no"); status != "" {
		t.Fatalf("expected clean tracked status after failed revert, got %q", status)
	}
	if staged := r.git("diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("expected empty index after failed revert, got %q", staged)
	}
	if fullStatus := r.git("status", "--porcelain"); fullStatus != "?? "+untrackedRel {
		t.Fatalf("status --porcelain = %q, want %q", fullStatus, "?? "+untrackedRel)
	}
	assertLocalFileContent(t, r.dir, untrackedRel, untrackedWant)
	active, err := r.repo().CheckoutTarget(t.Context())
	if err != nil {
		t.Fatalf("CheckoutTarget after failed revert failed: %v", err)
	}
	if !active {
		t.Fatal("expected CheckoutTarget to report active target branch")
	}
}

package coordination_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/gitcheck"
)

type undoTestRepo struct {
	t   *testing.T
	dir string
}

func newUndoTestRepo(t *testing.T) *undoTestRepo {
	t.Helper()
	dir := t.TempDir()
	r := &undoTestRepo{t: t, dir: dir}
	r.git("init", "--template=", "-b", "main")
	r.git("config", "user.name", "Test")
	r.git("config", "user.email", "test@example.invalid")
	return r
}

func (r *undoTestRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = merge.ScratchGitEnv("", "", "")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (r *undoTestRepo) write(rel, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.t.Fatalf("write %s: %v", rel, err)
	}
}

func (r *undoTestRepo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-m", msg)
	return r.git("rev-parse", "HEAD")
}

func (r *undoTestRepo) repo() gitcheck.Repository {
	return gitcheck.Repository{Key: "repo", Path: r.dir, Branch: "main"}
}

func TestRevertAutoMergeGitAuditCases(t *testing.T) {
	t.Run("collision_protects_untracked_file_overwriting_deleted_base", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "base")
		merged := r.commit("merged")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("base", "LOCAL")

		sha, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), r.git("rev-parse", "HEAD"), pre, merged)
		if err == nil {
			t.Fatalf("expected collision error when untracked file conflicts with restored path, got sha=%s", sha)
		}
		if !strings.Contains(err.Error(), "неотслеживаемый") {
			t.Fatalf("expected explicit untracked collision error, got: %v", err)
		}
		data, readErr := os.ReadFile(filepath.Join(r.dir, "base"))
		if readErr != nil || string(data) != "LOCAL" {
			t.Fatalf("local untracked base must remain LOCAL, got (%q, err=%v)", string(data), readErr)
		}
		if head := r.git("rev-parse", "HEAD"); head != merged {
			t.Fatalf("HEAD must remain untouched at %s, got %s", merged, head)
		}
	})

	t.Run("chain_reverts_entire_fast_forward_range_atomically", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("a", "A")
		r.commit("A")
		r.write("b", "B")
		merged := r.commit("B")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("c", "C")
		headBefore := r.commit("C")

		revertedSHA, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
		if err != nil {
			t.Fatalf("expected atomic chain revert to succeed, got error: %v", err)
		}
		if revertedSHA == "" || revertedSHA == headBefore {
			t.Fatalf("expected new revert commit SHA, got %q (before=%q)", revertedSHA, headBefore)
		}
		files := strings.Fields(r.git("ls-files"))
		slices.Sort(files)
		want := []string{"base", "c"}
		if !slices.Equal(files, want) {
			t.Fatalf("tracked files after chain revert = %v, want %v", files, want)
		}
		if status := r.git("status", "--porcelain"); status != "" {
			t.Fatalf("expected clean working tree after chain revert, got %q", status)
		}
	})

	t.Run("control_protects_modified_tracked_file", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("a", "A")
		r.commit("A")
		r.write("b", "B")
		merged := r.commit("B")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("base", "LOCAL")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), r.git("rev-parse", "HEAD"), pre, merged); err == nil {
			t.Fatalf("expected dirty tracked file to block revert")
		}
		data, readErr := os.ReadFile(filepath.Join(r.dir, "base"))
		if readErr != nil || string(data) != "LOCAL" {
			t.Fatalf("modified tracked base must remain LOCAL, got (%q, err=%v)", string(data), readErr)
		}
	})
}

func TestRevertAutoMergeGitEdgeCases(t *testing.T) {
	t.Run("untracked_parent_or_child_segment_collision_blocked", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("dir/sub.txt", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.git("rm", "dir/sub.txt")
		merged := r.commit("remove dir/sub.txt")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("dir", "LOCAL_FILE")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), r.git("rev-parse", "HEAD"), pre, merged); err == nil {
			t.Fatalf("expected untracked path segment collision to block revert")
		}
		data, readErr := os.ReadFile(filepath.Join(r.dir, "dir"))
		if readErr != nil || string(data) != "LOCAL_FILE" {
			t.Fatalf("untracked dir file must remain LOCAL_FILE, got (%q, err=%v)", string(data), readErr)
		}
	})

	t.Run("unrelated_untracked_file_preserved_on_reset", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("added", "A")
		merged := r.commit("add file")

		r.git("switch", "main")
		r.git("merge", "--ff-only", "feat")
		r.write("scratch.tmp", "KEEP_ME")

		reverted, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), r.git("rev-parse", "HEAD"), pre, merged)
		if err != nil {
			t.Fatalf("expected revert with unrelated untracked file to succeed: %v", err)
		}
		if reverted != pre {
			t.Fatalf("reverted=%s, want %s", reverted, pre)
		}
		data, readErr := os.ReadFile(filepath.Join(r.dir, "scratch.tmp"))
		if readErr != nil || string(data) != "KEEP_ME" {
			t.Fatalf("unrelated untracked file must be preserved, got (%q, err=%v)", string(data), readErr)
		}
	})
}

func TestRevertAutoMergeGitHistoryEdgeCases(t *testing.T) {
	t.Run("single_merge_commit_with_later_head_uses_mainline_1", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "feat")
		r.write("a", "A")
		r.commit("A")
		r.write("b", "B")
		r.commit("B")

		r.git("switch", "main")
		r.git("merge", "--no-ff", "-m", "merge feat", "feat")
		merged := r.git("rev-parse", "HEAD")

		r.write("c", "C")
		headBefore := r.commit("C")

		reverted, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged)
		if err != nil {
			t.Fatalf("expected non-ff merge revert to succeed: %v", err)
		}
		if reverted == headBefore {
			t.Fatalf("expected new revert commit")
		}
		files := strings.Fields(r.git("ls-files"))
		slices.Sort(files)
		if !slices.Equal(files, []string{"base", "c"}) {
			t.Fatalf("files after merge revert = %v, want [base c]", files)
		}
	})

	t.Run("nonlinear_range_with_internal_merge_rejected_explicitly", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		pre := r.commit("base")

		r.git("switch", "-c", "side")
		r.write("side.txt", "S")
		r.commit("side")

		r.git("switch", "main")
		r.write("a", "A")
		r.commit("A")
		r.git("merge", "--no-ff", "-m", "merge side", "side")
		merged := r.git("rev-parse", "HEAD")

		r.write("c", "C")
		headBefore := r.commit("C")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), headBefore, pre, merged); err == nil {
			t.Fatalf("expected nonlinear chain with merge commits to be rejected")
		}
		if head := r.git("rev-parse", "HEAD"); head != headBefore {
			t.Fatalf("HEAD must remain %s after rejected nonlinear revert, got %s", headBefore, head)
		}
	})

	t.Run("non_ancestor_pre_merge_rejected", func(t *testing.T) {
		r := newUndoTestRepo(t)
		r.write("base", "original")
		r.commit("base")

		r.git("switch", "-c", "other")
		r.write("other", "O")
		notAncestor := r.commit("other")

		r.git("switch", "main")
		r.write("a", "A")
		merged := r.commit("A")
		r.write("c", "C")
		head := r.commit("C")

		if _, err := coordination.RevertAutoMergeGit(t.Context(), r.repo(), head, notAncestor, merged); err == nil {
			t.Fatalf("expected non-ancestor preMergeSHA to be rejected")
		}
	})
}

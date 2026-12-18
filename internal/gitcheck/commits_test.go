package gitcheck

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func initCommitWalkRepo(t *testing.T) (Repository, func(args ...string) string, func(rel, content string)) {
	t.Helper()
	dir := t.TempDir()
	r := Repository{Key: "test", Path: dir, Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return out
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main", "--template=")
	write("README.md", "init\n")
	git("add", "README.md")
	git("commit", "-m", "chore: init")
	return r, git, write
}

func TestWalkFirstParentCommitsEmptyAndSameRange(t *testing.T) {
	t.Parallel()
	r, git, _ := initCommitWalkRepo(t)
	head := git("rev-parse", "HEAD")

	res, err := r.WalkFirstParentCommits(t.Context(), "", head, 20)
	if err != nil {
		t.Fatalf("empty fromSHA: %v", err)
	}
	if res.NonFastForward || len(res.Commits) != 0 {
		t.Fatalf("expected empty result for empty fromSHA, got %+v", res)
	}

	res, err = r.WalkFirstParentCommits(t.Context(), head, head, 20)
	if err != nil {
		t.Fatalf("same range: %v", err)
	}
	if res.NonFastForward || len(res.Commits) != 0 {
		t.Fatalf("expected empty result for same range, got %+v", res)
	}
}

func TestWalkFirstParentCommitsNormalRange(t *testing.T) {
	t.Parallel()
	r, git, write := initCommitWalkRepo(t)
	base := git("rev-parse", "HEAD")

	write("pkg/a.go", "package pkg\n")
	write("pkg/b.go", "package pkg\n")
	git("add", "pkg/a.go", "pkg/b.go")
	git("commit", "-m", "feat: add a and b")
	c1 := git("rev-parse", "HEAD")

	git("commit", "--allow-empty", "-m", "chore: empty marker")
	c2 := git("rev-parse", "HEAD")

	write("pkg/c.go", "package pkg\n")
	git("add", "pkg/c.go")
	git("commit", "-m", "feat: add c")
	c3 := git("rev-parse", "HEAD")

	res, err := r.WalkFirstParentCommits(t.Context(), base, c3, 20)
	if err != nil {
		t.Fatalf("WalkFirstParentCommits: %v", err)
	}
	if res.NonFastForward {
		t.Fatal("expected fast-forward walk")
	}
	if len(res.Commits) != 3 {
		t.Fatalf("got %d commits, want 3: %+v", len(res.Commits), res.Commits)
	}

	if res.Commits[0].SHA != c3 || res.Commits[0].ParentSHA != c2 || res.Commits[0].Subject != "feat: add c" {
		t.Fatalf("unexpected commit[0]: %+v", res.Commits[0])
	}
	if !slices.Equal(res.Commits[0].Files, []string{"pkg/c.go"}) {
		t.Fatalf("commit[0] files=%v, want [pkg/c.go]", res.Commits[0].Files)
	}
	if res.Commits[0].Author == "" || res.Commits[0].CommittedAt == "" {
		t.Fatalf("missing author/committed_at: %+v", res.Commits[0])
	}

	if res.Commits[1].SHA != c2 || len(res.Commits[1].Files) != 0 {
		t.Fatalf("unexpected empty commit[1]: %+v", res.Commits[1])
	}

	if res.Commits[2].SHA != c1 || res.Commits[2].ParentSHA != base {
		t.Fatalf("unexpected commit[2]: %+v", res.Commits[2])
	}
	if !slices.Equal(res.Commits[2].Files, []string{"pkg/a.go", "pkg/b.go"}) {
		t.Fatalf("commit[2] files=%v, want [pkg/a.go pkg/b.go]", res.Commits[2].Files)
	}
}

func TestWalkFirstParentCommitsThreeWayMerge(t *testing.T) {
	t.Parallel()
	r, git, write := initCommitWalkRepo(t)
	base := git("rev-parse", "HEAD")

	git("switch", "-c", "feat/branch")
	write("feat/one.go", "package feat\n")
	git("add", "feat/one.go")
	git("commit", "-m", "feat: side commit 1")
	write("feat/two.go", "package feat\n")
	git("add", "feat/two.go")
	git("commit", "-m", "feat: side commit 2")

	git("switch", "main")
	write("main.txt", "main work\n")
	git("add", "main.txt")
	git("commit", "-m", "chore: main work")
	mainParent := git("rev-parse", "HEAD")

	git("merge", "--no-ff", "feat/branch", "-m", "merge: integrate feat/branch")
	mergeSHA := git("rev-parse", "HEAD")

	res, err := r.WalkFirstParentCommits(t.Context(), base, mergeSHA, 20)
	if err != nil {
		t.Fatalf("WalkFirstParentCommits merge: %v", err)
	}
	if res.NonFastForward {
		t.Fatal("expected fast-forward walk across merge")
	}
	// First-parent walk must include ONLY mergeSHA and mainParent, skipping side-branch commits.
	if len(res.Commits) != 2 {
		t.Fatalf("got %d commits, want 2 first-parent commits: %+v", len(res.Commits), res.Commits)
	}
	mergeCommit := res.Commits[0]
	if mergeCommit.SHA != mergeSHA || mergeCommit.ParentSHA != mainParent {
		t.Fatalf("unexpected merge commit metadata: %+v", mergeCommit)
	}
	if !slices.Equal(mergeCommit.Files, []string{"feat/one.go", "feat/two.go"}) {
		t.Fatalf("merge commit files=%v, want [feat/one.go feat/two.go]", mergeCommit.Files)
	}
	if res.Commits[1].SHA != mainParent || !slices.Equal(res.Commits[1].Files, []string{"main.txt"}) {
		t.Fatalf("unexpected mainParent commit: %+v", res.Commits[1])
	}
}

func TestWalkFirstParentCommitsNonFastForward(t *testing.T) {
	t.Parallel()
	r, git, write := initCommitWalkRepo(t)
	base := git("rev-parse", "HEAD")

	// Old tip before force-push/rewind.
	write("old.txt", "old\n")
	git("add", "old.txt")
	git("commit", "-m", "old commit")
	oldTip := git("rev-parse", "HEAD")

	// Rewind main to base and create 12 new commits to verify min(maxCount, 10) cap.
	git("reset", "--hard", base)
	for i := range 12 {
		name := filepath.Join("new", string(rune('a'+i))+".txt")
		write(name, "data\n")
		git("add", name)
		git("commit", "-m", "rewritten commit")
	}
	newTip := git("rev-parse", "HEAD")

	res, err := r.WalkFirstParentCommits(t.Context(), oldTip, newTip, 50)
	if err != nil {
		t.Fatalf("WalkFirstParentCommits non-ff: %v", err)
	}
	if !res.NonFastForward {
		t.Fatal("expected NonFastForward=true after force-push/rewind")
	}
	if len(res.Commits) != 10 {
		t.Fatalf("got %d commits on non-ff walk, want capped 10", len(res.Commits))
	}
	if res.Commits[0].SHA != newTip {
		t.Fatalf("first commit=%s, want newTip=%s", res.Commits[0].SHA, newTip)
	}

	// Respect smaller maxCount (< 10) on non-ff walk too.
	resSmall, err := r.WalkFirstParentCommits(t.Context(), oldTip, newTip, 3)
	if err != nil {
		t.Fatalf("WalkFirstParentCommits non-ff small: %v", err)
	}
	if !resSmall.NonFastForward || len(resSmall.Commits) != 3 {
		t.Fatalf("expected NonFastForward=true and 3 commits, got %+v", resSmall)
	}
}

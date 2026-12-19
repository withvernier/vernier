package gitcheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type repoSnapshot struct {
	headRef string
	headSHA string
	refs    string
	index   string
	status  string
	objects []string
}

func snapshotRepo(t *testing.T, r Repository) repoSnapshot {
	t.Helper()
	ctx := t.Context()
	mustGit := func(args ...string) string {
		t.Helper()
		out, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	objDir := mustGit("rev-parse", "--path-format=absolute", "--git-path", "objects")
	var objects []string
	err := filepath.WalkDir(objDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(objDir, path)
		if err != nil {
			return err
		}
		// Background maintenance can finish between two snapshots. Its
		// transient lock at the object root is not part of the object set.
		if rel == "maintenance.lock" && d.Type().IsRegular() {
			return nil
		}
		objects = append(objects, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(objects)
	headRef, _ := r.git(ctx, "symbolic-ref", "-q", "HEAD")
	return repoSnapshot{
		headRef: headRef,
		headSHA: mustGit("rev-parse", "HEAD"),
		refs:    mustGit("for-each-ref", "--format=%(refname) %(objectname)"),
		index:   mustGit("ls-files", "--stage"),
		status:  mustGit("status", "--porcelain=v1", "--untracked-files=all"),
		objects: objects,
	}
}

func assertSnapshotEqual(t *testing.T, before, after repoSnapshot) {
	t.Helper()
	if before.headRef != after.headRef {
		t.Fatalf("HEAD ref changed: %q -> %q", before.headRef, after.headRef)
	}
	if before.headSHA != after.headSHA {
		t.Fatalf("HEAD SHA changed: %q -> %q", before.headSHA, after.headSHA)
	}
	if before.refs != after.refs {
		t.Fatalf("refs changed:\nbefore:\n%s\nafter:\n%s", before.refs, after.refs)
	}
	if before.index != after.index {
		t.Fatalf("index changed:\nbefore:\n%s\nafter:\n%s", before.index, after.index)
	}
	if before.status != after.status {
		t.Fatalf("working tree status changed:\nbefore:\n%s\nafter:\n%s", before.status, after.status)
	}
	if !slices.Equal(before.objects, after.objects) {
		t.Fatalf("git objects changed:\nbefore: %v\nafter:  %v", before.objects, after.objects)
	}
}

func newDivergenceFixture(t *testing.T) (Repository, func(...string) string, func(string, string)) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	r := Repository{Key: "repo", Path: root, Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--template=", "-b", "main")
	write("shared.txt", "line1\nline2\n")
	write("nested/file with space.txt", "alpha\nbeta\n")
	git("add", ".")
	git("commit", "-m", "base")
	return r, git, write
}

func TestCheckDivergenceNonFastForwardAndSync(t *testing.T) {
	t.Parallel()
	r, git, write := newDivergenceFixture(t)
	ctx := t.Context()
	base := git("rev-parse", "main")

	// Branch 1 and Branch 2 start from the same base commit and edit different files.
	git("switch", "-c", "branch-1")
	write("one.txt", "from branch 1\n")
	git("add", "one.txt")
	git("commit", "-m", "branch 1 change")
	b1 := git("rev-parse", "HEAD")

	git("switch", "-c", "branch-2", base)
	write("two.txt", "from branch 2\n")
	git("add", "two.txt")
	git("commit", "-m", "branch 2 change")
	b2 := git("rev-parse", "HEAD")

	// Also create a branch that stayed at base (0 commits ahead).
	git("branch", "branch-idle", base)

	// Before merging branch-1, branch-2 is synced with main.
	beforeMerge := r.CheckDivergence(ctx, "", "branch-2", "")
	if beforeMerge.Status != DivergenceSynced || beforeMerge.Diverged ||
		beforeMerge.Target != "main" || beforeMerge.TargetSHA != base ||
		beforeMerge.Branch != "branch-2" || beforeMerge.BranchSHA != b2 ||
		beforeMerge.MergeBase != base || beforeMerge.Behind != 0 || beforeMerge.Ahead != 1 ||
		len(beforeMerge.Conflicts) != 0 {
		t.Fatalf("unexpected synced divergence: %+v", beforeMerge)
	}

	// Merge branch-1 into main (fast-forward).
	git("switch", "main")
	git("merge", "--ff-only", "branch-1")
	if got := git("rev-parse", "main"); got != b1 {
		t.Fatalf("expected main at %s, got %s", b1, got)
	}

	// Keep branch-2 checked out with dirty staged + unstaged + untracked files to verify read-only invariance.
	git("switch", "branch-2")
	write("local.txt", "staged")
	git("add", "local.txt")
	write("local.txt", "unstaged")
	write("untracked.txt", "scratch")
	before := snapshotRepo(t, r)

	div := r.CheckDivergence(ctx, b1, "branch-2", "")
	after := snapshotRepo(t, r)
	assertSnapshotEqual(t, before, after)

	if div.Status != DivergenceNonFastForward || !div.Diverged ||
		div.Target != "main" || div.TargetSHA != b1 ||
		div.Branch != "branch-2" || div.BranchSHA != b2 ||
		div.MergeBase != base || div.Behind != 1 || div.Ahead != 1 ||
		len(div.Conflicts) != 0 {
		t.Fatalf("unexpected non_fast_forward divergence: %+v", div)
	}

	// Idle branch strictly behind target is also non_fast_forward (Behind=1, Ahead=0).
	idle := r.CheckDivergence(ctx, b1, "branch-idle", "")
	if idle.Status != DivergenceNonFastForward || !idle.Diverged ||
		idle.MergeBase != base || idle.Behind != 1 || idle.Ahead != 0 || len(idle.Conflicts) != 0 {
		t.Fatalf("unexpected idle divergence: %+v", idle)
	}
	assertSnapshotEqual(t, before, snapshotRepo(t, r))

	// Clean local scratch files, sync branch-2 by merging main, and verify status returns to synced.
	git("reset", "--hard", "HEAD")
	git("clean", "-fd")
	git("merge", "--no-edit", "main")
	syncedSHA := git("rev-parse", "HEAD")

	synced := r.CheckDivergence(ctx, b1, "branch-2", "")
	if synced.Status != DivergenceSynced || synced.Diverged ||
		synced.TargetSHA != b1 || synced.BranchSHA != syncedSHA ||
		synced.MergeBase != b1 || synced.Behind != 0 || synced.Ahead != 2 {
		t.Fatalf("unexpected divergence after sync: %+v", synced)
	}
}

func TestCheckDivergenceConflictAndReadOnlyIsolation(t *testing.T) {
	t.Parallel()
	r, git, write := newDivergenceFixture(t)
	ctx := t.Context()
	base := git("rev-parse", "main")

	// Configure a malicious merge driver in repo config to verify merge-tree never executes it.
	marker := filepath.Join(t.TempDir(), "driver-ran")
	git("config", "merge.evil.driver", "touch "+marker)

	git("switch", "-c", "branch-1")
	write(".gitattributes", "shared.txt merge=evil\n")
	write("shared.txt", "branch-1 line1\nline2\n")
	write("nested/file with space.txt", "branch-1 alpha\nbeta\n")
	git("add", ".")
	git("commit", "-m", "branch 1 edits")
	mainTip := git("rev-parse", "HEAD")

	git("switch", "-c", "branch-2", base)
	write("shared.txt", "branch-2 line1\nline2\n")
	write("nested/file with space.txt", "branch-2 alpha\nbeta\n")
	git("add", ".")
	git("commit", "-m", "branch 2 conflicting edits")
	b2Tip := git("rev-parse", "HEAD")

	git("switch", "main")
	git("merge", "--ff-only", "branch-1")

	// Also verify linked worktree support and zero mutations across worktree + objects.
	wt := filepath.Join(t.TempDir(), "wt-b2")
	git("worktree", "add", wt, "branch-2")
	before := snapshotRepo(t, r)

	for _, repo := range []Repository{r, {Key: "wt", Path: wt, Branch: "main"}} {
		div := repo.CheckDivergence(ctx, "", "branch-2", "")
		if div.Status != DivergenceConflict || !div.Diverged ||
			div.Target != "main" || div.TargetSHA != mainTip ||
			div.Branch != "branch-2" || div.BranchSHA != b2Tip ||
			div.MergeBase != base || div.Behind != 1 || div.Ahead != 1 {
			t.Fatalf("unexpected conflict divergence for %s: %+v", repo.Key, div)
		}
		wantConflicts := []string{"nested/file with space.txt", "shared.txt"}
		if !slices.Equal(div.Conflicts, wantConflicts) {
			t.Fatalf("conflicts = %v, want %v", div.Conflicts, wantConflicts)
		}
	}

	assertSnapshotEqual(t, before, snapshotRepo(t, r))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("executable merge driver ran during read-only check")
	}
}

func TestCheckDivergenceUnverifiedCases(t *testing.T) {
	t.Parallel()
	r, git, write := newDivergenceFixture(t)
	ctx := t.Context()
	mainTip := git("rev-parse", "main")

	// Missing working branch.
	missing := r.CheckDivergence(ctx, mainTip, "does-not-exist", "")
	if missing.Status != DivergenceUnverified || missing.Diverged || missing.TargetSHA != mainTip || missing.BranchSHA != "" || missing.Reason == "" {
		t.Fatalf("missing branch: %+v", missing)
	}

	// Invalid branch names.
	for _, bad := range []string{"", "@", "refs/heads/main", "../escape"} {
		got := r.CheckDivergence(ctx, mainTip, bad, "")
		if got.Status != DivergenceUnverified || got.Diverged || got.Reason == "" {
			t.Fatalf("invalid branch %q: %+v", bad, got)
		}
	}

	// Missing target branch.
	missingTarget := Repository{Key: "repo", Path: r.Path, Branch: "no-such-target"}.CheckDivergence(ctx, "", "main", "")
	if missingTarget.Status != DivergenceUnverified || missingTarget.Diverged || missingTarget.Reason == "" {
		t.Fatalf("missing target: %+v", missingTarget)
	}

	// Invalid explicit SHAs.
	badSHA := r.CheckDivergence(ctx, strings.Repeat("0", 40), "main", "")
	if badSHA.Status != DivergenceUnverified || badSHA.Diverged || badSHA.Reason == "" {
		t.Fatalf("bad target SHA: %+v", badSHA)
	}
	badBranchSHA := r.CheckDivergence(ctx, mainTip, "main", "short")
	if badBranchSHA.Status != DivergenceUnverified || badBranchSHA.Diverged || badBranchSHA.Reason == "" {
		t.Fatalf("bad branch SHA: %+v", badBranchSHA)
	}

	// Unrelated histories (orphan branch).
	git("switch", "--orphan", "orphan-branch")
	write("orphan.txt", "alone\n")
	git("add", "orphan.txt")
	git("commit", "-m", "orphan root")
	orphanTip := git("rev-parse", "HEAD")

	orphan := r.CheckDivergence(ctx, mainTip, "orphan-branch", "")
	if orphan.Status != DivergenceUnverified || orphan.Diverged || orphan.TargetSHA != mainTip || orphan.BranchSHA != orphanTip || orphan.MergeBase != "" || orphan.Reason == "" {
		t.Fatalf("orphan branch: %+v", orphan)
	}

	// Shallow repository returns unverified.
	git("switch", "main")
	write("second.txt", "two\n")
	git("add", "second.txt")
	git("commit", "-m", "second")
	shallowDir := filepath.Join(t.TempDir(), "shallow")
	if _, err := r.git(ctx, "clone", "--depth=1", "file://"+r.Path, shallowDir); err != nil {
		t.Fatalf("shallow clone: %v", err)
	}
	shallowRepo := Repository{Key: "shallow", Path: shallowDir, Branch: "main"}
	shallow := shallowRepo.CheckDivergence(ctx, "", "main", "")
	if shallow.Status != DivergenceUnverified || shallow.Diverged || shallow.Reason == "" {
		t.Fatalf("shallow repo: %+v", shallow)
	}
}

func TestSnapshotIgnoresOnlyMaintenanceLock(t *testing.T) {
	r := Repository{Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git("init", "--template=", "-b", "main")
	git("config", "maintenance.auto", "false")
	git("commit", "--allow-empty", "-m", "fixture")
	dir := git("rev-parse", "--path-format=absolute", "--git-path", "objects")
	lock := filepath.Join(dir, "maintenance.lock")
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotRepo(t, r)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	assertSnapshotEqual(t, before, snapshotRepo(t, r))
	oid := git("hash-object", "-w", "--stdin")
	after := snapshotRepo(t, r)
	if len(after.objects) != len(before.objects)+1 || !slices.Contains(after.objects, filepath.Join(oid[:2], oid[2:])) {
		t.Fatalf("new loose object %s missing from snapshot: %v", oid, after.objects)
	}
}

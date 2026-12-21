package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func initPairRangeRepo(t *testing.T) (Repository, string) {
	t.Helper()
	dir := t.TempDir()
	runGitIn := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitIn("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitIn("add", "README.md")
	runGitIn("commit", "-m", "init")
	base := runGitIn("rev-parse", "HEAD")
	return Repository{Key: "repo", Path: dir, Branch: "main"}, base
}

func commitInRepo(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("add", "--", rel)
	runGit("commit", "-m", msg)
	return runGit("rev-parse", "HEAD")
}

func runPairGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestInspectPairRangeSingleAndMultiCommitLinear(t *testing.T) {
	repo, base := initPairRangeRepo(t)
	runPairGit(t, repo.Path, "switch", "-c", "pair/multi")

	var shas []string
	for i, name := range []string{"notes/1.md", "notes/2.md", "notes/3.md", "notes/4.md", "notes/5.md", "notes/6.md"} {
		sha := commitInRepo(t, repo.Path, name, strings.Repeat("x", i+1)+"\n", "step "+name)
		shas = append(shas, sha)
	}

	// Single-commit range (base..shas[0]).
	single, err := repo.InspectPairRange(t.Context(), base, shas[0], []string{"notes/"})
	if err != nil {
		t.Fatalf("single InspectPairRange: %v", err)
	}
	if single.BaseSHA != base || single.TipSHA != shas[0] || !slices.Equal(single.Commits, shas[:1]) {
		t.Fatalf("unexpected single range: %+v", single)
	}
	wantTree0, err := repo.CommitTreeSHA(t.Context(), shas[0])
	if err != nil || single.TreeSHA != wantTree0 {
		t.Fatalf("single tree_sha = %q, want %q (%v)", single.TreeSHA, wantTree0, err)
	}

	// 6-commit linear range (like run 977).
	multi, err := repo.InspectPairRange(t.Context(), base, shas[5], []string{"notes/"})
	if err != nil {
		t.Fatalf("multi InspectPairRange: %v", err)
	}
	if !slices.Equal(multi.Commits, shas) {
		t.Fatalf("commits = %v, want %v", multi.Commits, shas)
	}
	if len(multi.TouchedPaths) != 6 || multi.TouchedPaths[0] != "notes/1.md" || multi.TouchedPaths[5] != "notes/6.md" {
		t.Fatalf("unexpected touched paths: %v", multi.TouchedPaths)
	}
	if err := repo.VerifyPairRangeMatch(t.Context(), multi); err != nil {
		t.Fatalf("VerifyPairRangeMatch failed: %v", err)
	}

	// Mutating expected tip or tree must fail verification.
	tampered := multi
	tampered.TreeSHA = strings.Repeat("0", 40)
	if err := repo.VerifyPairRangeMatch(t.Context(), tampered); err == nil {
		t.Fatal("VerifyPairRangeMatch accepted mismatched tree_sha")
	}

	// Preview lists all 6 commits and aggregate diff stat.
	prev, err := repo.PairRangePreview(t.Context(), base, shas[5])
	if err != nil {
		t.Fatalf("PairRangePreview: %v", err)
	}
	if len(prev.Commits) != 6 || prev.Commits[0].SHA != shas[0] || prev.Commits[5].SHA != shas[5] {
		t.Fatalf("unexpected preview commits: %+v", prev.Commits)
	}
	if !strings.Contains(prev.DiffStat, "notes/1.md") || !strings.Contains(prev.DiffStat, "notes/6.md") {
		t.Fatalf("expected aggregate diff stat to mention files, got %q", prev.DiffStat)
	}
}

func TestInspectPairRangeRejectsIntermediateOutOfScopeAndRetainsTouchedPaths(t *testing.T) {
	repo, base := initPairRangeRepo(t)
	runPairGit(t, repo.Path, "switch", "-c", "pair/intermediate")

	// Commit 1 writes outside allowed_paths; Commit 2 removes it so base..tip diff looks clean.
	c1 := commitInRepo(t, repo.Path, "secret/leak.txt", "leak\n", "bad intermediate")
	if err := os.Remove(filepath.Join(repo.Path, "secret", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	runPairGit(t, repo.Path, "add", "-A")
	runPairGit(t, repo.Path, "commit", "-m", "revert intermediate")
	tip := commitInRepo(t, repo.Path, "notes/ok.md", "ok\n", "clean tip")

	// Aggregate diff base..tip would only see notes/ok.md, so InspectPairRange MUST catch c1.
	if err := repo.CheckDiff(t.Context(), base, tip, []string{"notes/"}); err != nil {
		t.Fatalf("expected aggregate CheckDiff to miss reverted intermediate file, got %v", err)
	}
	_, err := repo.InspectPairRange(t.Context(), base, tip, []string{"notes/"})
	if err == nil || !strings.Contains(err.Error(), c1[:7]) || !strings.Contains(err.Error(), "secret/leak.txt") {
		t.Fatalf("expected intermediate out-of-scope error referencing %s and secret/leak.txt, got %v", c1[:7], err)
	}

	// When both paths are allowed, TouchedPaths still includes reverted intermediate file for A3/zone checks.
	got, err := repo.InspectPairRange(t.Context(), base, tip, []string{"notes/", "secret/"})
	if err != nil {
		t.Fatalf("expected allowed InspectPairRange to pass, got %v", err)
	}
	if !slices.Contains(got.TouchedPaths, "secret/leak.txt") || !slices.Contains(got.TouchedPaths, "notes/ok.md") {
		t.Fatalf("TouchedPaths missing reverted intermediate file: %v", got.TouchedPaths)
	}
}

func TestInspectPairRangeRejectsEmptyMergeRewriteAndShallow(t *testing.T) {
	repo, base := initPairRangeRepo(t)

	// 1. Empty range base == tip.
	if _, err := repo.InspectPairRange(t.Context(), base, base, []string{"notes/"}); err == nil || !strings.Contains(err.Error(), "нет новых коммитов") {
		t.Fatalf("expected empty range error, got %v", err)
	}

	// 2. Merge commit inside range.
	runPairGit(t, repo.Path, "switch", "-c", "pair/side")
	commitInRepo(t, repo.Path, "notes/side.md", "side\n", "side")
	runPairGit(t, repo.Path, "switch", "-c", "pair/merged", base)
	commitInRepo(t, repo.Path, "notes/mainline.md", "mainline\n", "mainline")
	runPairGit(t, repo.Path, "merge", "--no-ff", "pair/side", "-m", "merge side")
	mergeTip := runPairGit(t, repo.Path, "rev-parse", "HEAD")
	if _, err := repo.InspectPairRange(t.Context(), base, mergeTip, []string{"notes/"}); err == nil || !strings.Contains(err.Error(), "merge-коммит") {
		t.Fatalf("expected merge commit error, got %v", err)
	}

	// 3. Rewritten history where base is not ancestor of tip.
	runPairGit(t, repo.Path, "checkout", "--orphan", "pair/orphan")
	runPairGit(t, repo.Path, "rm", "-rf", ".")
	orphanTip := commitInRepo(t, repo.Path, "notes/orphan.md", "orphan\n", "orphan commit")
	if _, err := repo.InspectPairRange(t.Context(), base, orphanTip, []string{"notes/"}); err == nil || !strings.Contains(err.Error(), "не содержит исходный коммит базы") {
		t.Fatalf("expected history rewrite error, got %v", err)
	}

	// 4. Shallow repository rejected.
	runPairGit(t, repo.Path, "switch", "-c", "pair/clean", base)
	cleanTip := commitInRepo(t, repo.Path, "notes/clean.md", "clean\n", "clean")
	shallowDir := filepath.Join(t.TempDir(), "shallow")
	runPairGit(t, repo.Path, "clone", "--depth=1", "file://"+repo.Path, shallowDir)
	shallowRepo := Repository{Key: "shallow", Path: shallowDir, Branch: "main"}
	if _, err := shallowRepo.InspectPairRange(t.Context(), base, cleanTip, []string{"notes/"}); err == nil || !strings.Contains(err.Error(), "неполная история") {
		t.Fatalf("expected shallow incomplete history error, got %v", err)
	}
}

func TestCommitsBeforeBaseDetectsTargetShiftAndHiddenCommits(t *testing.T) {
	repo, base := initPairRangeRepo(t)

	// Base == main -> empty.
	before, err := repo.CommitsBeforeBase(t.Context(), base, base)
	if err != nil || len(before) != 0 {
		t.Fatalf("base == main: got %v, %v", before, err)
	}

	// Main shifts forward -> base is still an ancestor of main -> empty.
	mainMoved := commitInRepo(t, repo.Path, "other.txt", "shifted\n", "shift main")
	before, err = repo.CommitsBeforeBase(t.Context(), mainMoved, base)
	if err != nil || len(before) != 0 {
		t.Fatalf("main shifted forward: got %v, %v", before, err)
	}

	// Branch starts from an extra commit ahead of main -> returns that extra commit.
	runPairGit(t, repo.Path, "switch", "-c", "pair/ahead", mainMoved)
	hidden := commitInRepo(t, repo.Path, "notes/pre.md", "pre\n", "hidden pre-base")
	before, err = repo.CommitsBeforeBase(t.Context(), mainMoved, hidden)
	if err != nil || !slices.Equal(before, []string{hidden}) {
		t.Fatalf("hidden pre-base commit: got %v, %v", before, err)
	}
}

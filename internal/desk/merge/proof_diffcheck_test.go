package merge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func TestParseDirectDiffCheckTarget(t *testing.T) {
	t.Parallel()

	base := strings.Repeat("a", 40)
	head := strings.Repeat("b", 40)

	gotBase, gotHead, ok := parseDirectDiffCheckTarget(
		"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check "+base+" HEAD --",
		head,
	)
	if !ok || gotBase != base || gotHead != head {
		t.Fatalf("parseDirectDiffCheckTarget(base) = (%q, %q, %v), want (%q, %q, true)", gotBase, gotHead, ok, base, head)
	}

	gotBase, gotHead, ok = parseDirectDiffCheckTarget(
		"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD^1 HEAD --",
		head,
	)
	if !ok || gotBase != head+"^1" || gotHead != head {
		t.Fatalf("parseDirectDiffCheckTarget(HEAD^1) = (%q, %q, %v), want (%q, %q, true)", gotBase, gotHead, ok, head+"^1", head)
	}

	for _, bad := range []string{
		"git diff --check",
		"git -c core.hooksPath=/dev/null diff --check " + base + " HEAD --",
		"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check not-a-sha HEAD --",
		"go test ./...",
	} {
		if _, _, ok := parseDirectDiffCheckTarget(bad, head); ok {
			t.Fatalf("expected parseDirectDiffCheckTarget(%q) = false", bad)
		}
	}
}

func TestAdaptiveMergeGoMaxProcs(t *testing.T) {
	t.Parallel()

	if got := AdaptiveMergeGoMaxProcs(true); got != DefaultMergeGoMaxProcs {
		t.Fatalf("AdaptiveMergeGoMaxProcs(cancelable=true) = %d, want %d", got, DefaultMergeGoMaxProcs)
	}
	wantFG := max(DefaultMergeGoMaxProcs, runtime.NumCPU()/2)
	if got := AdaptiveMergeGoMaxProcs(false); got != wantFG {
		t.Fatalf("AdaptiveMergeGoMaxProcs(cancelable=false) = %d, want %d", got, wantFG)
	}
}

func TestRunDirectDiffCheckPassAndWhitespaceFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-m", "base")
	baseSHA := git("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("clean updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-m", "clean change")
	cleanSHA := git("rev-parse", "HEAD")
	cleanTree := git("rev-parse", "HEAD^{tree}")

	repo := gitcheck.Repository{Path: dir, Branch: "main"}
	cleanCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + baseSHA + " HEAD --"
	direct, evalCmds, _ := splitDirectDiffChecks([]string{cleanCmd}, []string{"git diff --check"}, cleanSHA)
	if len(direct) != 1 || len(evalCmds) != 0 {
		t.Fatalf("splitDirectDiffChecks = (direct=%d, eval=%d), want (1, 0)", len(direct), len(evalCmds))
	}
	if err := runDirectDiffCheck(context.Background(), repo, cleanSHA, cleanTree, direct[0], 15*time.Second); err != nil {
		t.Fatalf("expected clean direct diff check to pass, got %v", err)
	}

	// Trailing whitespace must fail with structured CheckError.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("trailing spaces   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-m", "bad whitespace")
	badSHA := git("rev-parse", "HEAD")
	badTree := git("rev-parse", "HEAD^{tree}")

	badDirect, _, _ := splitDirectDiffChecks([]string{cleanCmd}, []string{"git diff --check"}, badSHA)
	err := runDirectDiffCheck(context.Background(), repo, badSHA, badTree, badDirect[0], 15*time.Second)
	var checkErr *CheckError
	if !errors.As(err, &checkErr) {
		t.Fatalf("expected *CheckError for whitespace diff failure, got %T: %v", err, err)
	}
	if !strings.Contains(checkErr.Diagnostic.Output, "trailing whitespace") {
		t.Fatalf("expected trailing whitespace output in diagnostic, got %q", checkErr.Diagnostic.Output)
	}
}

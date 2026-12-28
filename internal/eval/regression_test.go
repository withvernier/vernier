package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	evalFixtureRootOnce sync.Once
	evalFixtureRootDir  string
	evalFixtureRootErr  error

	goFixtureTplOnce sync.Once
	goFixtureTplDir  string
	goFixtureTplErr  error

	evalRepoTplOnce   sync.Once
	evalRepoTplDir    string
	evalRepoTplCommit string
	evalRepoTplTree   string
	evalRepoTplErr    error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if evalFixtureRootDir != "" {
		_ = os.RemoveAll(evalFixtureRootDir)
	}
	os.Exit(code)
}

func evalFixtureTemplateRoot() (string, error) {
	evalFixtureRootOnce.Do(func() {
		dir, err := os.MkdirTemp("", "vrn-eval-fixture-tpl-*")
		if err != nil {
			evalFixtureRootErr = err
			return
		}
		if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
			dir = resolved
		}
		evalFixtureRootDir = dir
	})
	return evalFixtureRootDir, evalFixtureRootErr
}

func runEvalTestGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-C", dir,
		"-c", "user.name=Eval Tester",
		"-c", "user.email=eval@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v failed: %w\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

func evalTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runEvalTestGit(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func getGoFixtureTemplate() (string, error) {
	goFixtureTplOnce.Do(func() {
		root, err := evalFixtureTemplateRoot()
		if err != nil {
			goFixtureTplErr = err
			return
		}
		dir := filepath.Join(root, "go-fixture")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			goFixtureTplErr = err
			return
		}
		if _, err := runEvalTestGit(context.Background(), dir, "init", "-b", "main", "--template="); err != nil {
			goFixtureTplErr = err
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/evalfixture\n\ngo 1.24\n"), 0o600); err != nil {
			goFixtureTplErr = err
			return
		}
		goFixtureTplDir = dir
	})
	return goFixtureTplDir, goFixtureTplErr
}

func getEvalTestRepoTemplate() (dir, commitSHA, treeSHA string, err error) {
	evalRepoTplOnce.Do(func() {
		root, rootErr := evalFixtureTemplateRoot()
		if rootErr != nil {
			evalRepoTplErr = rootErr
			return
		}
		d := filepath.Join(root, "eval-repo")
		if mkErr := os.MkdirAll(d, 0o700); mkErr != nil {
			evalRepoTplErr = mkErr
			return
		}
		ctx := context.Background()
		if _, gitErr := runEvalTestGit(ctx, d, "init", "-b", "main", "--template="); gitErr != nil {
			evalRepoTplErr = gitErr
			return
		}
		if wErr := os.WriteFile(filepath.Join(d, "hello.txt"), []byte("committed-content\n"), 0o600); wErr != nil {
			evalRepoTplErr = wErr
			return
		}
		if _, gitErr := runEvalTestGit(ctx, d, "add", "--", "hello.txt"); gitErr != nil {
			evalRepoTplErr = gitErr
			return
		}
		if _, gitErr := runEvalTestGit(ctx, d, "commit", "-m", "initial commit"); gitErr != nil {
			evalRepoTplErr = gitErr
			return
		}
		cSHA, cErr := runEvalTestGit(ctx, d, "rev-parse", "--verify", "HEAD^{commit}")
		if cErr != nil {
			evalRepoTplErr = cErr
			return
		}
		tSHA, tErr := runEvalTestGit(ctx, d, "rev-parse", "--verify", "HEAD^{tree}")
		if tErr != nil {
			evalRepoTplErr = tErr
			return
		}
		evalRepoTplDir = d
		evalRepoTplCommit = cSHA
		evalRepoTplTree = tSHA
	})
	return evalRepoTplDir, evalRepoTplCommit, evalRepoTplTree, evalRepoTplErr
}

type goFixtureRepo struct {
	t   *testing.T
	dir string
}

func newGoFixtureRepo(t *testing.T) *goFixtureRepo {
	t.Helper()
	tplDir, err := getGoFixtureTemplate()
	if err != nil {
		t.Fatalf("init go fixture template: %v", err)
	}
	dir := t.TempDir()
	if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
		dir = resolved
	}
	if err := os.CopyFS(dir, os.DirFS(tplDir)); err != nil {
		t.Fatalf("copy go fixture template: %v", err)
	}
	return &goFixtureRepo{t: t, dir: dir}
}

func (f *goFixtureRepo) git(args ...string) string {
	f.t.Helper()
	return evalTestGit(f.t, f.dir, args...)
}

func (f *goFixtureRepo) write(rel, content string) {
	f.t.Helper()
	full := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *goFixtureRepo) commitAll(msg string) (commitSHA, treeSHA string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-m", msg)
	return f.git("rev-parse", "--verify", "HEAD^{commit}"), f.git("rev-parse", "--verify", "HEAD^{tree}")
}

func (f *goFixtureRepo) refsSnapshot() string {
	f.t.Helper()
	return f.git("for-each-ref", "--format=%(refname) %(objectname)")
}

func TestEvaluateRegressionNewTestConfirmsFix(t *testing.T) {
	t.Parallel()
	t.Run("new regression test added with fix reproduces assertion failure on base and passes on head", assertNewRegressionTestConfirmsFix)
	t.Run("existing subtest unchanged between base and head confirms fix without overlay", assertExistingSubtestConfirmsFix)
}

func assertNewRegressionTestConfirmsFix(t *testing.T) {
	t.Parallel()
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", `package calc

func SumPositive(nums []int) int {
	total := 0
	for _, n := range nums {
		total += n // bug: does not ignore negative numbers
	}
	return total
}
`)
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestSumPositiveBasic(t *testing.T) {
	if got := SumPositive([]int{1, 2, 3}); got != 6 {
		t.Fatalf("got %d, want 6", got)
	}
}
`)
	baseCommit, baseTree := repo.commitAll("base buggy implementation")

	repo.write("calc/calc.go", `package calc

func SumPositive(nums []int) int {
	total := 0
	for _, n := range nums {
		if n > 0 {
			total += n
		}
	}
	return total
}
`)
	repo.write("calc/testdata/expected.txt", "7\n")
	repo.write("calc/regression_test.go", `package calc

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRegressionIgnoresNegative(t *testing.T) {
	raw, err := os.ReadFile("testdata/expected.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	want, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if got := SumPositive([]int{4, -10, 3}); got != want {
		t.Fatalf("SumPositive([4,-10,3]) = %d, want %d", got, want)
	}
}
`)
	headCommit, headTree := repo.commitAll("fix negative handling and add regression test")

	req := RegressionRequest{
		RepoDir: repo.dir,
		BaseRef: baseCommit,
		HeadRef: headCommit,
		Package: "./calc",
		Test:    "TestRegressionIgnoresNegative",
		Timeout: 30 * time.Second,
	}
	report1, err := EvaluateRegression(t.Context(), req)
	if err != nil {
		t.Fatalf("EvaluateRegression #1 failed: %v", err)
	}
	verifyConfirmedRegressionReport(t, report1, baseCommit, baseTree, headCommit, headTree)

	report2, err := EvaluateRegression(t.Context(), req)
	if err != nil {
		t.Fatalf("EvaluateRegression #2 failed: %v", err)
	}
	if report2.TestSHA256 != report1.TestSHA256 || report2.EvidenceSHA256 != report1.EvidenceSHA256 {
		t.Fatalf("non-deterministic hashes: run1=(%s,%s) run2=(%s,%s)",
			report1.TestSHA256, report1.EvidenceSHA256, report2.TestSHA256, report2.EvidenceSHA256)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func verifyConfirmedRegressionReport(t *testing.T, r RegressionReport, baseCommit, baseTree, headCommit, headTree string) {
	t.Helper()
	if !r.Passed || r.Verdict != VerdictConfirmed || r.FailureReason != "" || r.Mode != "regression" {
		t.Fatalf("expected confirmed regression proof, got %+v", r)
	}
	if r.Base.CommitSHA != baseCommit || r.Base.TreeSHA != baseTree {
		t.Fatalf("Base mismatch: got %+v, want (%s, %s)", r.Base, baseCommit, baseTree)
	}
	if r.Head.CommitSHA != headCommit || r.Head.TreeSHA != headTree {
		t.Fatalf("Head mismatch: got %+v, want (%s, %s)", r.Head, headCommit, headTree)
	}
	if r.TestID != "./calc#TestRegressionIgnoresNegative" || !r.TestOverlayApplied {
		t.Fatalf("unexpected TestID/overlay: id=%q overlay=%t", r.TestID, r.TestOverlayApplied)
	}
	if !slices.Contains(r.TestFiles, "calc/regression_test.go") || !slices.Contains(r.TestFiles, "calc/testdata/expected.txt") {
		t.Fatalf("expected regression test and testdata in TestFiles, got %v", r.TestFiles)
	}
	if r.BaseRun.Outcome != OutcomeAssertionFailed || !r.BaseRun.TestExecuted || !r.BaseRun.TestFailed || r.BaseRun.DirtyAfterEval || !strings.Contains(r.BaseRun.Output, "want 7") {
		t.Fatalf("unexpected BaseRun: %+v", r.BaseRun)
	}
	if r.HeadRun.Outcome != OutcomePassed || !r.HeadRun.TestExecuted || !r.HeadRun.TestPassed || r.HeadRun.DirtyAfterEval {
		t.Fatalf("unexpected HeadRun: %+v", r.HeadRun)
	}
	if len(r.TestSHA256) != 64 || len(r.EvidenceSHA256) != 64 || ComputeRegressionEvidenceSHA256(r) != r.EvidenceSHA256 {
		t.Fatalf("invalid hashes: test=%q evidence=%q", r.TestSHA256, r.EvidenceSHA256)
	}
	for _, token := range []string{baseCommit, baseTree, headCommit, headTree, r.TestID, r.TestSHA256, r.EvidenceSHA256} {
		if !strings.Contains(r.ScenarioReport, token) {
			t.Fatalf("ScenarioReport missing %q: %s", token, r.ScenarioReport)
		}
	}
}

func assertExistingSubtestConfirmsFix(t *testing.T) {
	t.Parallel()
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Double(x int) int { return x }\n")
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestDoubleCases(t *testing.T) {
	t.Run("positive", func(t *testing.T) {
		if got := Double(3); got != 6 {
			t.Fatalf("got %d, want 6", got)
		}
	})
	t.Run("zero", func(t *testing.T) {
		if got := Double(0); got != 0 {
			t.Fatalf("got %d, want 0", got)
		}
	})
}
`)
	baseCommit, _ := repo.commitAll("base with failing subtest")

	repo.write("calc/calc.go", "package calc\n\nfunc Double(x int) int { return x * 2 }\n")
	headCommit, _ := repo.commitAll("fix Double")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir,
		BaseRef: baseCommit,
		HeadRef: headCommit,
		Package: "calc",
		Test:    "TestDoubleCases/positive",
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression failed: %v", err)
	}
	if !report.Passed || report.Verdict != VerdictConfirmed || report.TestOverlayApplied {
		t.Fatalf("expected confirmed verdict without overlay for subtest, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func TestEvaluateRegressionCancelAndErrorPreserveRepoAndRefs(t *testing.T) {
	t.Parallel()
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nimport \"time\"\n\nfunc Slow() int {\n\ttime.Sleep(10 * time.Second)\n\treturn 1\n}\n")
	baseCommit, _ := repo.commitAll("base slow")

	repo.write("calc/calc.go", "package calc\n\nimport \"time\"\n\nfunc Slow() int {\n\ttime.Sleep(10 * time.Second)\n\treturn 2\n}\n")
	started := filepath.Join(t.TempDir(), "started")
	repo.write("calc/calc_test.go", fmt.Sprintf(`package calc

import (
	"os"
	"testing"
)

func TestSlowCancel(t *testing.T) {
	if err := os.WriteFile(%q, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := Slow(); got != 2 {
		t.Fatalf("got %%d, want 2", got)
	}
}
`, started))
	headCommit, _ := repo.commitAll("head slow")

	// Dirty the source repo with tracked, staged, and untracked changes to verify complete isolation.
	repo.write("calc/calc.go", "package calc\n\nfunc Slow() int { return 999 }\n")
	repo.write("staged.txt", "staged-content\n")
	repo.git("add", "--", "staged.txt")
	repo.write("untracked.txt", "untracked-content\n")

	refsBefore := repo.refsSnapshot()
	headBefore := repo.git("rev-parse", "HEAD")
	statusBefore := repo.git("status", "--porcelain", "--untracked-files=all")

	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Wait for the command to run even when Git setup is slow under -race.
	go cancelWhenReady(cancelCtx, cancel, started)
	_, err := EvaluateRegression(cancelCtx, RegressionRequest{
		RepoDir: repo.dir,
		BaseRef: baseCommit,
		HeadRef: headCommit,
		Package: "./calc",
		Test:    "TestSlowCancel",
		Timeout: 30 * time.Second,
	})
	if _, statErr := os.Stat(started); statErr != nil {
		t.Fatalf("regression test never started: %v (evaluation: %v)", statErr, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on cancel, got %v", err)
	}
	assertNoLingeringWorktrees(t, repo.dir)

	for _, badReq := range []RegressionRequest{
		{RepoDir: repo.dir, BaseRef: "nonexistent-ref", HeadRef: headCommit, Package: "./calc", Test: "TestSlowCancel"},
		{RepoDir: repo.dir, BaseRef: "--bad", HeadRef: headCommit, Package: "./calc", Test: "TestSlowCancel"},
		{RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit, Package: "./...", Test: "TestSlowCancel"},
		{RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit, Package: "../escape", Test: "TestSlowCancel"},
		{RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit, Package: "./calc", Test: "NotATestFunc"},
	} {
		if _, reqErr := EvaluateRegression(t.Context(), badReq); reqErr == nil {
			t.Fatalf("expected validation/ref error for %+v", badReq)
		}
	}
	assertNoLingeringWorktrees(t, repo.dir)

	if got := repo.refsSnapshot(); got != refsBefore {
		t.Fatalf("git refs mutated:\nbefore:\n%s\nafter:\n%s", refsBefore, got)
	}
	if got := repo.git("rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("HEAD mutated: before=%s after=%s", headBefore, got)
	}
	if got := repo.git("status", "--porcelain", "--untracked-files=all"); got != statusBefore {
		t.Fatalf("working tree status mutated:\nbefore:\n%s\nafter:\n%s", statusBefore, got)
	}
	if raw, readErr := os.ReadFile(filepath.Join(repo.dir, "untracked.txt")); readErr != nil || string(raw) != "untracked-content\n" {
		t.Fatalf("untracked file altered: err=%v data=%q", readErr, string(raw))
	}
}

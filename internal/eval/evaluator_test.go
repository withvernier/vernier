package eval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func initEvalTestRepo(t *testing.T) (repoDir, commitSHA, treeSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}

	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir,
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
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("committed-content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "hello.txt")
	git("commit", "-m", "initial commit")

	commitSHA = git("rev-parse", "--verify", "HEAD^{commit}")
	treeSHA = git("rev-parse", "--verify", "HEAD^{tree}")
	t.Cleanup(func() {
		if commonDir, err := resolveRepoCommonGitDir(context.Background(), repoDir); err == nil {
			if slotsRoot, err := defaultEvalPool.resolveEvalSlotsRoot(); err == nil {
				_ = os.RemoveAll(filepath.Join(slotsRoot, repoSlotHash(commonDir)))
			}
		}
	})
	return repoDir, commitSHA, treeSHA
}

func assertNoLingeringWorktrees(t *testing.T, repoDir string) {
	t.Helper()
	out, err := gitOutput(t.Context(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatalf("git worktree list failed: %v", err)
	}
	if strings.Contains(out, "ctx-eval-") {
		t.Fatalf("expected temporary eval worktree to be cleaned up, got:\n%s", out)
	}
}

func TestEvaluateReadOnlySuccessByTreeSHA(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)

	// Dirty the source repo working tree to verify the evaluator runs against the
	// committed tree_sha in isolation and leaves the source working tree untouched.
	untrackedPath := filepath.Join(repoDir, "local-untracked.txt")
	if err := os.WriteFile(untrackedPath, []byte("local-only\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"cat hello.txt", "test ! -f local-untracked.txt"},
		Timeout:  30 * time.Second,
	}

	report1, err := Evaluate(t.Context(), req)
	if err != nil {
		t.Fatalf("Evaluate #1 returned error: %v", err)
	}
	if !report1.Passed {
		t.Fatalf("expected Passed=true, got %+v", report1)
	}
	if report1.DirtyAfterEval || len(report1.DirtyFiles) != 0 {
		t.Fatalf("expected clean read-only eval, got dirty=%v files=%v", report1.DirtyAfterEval, report1.DirtyFiles)
	}
	if report1.CommitSHA != commitSHA {
		t.Fatalf("CommitSHA = %q, want %q", report1.CommitSHA, commitSHA)
	}
	if report1.TreeSHA != treeSHA {
		t.Fatalf("TreeSHA = %q, want %q", report1.TreeSHA, treeSHA)
	}
	if len(report1.Checks) != 2 || !report1.Checks[0].Passed || !report1.Checks[1].Passed {
		t.Fatalf("unexpected checks: %+v", report1.Checks)
	}
	if strings.TrimSpace(report1.Checks[0].Output) != "committed-content" {
		t.Fatalf("unexpected check output: %q", report1.Checks[0].Output)
	}
	if len(report1.EvidenceSHA256) != 64 {
		t.Fatalf("expected 64-hex evidence_sha256, got %q", report1.EvidenceSHA256)
	}
	if got := ComputeEvidenceSHA256(report1); got != report1.EvidenceSHA256 {
		t.Fatalf("evidence_sha256 mismatch: report=%q computed=%q", report1.EvidenceSHA256, got)
	}

	// Second run on the exact same ref/tree_sha must yield the exact same evidence_sha256.
	report2, err := Evaluate(t.Context(), req)
	if err != nil {
		t.Fatalf("Evaluate #2 returned error: %v", err)
	}
	if report2.TreeSHA != report1.TreeSHA || report2.EvidenceSHA256 != report1.EvidenceSHA256 {
		t.Fatalf("expected deterministic tree_sha and evidence_sha256 across runs: run1=(%s,%s) run2=(%s,%s)",
			report1.TreeSHA, report1.EvidenceSHA256, report2.TreeSHA, report2.EvidenceSHA256)
	}

	// Verify temporary worktree was cleaned up and source repo is untouched.
	assertNoLingeringWorktrees(t, repoDir)
	localData, err := os.ReadFile(untrackedPath)
	if err != nil || string(localData) != "local-only\n" {
		t.Fatalf("source repo local file was unexpectedly modified: err=%v data=%q", err, string(localData))
	}
}

func TestEvaluateFailingCommand(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)

	report, err := Evaluate(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      commitSHA,
		Commands: []string{"echo before-fail && exit 7"},
	})
	if err != nil {
		t.Fatalf("Evaluate returned unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false for failing command, got %+v", report)
	}
	if report.DirtyAfterEval {
		t.Fatalf("expected DirtyAfterEval=false, got %+v", report)
	}
	if report.TreeSHA != treeSHA {
		t.Fatalf("TreeSHA = %q, want %q", report.TreeSHA, treeSHA)
	}
	if len(report.Checks) != 1 || report.Checks[0].Passed || report.Checks[0].ExitCode != 7 {
		t.Fatalf("unexpected check result: %+v", report.Checks)
	}
	if !strings.Contains(report.Checks[0].Output, "before-fail") {
		t.Fatalf("expected output to capture stdout, got %q", report.Checks[0].Output)
	}
	if len(report.EvidenceSHA256) != 64 {
		t.Fatalf("expected 64-hex evidence_sha256, got %q", report.EvidenceSHA256)
	}
	assertNoLingeringWorktrees(t, repoDir)
}

func TestEvaluateDetectsTreeMutation(t *testing.T) {
	t.Run("untracked file created during eval", func(t *testing.T) {
		repoDir, _, treeSHA := initEvalTestRepo(t)
		report, err := Evaluate(t.Context(), Request{
			RepoDir:  repoDir,
			Ref:      "HEAD",
			Commands: []string{"echo hack > dirty.txt"},
		})
		if err != nil {
			t.Fatalf("Evaluate returned unexpected error: %v", err)
		}
		if report.Passed {
			t.Fatalf("expected Passed=false when tree mutated, got %+v", report)
		}
		if !report.DirtyAfterEval {
			t.Fatalf("expected DirtyAfterEval=true, got %+v", report)
		}
		if !slices.Contains(report.DirtyFiles, "dirty.txt") {
			t.Fatalf("expected dirty_files to contain dirty.txt, got %v", report.DirtyFiles)
		}
		if report.TreeSHA != treeSHA {
			t.Fatalf("TreeSHA = %q, want %q", report.TreeSHA, treeSHA)
		}
		if _, statErr := os.Stat(filepath.Join(repoDir, "dirty.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("mutation leaked into source repository: %v", statErr)
		}
		assertNoLingeringWorktrees(t, repoDir)
	})

	t.Run("tracked file modified during eval", func(t *testing.T) {
		repoDir, _, _ := initEvalTestRepo(t)
		report, err := Evaluate(t.Context(), Request{
			RepoDir:  repoDir,
			Ref:      "HEAD",
			Commands: []string{"echo mutated >> hello.txt"},
		})
		if err != nil {
			t.Fatalf("Evaluate returned unexpected error: %v", err)
		}
		if report.Passed || !report.DirtyAfterEval || !slices.Contains(report.DirtyFiles, "hello.txt") {
			t.Fatalf("expected tracked mutation to fail read-only invariant, got %+v", report)
		}
		assertNoLingeringWorktrees(t, repoDir)
	})

	t.Run("commit inside detached worktree changes HEAD tree", func(t *testing.T) {
		repoDir, _, _ := initEvalTestRepo(t)
		cmd := `echo stealth > stealth.txt && git -c user.name=x -c user.email=x@x.invalid add stealth.txt && git -c user.name=x -c user.email=x@x.invalid -c commit.gpgSign=false commit -m stealth`
		report, err := Evaluate(t.Context(), Request{
			RepoDir:  repoDir,
			Ref:      "HEAD",
			Commands: []string{cmd},
		})
		if err != nil {
			t.Fatalf("Evaluate returned unexpected error: %v", err)
		}
		if report.Passed || !report.DirtyAfterEval {
			t.Fatalf("expected HEAD^{tree} change to be caught as dirty_after_eval, got %+v", report)
		}
		assertNoLingeringWorktrees(t, repoDir)
	})
}

func TestEvaluateOutputBoundedAndValidation(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)

	// Output exceeding 8 KiB is bounded to last 8 KiB.
	report, err := Evaluate(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"awk 'BEGIN { for (i = 0; i < 1200; i++) printf \"line-%04d-0123456789\\n\", i }'"},
	})
	if err != nil {
		t.Fatalf("Evaluate large output failed: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected Passed=true, got %+v", report)
	}
	if len(report.Checks[0].Output) > MaxOutputBytes {
		t.Fatalf("output len = %d exceeds MaxOutputBytes=%d", len(report.Checks[0].Output), MaxOutputBytes)
	}
	if !strings.Contains(report.Checks[0].Output, "line-1199-0123456789") {
		t.Fatalf("expected tail of output to be preserved, got tail=%q", report.Checks[0].Output[max(0, len(report.Checks[0].Output)-80):])
	}

	// Timeout enforcement cleans up temporary worktree.
	timedOut, err := Evaluate(context.Background(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"sleep 3"},
		Timeout:  100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Evaluate timeout returned unexpected error: %v", err)
	}
	if timedOut.Passed || timedOut.Checks[0].Passed {
		t.Fatalf("expected timed-out command to fail, got %+v", timedOut)
	}
	assertNoLingeringWorktrees(t, repoDir)

	// Validation errors.
	if _, err := Evaluate(t.Context(), Request{RepoDir: repoDir, Commands: nil}); err == nil {
		t.Fatal("expected error when commands is empty")
	}
	if _, err := Evaluate(t.Context(), Request{RepoDir: repoDir, Ref: "--bad-ref", Commands: []string{"true"}}); err == nil {
		t.Fatal("expected error for flag-like ref")
	}
	if _, err := Evaluate(t.Context(), Request{RepoDir: t.TempDir(), Commands: []string{"true"}}); err == nil {
		t.Fatal("expected error for non-git directory")
	}
}

func TestEvaluateReusesSharedWebNodeModulesCleanly(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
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
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	// Commit web/package.json (without web/node_modules, and even without .gitignore).
	webDir := filepath.Join(repoDir, "web")
	if err := os.MkdirAll(webDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "package.json"), []byte(`{"name":"test-web"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(repoDir, "add", "--", "web/package.json")
	git(repoDir, "commit", "-m", "add web package")

	// Populate untracked web/node_modules in main repository only.
	sharedMarker := filepath.Join(webDir, "node_modules", "sample-pkg", "marker.txt")
	if err := os.MkdirAll(filepath.Dir(sharedMarker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sharedMarker, []byte("shared-node-modules-ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Evaluate from the main repo: symlink is visible during commands and removed before git status.
	report, err := Evaluate(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"test -L web/node_modules && cat web/node_modules/sample-pkg/marker.txt"},
		Timeout:  30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Evaluate from main repo failed: %v", err)
	}
	if !report.Passed || report.DirtyAfterEval || len(report.DirtyFiles) != 0 {
		t.Fatalf("expected clean pass reusing web/node_modules, got %+v", report)
	}
	if strings.TrimSpace(report.Checks[0].Output) != "shared-node-modules-ok" {
		t.Fatalf("unexpected command output: %q", report.Checks[0].Output)
	}

	// 2. Evaluate from a linked worktree (which has NO web/node_modules of its own):
	//    must resolve git-common-dir parent and reuse main repo's web/node_modules cleanly.
	linkedWT := filepath.Join(t.TempDir(), "linked-wt")
	git(repoDir, "worktree", "add", "-b", "feat-linked", linkedWT, "HEAD")
	defer func() {
		_, _ = gitRaw(context.Background(), repoDir, "worktree", "remove", "--force", linkedWT)
	}()

	wtReport, err := Evaluate(t.Context(), Request{
		RepoDir:  linkedWT,
		Ref:      "HEAD",
		Commands: []string{"test -L web/node_modules && cat web/node_modules/sample-pkg/marker.txt"},
		Timeout:  30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Evaluate from linked worktree failed: %v", err)
	}
	if !wtReport.Passed || wtReport.DirtyAfterEval || len(wtReport.DirtyFiles) != 0 {
		t.Fatalf("expected clean pass from linked worktree, got %+v", wtReport)
	}
	if strings.TrimSpace(wtReport.Checks[0].Output) != "shared-node-modules-ok" {
		t.Fatalf("unexpected linked worktree output: %q", wtReport.Checks[0].Output)
	}

	// 3. Even when a command fails, temporary symlink is cleaned up before dirty check.
	failReport, err := Evaluate(t.Context(), Request{
		RepoDir:  linkedWT,
		Ref:      "HEAD",
		Commands: []string{"test -L web/node_modules && exit 1"},
		Timeout:  30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Evaluate failing cmd failed: %v", err)
	}
	if failReport.Passed || failReport.DirtyAfterEval {
		t.Fatalf("expected Passed=false and DirtyAfterEval=false, got %+v", failReport)
	}

	// Main repo's shared web/node_modules must remain intact.
	data, err := os.ReadFile(sharedMarker)
	if err != nil || string(data) != "shared-node-modules-ok\n" {
		t.Fatalf("main repo web/node_modules was altered: err=%v data=%q", err, string(data))
	}
	assertNoLingeringWorktrees(t, repoDir)
}

func TestEvaluateFixedSlotPreservesGoTestCacheAndWorktreeList(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir,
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
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/evalcache\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "calc.go"), []byte("package evalcache\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "calc_test.go"), []byte("package evalcache\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "go.mod", "calc.go", "calc_test.go")
	git("commit", "-m", "add sample go package")

	beforeWorktrees, err := gitOutput(t.Context(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatalf("git worktree list failed: %v", err)
	}

	wtCheckCmd := "git -C '" + strings.ReplaceAll(repoDir, "'", `'\''`) + "' worktree list --porcelain"
	req := Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"pwd", wtCheckCmd, "go test ./..."},
		Timeout:  60 * time.Second,
	}

	report1, err := Evaluate(t.Context(), req)
	if err != nil {
		t.Fatalf("Evaluate #1 failed: %v", err)
	}
	if !report1.Passed || report1.DirtyAfterEval {
		t.Fatalf("Evaluate #1 expected clean pass, got %+v", report1)
	}
	if strings.TrimSpace(report1.Checks[1].Output) != beforeWorktrees {
		t.Fatalf("git worktree list grew during Evaluate #1:\nbefore:\n%s\nduring:\n%s", beforeWorktrees, report1.Checks[1].Output)
	}

	report2, err := Evaluate(t.Context(), req)
	if err != nil {
		t.Fatalf("Evaluate #2 failed: %v", err)
	}
	if !report2.Passed || report2.DirtyAfterEval {
		t.Fatalf("Evaluate #2 expected clean pass, got %+v", report2)
	}
	slot1 := strings.TrimSpace(report1.Checks[0].Output)
	slot2 := strings.TrimSpace(report2.Checks[0].Output)
	if slot1 == "" || slot1 != slot2 {
		t.Fatalf("expected repeated Evaluate to reuse fixed slot dir, got run1=%q run2=%q", slot1, slot2)
	}
	if !strings.Contains(report2.Checks[2].Output, "(cached)") {
		t.Fatalf("expected second go test run to hit Go test cache (cached), got:\n%s", report2.Checks[2].Output)
	}
	if strings.TrimSpace(report2.Checks[1].Output) != beforeWorktrees {
		t.Fatalf("git worktree list grew during Evaluate #2:\nbefore:\n%s\nduring:\n%s", beforeWorktrees, report2.Checks[1].Output)
	}

	afterWorktrees, err := gitOutput(t.Context(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatalf("git worktree list after failed: %v", err)
	}
	if afterWorktrees != beforeWorktrees {
		t.Fatalf("git worktree list changed after Evaluate:\nbefore:\n%s\nafter:\n%s", beforeWorktrees, afterWorktrees)
	}
}

func TestEvaluateKillsProcessGroupGrandchildrenOnTimeout(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	// Spawn a background grandchild holding stdout open (fd inheritance) and sleeping 60s.
	cmd := `sh -c 'sleep 60' & echo $! > '` + pidFile + `'; wait`

	start := time.Now()
	report, err := Evaluate(context.Background(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{cmd},
		Timeout:  200 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Evaluate returned unexpected error: %v", err)
	}
	if report.Passed || len(report.Checks) != 1 || report.Checks[0].Passed {
		t.Fatalf("expected timed-out command to fail, got %+v", report)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("Evaluate hung waiting for grandchild process group: %v", elapsed)
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("expected grandchild pid file to be written: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil || pid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), convErr)
	}
	// Grandchild must be dead promptly (SIGKILL to -pgid).
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("grandchild PID %d survived eval timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEvaluateRejectsZeroTestsExecuted(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir,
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
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/zerotest\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "empty", "empty.go"), []byte("package empty\n\nfunc One() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "sample_test.go"), []byte("package zerotest\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) {\n\tif 1+1 != 2 {\n\t\tt.Fatal(\"bad math\")\n\t}\n}\n\nfunc TestSkippedOnly(t *testing.T) {\n\tt.Skip(\"skipped\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "go.mod", "empty/empty.go", "sample_test.go")
	git("commit", "-m", "add test packages")

	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"no_matching_test", "go test -run ^DoesNotExist$ ./..."},
		{"no_test_files", "go test ./empty"},
		{"all_skipped_verbose", "go test -v -run ^TestSkippedOnly$ ."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := Evaluate(t.Context(), Request{
				RepoDir:  repoDir,
				Ref:      "HEAD",
				Commands: []string{tc.cmd},
				Timeout:  60 * time.Second,
			})
			if err != nil {
				t.Fatalf("Evaluate(%s) unexpected error: %v", tc.name, err)
			}
			if report.Passed || len(report.Checks) != 1 || report.Checks[0].Passed || report.Checks[0].ExitCode != 0 {
				t.Fatalf("expected exit 0 with Passed=false for %s, got %+v", tc.name, report)
			}
		})
	}

	okReport, err := Evaluate(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"go test -run ^TestReal$ ."},
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("Evaluate(real) unexpected error: %v", err)
	}
	if !okReport.Passed || !okReport.Checks[0].Passed {
		t.Fatalf("expected real test to pass, got %+v", okReport)
	}
}

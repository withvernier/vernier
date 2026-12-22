package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveDefaultEvalSlotsRootUsesVRNTmpDir(t *testing.T) {
	customTmp := filepath.Join(t.TempDir(), "disk-volume-tmp")
	t.Setenv("VRN_TMPDIR", customTmp)

	got, err := resolveDefaultEvalSlotsRoot()
	if err != nil {
		t.Fatalf("resolveDefaultEvalSlotsRoot with VRN_TMPDIR failed: %v", err)
	}
	resolvedCustom, err := filepath.EvalSymlinks(customTmp)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", customTmp, err)
	}
	want := filepath.Join(resolvedCustom, "vernier", "eval-slots")
	if got != want {
		t.Fatalf("slots root = %q, want %q", got, want)
	}

	// Relative VRN_TMPDIR must fail closed.
	t.Setenv("VRN_TMPDIR", "relative/tmp")
	if _, err := resolveDefaultEvalSlotsRoot(); err == nil {
		t.Fatal("expected relative VRN_TMPDIR to fail")
	}

	// Symlinked VRN_TMPDIR must fail closed.
	victim := t.TempDir()
	symlinkTmp := filepath.Join(t.TempDir(), "sym-tmp")
	if err := os.Symlink(victim, symlinkTmp); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_TMPDIR", symlinkTmp)
	if _, err := resolveDefaultEvalSlotsRoot(); err == nil {
		t.Fatal("expected symlink VRN_TMPDIR to fail")
	}
}

func TestCleanupOrphanedEvalWorktreesRespectsVRNTmpDir(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	commonDir, err := resolveRepoCommonGitDir(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	customTmp := filepath.Join(t.TempDir(), "vrn-tmp")
	if err := os.MkdirAll(customTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_TMPDIR", customTmp)

	orphanWT := filepath.Join(customTmp, "ctx-eval-stale-1")
	if err := os.MkdirAll(orphanWT, 0o700); err != nil {
		t.Fatal(err)
	}
	entryDir := filepath.Join(commonDir, "worktrees", "ctx-eval-stale-1")
	if err := os.MkdirAll(entryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitdirFile := filepath.Join(entryDir, "gitdir")
	if err := os.WriteFile(gitdirFile, []byte(filepath.Join(orphanWT, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(gitdirFile, oldTime, oldTime)
	_ = os.Chtimes(entryDir, oldTime, oldTime)

	cleanupOrphanedEvalWorktrees(repoDir, commonDir, 15*time.Minute)

	if _, err := os.Stat(orphanWT); !os.IsNotExist(err) {
		t.Fatalf("expected stale eval worktree in VRN_TMPDIR to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(entryDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale worktree git entry to be removed, stat err=%v", err)
	}
}

func TestBootstrapRemoteModeAvoidsSharedWebNodeModulesSymlink(t *testing.T) {
	f := newGoFixtureRepo(t)
	f.write("web/index.ts", "export const v = 1;\n")
	f.commitAll("add web dir")
	f.write("web/node_modules/marker.txt", "original")

	t.Setenv("VRN_MODE", "remote")
	pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
	report, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  f.dir,
		Ref:      "HEAD",
		Commands: []string{`test ! -L web/node_modules && test -d web/node_modules && echo mutated > web/node_modules/marker.txt`},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("evaluateWithPool in remote mode failed: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected isolated web/node_modules copy in remote mode, got: %+v", report)
	}
	hostContent, err := os.ReadFile(filepath.Join(f.dir, "web/node_modules/marker.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(hostContent)) != "original" {
		t.Fatalf("host web/node_modules was mutated: %q", string(hostContent))
	}
}

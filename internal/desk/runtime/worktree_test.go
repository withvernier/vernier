package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestRunnerWorktreeLifecycle(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = RunnerGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "base")
	head := git("rev-parse", "HEAD")
	repo := gitcheck.Repository{Key: "repo", Path: root, Branch: "main"}
	wt, branch, sha, err := CreateRunnerWorktree(t.Context(), repo, "VRN-7", "R1", "codex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CleanupRunnerWorktree(root, wt, branch) })
	if sha != head || !strings.HasPrefix(branch, "runner/vrn-7-r1-codex-") {
		t.Fatalf("wrong branch or base %q %q", branch, sha)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal(err)
	}
	CleanupRunnerWorktree(root, wt, branch)
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
	if strings.Contains(git("branch", "--list"), branch) {
		t.Fatalf("branch still exists: %s", branch)
	}
	if git("rev-parse", "main") != head {
		t.Fatal("main changed")
	}
}

func TestPathsTouchWebUI(t *testing.T) {
	for _, path := range []string{"web", "./web/src/app.ts", "internal/desk/ui/dist/x"} {
		if !PathsTouchWebUI([]string{path}) {
			t.Errorf("missed %s", path)
		}
	}
	for _, path := range []string{"web-other", "internal/desk/ui-other", "docs/x"} {
		if PathsTouchWebUI([]string{path}) {
			t.Errorf("accepted %s", path)
		}
	}
}

func TestProvisionWorktreeNodeModulesFlags(t *testing.T) {
	if got := cloneNodeModulesArgs("darwin", "/src", "/dst"); !reflect.DeepEqual(got, []string{"-cRP", "/src", "/dst"}) {
		t.Fatalf("darwin clone args = %v, want [-cRP /src /dst]", got)
	}
	if got := cloneNodeModulesArgs("linux", "/src", "/dst"); !reflect.DeepEqual(got, []string{"--reflink=always", "-a", "/src", "/dst"}) {
		t.Fatalf("linux clone args = %v, want [--reflink=always -a /src /dst]", got)
	}
	if got := cloneNodeModulesArgs("freebsd", "/src", "/dst"); got != nil {
		t.Fatalf("freebsd clone args = %v, want nil", got)
	}
	if got := copyNodeModulesIsolatedArgs("darwin", "/src", "/dst"); !reflect.DeepEqual(got, []string{"-RP", "/src", "/dst"}) {
		t.Fatalf("darwin isolated copy args = %v, want [-RP /src /dst]", got)
	}
	if got := copyNodeModulesIsolatedArgs("linux", "/src", "/dst"); !reflect.DeepEqual(got, []string{"-a", "/src", "/dst"}) {
		t.Fatalf("linux isolated copy args = %v, want [-a /src /dst]", got)
	}

	t.Setenv("VRN_MODE", "local")
	t.Setenv("VRN_NO_SHARED_NODE_MODULES_SYMLINK", "")
	t.Setenv("VRN_WORKTREE_COPY_NODE_MODULES", "")
	if opts := DefaultNodeModulesProvisionOptions(); opts.NoSharedNodeModulesSymlink || opts.CopyFallback {
		t.Fatalf("local options = %+v, want both false", opts)
	}

	t.Setenv("VRN_MODE", "remote")
	t.Setenv("VRN_WORKTREE_COPY_NODE_MODULES", "1")
	if opts := DefaultNodeModulesProvisionOptions(); !opts.NoSharedNodeModulesSymlink || !opts.CopyFallback {
		t.Fatalf("remote options = %+v, want both true", opts)
	}
}

func setupWebNodeModulesFixture(t *testing.T) (repoDir, wtDir string) {
	t.Helper()
	repoDir = t.TempDir()
	wtDir = t.TempDir()
	pkgDir := filepath.Join(repoDir, "web", "node_modules", "pkg")
	binDir := filepath.Join(repoDir, "web", "node_modules", ".bin")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "index.js"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../pkg/index.js", filepath.Join(binDir, "tool")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wtDir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	return repoDir, wtDir
}

func installFakeCP(t *testing.T, script string) string {
	t.Helper()
	binDir := t.TempDir()
	cpPath := filepath.Join(binDir, "cp")
	if err := os.WriteFile(cpPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cpPath
}

func TestProvisionWorktreeNodeModulesClonePreservesSymlinksAndIsolation(t *testing.T) {
	repoDir, wtDir := setupWebNodeModulesFixture(t)
	ProvisionWorktreeNodeModulesWithOptions(t.Context(), repoDir, wtDir, NodeModulesProvisionOptions{
		NoSharedNodeModulesSymlink: true,
		CopyFallback:               true,
	})

	dst := filepath.Join(wtDir, "web", "node_modules")
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatalf("expected cloned web/node_modules: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("expected real directory for web/node_modules, got mode %v", info.Mode())
	}
	linkTarget, err := os.Readlink(filepath.Join(dst, ".bin", "tool"))
	if err != nil || linkTarget != "../pkg/index.js" {
		t.Fatalf("expected relative symlink preserved, got %q, err=%v", linkTarget, err)
	}
	if err := os.WriteFile(filepath.Join(dst, "pkg", "index.js"), []byte("mutated"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostData, err := os.ReadFile(filepath.Join(repoDir, "web", "node_modules", "pkg", "index.js"))
	if err != nil || string(hostData) != "original" {
		t.Fatalf("host node_modules mutated: %q, err=%v", string(hostData), err)
	}
}

func TestProvisionWorktreeNodeModulesFallbackLocalMode(t *testing.T) {
	repoDir, wtDir := setupWebNodeModulesFixture(t)
	logFile := filepath.Join(t.TempDir(), "cp.log")
	installFakeCP(t, `#!/bin/sh
echo "$@" >> `+logFile+`
for last; do :; done
mkdir -p "$last"
echo partial > "$last/partial.tmp"
echo "cp: Operation not supported" >&2
exit 1
`)

	ProvisionWorktreeNodeModulesWithOptions(t.Context(), repoDir, wtDir, NodeModulesProvisionOptions{
		NoSharedNodeModulesSymlink: false,
	})

	dst := filepath.Join(wtDir, "web", "node_modules")
	target, err := os.Readlink(dst)
	if err != nil {
		t.Fatalf("expected symlink fallback in local mode, got err=%v", err)
	}
	want := filepath.Join(repoDir, "web", "node_modules")
	if target != want {
		t.Fatalf("symlink target = %q, want %q", target, want)
	}
	if runtime.GOOS == "darwin" {
		logged, err := os.ReadFile(logFile)
		if err != nil || !strings.Contains(string(logged), "-cRP ") {
			t.Fatalf("expected darwin clone attempt with -cRP, log=%q, err=%v", string(logged), err)
		}
	}
}

func TestProvisionWorktreeNodeModulesRemoteModeIsolation(t *testing.T) {
	realCP := "/bin/cp"
	if p, err := exec.LookPath("cp"); err == nil && p != "" {
		realCP = p
	}
	t.Run("no_copy_fallback_skips_symlink", func(t *testing.T) {
		repoDir, wtDir := setupWebNodeModulesFixture(t)
		installFakeCP(t, "#!/bin/sh\necho 'Operation not supported' >&2\nexit 1\n")

		ProvisionWorktreeNodeModulesWithOptions(t.Context(), repoDir, wtDir, NodeModulesProvisionOptions{
			NoSharedNodeModulesSymlink: true,
			CopyFallback:               false,
		})

		dst := filepath.Join(wtDir, "web", "node_modules")
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Fatalf("expected no shared symlink in remote mode, got err=%v", err)
		}
	})

	t.Run("copy_fallback_isolated_directory", func(t *testing.T) {
		repoDir, wtDir := setupWebNodeModulesFixture(t)
		installFakeCP(t, `#!/bin/sh
case "$1" in
  -c*|--reflink=always)
    echo "Operation not supported" >&2
    exit 1
    ;;
esac
exec `+realCP+` "$@"
`)

		ProvisionWorktreeNodeModulesWithOptions(t.Context(), repoDir, wtDir, NodeModulesProvisionOptions{
			NoSharedNodeModulesSymlink: true,
			CopyFallback:               true,
		})

		dst := filepath.Join(wtDir, "web", "node_modules")
		info, err := os.Lstat(dst)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			t.Fatalf("expected isolated real directory copy, info=%v, err=%v", info, err)
		}
		if err := os.WriteFile(filepath.Join(dst, "pkg", "index.js"), []byte("remote-edit"), 0o644); err != nil {
			t.Fatal(err)
		}
		hostData, err := os.ReadFile(filepath.Join(repoDir, "web", "node_modules", "pkg", "index.js"))
		if err != nil || string(hostData) != "original" {
			t.Fatalf("host node_modules mutated: %q, err=%v", string(hostData), err)
		}
	})

	t.Run("symlink_source_skipped_in_remote_mode", func(t *testing.T) {
		repoDir := t.TempDir()
		wtDir := t.TempDir()
		external := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, "web"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(wtDir, "web"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(external, filepath.Join(repoDir, "web", "node_modules")); err != nil {
			t.Fatal(err)
		}

		ProvisionWorktreeNodeModulesWithOptions(t.Context(), repoDir, wtDir, NodeModulesProvisionOptions{
			NoSharedNodeModulesSymlink: true,
			CopyFallback:               true,
		})

		dst := filepath.Join(wtDir, "web", "node_modules")
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Fatalf("expected symlinked source to be skipped in remote mode, got err=%v", err)
		}
	})
}

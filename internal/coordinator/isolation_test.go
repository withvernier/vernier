package coordinator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsolationConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "isolation.yaml")
	policy := "projects:\n  sample:\n    sol: {image: alpine:3.21, cpus: 2, memory_mib: 256, network: none, workspace: ro}\n"
	if p, e := LoadIsolation(dir, "sample", "sol"); e != nil || p != nil {
		t.Fatal(p, e)
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(policy)
	if p, e := LoadIsolation(dir, "sample", "sol"); e != nil || p == nil || p.CPUs != 2 {
		t.Fatal(p, e)
	}
	if p, e := LoadIsolation(dir, "other", "sol"); e != nil || p != nil {
		t.Fatal(p, e)
	}
	if _, e := LoadIsolation(dir, "sample", "unknown"); e == nil {
		t.Fatal("unlisted runner allowed")
	}
	for _, bad := range []string{"", "projects: {}", policy + "---\n{}", strings.Replace(policy, "none", "host", 1), strings.Replace(policy, "workspace", "typo", 1), strings.Replace(policy, "256", "0", 1), strings.Replace(policy, "ro}", "yes}", 1)} {
		write(bad)
		if _, e := LoadIsolation(dir, "sample", "sol"); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	write(policy)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, e := LoadIsolation(dir, "sample", "sol"); e == nil {
		t.Fatal("insecure configuration")
	}
}

func TestIsolationCommand(t *testing.T) {
	p := Isolation{Image: "test:1", CPUs: 2, MemoryMiB: 512, Network: "none", Access: "ro"}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	argv, e := p.dockerArgs(dir, "sol", "test-run", []string{"--help"})
	if e != nil {
		t.Fatal(e)
	}
	full := strings.Join(argv, " ")
	for _, key := range []string{"--cpus 2", "--network none", "--memory 512m", "--cap-drop=ALL", "--read-only", "--pull=never", "--entrypoint sol test:1 --help", "bind-recursive=disabled,readonly"} {
		if !strings.Contains(full, key) {
			t.Error(full, key)
		}
	}
	if _, e := p.dockerArgs("/", "sol", "bad", nil); e == nil {
		t.Fatal("allowed host root")
	}
	if _, e := StartProcess(t.Context(), StartProcessOptions{Isolation: &p, WorkDir: dir, Profile: RunnerProfile{Binary: "/bin/true"}}); e == nil {
		t.Fatal("host fallback")
	}
}

func TestIsolationWorktreeGitCommonDirMount(t *testing.T) {
	repoDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
			"-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(repoDir, "init", "--template=", "-b", "main")
	runGit(repoDir, "commit", "--allow-empty", "-m", "init")

	wtBase, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(wtBase, "wt-1")
	runGit(repoDir, "worktree", "add", "-b", "feat/wt-1", wtDir)

	commonDir := filepath.Join(repoDir, ".git")
	for _, access := range []string{"rw", "ro"} {
		p := Isolation{Image: "test:1", CPUs: 2, MemoryMiB: 512, Network: "none", Access: access}
		argv, err := p.dockerArgs(wtDir, "sol", "test-wt", []string{"status"})
		if err != nil {
			t.Fatalf("dockerArgs(%s): %v", access, err)
		}
		wantMount := "type=bind,src=" + commonDir + ",dst=" + commonDir + ",bind-recursive=disabled"
		if access == "ro" {
			wantMount += ",readonly"
		}
		found := false
		for _, arg := range argv {
			if arg == wantMount {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("access=%s missing git-common-dir mount %q in argv=%v", access, wantMount, argv)
		}
	}

	// Tampered .git pointer targeting a non-git directory must fail closed.
	fakeWT, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notGitDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeWT, ".git"), []byte("gitdir: "+notGitDir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := Isolation{Image: "test:1", CPUs: 1, MemoryMiB: 256, Network: "none", Access: "rw"}
	if _, err := p.dockerArgs(fakeWT, "sol", "bad-wt", nil); err == nil {
		t.Fatal("expected tampered .git pointer to non-git directory to fail closed")
	}
}

func TestIsolationDockerSmoke(t *testing.T) {
	image := os.Getenv("VRN_TEST_ISOLATION_IMAGE")
	var binary string
	if image == "" {
		image = "test:1"
		binary = filepath.Join(t.TempDir(), "docker")
		const cli = `#!/bin/sh
set -eu
test "$1" = run
test -z "${CANARY:-}"
case "$*" in
 *"dst=/workspace,bind-recursive=disabled,readonly "*) exit 0 ;;
 *"dst=/workspace,bind-recursive=disabled "*) touch ./file ;;
 *) exit 5 ;;
esac
`
		if err := os.WriteFile(binary, []byte(cli), 0700); err != nil {
			t.Fatal(err)
		}
	} else {
		path, err := exec.LookPath("docker")
		if err != nil {
			t.Fatal(err)
		}
		binary = path
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, access := range []string{"ro", "rw"} {
		policy := Isolation{Image: image, CPUs: 1, MemoryMiB: 128, Network: "none", Access: access}
		script := "test -z \"$CANARY\" && test ! -e /sys/class/net/eth0 && test ! -e /var/run/docker.sock && test \"$(cat /sys/fs/cgroup/memory.max)\" = 134217728 && test \"$(cat /sys/fs/cgroup/cpu.max)\" = '100000 100000' && "
		if access == "ro" {
			script += "! touch /workspace/file"
		} else {
			script += "touch /workspace/file"
		}
		proc, e := StartProcess(ctx, StartProcessOptions{Binary: binary, Isolation: &policy, WorkDir: root, Profile: RunnerProfile{Binary: "/bin/sh", Args: []string{"-c", script}, Env: map[string]string{"CANARY": "leaked"}}, OnRawLine: func(_ StreamKind, s string) { t.Log(s) }})
		if e != nil {
			t.Fatal(e)
		}
		if result := proc.Wait(); result.Err != nil {
			t.Fatal(result.Err)
		}
		if _, err := os.Stat(filepath.Join(root, "file")); (err == nil) != (access == "rw") {
			t.Fatal(access, err)
		}
	}
}

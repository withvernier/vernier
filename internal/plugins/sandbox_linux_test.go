//go:build linux

package plugins

import (
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestLinuxSandboxProcAttrSetsPdeathsig(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("/bin/true")
	configureProcAttr(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Fatalf("unexpected Linux SysProcAttr: %+v", cmd.SysProcAttr)
	}
}

func TestBuildPrlimitArgsIncludesAllResourceLimits(t *testing.T) {
	t.Parallel()
	args := buildPrlimitArgs(DefaultLinuxResourceLimits(), "/opt/vrn/plugin", []string{"--serve"})
	for _, want := range []string{"--nofile=256", "--as=1073741824", "--nproc=64", "--fsize=67108864", "--", "/opt/vrn/plugin", "--serve"} {
		if !slices.Contains(args, want) {
			t.Fatalf("missing %q in prlimit args: %v", want, args)
		}
	}
}

func TestBuildLandlockAllowlistSeparatesScratchRWFromWorktreeRO(t *testing.T) {
	t.Parallel()
	rules := BuildLandlockAllowlist(SandboxSpec{
		PluginDir:     "/opt/plugins/demo",
		ScratchDir:    "/var/tmp/scratch",
		WorktreeRODir: "/srv/repo",
	}, "/opt/plugins/demo/bin", 3)

	var foundScratch, foundWorktree bool
	for _, r := range rules {
		switch r.Path {
		case "/var/tmp/scratch":
			foundScratch = true
			if r.AllowedAccess&landlockAccessFSWriteFile == 0 || r.AllowedAccess&landlockAccessFSTruncate == 0 {
				t.Fatalf("scratch dir missing RW/truncate flags: %#x", r.AllowedAccess)
			}
		case "/srv/repo":
			foundWorktree = true
			if r.AllowedAccess&landlockAccessFSWriteFile != 0 {
				t.Fatalf("worktree dir must be read-only in Landlock: %#x", r.AllowedAccess)
			}
		}
	}
	if !foundScratch || !foundWorktree {
		t.Fatalf("expected scratch and worktree rules in Landlock allowlist: %+v", rules)
	}
}

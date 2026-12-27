//go:build linux

package plugins

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	// Linux prctl(2) option PR_SET_NO_NEW_PRIVS (kernel >= 3.5).
	linuxPRSetNoNewPrivs = 38
	// Linux RLIMIT_NPROC resource constant (asm-generic/resource.h).
	linuxRLimitNproc = 6
)

var prlimitExecPath = "/usr/bin/prlimit"

// LinuxResourceLimits defines conservative default kernel resource bounds for
// isolated out-of-process plugin workers on Linux.
type LinuxResourceLimits struct {
	NoFile uint64
	AS     uint64
	NProc  uint64
	FSize  uint64
}

// DefaultLinuxResourceLimits returns the standard plugin worker limits:
// 256 FDs, 1 GiB virtual memory, 64 processes, 64 MiB max file size.
func DefaultLinuxResourceLimits() LinuxResourceLimits {
	return LinuxResourceLimits{
		NoFile: 256,
		AS:     1 << 30,
		NProc:  64,
		FSize:  64 << 20,
	}
}

func applyPlatformProcAttr(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Ensure plugin workers terminate immediately if the Desk host dies unexpectedly.
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

// SetNoNewPrivs calls prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) on the current process
// so execve cannot gain privileges via setuid/setgid or file capabilities.
func SetNoNewPrivs() error {
	_, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, linuxPRSetNoNewPrivs, 1, 0, 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("plugins sandbox: prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
	}
	return nil
}

// ApplyLinuxResourceLimits applies RLIMIT_NOFILE, RLIMIT_AS, RLIMIT_NPROC, and RLIMIT_FSIZE
// to the current process, clamping against existing hard limits so unprivileged workers never fail.
func ApplyLinuxResourceLimits(limits LinuxResourceLimits) error {
	entries := []struct {
		name     string
		resource int
		limit    uint64
	}{
		{name: "RLIMIT_NOFILE", resource: syscall.RLIMIT_NOFILE, limit: limits.NoFile},
		{name: "RLIMIT_AS", resource: syscall.RLIMIT_AS, limit: limits.AS},
		{name: "RLIMIT_NPROC", resource: linuxRLimitNproc, limit: limits.NProc},
		{name: "RLIMIT_FSIZE", resource: syscall.RLIMIT_FSIZE, limit: limits.FSize},
	}
	for _, entry := range entries {
		if entry.limit == 0 {
			continue
		}
		if err := setClampedRLimit(entry.resource, entry.limit); err != nil {
			return fmt.Errorf("plugins sandbox: setrlimit(%s): %w", entry.name, err)
		}
	}
	return nil
}

func setClampedRLimit(resource int, target uint64) error {
	var cur syscall.Rlimit
	if err := syscall.Getrlimit(resource, &cur); err != nil {
		return err
	}
	effective := target
	if cur.Max != ^uint64(0) && effective > cur.Max {
		effective = cur.Max
	}
	next := syscall.Rlimit{Cur: effective, Max: effective}
	return syscall.Setrlimit(resource, &next)
}

// ApplyLinuxSelfSandbox enforces PR_SET_NO_NEW_PRIVS, resource limits, and best-effort
// Landlock LSM filesystem confinement on the current process (used by Go plugin workers).
func ApplyLinuxSelfSandbox(spec SandboxSpec, binPath string) error {
	if err := ApplyLinuxResourceLimits(DefaultLinuxResourceLimits()); err != nil {
		return err
	}
	if err := SetNoNewPrivs(); err != nil {
		return err
	}
	return ApplyLandlock(spec, binPath)
}

// WrapCommand enforces Linux kernel resource limits via /usr/bin/prlimit when available
// (without requiring root privileges) and prepares scratchDir with 0700 permissions.
func WrapCommand(spec SandboxSpec, scratchDir, binPath string, args []string) (string, []string, SandboxMode, func(), error) {
	noop := func() {}
	effectiveScratch := strings.TrimSpace(scratchDir)
	if effectiveScratch == "" {
		effectiveScratch = strings.TrimSpace(spec.ScratchDir)
	}
	if effectiveScratch != "" {
		if err := os.MkdirAll(effectiveScratch, 0o700); err != nil {
			return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: mkdir scratchDir: %w", err)
		}
	}
	if _, err := os.Stat(prlimitExecPath); err != nil {
		return binPath, args, SandboxModeRlimitOnly, noop, nil
	}
	wrappedArgs := buildPrlimitArgs(DefaultLinuxResourceLimits(), binPath, args)
	return prlimitExecPath, wrappedArgs, SandboxModeRlimitOnly, noop, nil
}

func buildPrlimitArgs(limits LinuxResourceLimits, binPath string, args []string) []string {
	out := make([]string, 0, len(args)+6)
	if limits.NoFile > 0 {
		out = append(out, "--nofile="+strconv.FormatUint(limits.NoFile, 10))
	}
	if limits.AS > 0 {
		out = append(out, "--as="+strconv.FormatUint(limits.AS, 10))
	}
	if limits.NProc > 0 {
		out = append(out, "--nproc="+strconv.FormatUint(limits.NProc, 10))
	}
	if limits.FSize > 0 {
		out = append(out, "--fsize="+strconv.FormatUint(limits.FSize, 10))
	}
	out = append(out, "--", filepath.Clean(binPath))
	out = append(out, args...)
	return out
}

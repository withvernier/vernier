//go:build !darwin && !linux

package plugins

import "os/exec"

func applyPlatformProcAttr(_ *exec.Cmd) {}

// WrapCommand reports no OS sandbox wrapper on unsupported platforms.
func WrapCommand(_ SandboxSpec, _ string, binPath string, args []string) (string, []string, SandboxMode, func(), error) {
	return binPath, args, SandboxModeNone, func() {}, nil
}

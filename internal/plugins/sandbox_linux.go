//go:build linux

package plugins

// WrapCommand reports rlimit-only isolation on Linux without requiring external
// sandbox binaries or elevated privileges.
func WrapCommand(_ SandboxSpec, _ string, binPath string, args []string) (string, []string, SandboxMode, func(), error) {
	return binPath, args, SandboxModeRlimitOnly, func() {}, nil
}

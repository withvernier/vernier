//go:build !darwin && !linux

package plugins

// WrapCommand reports no OS sandbox wrapper on unsupported platforms.
func WrapCommand(_ SandboxSpec, _ string, binPath string, args []string) (string, []string, SandboxMode, func(), error) {
	return binPath, args, SandboxModeNone, func() {}, nil
}

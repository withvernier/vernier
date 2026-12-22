package workflow

import (
	"context"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
)

// IsRemoteOrigin reports whether origin points to a non-loopback host.
// Empty origins and 127.0.0.1 / localhost / ::1 return false to preserve local mode.
func IsRemoteOrigin(origin string) bool {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" {
		return false
	}
	raw := trimmed
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

// ResolveLocalRepoRoot returns serverRepoPath unchanged in local mode (!remote).
// In remote mode it resolves the local Git repository root from cwd and never invokes
// git against serverRepoPath.
func ResolveLocalRepoRoot(serverRepoPath, cwd string, remote bool) string {
	return ResolveLocalRepoRootContext(context.Background(), serverRepoPath, cwd, remote)
}

// ResolveLocalRepoRootContext is the context-aware variant of ResolveLocalRepoRoot.
func ResolveLocalRepoRootContext(ctx context.Context, serverRepoPath, cwd string, remote bool) string {
	if !remote {
		return serverRepoPath
	}
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	if dir == "" {
		return ""
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git",
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", "--path-format=absolute", "--show-toplevel",
	)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root)
}

// ResolveStateForRemote returns a shallow copy of s whose Repos[*].Path entries are
// rewritten to the local Git repository root when remote is true.
func ResolveStateForRemote(s deskclient.State, cwd string, remote bool) deskclient.State {
	return ResolveStateForRemoteContext(context.Background(), s, cwd, remote)
}

// ResolveStateForRemoteContext is the context-aware variant of ResolveStateForRemote.
func ResolveStateForRemoteContext(ctx context.Context, s deskclient.State, cwd string, remote bool) deskclient.State {
	if !remote || len(s.Repos) == 0 {
		return s
	}
	localRoot := ResolveLocalRepoRootContext(ctx, "", cwd, true)
	repos := make(map[string]struct{ Path, Branch string }, len(s.Repos))
	for k, v := range s.Repos {
		v.Path = localRoot
		repos[k] = v
	}
	s.Repos = repos
	return s
}

// NormalizeRelativeWritePaths converts paths relative to cwd (or absolute paths inside workRoot)
// into slash-separated paths relative to workRoot without cleaning away traversal segments.
func NormalizeRelativeWritePaths(cwd, workRoot string, paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	normRoot := NormalizeHookHintPath(workRoot)
	normCwd := NormalizeHookHintPath(cwd)
	rootSlash := filepath.ToSlash(strings.TrimRight(normRoot, string(filepath.Separator)))
	cwdRelRoot := ""
	if normRoot != "" && normCwd != "" && normCwd != normRoot {
		if rel, ok := strings.CutPrefix(filepath.ToSlash(normCwd), rootSlash+"/"); ok {
			cwdRelRoot = strings.Trim(rel, "/")
		}
	}
	out := make([]string, len(paths))
	for i, raw := range paths {
		out[i] = normalizeSingleRelativeWritePath(raw, normRoot, rootSlash, cwdRelRoot)
	}
	return out
}

func normalizeSingleRelativeWritePath(raw, normRoot, rootSlash, cwdRelRoot string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "..") {
		return raw
	}
	if filepath.IsAbs(trimmed) {
		if normRoot == "" {
			return raw
		}
		if rebased, ok := rebasePrefixToBoundRoot(trimmed, normRoot); ok {
			if rel, ok := strings.CutPrefix(filepath.ToSlash(rebased), rootSlash+"/"); ok {
				return trimLeadingDotSlash(rel)
			}
		}
		if rel, ok := strings.CutPrefix(filepath.ToSlash(trimmed), rootSlash+"/"); ok {
			return trimLeadingDotSlash(rel)
		}
		return raw
	}
	rel := trimLeadingDotSlash(filepath.ToSlash(trimmed))
	if cwdRelRoot != "" {
		return cwdRelRoot + "/" + rel
	}
	return rel
}

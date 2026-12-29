package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/processenv"
	"vernier/internal/runtimeconfig"
)

func RunnerShortSuffix() string {
	var raw [3]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()%1000000, 16)
	}
	return hex.EncodeToString(raw[:])
}

func RunnerGitEnv() []string {
	return processenv.BuildGitEnv(processenv.GitSpec{IsolatedConfig: true}, nil)
}

func CreateRunnerWorktree(ctx context.Context, repo gitcheck.Repository, taskKey, part, preset string, baseRef ...string) (wtPath, branch, baseSHA string, err error) {
	resolvedBase := strings.TrimSpace(repo.Branch)
	if len(baseRef) > 0 {
		if trimmed := strings.TrimSpace(baseRef[0]); trimmed != "" {
			resolvedBase = trimmed
		}
	}
	slug := fmt.Sprintf("%s-%s-%s-%s", strings.ToLower(taskKey), strings.ToLower(part), preset, RunnerShortSuffix())
	branch = "runner/" + slug
	worktreesDir := filepath.Join(repo.Path, ".worktrees")
	if err = os.MkdirAll(worktreesDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("создание каталога .worktrees: %w", err)
	}
	wtPath = filepath.Join(worktreesDir, "runner-"+slug)
	addCmd := exec.CommandContext(ctx, "git", "-C", repo.Path, "worktree", "add", "-b", branch, wtPath, resolvedBase)
	addCmd.Env = RunnerGitEnv()
	if out, runErr := addCmd.CombinedOutput(); runErr != nil {
		return "", "", "", deskkit.Problem(fmt.Sprintf("не удалось создать worktree для runner: %s", strings.TrimSpace(string(out))))
	}
	if resolved, evalErr := filepath.EvalSymlinks(wtPath); evalErr == nil {
		wtPath = resolved
	}
	baseSHA, err = repo.WorktreeHead(ctx, wtPath, branch)
	if err != nil {
		CleanupRunnerWorktree(repo.Path, wtPath, branch)
		return "", "", "", deskkit.Problem(err.Error())
	}
	ProvisionWorktreeNodeModules(ctx, repo.Path, wtPath)
	return wtPath, branch, baseSHA, nil
}

func PathsTouchWebUI(paths []string) bool {
	for _, raw := range paths {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if p == "web" || strings.HasPrefix(p, "web/") || p == "internal/desk/ui" || strings.HasPrefix(p, "internal/desk/ui/") {
			return true
		}
	}
	return false
}

func lookupCP() string {
	if p, err := exec.LookPath("cp"); err == nil && p != "" {
		return p
	}
	return "/bin/cp"
}

// NodeModulesProvisionOptions controls how node_modules is provisioned into a runner worktree.
type NodeModulesProvisionOptions struct {
	// NoSharedNodeModulesSymlink prevents falling back to a shared mutable symlink
	// when copy-on-write cloning fails (such as on Linux ext4 in multi-user remote mode).
	NoSharedNodeModulesSymlink bool
	// CopyFallback performs an isolated copy when CoW cloning is unavailable and symlinking is disabled.
	// When false, provisioning skips the symlink fallback with a warning.
	CopyFallback bool
}

// NodeModulesProvisionOptionsFromConfig constructs worktree node_modules provisioning
// policy from typed runtimeconfig.Eval and server mode (ADR-0065).
func NodeModulesProvisionOptionsFromConfig(evalCfg runtimeconfig.Eval, mode string) NodeModulesProvisionOptions {
	noSymlink := strings.EqualFold(strings.TrimSpace(mode), "remote") || evalCfg.NoSharedNodeModulesSymlink
	return NodeModulesProvisionOptions{
		NoSharedNodeModulesSymlink: noSymlink,
		CopyFallback:               evalCfg.WorktreeCopyNodeModules,
	}
}

// DefaultNodeModulesProvisionOptions resolves provisioning policy from runtimeconfig.
// Remote mode (server.mode=remote) disables shared mutable node_modules symlinks by default.
func DefaultNodeModulesProvisionOptions() NodeModulesProvisionOptions {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return NodeModulesProvisionOptionsFromConfig(snap.Config.Eval, snap.Config.Server.Mode)
	}
	mode := ""
	if runtimeconfig.IsRemoteMode() {
		mode = "remote"
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		LookupEnv: filteredWorktreeEnvLookup,
	}); err == nil {
		if mode == "" {
			mode = snap.Config.Server.Mode
		}
		return NodeModulesProvisionOptionsFromConfig(snap.Config.Eval, mode)
	}
	return NodeModulesProvisionOptions{NoSharedNodeModulesSymlink: mode == "remote"}
}

func filteredWorktreeEnvLookup(key string) (string, bool) {
	if key != "VRN_NO_SHARED_NODE_MODULES_SYMLINK" && key != "VRN_WORKTREE_COPY_NODE_MODULES" {
		return "", false
	}
	prefix := key + "="
	for _, entry := range os.Environ() {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			if strings.TrimSpace(val) == "" {
				return "", false
			}
			return val, true
		}
	}
	return "", false
}

// ProvisionWorktreeNodeModules clones (CoW when supported) or provisions node_modules into a worktree.
func ProvisionWorktreeNodeModules(ctx context.Context, repoPath, wtPath string) {
	ProvisionWorktreeNodeModulesWithOptions(ctx, repoPath, wtPath, DefaultNodeModulesProvisionOptions())
}

// ProvisionWorktreeNodeModulesWithOptions provisions node_modules using explicit isolation options.
func ProvisionWorktreeNodeModulesWithOptions(ctx context.Context, repoPath, wtPath string, opts NodeModulesProvisionOptions) {
	for _, relParent := range []string{"", "web"} {
		provisionNodeModulesDir(ctx, repoPath, wtPath, relParent, opts)
	}
}

func provisionNodeModulesDir(ctx context.Context, repoPath, wtPath, relParent string, opts NodeModulesProvisionOptions) {
	srcParent := repoPath
	wtParent := wtPath
	if relParent != "" {
		srcParent = filepath.Join(repoPath, relParent)
		wtParent = filepath.Join(wtPath, relParent)
	}
	src := filepath.Join(srcParent, "node_modules")
	linfo, lerr := os.Lstat(src)
	if lerr != nil {
		return
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		if opts.NoSharedNodeModulesSymlink {
			slog.Warn(fmt.Sprintf("worktree: source %s is a symlink; skipping shared node_modules in isolated mode", src))
			return
		}
		info, err := os.Stat(src)
		if err != nil || !info.IsDir() {
			return
		}
	} else if !linfo.IsDir() {
		return
	}
	if info, err := os.Stat(wtParent); err != nil || !info.IsDir() {
		return
	}
	dst := filepath.Join(wtParent, "node_modules")
	if _, err := os.Lstat(dst); err == nil {
		return
	}
	if linfo.Mode()&os.ModeSymlink == 0 && cloneNodeModules(ctx, src, dst) {
		return
	}
	if opts.NoSharedNodeModulesSymlink {
		if opts.CopyFallback {
			if !copyNodeModulesIsolated(ctx, src, dst) {
				slog.Warn(fmt.Sprintf("worktree: isolated node_modules copy failed for %s; skipping shared symlink fallback", dst))
			}
			return
		}
		slog.Warn(fmt.Sprintf("worktree: CoW clone unavailable for %s; skipping shared mutable node_modules symlink fallback", dst))
		return
	}
	_ = os.Symlink(src, dst)
}

func cloneNodeModulesArgs(goos, src, dst string) []string {
	switch goos {
	case "darwin":
		return []string{"-cRP", src, dst}
	case "linux":
		return []string{"--reflink=always", "-a", src, dst}
	default:
		return nil
	}
}

func copyNodeModulesIsolatedArgs(goos, src, dst string) []string {
	if goos == "linux" {
		return []string{"-a", src, dst}
	}
	return []string{"-RP", src, dst}
}

func isUnsupportedOptionOutput(out []byte) bool {
	lower := strings.ToLower(string(out))
	return strings.Contains(lower, "invalid option") ||
		strings.Contains(lower, "illegal option") ||
		strings.Contains(lower, "unrecognized option")
}

func cloneNodeModules(ctx context.Context, src, dst string) bool {
	args := cloneNodeModulesArgs(runtime.GOOS, src, dst)
	if len(args) == 0 {
		return false
	}
	cpBin := lookupCP()
	cloneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cloneCtx, cpBin, args...).CombinedOutput()
	if err == nil {
		return true
	}
	_ = os.RemoveAll(dst)
	if runtime.GOOS == "darwin" && cloneCtx.Err() == nil && isUnsupportedOptionOutput(out) {
		// GNU cp in PATH on macOS rejects BSD -c; try GNU --reflink=always.
		if exec.CommandContext(cloneCtx, cpBin, "--reflink=always", "-a", src, dst).Run() == nil {
			return true
		}
		_ = os.RemoveAll(dst)
	}
	return false
}

func copyNodeModulesIsolated(ctx context.Context, src, dst string) bool {
	args := copyNodeModulesIsolatedArgs(runtime.GOOS, src, dst)
	copyCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if exec.CommandContext(copyCtx, lookupCP(), args...).Run() == nil {
		return true
	}
	_ = os.RemoveAll(dst)
	return false
}

func CleanupRunnerWorktree(repoPath, wtPath, branch string) {
	CleanupRunnerWorktreeContext(context.Background(), repoPath, wtPath, branch)
}

// CleanupRunnerWorktreeContext removes a runner worktree and its branch using a detached timeout derived from ctx.
func CleanupRunnerWorktreeContext(ctx context.Context, repoPath, wtPath, branch string) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	env := RunnerGitEnv()
	rmCmd := exec.CommandContext(cleanCtx, "git", "-C", repoPath, "worktree", "remove", "--force", wtPath)
	rmCmd.Env = env
	_ = rmCmd.Run()
	brCmd := exec.CommandContext(cleanCtx, "git", "-C", repoPath, "branch", "-D", branch)
	brCmd.Env = env
	_ = brCmd.Run()
}

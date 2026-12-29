package eval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

const (
	copyModules    = "copy-node-modules"
	copyWebModules = "copy-web-node-modules"
)

// WorktreePolicy accepts profile names only. No shell is invoked.
type WorktreePolicy struct {
	BootstrapCmd string `yaml:"bootstrap_cmd"`
}

func (w WorktreePolicy) Validate() error {
	switch w.BootstrapCmd {
	case "", "none", copyModules, copyWebModules:
		return nil
	}
	return errors.New("unsupported worktree.bootstrap_cmd")
}

func loadBootstrap(ctx context.Context, main, commit string) (string, error) {
	const policy = ".vernier/policy.yaml"
	if commit == "" {
		var err error
		commit, err = gitOutput(ctx, main, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return "", err
		}
	}
	if !gitSHAPattern.MatchString(commit) {
		return "", errors.New("invalid policy commit")
	}
	entry, err := gitOutput(ctx, main, "ls-tree", commit, "--", policy)
	if err != nil || entry == "" {
		return "", err
	}
	if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
		return "", errors.New("expected regular policy file")
	}
	raw, err := gitRaw(ctx, main, "show", commit+":"+policy)
	if err != nil {
		return "", err
	}
	var cfg struct {
		Worktree WorktreePolicy `yaml:"worktree"`
		Other    map[string]any `yaml:",inline"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("invalid project policy")
	}
	if dec.Decode(new(any)) != io.EOF {
		return "", errors.New("expected one project policy")
	}
	return cfg.Worktree.BootstrapCmd, cfg.Worktree.Validate()
}

type bootstrap struct {
	profile string
	clean   func()
}

// Resolving a pinned policy is part of Git input validation. The caller
// bounds this step with its context and the normal per-Git-command limits.
type bootstrapPlan struct {
	main, repo, profile string
}

func resolveBootstrap(ctx context.Context, repo, commit string) (bootstrapPlan, error) {
	common, err := resolveRepoCommonGitDir(ctx, repo)
	if err != nil {
		return bootstrapPlan{}, err
	}
	main := filepath.Dir(common)
	profile, err := loadBootstrap(ctx, main, commit)
	if err != nil {
		return bootstrapPlan{}, fmt.Errorf("eval: bootstrap: %w", err)
	}
	return bootstrapPlan{main: main, repo: repo, profile: profile}, nil
}

// Dependency setup and the commands that consume it share one deadline.
func (plan bootstrapPlan) prepare(ctx context.Context, runner string, dirs ...string) (bootstrap, error) {
	b := bootstrap{profile: plan.profile, clean: func() {}}
	if b.profile == "" {
		if shouldSkipWebModules(ctx) {
			return b, nil
		}
		if len(dirs) == 1 {
			if ctx.Err() == nil {
				if noSharedNodeModulesSymlink() || (!allowSharedNodeModulesSymlink() && hasWebLockfile(dirs[0])) {
					return plan.prepareIsolatedWebModules(ctx, b, dirs[0])
				}
				b.clean = linkSharedWebNodeModules(plan.main, plan.repo, dirs[0])
			}
			return b, nil
		}
		if runner != "bun" {
			return b, nil
		}
		for _, dir := range append(dirs, plan.main) {
			rel := "web"
			if dir == plan.main {
				rel = "web/node_modules"
			}
			if _, err := os.Lstat(filepath.Join(dir, rel)); errors.Is(err, os.ErrNotExist) {
				return b, nil
			}
		}
		b.profile = copyWebModules
	}
	if b.profile == "none" {
		return b, nil
	}
	parent := "."
	if b.profile == copyWebModules {
		parent = "web"
	}
	var roots []*os.Root
	b.clean = sync.OnceFunc(func() {
		for _, r := range roots {
			_ = r.RemoveAll("node_modules")
			_ = r.Close()
		}
	})
	for _, dir := range dirs {
		root, err := copyDependencies(ctx, filepath.Join(plan.main, parent), filepath.Join(dir, parent))
		if err != nil {
			b.clean()
			return bootstrap{}, fmt.Errorf("eval: bootstrap %s: %w", b.profile, err)
		}
		roots = append(roots, root)
	}
	return b, nil
}

func lookupCP() string {
	if p, err := exec.LookPath("cp"); err == nil && p != "" {
		return p
	}
	return "/bin/cp"
}

func cpCopyFlags(goos string) string {
	switch goos {
	case "darwin":
		return "-cRP"
	case "linux":
		return "-a"
	default:
		return "-RP"
	}
}

func cpFallbackFlags(goos string) string {
	if goos == "darwin" {
		return "-RP"
	}
	return ""
}

func copyDependencies(ctx context.Context, src, dst string) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deps := filepath.Join(src, "node_modules")
	for _, dir := range []string{src, deps, dst} {
		if err := verifyNotSymlinkIfExists(dir, true); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return nil, err
	}
	if err = root.Mkdir("node_modules", 0700); err != nil {
		root.Close()
		return nil, err
	}
	target := filepath.Join(dst, "node_modules")
	err = runCopyDependencies(ctx, root, deps, target)
	if err == nil {
		err = checkCopiedLinks(ctx, target)
	}
	if err != nil {
		_ = root.RemoveAll("node_modules")
		root.Close()
		return nil, err
	}
	return root, nil
}

func runCopyDependencies(ctx context.Context, root *os.Root, deps, target string) error {
	cpBin := lookupCP()
	err := exec.CommandContext(ctx, cpBin, cpCopyFlags(runtime.GOOS), deps+"/.", target).Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	fallback := cpFallbackFlags(runtime.GOOS)
	if fallback == "" {
		return err
	}
	if rmErr := root.RemoveAll("node_modules"); rmErr != nil {
		return err
	}
	if mkErr := root.Mkdir("node_modules", 0700); mkErr != nil {
		return mkErr
	}
	err = exec.CommandContext(ctx, cpBin, fallback, deps+"/.", target).Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Keep relative package links inside the copy and drop links to the host.
func checkCopiedLinks(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if _, err := root.Stat(rel); err != nil {
			return os.Remove(path)
		}
		return nil
	})
}

func linkSharedWebNodeModules(mainRoot, repoRoot, worktreeDir string) func() {
	noop := func() {}
	dstWebDir := filepath.Join(worktreeDir, "web")
	webInfo, err := os.Lstat(dstWebDir)
	if err != nil || !webInfo.IsDir() || webInfo.Mode()&os.ModeSymlink != 0 {
		return noop
	}
	dstNodeModules := filepath.Join(dstWebDir, "node_modules")
	if _, err := os.Lstat(dstNodeModules); !errors.Is(err, os.ErrNotExist) {
		return noop
	}

	srcNodeModules := ""
	for _, candidateRoot := range []string{mainRoot, repoRoot} {
		if candidateRoot == "" {
			continue
		}
		candidate := filepath.Join(candidateRoot, "web", "node_modules")
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			srcNodeModules = candidate
			break
		}
	}
	if srcNodeModules == "" {
		return noop
	}
	if err := os.Symlink(srcNodeModules, dstNodeModules); err != nil {
		return noop
	}

	return sync.OnceFunc(func() {
		if target, err := os.Readlink(dstNodeModules); err == nil && target == srcNodeModules {
			_ = os.Remove(dstNodeModules)
		}
	})
}

func hasWebLockfile(worktreeDir string) bool {
	webDir := filepath.Join(worktreeDir, "web")
	for _, name := range []string{"bun.lock", "bun.lockb", "package-lock.json", "pnpm-lock.yaml", "yarn.lock"} {
		if info, err := os.Lstat(filepath.Join(webDir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// prepareIsolatedWebModules avoids creating a shared mutable symlink to web/node_modules
// in remote/multi-user mode by copying into the slot when web/node_modules exists.
func (plan bootstrapPlan) prepareIsolatedWebModules(ctx context.Context, b bootstrap, worktreeDir string) (bootstrap, error) {
	dstWebDir := filepath.Join(worktreeDir, "web")
	webInfo, err := os.Lstat(dstWebDir)
	if err != nil || !webInfo.IsDir() || webInfo.Mode()&os.ModeSymlink != 0 {
		return b, nil
	}
	if _, err := os.Lstat(filepath.Join(dstWebDir, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	srcWebDir := ""
	for _, candidateRoot := range []string{plan.main, plan.repo} {
		if candidateRoot == "" {
			continue
		}
		candidate := filepath.Join(candidateRoot, "web", "node_modules")
		if info, statErr := os.Lstat(candidate); statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			srcWebDir = filepath.Join(candidateRoot, "web")
			break
		}
	}
	if srcWebDir == "" {
		return b, nil
	}
	root, err := copyDependencies(ctx, srcWebDir, dstWebDir)
	if err != nil {
		return bootstrap{}, fmt.Errorf("eval: isolated web node_modules copy: %w", err)
	}
	b.clean = sync.OnceFunc(func() {
		_ = root.RemoveAll("node_modules")
		_ = root.Close()
	})
	return b, nil
}

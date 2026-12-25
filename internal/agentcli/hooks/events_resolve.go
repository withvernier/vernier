package hooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/hook"
	"vernier/internal/security"
)

type preToolRunResolution struct {
	client           deskclient.Client
	ownsClient       bool
	bound            *RunBinding
	state            deskclient.State
	taintByRun       map[int64]security.TaintState
	resolvedFromHint bool
	failClosed       bool
	unboundDir       string
	stateErr         error
	runErr           error
}

func (r *preToolRunResolution) close() {
	if r != nil && r.ownsClient {
		r.client.Close()
		r.ownsClient = false
	}
}

func resolveHookRunForPreTool(
	ctx context.Context,
	c deskclient.Client,
	workDir, taskFlag, partFlag, holderFlag string,
	runFlag int64,
	ev hook.HookEvent,
) preToolRunResolution {
	canReResolve := canReResolveHookClient(c)
	workResolveDir := nearestExistingDir(workDir)
	workRoot, workInGit := canonicalGitRoot(workResolveDir)

	var (
		bound      *RunBinding
		s          deskclient.State
		taintByRun map[int64]security.TaintState
		stateErr   error
		runErr     error
	)
	if isUnboundDefaultPortFallback(c, canReResolve, workResolveDir) {
		stateErr = missingLiveDeskError(workRoot, workResolveDir)
	} else {
		bound, s, taintByRun, stateErr, runErr = ResolveRunWithTaint(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
	}
	if stateErr == nil && runErr == nil {
		return preToolRunResolution{client: c, bound: bound, state: s, taintByRun: taintByRun}
	}
	if !canReResolve && (stateErr != nil || taskFlag != "" || runFlag > 0) {
		return preToolRunResolution{client: c, bound: bound, state: s, taintByRun: taintByRun, stateErr: stateErr, runErr: runErr}
	}

	resolvedFiles := workflow.ResolveHookEventFilePaths(workDir, ev.FilePaths)
	cdDirs, hasCd := workflow.ExtractHookCdDirs(workDir, ev.Command)
	hasCmd := strings.TrimSpace(ev.Command) != ""
	candidates := workflow.CollectHookHintDirs(workDir, resolvedFiles, cdDirs)

	return resolveHookRunFromCandidates(
		ctx, c, canReResolve, workRoot, workInGit,
		taskFlag, partFlag, holderFlag, runFlag,
		s, taintByRun, stateErr, runErr,
		candidates, resolvedFiles, hasCmd, cdDirs, hasCd,
	)
}

func resolveHookRunFromCandidates(
	ctx context.Context,
	c deskclient.Client,
	canReResolve bool,
	workRoot string,
	workInGit bool,
	taskFlag, partFlag, holderFlag string,
	runFlag int64,
	initialState deskclient.State,
	initialTaint map[int64]security.TaintState,
	initialStateErr, initialRunErr error,
	candidates, resolvedFiles []string,
	hasCmd bool,
	cdDirs []string,
	hasCd bool,
) preToolRunResolution {
	var (
		fallbackStateErr  error
		fallbackFailClose bool
		unboundRunErr     error
		unboundDir        string
		unboundState      deskclient.State
		unboundTaint      map[int64]security.TaintState
	)

	for _, candDir := range candidates {
		candResolveDir := nearestExistingDir(candDir)
		candRoot, candInGit := canonicalGitRoot(candResolveDir)
		differentRepo := candInGit && (!workInGit || !sameCleanPath(workRoot, candRoot))

		if (taskFlag != "" || runFlag > 0) && !differentRepo && initialStateErr == nil {
			continue
		}

		candClient, ownsCandClient, skip, err, failClose := selectCandidateHookClient(
			c, canReResolve, differentRepo, initialStateErr != nil, candResolveDir, candRoot, candInGit,
		)
		if skip {
			if err != nil {
				fallbackStateErr = err
				fallbackFailClose = fallbackFailClose || failClose
			}
			continue
		}

		cb, cs, ct, cStateErr, cRunErr := ResolveRunWithTaint(ctx, candClient, candDir, taskFlag, partFlag, holderFlag, runFlag)
		if cStateErr != nil {
			if ownsCandClient {
				candClient.Close()
			}
			if errors.Is(cStateErr, deskclient.ErrProjectIsolationMismatch) {
				return preToolRunResolution{client: c, failClosed: true, stateErr: cStateErr}
			}
			if !ownsCandClient {
				return preToolRunResolution{client: c, stateErr: cStateErr}
			}
			if IsBoundProjectWorktree(candResolveDir) {
				return preToolRunResolution{client: c, failClosed: true, stateErr: cStateErr}
			}
			if fallbackStateErr == nil {
				fallbackStateErr = cStateErr
			}
			continue
		}
		if cRunErr == nil && cb != nil && workflow.HookEventContainedInRoot(cb.Root, resolvedFiles, hasCmd, cdDirs, hasCd) {
			return preToolRunResolution{
				client:           candClient,
				ownsClient:       ownsCandClient,
				bound:            cb,
				state:            cs,
				taintByRun:       ct,
				resolvedFromHint: true,
			}
		}
		if ownsCandClient {
			candClient.Close()
			if initialStateErr != nil && cRunErr != nil && unboundRunErr == nil {
				unboundRunErr = cRunErr
				unboundDir = candDir
				unboundState = cs
				unboundTaint = ct
			}
		}
	}

	if fallbackStateErr != nil && fallbackFailClose {
		return preToolRunResolution{client: c, failClosed: true, stateErr: fallbackStateErr}
	}
	if initialStateErr != nil && unboundRunErr != nil {
		return preToolRunResolution{
			client:     c,
			state:      unboundState,
			taintByRun: unboundTaint,
			unboundDir: unboundDir,
			runErr:     unboundRunErr,
		}
	}
	if fallbackStateErr != nil && initialStateErr != nil {
		return preToolRunResolution{client: c, stateErr: fallbackStateErr}
	}
	return preToolRunResolution{
		client:     c,
		state:      initialState,
		taintByRun: initialTaint,
		stateErr:   initialStateErr,
		runErr:     initialRunErr,
	}
}

func selectCandidateHookClient(
	base deskclient.Client,
	canReResolve, differentRepo, initialFailed bool,
	candResolveDir, candRoot string,
	candInGit bool,
) (client deskclient.Client, owns, skip bool, err error, failClose bool) {
	needReResolve := canReResolve && (differentRepo || initialFailed)
	if !needReResolve {
		if initialFailed {
			return deskclient.Client{}, false, true, nil, false
		}
		return base, false, false, nil, false
	}
	if !candInGit && !hasDotVernierPort(candResolveDir) {
		return deskclient.Client{}, false, true, nil, false
	}
	if !hasCandidateLocalDeskTarget(candResolveDir) {
		if IsBoundProjectWorktree(candResolveDir) {
			return deskclient.Client{}, false, true, missingLiveDeskError(candRoot, candResolveDir), true
		}
		return deskclient.Client{}, false, true, nil, false
	}
	resolved, resolveErr := resolveHookClient(candResolveDir, base.Actor)
	if resolveErr != nil {
		bound := IsBoundProjectWorktree(candResolveDir)
		if bound || initialFailed {
			return deskclient.Client{}, false, true, resolveErr, bound
		}
		return deskclient.Client{}, false, true, nil, false
	}
	return resolved, true, false, nil, false
}

func canReResolveHookClient(c deskclient.Client) bool {
	if hasExplicitHookTargetPin() {
		return false
	}
	if c.ConfigErr != nil {
		// ErrorClient from failed local auto-discovery leaves Origin/BaseURL empty.
		return c.EffectiveOrigin() == "" && c.EffectiveBaseURL() == ""
	}
	if c.IsRemote() {
		return false
	}
	if c.AutoPort {
		return true
	}
	if c.HTTP != nil {
		if _, ok := c.HTTP.Transport.(hookRepoTransport); ok {
			return true
		}
	}
	if c.BaseURL == "" || c.ProjectID != "" {
		return false
	}
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		return false
	}
	port := ops.ResolveProjectPort(cwd, deskclient.DefaultPort, false)
	return port != deskclient.DefaultPort && c.EffectiveOrigin() == deskclient.LocalBaseURL(port)
}

func hasExplicitHookTargetPin() bool {
	if deskclient.HasExplicitPortFlag(os.Args[1:]) || hasExplicitHookTargetFlag(os.Args[1:]) {
		return true
	}
	if port, err := strconv.Atoi(strings.TrimSpace(os.Getenv("VRN_PORT"))); err == nil && deskclient.ValidPort(port) {
		return true
	}
	for _, key := range []string{"VRN_SERVER_URL", "VRN_PROFILE", "VRN_PROJECT", "VRN_REPO"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func hasExplicitHookTargetFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		for _, flag := range []string{"server", "profile", "project", "repo"} {
			if arg == "-"+flag || arg == "--"+flag ||
				strings.HasPrefix(arg, "-"+flag+"=") || strings.HasPrefix(arg, "--"+flag+"=") {
				return true
			}
		}
	}
	return false
}

func isUnboundDefaultPortFallback(c deskclient.Client, canReResolve bool, workResolveDir string) bool {
	if !canReResolve || c.ConfigErr != nil || c.IsRemote() {
		return false
	}
	if !c.AutoPort || c.EffectiveOrigin() != deskclient.LocalBaseURL(deskclient.DefaultPort) {
		return false
	}
	return !hasCandidateLocalDeskTarget(workResolveDir)
}

func missingLiveDeskError(repoRoot, dir string) error {
	target := strings.TrimSpace(repoRoot)
	if target == "" {
		target = strings.TrimSpace(dir)
	}
	if target == "" {
		return errors.New("живой vrn-desk не найден в runtime/ports")
	}
	return fmt.Errorf("живой vrn-desk для %s не найден в runtime/ports", target)
}

func canonicalGitRoot(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	return deskclient.CanonicalGitRepoRoot(dir)
}

func sameCleanPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func nearestExistingDir(path string) string {
	cur := strings.TrimSpace(path)
	if cur == "" {
		return ""
	}
	if abs, err := filepath.Abs(cur); err == nil {
		cur = abs
	}
	cur = filepath.Clean(cur)
	for {
		if info, err := os.Stat(cur); err == nil {
			if info.IsDir() {
				if resolved, err := filepath.EvalSymlinks(cur); err == nil {
					return resolved
				}
				return cur
			}
			cur = filepath.Dir(cur)
			continue
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func hasCandidateLocalDeskTarget(dir string) bool {
	existing := nearestExistingDir(dir)
	if existing == "" {
		return false
	}
	if root, ok := deskclient.CanonicalGitRepoRoot(existing); ok && hasLiveRuntimePortForRoot(root) {
		return true
	}
	return hasDotVernierPort(existing)
}

func hasLiveRuntimePortForRoot(root string) bool {
	if root == "" {
		return false
	}
	hash := deskclient.RepoRootHash(root)
	for _, rec := range deskclient.LiveRuntimePorts() {
		if strings.EqualFold(rec.RepoHash, hash) {
			return true
		}
		for _, repo := range rec.Repos {
			if strings.EqualFold(repo.RepoHash, hash) {
				return true
			}
		}
	}
	return false
}

func hasDotVernierPort(dir string) bool {
	start := nearestExistingDir(dir)
	if start == "" {
		return false
	}
	commonRoot, inGit := deskclient.CanonicalGitRepoRoot(start)
	if !inGit {
		return isValidPortFile(filepath.Join(start, ".vernier", "port"))
	}
	cur := start
	for {
		if isValidPortFile(filepath.Join(cur, ".vernier", "port")) {
			return true
		}
		if sameCleanPath(cur, commonRoot) {
			break
		}
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if commonRoot != "" && !sameCleanPath(commonRoot, cur) {
		return isValidPortFile(filepath.Join(commonRoot, ".vernier", "port"))
	}
	return false
}

func isValidPortFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return err == nil && deskclient.ValidPort(port)
}

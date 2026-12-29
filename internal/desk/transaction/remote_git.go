package transaction

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	gitmerge "vernier/internal/gitcheck/merge"
	"vernier/internal/runtimeconfig"
)

const (
	remoteRunRefPrefix      = "refs/vernier/runs/"
	remoteGitFetchTimeout   = 30 * time.Second
	remoteStartFetchBudget  = 30 * time.Second
	maxRemoteGitStderrBytes = 2048
)

var (
	remoteRepoFFMu    sync.Mutex
	remoteRepoFFLocks = map[string]*sync.Mutex{}
)

type limitedStderrBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedStderrBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedStderrBuffer) CleanString() string {
	return strings.Join(strings.Fields(b.buf.String()), " ")
}

func repoFFLock(repoPath string) *sync.Mutex {
	key := filepath.Clean(repoPath)
	if resolved, err := filepath.EvalSymlinks(key); err == nil {
		key = filepath.Clean(resolved)
	}
	remoteRepoFFMu.Lock()
	defer remoteRepoFFMu.Unlock()
	mu, ok := remoteRepoFFLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		remoteRepoFFLocks[key] = mu
	}
	return mu
}

func isRemoteStartCommand(c Command) bool {
	return strings.EqualFold(strings.TrimSpace(c.Source), "remote")
}

func commandRemoteRef(c Command) string {
	target := strings.TrimSpace(c.Target)
	if strings.HasPrefix(target, remoteRunRefPrefix) {
		return target
	}
	if strings.EqualFold(strings.TrimSpace(c.Source), "remote") {
		return target
	}
	return ""
}

func isRemoteSubmitCommand(c Command) bool {
	return strings.HasPrefix(strings.TrimSpace(c.Target), remoteRunRefPrefix) ||
		strings.EqualFold(strings.TrimSpace(c.Source), "remote")
}

func validateRemoteRunRef(runID int64, ref string) error {
	ref = strings.TrimSpace(ref)
	if runID <= 0 {
		return errors.New("некорректный идентификатор запуска для remote_ref")
	}
	want := fmt.Sprintf("%s%d", remoteRunRefPrefix, runID)
	if ref != want {
		return fmt.Errorf("некорректный remote_ref %q: ожидается %s", ref, want)
	}
	return nil
}

func effectiveRemoteGitConfig() runtimeconfig.Git {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Git
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{}); err == nil && snap != nil {
		return snap.Config.Git
	}
	return runtimeconfig.Git{}
}

func readOnlyRemoteGitEnv() []string {
	return append(runtime.RunnerGitEnv(), "GIT_ALLOW_PROTOCOL=")
}

func configuredGitRemote(ctx context.Context, repoPath string) string {
	if strings.TrimSpace(repoPath) == "" {
		return ""
	}
	remote := strings.TrimSpace(effectiveRemoteGitConfig().Remote)
	if remote == "" {
		remote = "origin"
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"config", "--get", "remote."+remote+".url",
	)
	cmd.Env = runtime.RunnerGitEnv()
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return ""
	}
	return remote
}

func fetchServerRefFromRemote(ctx context.Context, repoPath, refspec string) error {
	if strings.TrimSpace(refspec) == "" {
		return errors.New("не задан refspec для git fetch")
	}
	remote := configuredGitRemote(ctx, repoPath)
	if remote == "" {
		return errors.New("удалённый репозиторий не настроен")
	}
	fetchCtx, cancel := context.WithTimeout(ctx, remoteGitFetchTimeout)
	defer cancel()
	stderr := &limitedStderrBuffer{limit: maxRemoteGitStderrBytes}
	cmd := exec.CommandContext(fetchCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"fetch", "--no-tags", "--", remote, refspec,
	)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.CleanString()
		slog.WarnContext(ctx, "remote git fetch failed",
			"repo", repoPath,
			"remote", remote,
			"refspec", refspec,
			"err", err,
			"stderr", msg,
		)
		if msg != "" {
			return fmt.Errorf("git fetch %s %s: %w: %s", remote, refspec, err, msg)
		}
		return fmt.Errorf("git fetch %s %s: %w", remote, refspec, err)
	}
	return nil
}

func revParseServerRefCommit(ctx context.Context, repoPath, ref string) (string, error) {
	if strings.TrimSpace(repoPath) == "" || strings.TrimSpace(ref) == "" {
		return "", errors.New("не задан репозиторий или ссылка Git")
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", "--verify", "--quiet", ref+"^{commit}",
	)
	cmd.Env = readOnlyRemoteGitEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ссылка %s не найдена в серверном Git", ref)
	}
	sha := strings.TrimSpace(string(out))
	if !GitSHAPattern.MatchString(sha) {
		return "", fmt.Errorf("ссылка %s не указывает на корректный коммит", ref)
	}
	return sha, nil
}

func resolveServerRefCommit(ctx context.Context, repoPath, ref string) (string, error) {
	sha, err := revParseServerRefCommit(ctx, repoPath, ref)
	if err == nil {
		return sha, nil
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", err
	}
	if fetchErr := fetchServerRefFromRemote(ctx, repoPath, "+"+ref+":"+ref); fetchErr != nil {
		return "", fmt.Errorf("%w (%w)", err, fetchErr)
	}
	if fetched, retryErr := revParseServerRefCommit(ctx, repoPath, ref); retryErr == nil {
		return fetched, nil
	}
	return "", err
}

func serverRepoBranchFetchMode(ctx context.Context, repoPath, branch string) (bare bool, directAllowed bool) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	env := readOnlyRemoteGitEnv()
	bareCmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", "--is-bare-repository",
	)
	bareCmd.Env = env
	if out, err := bareCmd.Output(); err == nil && strings.TrimSpace(string(out)) == "true" {
		return true, true
	}
	headCmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"symbolic-ref", "--short", "HEAD",
	)
	headCmd.Env = env
	if out, err := headCmd.Output(); err == nil && strings.TrimSpace(string(out)) == branch {
		return false, false
	}
	return false, true
}

func ffRemoteBranchIfClean(ctx context.Context, repoPath, branch string) {
	mu := repoFFLock(repoPath)
	mu.Lock()
	defer mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	headCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "symbolic-ref", "--short", "HEAD")
	headCmd.Env = env
	if out, err := headCmd.Output(); err != nil || strings.TrimSpace(string(out)) != branch {
		return
	}
	statusCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "status", "--porcelain")
	statusCmd.Env = env
	if out, err := statusCmd.Output(); err != nil || strings.TrimSpace(string(out)) != "" {
		return
	}
	mergeCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"merge", "--ff-only", "--no-edit", "--no-stat", "FETCH_HEAD")
	mergeCmd.Env = env
	_ = mergeCmd.Run()
}

func fetchRemoteStartCommit(ctx context.Context, r gitcheck.Repository, c Command) {
	fetchCtx, cancel := context.WithTimeout(ctx, remoteStartFetchBudget)
	defer cancel()

	if remoteRef := commandRemoteRef(c); remoteRef != "" {
		if fetchServerRefFromRemote(fetchCtx, r.Path, "+"+remoteRef+":"+remoteRef) == nil && r.CheckCommit(fetchCtx, c.SHA) == nil {
			return
		}
	}
	if fetchCtx.Err() != nil {
		return
	}
	if branch := strings.TrimSpace(r.Branch); branch != "" {
		bare, directAllowed := serverRepoBranchFetchMode(fetchCtx, r.Path, branch)
		branchFetched := false
		if directAllowed {
			if err := fetchServerRefFromRemote(fetchCtx, r.Path, "refs/heads/"+branch+":refs/heads/"+branch); err == nil {
				branchFetched = true
				if r.CheckCommit(fetchCtx, c.SHA) == nil {
					return
				}
			}
		}
		if !branchFetched && fetchCtx.Err() == nil {
			if fetchServerRefFromRemote(fetchCtx, r.Path, branch) == nil {
				if !bare {
					ffRemoteBranchIfClean(fetchCtx, r.Path, branch)
				}
				if r.CheckCommit(fetchCtx, c.SHA) == nil {
					return
				}
			}
		}
	}
	for _, refspec := range []string{strings.TrimSpace(c.Branch), c.SHA} {
		if fetchCtx.Err() != nil {
			return
		}
		if refspec == "" || refspec == strings.TrimSpace(r.Branch) {
			continue
		}
		if refspec == c.SHA && !GitSHAPattern.MatchString(c.SHA) {
			continue
		}
		if fetchServerRefFromRemote(fetchCtx, r.Path, refspec) == nil && r.CheckCommit(fetchCtx, c.SHA) == nil {
			return
		}
	}
}

func verifyRemoteStartCommit(ctx context.Context, r gitcheck.Repository, c Command) (string, error) {
	if strings.TrimSpace(c.Root) == "" || strings.TrimSpace(c.Branch) == "" || strings.TrimSpace(c.Branch) == r.Branch {
		return "", errors.New("нужна рабочая ветка и каталог запуска")
	}
	if err := r.CheckCommit(ctx, c.SHA); err != nil {
		fetchRemoteStartCommit(ctx, r, c)
		if retryErr := r.CheckCommit(ctx, c.SHA); retryErr != nil {
			return "", retryErr
		}
	}
	return c.SHA, nil
}

func verifyRemoteRunSubmitCommit(ctx context.Context, r gitcheck.Repository, b runScope, runID int64, part, sha, remoteRef string) (string, error) {
	if err := validateRemoteRunRef(runID, remoteRef); err != nil {
		return "", problem(part + ": " + err.Error())
	}
	refSHA, err := resolveServerRefCommit(ctx, r.Path, remoteRef)
	if err != nil {
		return "", problem(part + ": " + err.Error() + ". Выполните git push в " + remoteRef + ".")
	}
	if refSHA != sha && fetchServerRefFromRemote(ctx, r.Path, "+"+remoteRef+":"+remoteRef) == nil {
		if refreshed, retryErr := revParseServerRefCommit(ctx, r.Path, remoteRef); retryErr == nil {
			refSHA = refreshed
		}
	}
	if refSHA != sha {
		return "", problem(part + ": SHA в " + remoteRef + " не совпадает с переданным -sha.")
	}
	if err := r.CheckCommit(ctx, sha); err != nil {
		return "", problem(part + ": " + err.Error())
	}
	if !r.Contains(ctx, b.base, sha) {
		return "", problem(part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	return refSHA, nil
}

func remoteCandidateStillCurrent(ctx context.Context, r gitcheck.Repository, d gitcheck.Divergence, sha, remoteRef string) bool {
	if d.Target != r.Branch || d.BranchSHA != sha || d.TargetSHA == "" {
		return false
	}
	target, err := r.Head(ctx, r.Branch)
	if err != nil || target != d.TargetSHA {
		return false
	}
	if remoteRef != "" {
		refSHA, err := resolveServerRefCommit(ctx, r.Path, remoteRef)
		return err == nil && refSHA == sha
	}
	return r.CheckCommit(ctx, sha) == nil
}

func isRemoteBranchTipMismatchErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, stale) || errors.Is(err, gitmerge.ErrBranchHeadsChanged)
}

func remoteCandidateInput(ctx context.Context, c Command, r gitcheck.Repository, submitting bool) merge.Candidate {
	cand := candidateFromCommand(c)
	if !submitting {
		if targetHead, err := r.Head(ctx, r.Branch); err == nil && targetHead == c.SHA {
			cand.Branch = r.Branch
		}
	}
	return cand
}

func preflightCandidateForCommand(
	ctx context.Context,
	q *dbgen.Queries,
	c Command,
	r gitcheck.Repository,
	scope []string,
	submitting, isRemote bool,
	remoteRef string,
) (gitcheck.Divergence, string, error) {
	if !isRemote {
		return preflightCandidate(ctx, q, c, r, scope, submitting)
	}
	parts, err := merge.LoadPendingParts(ctx, q, r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return gitcheck.Divergence{}, "", err
	}
	digest := merge.PendingPartsDigest(parts)
	d, err := merge.EvaluateCandidate(ctx, remoteCandidateInput(ctx, c, r, submitting), r, scope, parts, submitting)
	if isRemoteBranchTipMismatchErr(err) && remoteCandidateStillCurrent(ctx, r, d, c.SHA, remoteRef) {
		return d, digest, nil
	}
	return d, digest, err
}

func checkCandidateForCommand(w Work, c Command, r gitcheck.Repository, scope []string, submitting, isRemote bool, remoteRef string) error {
	if !isRemote {
		return w.checkCandidate(c, r, scope, submitting)
	}
	parts, err := merge.LoadPendingParts(w.Context, dbgen.New(w.Tx), r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return err
	}
	if pf := ActionPreflightFromContext(w.Context); pf.matchesCandidate(c, r.Key, scope, submitting) {
		if pf.candDigest == merge.PendingPartsDigest(parts) {
			if pf.candErr != nil {
				return pf.candErr
			}
			if !remoteCandidateStillCurrent(w.Context, r, pf.candDiv, c.SHA, remoteRef) {
				return stale
			}
			return nil
		}
	}
	d, err := merge.EvaluateCandidate(w.Context, remoteCandidateInput(w.Context, c, r, submitting), r, scope, parts, submitting)
	if isRemoteBranchTipMismatchErr(err) && remoteCandidateStillCurrent(w.Context, r, d, c.SHA, remoteRef) {
		return nil
	}
	return err
}

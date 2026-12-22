// Package prpublish implements remote PR host detection, branch pushing,
// remote merge checking, PR preview building, AEAD secret sealing, and GitHub/GitLab/Gitea/Bitbucket provider APIs.
package prpublish

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"unicode/utf8"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/gitcheck/merge"
	"vernier/internal/runtimeconfig"
)

type PRProvider string

const (
	PRProviderGitLab    PRProvider = "gitlab"
	PRProviderBitbucket PRProvider = "bitbucket"
	PRProviderGitHub    PRProvider = "github"
	PRProviderGitea     PRProvider = "gitea"
	ProviderGitea                  = PRProviderGitea
	PRProviderUnknown   PRProvider = "unknown"

	defaultPRRemoteName   = "origin"
	prURLDescriptionLimit = 4000
	prMaxPreviewCommits   = 100
)

// PRRemoteInfo holds normalized metadata parsed from a Git remote URL.
type PRRemoteInfo struct {
	Provider   PRProvider `json:"provider"`
	RemoteName string     `json:"remote_name"`
	RemoteURL  string     `json:"remote_url"`
	Scheme     string     `json:"scheme,omitempty"`
	Host       string     `json:"host,omitempty"`
	Project    string     `json:"project,omitempty"`
	Repo       string     `json:"repo,omitempty"`
	RepoPath   string     `json:"repo_path,omitempty"`
}

// PRPreviewCommit represents one commit included in a PR preview.
type PRPreviewCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// PRPreviewCheck represents one verification check included in a PR preview.
type PRPreviewCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
}

// PRPreviewData contains the clean PR package prepared for operator review.
type PRPreviewData struct {
	Remote      PRRemoteInfo      `json:"remote"`
	Source      string            `json:"source"`
	Target      string            `json:"target"`
	HeadSHA     string            `json:"head_sha"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	CreatePRURL string            `json:"create_pr_url"`
	Ahead       int               `json:"ahead"`
	Behind      int               `json:"behind"`
	Commits     []PRPreviewCommit `json:"commits"`
	Files       []string          `json:"files"`
	DiffStat    string            `json:"diff_stat"`
	Checks      []PRPreviewCheck  `json:"checks"`
}

// PushBranchOptions configures safety rules and optional scoped HTTPS auth for PushBranch.
type PushBranchOptions struct {
	Mode           string
	TargetBranch   string
	ScopedToken    string
	ScopedUsername string
}

// RemoteMergeStatus describes whether a pushed commit has been merged remotely.
type RemoteMergeStatus struct {
	Merged          bool   `json:"merged"`
	Method          string `json:"method,omitempty"`
	RemoteTargetSHA string `json:"remote_target_sha,omitempty"`
}

var (
	prJiraKeyRe       = regexp.MustCompile(`(?i)\b([A-Z][A-Z0-9]{1,15}-[0-9]+)\b`)
	prLeadingCTXRe    = regexp.MustCompile(`(?i)^\s*ctx\s*:\s*`)
	prVRNPrefixRe     = regexp.MustCompile(`(?i)^\s*(?:\[?vrn-\d+\]?|\(vrn-\d+\))\s*[:\-]?\s*`)
	prVRNInlineRe     = regexp.MustCompile(`(?i)\bvrn-\d+\b`)
	prBranchLeadRe    = regexp.MustCompile(`(?i)^(?:feat|feature|fix|bugfix|hotfix|chore|refactor|docs|test|ci|build|perf|release|task)/`)
	prBranchVRNSlugRe = regexp.MustCompile(`(?i)^vrn-\d+(?:-r\d+)?[-_]?`)
	prNoiseLineRe     = regexp.MustCompile(`(?i)\b(?:vernier|vrn-desk|vrn-agent|vrn\s+agent)\b|generated\s+with|co-authored-by:.*(?:claude|codex|copilot|gemini|vernier|assistant|bot)`)
	prRemoteNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	prSCPRemoteRe     = regexp.MustCompile(`^(?:[^@/\s]+@)?([^:/\s]+):(.+)$`)
)

// IsProtectedBranch reports whether branch is a protected target branch that must never be pushed.
func IsProtectedBranch(branch string) bool {
	norm := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(branch)), "refs/heads/")
	return norm == "main" || norm == "master" || norm == "develop"
}

func validateRemoteName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return defaultPRRemoteName, nil
	}
	if !prRemoteNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid git remote name %q", name)
	}
	return name, nil
}

// DetectPRRemote reads the configured URL for remoteName and classifies the PR hosting provider.
func DetectPRRemote(ctx context.Context, repo gitcmd.Repo, remoteName string) (PRRemoteInfo, error) {
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return PRRemoteInfo{}, err
	}
	return detectPRRemoteWithProfile(ctx, repo, remoteName, cfg.Integrations)
}

func detectPRRemoteWithProfile(ctx context.Context, repo gitcmd.Repo, remoteName string, cfg runtimeconfig.Integrations) (PRRemoteInfo, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return PRRemoteInfo{}, err
	}
	rawURL, err := repo.Run(ctx, "remote", "get-url", remote)
	if err != nil {
		return PRRemoteInfo{Provider: PRProviderUnknown, RemoteName: remote}, gitcmd.OpError{Operation: "failed to read git remote URL", Cause: err}
	}
	return parsePRPublishRemote(remote, rawURL, cfg), nil
}

// ParsePRRemoteURL parses an SSH, SCP-like, or HTTP(S) Git remote URL and detects the provider.
func ParsePRRemoteURL(remoteName, rawURL string) PRRemoteInfo {
	return parsePRPublishRemote(remoteName, rawURL, runtimeconfig.Integrations{})
}

func parsePRPublishRemote(remoteName, rawURL string, cfg runtimeconfig.Integrations) PRRemoteInfo {
	if remoteName = strings.TrimSpace(remoteName); remoteName == "" {
		remoteName = defaultPRRemoteName
	}
	trimmed := strings.TrimSpace(rawURL)
	info := PRRemoteInfo{Provider: PRProviderUnknown, RemoteName: remoteName, RemoteURL: trimmed}
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../") || strings.HasPrefix(trimmed, "file://") {
		return info
	}
	scheme, host, port, rawPath, cleanURL, ok := parseGitRemoteLocation(trimmed)
	if !ok || host == "" || rawPath == "" {
		return info
	}
	info.RemoteURL, info.Scheme = cleanURL, scheme
	info.Host = prRemoteAuthority(scheme, host, port)
	if scheme == "ssh" {
		info.Scheme = "https"
	}
	provider, _ := resolveConfiguredPRHost(cfg, info.Host, host, port, rawPath, "")
	if provider != PRProviderUnknown {
		ns, repo, err := parseProviderRepoPath(provider, rawPath)
		if err == nil {
			info.Provider, info.Project, info.Repo, info.RepoPath = provider, ns, repo, ns+"/"+repo
		}
	}
	return info
}

func parseGitRemoteLocation(raw string) (scheme, host, port, path, cleanURL string, ok bool) {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", "", "", "", "", false
		}
		sch := strings.ToLower(u.Scheme)
		if sch != "https" && sch != "http" && sch != "ssh" && sch != "git" {
			return "", "", "", "", "", false
		}
		if sch == "git" {
			sch = "ssh"
		}
		clean := *u
		clean.User = nil
		return sch, u.Hostname(), u.Port(), u.Path, clean.String(), true
	}
	if m := prSCPRemoteRe.FindStringSubmatch(raw); len(m) == 3 {
		return "ssh", m[1], "", m[2], raw, true
	}
	return "", "", "", "", "", false
}

func splitNonEmptyPath(p string) []string {
	var out []string
	for seg := range strings.SplitSeq(p, "/") {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

// BuildCreatePRURL constructs a provider-specific browser URL to open a pre-filled PR/MR form.
func BuildCreatePRURL(remote PRRemoteInfo, source, target, title, description string) string {
	source, target = strings.TrimSpace(source), strings.TrimSpace(target)
	if source == "" || target == "" || strings.TrimSpace(remote.Host) == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(remote.Scheme))
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	title = strings.TrimSpace(title)
	desc := truncateUTF8(strings.TrimSpace(description), prURLDescriptionLimit)

	switch remote.Provider {
	case PRProviderGitLab:
		if repoPath := escapeSlashSegments(remote.RepoPath, url.PathEscape); repoPath != "" {
			return fmt.Sprintf("%s://%s/%s/-/merge_requests/new?merge_request[source_branch]=%s&merge_request[target_branch]=%s&merge_request[title]=%s&merge_request[description]=%s",
				scheme, remote.Host, repoPath, url.QueryEscape(source), url.QueryEscape(target), url.QueryEscape(title), url.QueryEscape(desc))
		}
	case PRProviderBitbucket:
		if remote.Project != "" && remote.Repo != "" {
			return fmt.Sprintf("%s://%s/projects/%s/repos/%s/pull-requests?create&sourceBranch=%s&targetBranch=%s",
				scheme, remote.Host, url.PathEscape(remote.Project), url.PathEscape(remote.Repo),
				escapeSlashSegments("refs/heads/"+source, url.QueryEscape), escapeSlashSegments("refs/heads/"+target, url.QueryEscape))
		}
	case PRProviderGitHub:
		if remote.Project != "" && remote.Repo != "" {
			return fmt.Sprintf("%s://%s/%s/%s/compare/%s...%s?expand=1&title=%s&body=%s",
				scheme, remote.Host, url.PathEscape(remote.Project), url.PathEscape(remote.Repo),
				escapeSlashSegments(target, url.PathEscape), escapeSlashSegments(source, url.PathEscape),
				url.QueryEscape(title), url.QueryEscape(desc))
		}
	case PRProviderGitea:
		if remote.Project != "" && remote.Repo != "" {
			return fmt.Sprintf("%s://%s/%s/%s/compare/%s...%s",
				scheme, remote.Host, url.PathEscape(remote.Project), url.PathEscape(remote.Repo),
				escapeSlashSegments(target, url.PathEscape), escapeSlashSegments(source, url.PathEscape))
		}
	}
	return ""
}

func escapeSlashSegments(raw string, esc func(string) string) string {
	segs := splitNonEmptyPath(raw)
	for i, seg := range segs {
		segs[i] = esc(seg)
	}
	return strings.Join(segs, "/")
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	out := s[:maxBytes]
	for len(out) > 0 && !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}

func gitOperatorRemoteCommand(r gitcmd.Repo, ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Path, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}
	for _, key := range []string{"USER", "SSH_AUTH_SOCK", "SSH_AGENT_PID", "GIT_SSH", "GIT_SSH_COMMAND", "KRB5CCNAME"} {
		if val := os.Getenv(key); val != "" {
			env = append(env, key+"="+val)
		}
	}
	cmd.Env = env
	return cmd
}

// PushBranch pushes a non-protected local feature branch to remote without --force.
func PushBranch(ctx context.Context, repo gitcmd.Repo, remoteName, source string, opts PushBranchOptions) (string, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	source = strings.TrimSpace(source)
	if err := repo.ValidateLocalBranch(ctx, source); err != nil {
		return "", err
	}
	if IsProtectedBranch(source) {
		return "", fmt.Errorf("refusing to push protected branch %q", source)
	}
	if targetBranch := strings.TrimSpace(opts.TargetBranch); targetBranch != "" && source == targetBranch {
		return "", fmt.Errorf("refusing to push target branch %q", source)
	}
	if repo.Branch != "" && source == repo.Branch && strings.TrimSpace(opts.Mode) != "branch" {
		return "", fmt.Errorf("refusing to push repository target branch %q without branch mode", source)
	}
	headSHA, err := repo.Head(ctx, source)
	if err != nil {
		return "", err
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return "", err
	}
	opCtx, cancel := context.WithTimeout(ctx, cfg.Integrations.GitRemoteTimeout)
	defer cancel()
	refspec := "refs/heads/" + source + ":refs/heads/" + source
	cmd, cleanup, err := buildGitRemoteCommand(repo, opCtx, gitRemoteAuth{
		token:    opts.ScopedToken,
		username: opts.ScopedUsername,
	}, "push", "-u", remote, refspec)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if _, err := gitcmd.CommandOutput(opCtx, cmd); err != nil {
		return "", gitcmd.OpError{Operation: "failed to push branch to remote", Cause: scrubSecretError(err, opts.ScopedToken)}
	}
	return headSHA, nil
}

// FetchOrigin updates remote-tracking refs from the configured remote.
func FetchOrigin(ctx context.Context, repo gitcmd.Repo, remoteName string) error {
	return FetchOriginWithOptions(ctx, repo, remoteName, FetchOriginOptions{})
}

// FetchOriginWithOptions updates remote-tracking refs using optional scoped HTTPS authentication.
func FetchOriginWithOptions(ctx context.Context, repo gitcmd.Repo, remoteName string, opts FetchOriginOptions) error {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return err
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithTimeout(ctx, cfg.Integrations.GitRemoteTimeout)
	defer cancel()
	cmd, cleanup, err := buildGitRemoteCommand(repo, opCtx, gitRemoteAuth{
		token:    opts.ScopedToken,
		username: opts.ScopedUsername,
	}, "fetch", "--prune", remote)
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := gitcmd.CommandOutput(opCtx, cmd); err != nil {
		return gitcmd.OpError{Operation: "failed to fetch remote refs", Cause: scrubSecretError(err, opts.ScopedToken)}
	}
	return nil
}

// CheckRemoteMerged checks whether sha is included in refs/remotes/<remote>/<target>
// via commit ancestry, git cherry, or patch-id matching (including squash merges).
func CheckRemoteMerged(ctx context.Context, repo gitcmd.Repo, remoteName, target, sha string) (RemoteMergeStatus, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return RemoteMergeStatus{}, err
	}
	target, sha = strings.TrimSpace(target), strings.TrimSpace(sha)
	remoteTargetSHA, err := resolveRemoteTargetSHA(repo, ctx, remote, target)
	if err != nil {
		return RemoteMergeStatus{}, err
	}
	if err := repo.CheckCommit(ctx, sha); err != nil {
		return RemoteMergeStatus{}, err
	}
	status := RemoteMergeStatus{RemoteTargetSHA: remoteTargetSHA}
	if _, err := repo.Run(ctx, "merge-base", "--is-ancestor", sha, remoteTargetSHA); err == nil {
		return RemoteMergeStatus{Merged: true, Method: "ancestor", RemoteTargetSHA: remoteTargetSHA}, nil
	}
	if cherryOut, err := repo.Run(ctx, "cherry", remoteTargetSHA, sha); err == nil && allCherryLinesMerged(cherryOut) {
		return RemoteMergeStatus{Merged: true, Method: "cherry", RemoteTargetSHA: remoteTargetSHA}, nil
	}
	if (merge.Engine{Repo: repo}).FindPatchMatch(ctx, sha, remoteTargetSHA, 100) != nil || checkSquashPatchMatch(repo, ctx, sha, remoteTargetSHA) || checkBranchSquashMerged(repo, ctx, sha, remoteTargetSHA) {
		return RemoteMergeStatus{Merged: true, Method: "patch_id", RemoteTargetSHA: remoteTargetSHA}, nil
	}
	return status, nil
}

func allCherryLinesMerged(out string) bool {
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			return false
		}
		count++
	}
	return count > 0
}

func checkSquashPatchMatch(r gitcmd.Repo, ctx context.Context, sourceSHA, remoteTargetSHA string) bool {
	base, err := r.MergeBase(ctx, remoteTargetSHA, sourceSHA)
	if err != nil || base == "" || base == sourceSHA {
		return false
	}
	patchID := []string{"patch-id", "--stable"}
	squashOut, err := r.Pipe(ctx, []string{"diff", "--binary", "--no-ext-diff", "--no-color", "--no-renames", base, sourceSHA, "--"}, patchID)
	fields := strings.Fields(squashOut)
	if err != nil || len(fields) == 0 || !gitcmd.SHAPattern.MatchString(fields[0]) {
		return false
	}
	logOut, err := r.Pipe(ctx, []string{"log", "-p", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--max-count=50", base + ".." + remoteTargetSHA, "--"}, patchID)
	if err != nil || logOut == "" {
		return false
	}
	for line := range strings.SplitSeq(logOut, "\n") {
		if parts := strings.Fields(line); len(parts) >= 2 && parts[0] == fields[0] {
			return true
		}
	}
	return false
}

package gitcheck

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// PRProvider identifies the Git hosting provider detected from a remote URL.
type PRProvider string

const (
	PRProviderGitLab    PRProvider = "gitlab"
	PRProviderBitbucket PRProvider = "bitbucket"
	PRProviderGitHub    PRProvider = "github"
	PRProviderUnknown   PRProvider = "unknown"

	defaultPRRemoteName   = "origin"
	prRemoteOpTimeout     = 60 * time.Second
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

// PushBranchOptions configures safety rules for PushBranch.
type PushBranchOptions struct {
	Mode         string
	TargetBranch string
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
func DetectPRRemote(ctx context.Context, repo Repository, remoteName string) (PRRemoteInfo, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return PRRemoteInfo{}, err
	}
	rawURL, err := repo.git(ctx, "remote", "get-url", remote)
	if err != nil {
		return PRRemoteInfo{Provider: PRProviderUnknown, RemoteName: remote}, gitOperationError{"failed to read git remote URL", err}
	}
	return ParsePRRemoteURL(remote, rawURL), nil
}

// ParsePRRemoteURL parses an SSH, SCP-like, or HTTP(S) Git remote URL and detects the provider.
func ParsePRRemoteURL(remoteName, rawURL string) PRRemoteInfo {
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
	segments := splitNonEmptyPath(strings.TrimSuffix(strings.Trim(rawPath, "/"), ".git"))
	if len(segments) < 2 {
		info.Host = host
		return info
	}
	webHost := host
	if port != "" && scheme != "ssh" && !((scheme == "https" && port == "443") || (scheme == "http" && port == "80")) {
		webHost = host + ":" + port
	}
	info.Host = webHost
	if scheme == "ssh" {
		info.Scheme = "https"
	}
	classifyPRProvider(&info, strings.ToLower(host), port, segments)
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

func classifyPRProvider(info *PRRemoteInfo, hostLower, port string, segs []string) {
	switch {
	case strings.EqualFold(segs[0], "scm") && len(segs) >= 3:
		info.Provider, info.Project, info.Repo, info.RepoPath = PRProviderBitbucket, segs[1], segs[2], segs[1]+"/"+segs[2]
	case len(segs) >= 4 && strings.EqualFold(segs[0], "projects") && strings.EqualFold(segs[2], "repos"):
		info.Provider, info.Project, info.Repo, info.RepoPath = PRProviderBitbucket, segs[1], segs[3], segs[1]+"/"+segs[3]
	case hostLower == "github.com" || strings.HasSuffix(hostLower, ".github.com") || strings.Contains(hostLower, "github"):
		info.Provider, info.Project, info.Repo, info.RepoPath = PRProviderGitHub, segs[0], segs[1], segs[0]+"/"+segs[1]
	case strings.Contains(hostLower, "bitbucket") || strings.Contains(hostLower, "stash") || port == "7999":
		info.Provider, info.Project, info.Repo, info.RepoPath = PRProviderBitbucket, segs[0], segs[1], segs[0]+"/"+segs[1]
	case hostLower == "gitlab.com" || strings.HasSuffix(hostLower, ".gitlab.com") || strings.Contains(hostLower, "gitlab"):
		info.Provider, info.Repo = PRProviderGitLab, segs[len(segs)-1]
		info.Project, info.RepoPath = strings.Join(segs[:len(segs)-1], "/"), strings.Join(segs, "/")
	}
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

func (r Repository) gitOperatorRemoteCommand(ctx context.Context, args ...string) *exec.Cmd {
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
func PushBranch(ctx context.Context, repo Repository, remoteName, source string, opts PushBranchOptions) (string, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	source = strings.TrimSpace(source)
	if err := repo.validateLocalBranch(ctx, source); err != nil {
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
	opCtx, cancel := context.WithTimeout(ctx, prRemoteOpTimeout)
	defer cancel()
	refspec := "refs/heads/" + source + ":refs/heads/" + source
	if _, err := gitCommandOutput(opCtx, repo.gitOperatorRemoteCommand(opCtx, "push", "-u", remote, refspec)); err != nil {
		return "", gitOperationError{"failed to push branch to remote", err}
	}
	return headSHA, nil
}

// FetchOrigin updates remote-tracking refs from the configured remote.
func FetchOrigin(ctx context.Context, repo Repository, remoteName string) error {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithTimeout(ctx, prRemoteOpTimeout)
	defer cancel()
	if _, err := gitCommandOutput(opCtx, repo.gitOperatorRemoteCommand(opCtx, "fetch", "--prune", remote)); err != nil {
		return gitOperationError{"failed to fetch remote refs", err}
	}
	return nil
}

// CheckRemoteMerged checks whether sha is included in refs/remotes/<remote>/<target>
// via commit ancestry, git cherry, or patch-id matching (including squash merges).
func CheckRemoteMerged(ctx context.Context, repo Repository, remoteName, target, sha string) (RemoteMergeStatus, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return RemoteMergeStatus{}, err
	}
	target, sha = strings.TrimSpace(target), strings.TrimSpace(sha)
	remoteTargetSHA, err := repo.resolveRemoteTargetSHA(ctx, remote, target)
	if err != nil {
		return RemoteMergeStatus{}, err
	}
	if err := repo.CheckCommit(ctx, sha); err != nil {
		return RemoteMergeStatus{}, err
	}
	status := RemoteMergeStatus{RemoteTargetSHA: remoteTargetSHA}
	if _, err := repo.git(ctx, "merge-base", "--is-ancestor", sha, remoteTargetSHA); err == nil {
		return RemoteMergeStatus{Merged: true, Method: "ancestor", RemoteTargetSHA: remoteTargetSHA}, nil
	}
	if cherryOut, err := repo.git(ctx, "cherry", remoteTargetSHA, sha); err == nil && allCherryLinesMerged(cherryOut) {
		return RemoteMergeStatus{Merged: true, Method: "cherry", RemoteTargetSHA: remoteTargetSHA}, nil
	}
	if repo.FindPatchMatch(ctx, sha, remoteTargetSHA, 100) != nil || repo.checkSquashPatchMatch(ctx, sha, remoteTargetSHA) || repo.checkBranchSquashMerged(ctx, sha, remoteTargetSHA) {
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

func (r Repository) checkSquashPatchMatch(ctx context.Context, sourceSHA, remoteTargetSHA string) bool {
	base, err := r.mergeBase(ctx, remoteTargetSHA, sourceSHA)
	if err != nil || base == "" || base == sourceSHA {
		return false
	}
	patchID := []string{"patch-id", "--stable"}
	squashOut, err := r.gitPipe(ctx, []string{"diff", "--binary", "--no-ext-diff", "--no-color", "--no-renames", base, sourceSHA, "--"}, patchID)
	fields := strings.Fields(squashOut)
	if err != nil || len(fields) == 0 || !shaPattern.MatchString(fields[0]) {
		return false
	}
	logOut, err := r.gitPipe(ctx, []string{"log", "-p", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--max-count=50", base + ".." + remoteTargetSHA, "--"}, patchID)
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

// SanitizePRText strips internal tool prefixes, task markers, and assistant lines.
func SanitizePRText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if prNoiseLineRe.MatchString(line) {
			continue
		}
		clean := prVRNInlineRe.ReplaceAllString(prVRNPrefixRe.ReplaceAllString(prLeadingCTXRe.ReplaceAllString(line, ""), ""), "")
		for strings.Contains(clean, "  ") {
			clean = strings.ReplaceAll(clean, "  ", " ")
		}
		kept = append(kept, strings.TrimRight(clean, " \t"))
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// ExtractJiraKey returns the first external Jira issue key (excluding VRN-* and CTX-*).
func ExtractJiraKey(texts ...string) string {
	for _, text := range texts {
		for _, match := range prJiraKeyRe.FindAllStringSubmatch(text, -1) {
			if len(match) >= 2 {
				if key := strings.ToUpper(match[1]); !strings.HasPrefix(key, "VRN-") && !strings.HasPrefix(key, "CTX-") {
					return key
				}
			}
		}
	}
	return ""
}

// BuildPRPreviewData collects branch diff metadata and builds a clean PR title, description, and URL.
func BuildPRPreviewData(ctx context.Context, repo Repository, remoteName, source, target string, checks []PRPreviewCheck) (PRPreviewData, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return PRPreviewData{}, err
	}
	source, target = strings.TrimSpace(source), strings.TrimSpace(target)
	if err := repo.validateLocalBranch(ctx, source); err != nil {
		return PRPreviewData{}, err
	}
	if err := repo.validateLocalBranch(ctx, target); err != nil {
		return PRPreviewData{}, err
	}
	headSHA, err := repo.Head(ctx, source)
	if err != nil {
		return PRPreviewData{}, err
	}
	targetRef, err := repo.resolvePRTargetRef(ctx, remote, target)
	if err != nil {
		return PRPreviewData{}, err
	}
	remoteInfo, _ := DetectPRRemote(ctx, repo, remote)
	sourceRef := "refs/heads/" + source
	var behind, ahead int
	if out, err := repo.git(ctx, "rev-list", "--left-right", "--count", targetRef+"..."+sourceRef); err == nil {
		if fields := strings.Fields(out); len(fields) == 2 {
			behind, _ = strconv.Atoi(fields[0])
			ahead, _ = strconv.Atoi(fields[1])
		}
	}
	commits := repo.prPreviewCommits(ctx, targetRef, sourceRef)
	files := repo.prPreviewFiles(ctx, targetRef, sourceRef)
	diffStat, _ := repo.git(ctx, "diff", "--stat", targetRef+"..."+sourceRef, "--")
	cleanChecks := make([]PRPreviewCheck, 0, len(checks))
	for _, c := range checks {
		if name := SanitizePRText(c.Name); name != "" {
			cleanChecks = append(cleanChecks, PRPreviewCheck{Name: name, Passed: c.Passed})
		}
	}
	title := buildCleanPRTitle(source, commits)
	description := buildCleanPRDescription(commits, strings.TrimSpace(diffStat), files, cleanChecks)
	return PRPreviewData{
		Remote: remoteInfo, Source: source, Target: target, HeadSHA: headSHA,
		Title: title, Description: description,
		CreatePRURL: BuildCreatePRURL(remoteInfo, source, target, title, description),
		Ahead: ahead, Behind: behind, Commits: commits, Files: files,
		DiffStat: strings.TrimSpace(diffStat), Checks: cleanChecks,
	}, nil
}

func (r Repository) resolvePRTargetRef(ctx context.Context, remote, target string) (string, error) {
	for _, ref := range []string{"refs/remotes/" + remote + "/" + target, "refs/heads/" + target} {
		if _, err := r.git(ctx, "rev-parse", "--verify", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	return "", fmt.Errorf("target branch %q not found locally or on %s", target, remote)
}

func (r Repository) prPreviewCommits(ctx context.Context, targetRef, sourceRef string) []PRPreviewCommit {
	out, err := r.git(ctx, "log", fmt.Sprintf("--max-count=%d", prMaxPreviewCommits), "--format=%H%x1f%s", targetRef+".."+sourceRef, "--")
	if err != nil || out == "" {
		return []PRPreviewCommit{}
	}
	commits := make([]PRPreviewCommit, 0)
	for line := range strings.SplitSeq(out, "\n") {
		if sha, subj, ok := strings.Cut(line, "\x1f"); ok {
			cleanSubj := SanitizePRText(subj)
			if cleanSubj == "" {
				cleanSubj = "Update changes"
			}
			commits = append(commits, PRPreviewCommit{SHA: strings.TrimSpace(sha), Subject: cleanSubj})
		}
	}
	return commits
}

func (r Repository) prPreviewFiles(ctx context.Context, targetRef, sourceRef string) []string {
	out, err := r.git(ctx, "diff", "--name-only", targetRef+"..."+sourceRef, "--")
	if err != nil || out == "" {
		return []string{}
	}
	files := make([]string, 0)
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}

func buildCleanPRTitle(source string, commits []PRPreviewCommit) string {
	sources := make([]string, 0, 1+len(commits))
	sources = append(sources, source)
	for _, c := range commits {
		sources = append(sources, c.Subject)
	}
	jiraKey := ExtractJiraKey(sources...)
	subject := ""
	if len(commits) == 1 {
		subject = SanitizePRText(commits[0].Subject)
	}
	if subject == "" {
		slug := prBranchVRNSlugRe.ReplaceAllString(prBranchLeadRe.ReplaceAllString(strings.TrimSpace(source), ""), "")
		if jiraKey != "" {
			slug = regexp.MustCompile(`(?i)^`+regexp.QuoteMeta(jiraKey)+`[-_\s:]*`).ReplaceAllString(slug, "")
		}
		subject = SanitizePRText(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(slug))
	}
	if subject == "" && len(commits) > 0 {
		subject = SanitizePRText(commits[0].Subject)
	}
	if subject == "" {
		subject = "Update changes"
	}
	if jiraKey != "" && !strings.HasPrefix(strings.ToUpper(subject), jiraKey) {
		return jiraKey + ": " + subject
	}
	return subject
}

func buildCleanPRDescription(commits []PRPreviewCommit, diffStat string, files []string, checks []PRPreviewCheck) string {
	var b bytes.Buffer
	b.WriteString("## Summary\n")
	if len(commits) == 0 {
		b.WriteString("- No commits ahead of target branch.\n")
	}
	for _, c := range commits {
		fmt.Fprintf(&b, "- `%s` %s\n", c.SHA[:min(len(c.SHA), 7)], c.Subject)
	}
	if diffStat != "" || len(files) > 0 {
		b.WriteString("\n## Changes\n")
		if diffStat != "" {
			fmt.Fprintf(&b, "```text\n%s\n```\n", diffStat)
		}
		if len(files) > 0 {
			b.WriteString("\nChanged files:\n")
			limit := min(len(files), 30)
			for _, f := range files[:limit] {
				fmt.Fprintf(&b, "- `%s`\n", f)
			}
			if len(files) > limit {
				fmt.Fprintf(&b, "- ... and %d more files\n", len(files)-limit)
			}
		}
	}
	if len(checks) > 0 {
		b.WriteString("\n## Verification\n")
		for _, chk := range checks {
			mark := " "
			if chk.Passed {
				mark = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s\n", mark, chk.Name)
		}
	}
	return SanitizePRText(b.String())
}

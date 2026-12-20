package gitcheck

import (
	"context"

	"vernier/internal/gitcheck/prpublish"
	"vernier/internal/runtimeconfig"
)

// PRProvider identifies a supported Git hosting platform for PR workflows.
type PRProvider = prpublish.PRProvider

const (
	PRProviderGitLab    = prpublish.PRProviderGitLab
	PRProviderBitbucket = prpublish.PRProviderBitbucket
	PRProviderGitHub    = prpublish.PRProviderGitHub
	PRProviderUnknown   = prpublish.PRProviderUnknown
)

// ErrPRTokenNotConfigured indicates neither ~/.vernier/pr-tokens.json nor VRN_PR_TOKEN provides a token.
var ErrPRTokenNotConfigured = prpublish.ErrPRTokenNotConfigured

// PRRemoteInfo describes a parsed Git remote URL for PR publication workflows.
type PRRemoteInfo = prpublish.PRRemoteInfo

// PRPreviewCommit represents one commit summarized in a PR preview.
type PRPreviewCommit = prpublish.PRPreviewCommit

// PRPreviewCheck represents one verification check summarized in a PR preview.
type PRPreviewCheck = prpublish.PRPreviewCheck

// PRPreviewData contains clean PR preview metadata computed from Git history.
type PRPreviewData = prpublish.PRPreviewData

// PRPreviewTask describes one task included in a multi-task branch PR summary.
type PRPreviewTask = prpublish.PRPreviewTask

// PushBranchOptions configures guarded branch pushing.
type PushBranchOptions = prpublish.PushBranchOptions

// RemoteMergeStatus reports whether a commit is already merged in a remote target branch.
type RemoteMergeStatus = prpublish.RemoteMergeStatus

// PRAPIRemoteInfo holds normalized provider API coordinates parsed from a Git remote URL.
type PRAPIRemoteInfo = prpublish.PRAPIRemoteInfo

// PRProviderClientConfig configures timeouts and HTTP behavior for a PR provider client.
type PRProviderClientConfig = prpublish.PRProviderClientConfig

// PRProviderClient calls GitHub, GitLab, or Bitbucket Server PR APIs.
type PRProviderClient = prpublish.PRProviderClient

// CreatePRRequest describes parameters for creating a pull or merge request.
type CreatePRRequest = prpublish.CreatePRRequest

// PRInfo describes a created or existing pull or merge request.
type PRInfo = prpublish.PRInfo

// PRRef identifies one pull or merge request by number or ID.
type PRRef = prpublish.PRRef

// PRStatus summarizes the state and CI status of a pull or merge request.
type PRStatus = prpublish.PRStatus

// PRReviewComment represents one review comment fetched from a PR provider.
type PRReviewComment = prpublish.PRReviewComment

// IsProtectedBranch reports whether branch is a protected default branch name.
func IsProtectedBranch(branch string) bool { return prpublish.IsProtectedBranch(branch) }

// DetectPRRemote reads remoteName from repo and resolves its PR provider metadata.
func DetectPRRemote(ctx context.Context, repo Repository, remoteName string) (PRRemoteInfo, error) {
	return prpublish.DetectPRRemote(ctx, repo.cmd(), remoteName)
}

// ParsePRRemoteURL parses a Git remote URL into PR provider metadata.
func ParsePRRemoteURL(remoteName, rawURL string) PRRemoteInfo {
	return prpublish.ParsePRRemoteURL(remoteName, rawURL)
}

// BuildCreatePRURL constructs a web URL to open a new PR for source into target.
func BuildCreatePRURL(remote PRRemoteInfo, source, target, title, description string) string {
	return prpublish.BuildCreatePRURL(remote, source, target, title, description)
}

// PushBranch pushes a non-protected local feature branch to remote without --force.
func PushBranch(ctx context.Context, repo Repository, remoteName, source string, opts PushBranchOptions) (string, error) {
	return prpublish.PushBranch(ctx, repo.cmd(), remoteName, source, opts)
}

// FetchOrigin updates remote-tracking refs from the configured remote.
func FetchOrigin(ctx context.Context, repo Repository, remoteName string) error {
	return prpublish.FetchOrigin(ctx, repo.cmd(), remoteName)
}

// CheckRemoteMerged checks whether sha is included in refs/remotes/<remote>/<target>.
func CheckRemoteMerged(ctx context.Context, repo Repository, remoteName, target, sha string) (RemoteMergeStatus, error) {
	return prpublish.CheckRemoteMerged(ctx, repo.cmd(), remoteName, target, sha)
}

// SanitizePRText strips internal tool prefixes, task markers, and assistant lines.
func SanitizePRText(text string) string { return prpublish.SanitizePRText(text) }

// SanitizeBranchPRText strips internal tool markers while keeping branch PR prose clean.
func SanitizeBranchPRText(text string) string { return prpublish.SanitizeBranchPRText(text) }

// ExtractJiraKey extracts the first Jira-style issue key from texts.
func ExtractJiraKey(texts ...string) string { return prpublish.ExtractJiraKey(texts...) }

// BuildPRPreviewData builds clean PR preview data for source against target.
func BuildPRPreviewData(ctx context.Context, repo Repository, remoteName, source, target string, checks []PRPreviewCheck) (PRPreviewData, error) {
	return prpublish.BuildPRPreviewData(ctx, repo.cmd(), remoteName, source, target, checks)
}

// BuildMultiTaskPRMetadata builds a clean title and description for a multi-task branch PR.
func BuildMultiTaskPRMetadata(
	source, target string,
	tasks []PRPreviewTask,
	commits []PRPreviewCommit,
	checks []PRPreviewCheck,
) (title, description string) {
	return prpublish.BuildMultiTaskPRMetadata(source, target, tasks, commits, checks)
}

// RemoteURL returns the configured Git remote URL for name.
func (r Repository) RemoteURL(ctx context.Context, name string) (string, error) {
	return prpublish.RemoteURL(ctx, r.cmd(), name)
}

// ParsePRRemote parses remoteURL into normalized PR API coordinates.
func ParsePRRemote(remoteURL string) (PRAPIRemoteInfo, error) {
	return prpublish.ParsePRRemote(remoteURL)
}

// ParsePRRemoteWithProvider parses remoteURL using an optional explicit provider override.
func ParsePRRemoteWithProvider(remoteURL, providerOverride string) (PRAPIRemoteInfo, error) {
	return prpublish.ParsePRRemoteWithProvider(remoteURL, providerOverride)
}

// ParsePRRemoteWithProfile parses remoteURL using configured host overrides.
func ParsePRRemoteWithProfile(remoteURL, providerOverride string, cfg runtimeconfig.Integrations) (PRAPIRemoteInfo, error) {
	return prpublish.ParsePRRemoteWithProfile(remoteURL, providerOverride, cfg)
}

// NewPRProviderClient constructs a PR provider HTTP client for remote.
func NewPRProviderClient(remote PRAPIRemoteInfo, token string, cfg PRProviderClientConfig) (*PRProviderClient, error) {
	return prpublish.NewPRProviderClient(remote, token, cfg)
}

// LoadOperatorPRToken loads the operator PR token configured for host.
func LoadOperatorPRToken(host string) (string, error) { return prpublish.LoadOperatorPRToken(host) }

// LoadOperatorPRTokenForRemote loads the operator PR token for host and origin.
func LoadOperatorPRTokenForRemote(host, origin string) (string, error) {
	return prpublish.LoadOperatorPRTokenForRemote(host, origin)
}

// HasOperatorPRToken reports whether an operator PR token is available for host.
func HasOperatorPRToken(host string) bool { return prpublish.HasOperatorPRToken(host) }

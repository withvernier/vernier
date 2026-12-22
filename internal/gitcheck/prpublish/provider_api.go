package prpublish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/runtimeconfig"
)

var (
	// ErrPRTokenNotConfigured indicates neither ~/.vernier/pr-tokens.json nor VRN_PR_TOKEN provides a token.
	ErrPRTokenNotConfigured = errors.New("operator PR token is not configured")
	prNumericIDRe           = regexp.MustCompile(`^[1-9][0-9]*$`)
	prSCPStyleURLRe         = regexp.MustCompile(`^(?:[^@/\s]+@)?([A-Za-z0-9.-]+):(.+)$`)
	prStateMap              = map[string]string{"open": "open", "opened": "open", "merged": "merged", "closed": "declined", "declined": "declined", "superseded": "declined"}
	prCIStatusMap           = map[string]string{"success": "success", "successful": "success", "passed": "success", "running": "running", "pending": "running", "created": "running", "preparing": "running", "waiting_for_resource": "running", "inprogress": "running", "in_progress": "running", "failed": "failed", "failure": "failed", "error": "failed", "canceled": "failed", "cancelled": "failed"}
)

// PRAPIRemoteInfo holds normalized provider API coordinates parsed from a Git remote URL.
type PRAPIRemoteInfo struct {
	Provider    PRProvider `json:"provider"`
	Host        string     `json:"host"`
	APIBaseURL  string     `json:"api_base_url"`
	Namespace   string     `json:"namespace"`
	Repo        string     `json:"repo"`
	ProjectPath string     `json:"project_path"`
}
type PRProviderClientConfig struct {
	BaseURL          string
	HTTPClient       *http.Client
	AllowHTTPForTest bool
	Timeout          time.Duration
	MaxBodyBytes     int64
}
type PRProviderClient struct {
	remote         PRAPIRemoteInfo
	baseURL, token string
	httpClient     *http.Client
	maxBodyBytes   int64
}
type CreatePRRequest struct {
	SourceBranch string   `json:"source_branch"`
	TargetBranch string   `json:"target_branch"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Draft        bool     `json:"draft,omitempty"`
	Reviewers    []string `json:"reviewers,omitempty"`
}
type PRInfo struct {
	Provider     string `json:"provider"`
	ID           string `json:"id"`
	Number       int    `json:"number"`
	State        string `json:"state"`
	Title        string `json:"title"`
	WebURL       string `json:"web_url"`
	SourceBranch string `json:"source_branch,omitempty"`
	TargetBranch string `json:"target_branch,omitempty"`
}
type PRRef struct {
	Number int    `json:"number"`
	ID     string `json:"id,omitempty"`
}
type PRStatus struct {
	Provider  string `json:"provider"`
	Number    int    `json:"number"`
	State     string `json:"state"`
	Approvals int    `json:"approvals"`
	CIStatus  string `json:"ci_status"`
	WebURL    string `json:"web_url"`
	Title     string `json:"title,omitempty"`
}
type PRReviewComment struct {
	CommentID string `json:"comment_id"`
	Author    string `json:"author"`
	FilePath  string `json:"file_path,omitempty"`
	Line      int    `json:"line,omitempty"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at,omitempty"`
}

// RemoteURL reads a named Git remote URL from the local repository checkout.
func RemoteURL(ctx context.Context, r gitcmd.Repo, name string) (string, error) {
	if remote := firstNonEmpty(strings.TrimSpace(name), "origin"); !prRemoteNameRe.MatchString(remote) {
		return "", errors.New("invalid git remote name")
	} else if out, err := r.Run(ctx, "remote", "get-url", remote); err != nil {
		return "", gitcmd.OpError{Operation: "read remote URL", Cause: err}
	} else {
		return strings.TrimSpace(out), nil
	}
}

// ParsePRRemote parses a Git remote URL and auto-detects the hosting provider.
func ParsePRRemote(remoteURL string) (PRAPIRemoteInfo, error) {
	return ParsePRRemoteWithProvider(remoteURL, "")
}

// ParsePRRemoteWithProvider parses a Git remote URL with an optional explicit provider override.
func ParsePRRemoteWithProvider(remoteURL, providerOverride string) (PRAPIRemoteInfo, error) {
	return ParsePRRemoteWithProfile(remoteURL, providerOverride, runtimeconfig.Integrations{})
}

// ParsePRRemoteWithProfile applies an operator-owned host profile before a caller's provider hint.
func ParsePRRemoteWithProfile(remoteURL, providerOverride string, cfg runtimeconfig.Integrations) (PRAPIRemoteInfo, error) {
	raw, provider := strings.TrimSpace(remoteURL), PRProvider(strings.ToLower(strings.TrimSpace(providerOverride)))
	if raw == "" || strings.ContainsAny(raw, " \t\r\n\x00") {
		return PRAPIRemoteInfo{}, errors.New("invalid remote URL")
	}
	if provider != "" && provider != PRProviderGitLab && provider != PRProviderBitbucket && provider != PRProviderGitHub && provider != PRProviderGitea {
		return PRAPIRemoteInfo{}, fmt.Errorf("unsupported PR provider %q", providerOverride)
	}
	scheme, host, port, rawPath := "ssh", "", "", ""
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return PRAPIRemoteInfo{}, errors.New("invalid remote URL")
		}
		scheme, host, port, rawPath = strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port(), u.Path
		if scheme != "https" && scheme != "http" && scheme != "ssh" && scheme != "git" {
			return PRAPIRemoteInfo{}, fmt.Errorf("unsupported remote URL scheme %q", u.Scheme)
		}
	} else if m := prSCPStyleURLRe.FindStringSubmatch(raw); len(m) == 3 {
		host, rawPath = strings.ToLower(m[1]), "/"+strings.TrimPrefix(m[2], "/")
	} else {
		return PRAPIRemoteInfo{}, errors.New("unsupported remote URL format")
	}
	apiHost := prRemoteAuthority(scheme, host, port)
	provider, apiBase := resolveConfiguredPRHost(cfg, apiHost, host, port, rawPath, provider)
	if provider == PRProviderUnknown {
		provider = PRProviderGitLab // Legacy REST inference for unrecognized hosts.
	}
	ns, repo, err := parseProviderRepoPath(provider, rawPath)
	if err != nil {
		return PRAPIRemoteInfo{}, err
	}
	if apiBase == "" {
		apiBase = defaultPRAPIBase(provider, host, apiHost)
	}
	return PRAPIRemoteInfo{Provider: provider, Host: apiHost, APIBaseURL: apiBase, Namespace: ns, Repo: repo, ProjectPath: ns + "/" + repo}, nil
}

func parseProviderRepoPath(provider PRProvider, rawPath string) (string, string, error) {
	cleaned := strings.Trim(strings.TrimSpace(rawPath), "/")
	if cleaned == "" || strings.Contains(cleaned, "..") || strings.ContainsAny(cleaned, "?#\\") {
		return "", "", errors.New("invalid remote repository path")
	}
	if provider == PRProviderBitbucket {
		if lower := strings.ToLower(cleaned); strings.Contains(lower, "projects/") {
			if p := strings.Split(cleaned[strings.Index(lower, "projects/")+9:], "/"); len(p) >= 3 && strings.EqualFold(p[1], "repos") {
				cleaned = p[0] + "/" + p[2]
			}
		} else if strings.HasPrefix(lower, "scm/") {
			cleaned = cleaned[4:]
		}
	} else if provider == PRProviderGitLab && strings.Contains(cleaned, "/-/") {
		cleaned = cleaned[:strings.Index(cleaned, "/-/")]
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(cleaned, ".git"), "/"), "/")
	if len(parts) < 2 || (provider == PRProviderBitbucket && len(parts) != 2) {
		return "", "", fmt.Errorf("invalid %s repository path", provider)
	}
	for _, seg := range parts {
		if strings.TrimSpace(seg) == "" {
			return "", "", fmt.Errorf("invalid %s repository path", provider)
		}
	}
	if provider == PRProviderGitHub || provider == PRProviderGitea {
		return parts[0], strings.TrimSuffix(parts[1], ".git"), nil
	}
	return strings.Join(parts[:len(parts)-1], "/"), parts[len(parts)-1], nil
}

func validatePRToken(token string) error {
	if strings.TrimSpace(token) == "" {
		return ErrPRTokenNotConfigured
	}
	if strings.ContainsAny(token, "\r\n\x00") {
		return errors.New("operator PR token contains invalid control characters")
	}
	return nil
}

// NewPRProviderClient constructs a validated REST API client for the parsed remote.
func NewPRProviderClient(remote PRAPIRemoteInfo, token string, cfg PRProviderClientConfig) (*PRProviderClient, error) {
	if (remote.Provider != PRProviderGitLab && remote.Provider != PRProviderBitbucket && remote.Provider != PRProviderGitHub && remote.Provider != PRProviderGitea) ||
		strings.TrimSpace(remote.Namespace) == "" || strings.TrimSpace(remote.Repo) == "" {
		return nil, errors.New("remote provider, namespace, and repository are required")
	}
	remote.ProjectPath = firstNonEmpty(remote.ProjectPath, remote.Namespace+"/"+remote.Repo)
	if err := validatePRToken(token); err != nil {
		return nil, err
	}
	rawBase := firstNonEmpty(strings.TrimSpace(cfg.BaseURL), remote.APIBaseURL)
	u, err := url.Parse(rawBase)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(rawBase, "?#\\") {
		return nil, errors.New("invalid PR provider base URL")
	}
	if s := strings.ToLower(u.Scheme); s != "https" && !(cfg.AllowHTTPForTest && s == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || strings.EqualFold(u.Hostname(), "localhost"))) {
		return nil, errors.New("PR provider base URL must use https")
	}
	if !cfg.AllowHTTPForTest && cfg.BaseURL != "" {
		base, baseErr := url.Parse(remote.APIBaseURL)
		if baseErr != nil || base == nil || !strings.EqualFold(u.Host, base.Host) {
			return nil, errors.New("PR API override must use the resolved API host")
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = runtimeconfig.Defaults().Integrations.PRTimeout
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &PRProviderClient{remote: remote, baseURL: strings.TrimRight(u.String(), "/"), token: strings.TrimSpace(token), httpClient: cfg.HTTPClient, maxBodyBytes: cfg.MaxBodyBytes}, nil
}

// HTTPClient returns the underlying configured HTTP client used for provider API requests.
func (c *PRProviderClient) HTTPClient() *http.Client { return c.httpClient }

func (ref PRRef) idString() (string, int, error) {
	if ref.Number > 0 {
		return strconv.Itoa(ref.Number), ref.Number, nil
	}
	if id := strings.TrimSpace(ref.ID); prNumericIDRe.MatchString(id) {
		if n, err := strconv.Atoi(id); err == nil && n > 0 {
			return id, n, nil
		}
	}
	return "", 0, errors.New("invalid pull request number")
}
func (c *PRProviderClient) repoPath(suffix string) string {
	switch c.remote.Provider {
	case PRProviderGitLab:
		return "/api/v4/projects/" + url.PathEscape(c.remote.ProjectPath) + suffix
	case PRProviderBitbucket:
		return "/rest/api/1.0/projects/" + url.PathEscape(c.remote.Namespace) + "/repos/" + url.PathEscape(c.remote.Repo) + suffix
	case PRProviderGitea:
		prefix := "/api/v1/repos/"
		if strings.HasSuffix(strings.TrimRight(c.baseURL, "/"), "/api/v1") {
			prefix = "/repos/"
		}
		return prefix + url.PathEscape(c.remote.Namespace) + "/" + url.PathEscape(c.remote.Repo) + suffix
	default:
		return "/repos/" + url.PathEscape(c.remote.Namespace) + "/" + url.PathEscape(c.remote.Repo) + suffix
	}
}
func (c *PRProviderClient) doJSON(ctx context.Context, method, path string, reqBody, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return errors.New("failed to encode PR provider request")
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %s", strings.ReplaceAll(err.Error(), c.token, "[REDACTED]"))
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch c.remote.Provider {
	case PRProviderGitLab:
		req.Header.Set("PRIVATE-TOKEN", c.token)
	case PRProviderGitHub:
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	case PRProviderGitea:
		req.Header.Set("Authorization", "token "+c.token)
	default:
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("provider request failed: %s", strings.ReplaceAll(err.Error(), c.token, "[REDACTED]"))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodyBytes+1))
	if err != nil {
		return fmt.Errorf("read provider response: %s", strings.ReplaceAll(err.Error(), c.token, "[REDACTED]"))
	}
	if int64(len(data)) > c.maxBodyBytes {
		return errors.New("PR provider response exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("PR provider %s returned HTTP %d", c.remote.Provider, resp.StatusCode)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 && json.Unmarshal(data, out) != nil {
		return fmt.Errorf("PR provider %s returned invalid JSON", c.remote.Provider)
	}
	return nil
}

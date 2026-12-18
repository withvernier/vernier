package gitcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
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
func (r Repository) RemoteURL(ctx context.Context, name string) (string, error) {
	if remote := firstNonEmpty(strings.TrimSpace(name), "origin"); !prRemoteNameRe.MatchString(remote) {
		return "", errors.New("invalid git remote name")
	} else if out, err := r.git(ctx, "remote", "get-url", remote); err != nil {
		return "", gitOperationError{operation: "read remote URL", cause: err}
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
	raw, provider := strings.TrimSpace(remoteURL), PRProvider(strings.ToLower(strings.TrimSpace(providerOverride)))
	if raw == "" || strings.ContainsAny(raw, " \t\r\n\x00") {
		return PRAPIRemoteInfo{}, errors.New("invalid remote URL")
	}
	if provider != "" && provider != PRProviderGitLab && provider != PRProviderBitbucket && provider != PRProviderGitHub {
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
	if provider == "" {
		lp := strings.ToLower(rawPath)
		switch {
		case host == "github.com" || strings.HasSuffix(host, ".github.com"):
			provider = PRProviderGitHub
		case port == "7999" || strings.HasPrefix(lp, "/scm/") || (strings.Contains(lp, "/projects/") && strings.Contains(lp, "/repos/")) || strings.Contains(host, "bitbucket") || strings.HasPrefix(host, "stash."):
			provider = PRProviderBitbucket
		default:
			provider = PRProviderGitLab
		}
	}
	ns, repo, err := parseProviderRepoPath(provider, rawPath)
	if err != nil {
		return PRAPIRemoteInfo{}, err
	}
	apiHost := host
	if port != "" && (scheme == "https" || scheme == "http") && port != "443" && port != "80" {
		apiHost = host + ":" + port
	}
	apiBase := "https://" + apiHost
	if provider == PRProviderGitHub && host == "github.com" {
		apiBase = "https://api.github.com"
	} else if provider == PRProviderGitHub {
		apiBase = "https://" + apiHost + "/api/v3"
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
	if provider == PRProviderGitHub {
		return parts[0], strings.TrimSuffix(parts[1], ".git"), nil
	}
	return strings.Join(parts[:len(parts)-1], "/"), parts[len(parts)-1], nil
}

// LoadOperatorPRToken loads an operator-owned PAT for host from ~/.vernier/pr-tokens.json
// (requiring regular file, current UID ownership, and 0600 mode) or falls back to VRN_PR_TOKEN.
func LoadOperatorPRToken(host string) (string, error) {
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dir := filepath.Join(home, ".vernier")
		if info, err := os.Lstat(dir); err == nil {
			if !info.IsDir() || !isOwnedByCurrentUser(info) || info.Mode().Perm()&0022 != 0 {
				return "", errors.New("operator token directory permissions or ownership check failed")
			}
			if tok, found, fileErr := readOperatorPRTokenFile(filepath.Join(dir, "pr-tokens.json"), host); fileErr != nil || found {
				return tok, fileErr
			}
		} else if !os.IsNotExist(err) {
			return "", errors.New("failed to inspect operator token directory")
		}
	}
	tok := strings.TrimSpace(os.Getenv("VRN_PR_TOKEN"))
	return tok, validatePRToken(tok)
}

// HasOperatorPRToken reports whether a valid operator PAT is configured for host.
func HasOperatorPRToken(host string) bool {
	tok, err := LoadOperatorPRToken(host)
	return err == nil && tok != ""
}
func readOperatorPRTokenFile(path, host string) (string, bool, error) {
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil || !before.Mode().IsRegular() || !isOwnedByCurrentUser(before) || before.Mode().Perm()&0077 != 0 {
		return "", false, errors.New("operator token file must be a regular file owned by current user with 0600 permissions")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, errors.New("failed to open operator token file")
	}
	defer f.Close()
	if after, err := f.Stat(); err != nil || !os.SameFile(after, before) || !isOwnedByCurrentUser(after) || after.Mode().Perm()&0077 != 0 {
		return "", false, errors.New("operator token file verification failed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	var entries map[string]string
	if err != nil || len(raw) == 0 || len(raw) > 64<<10 || json.Unmarshal(raw, &entries) != nil {
		return "", false, errors.New("operator token file is empty, oversized, or invalid JSON")
	}
	norm := strings.ToLower(strings.TrimSpace(host))
	hostOnly, _, _ := strings.Cut(norm, ":")
	lower := make(map[string]string, len(entries))
	for k, v := range entries {
		lower[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	for _, key := range []string{norm, hostOnly, "*", "default"} {
		if tok := lower[key]; key != "" && tok != "" {
			return tok, true, validatePRToken(tok)
		}
	}
	return "", false, nil
}
func isOwnedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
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
	if (remote.Provider != PRProviderGitLab && remote.Provider != PRProviderBitbucket && remote.Provider != PRProviderGitHub) ||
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
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &PRProviderClient{remote: remote, baseURL: strings.TrimRight(u.String(), "/"), token: strings.TrimSpace(token), httpClient: cfg.HTTPClient, maxBodyBytes: cfg.MaxBodyBytes}, nil
}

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

type prWireResp struct {
	ID, IID, Number int
	Merged          bool
	State, Title    string
	WebURL          string                   `json:"web_url"`
	HTMLURL         string                   `json:"html_url"`
	SourceBranch    string                   `json:"source_branch"`
	TargetBranch    string                   `json:"target_branch"`
	HeadPipeline    *struct{ Status string } `json:"head_pipeline"`
	Head            struct{ SHA string }
	FromRef         struct{ LatestCommit string }
	Reviewers       []struct {
		Approved bool
		Status   string
	}
	Links struct{ Self []struct{ Href string } }
}
type prCommentWire struct {
	ID, Line, CreatedDate int64
	OriginalLine          int64 `json:"original_line"`
	System                bool
	Body, Text, Path      string
	CreatedAt             string `json:"created_at"`
	Author                struct{ Username, Slug, Name, DisplayName string }
	User                  struct{ Login string }
	Position              *struct {
		NewPath string `json:"new_path"`
		OldPath string `json:"old_path"`
		NewLine int    `json:"new_line"`
		OldLine int    `json:"old_line"`
	}
	Comments []prCommentWire
}

// CreatePR creates a pull/merge request on the configured remote provider.
func (c *PRProviderClient) CreatePR(ctx context.Context, req CreatePRRequest) (PRInfo, error) {
	src, dst, title := strings.TrimSpace(req.SourceBranch), strings.TrimSpace(req.TargetBranch), strings.TrimSpace(req.Title)
	if src == "" || dst == "" || title == "" || strings.ContainsAny(src+dst+title, "\r\n\x00") {
		return PRInfo{}, errors.New("valid source_branch, target_branch, and title are required")
	}
	var r prWireResp
	path, payload := "", map[string]any(nil)
	switch c.remote.Provider {
	case PRProviderGitLab:
		if req.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
			title = "Draft: " + title
		}
		path, payload = c.repoPath("/merge_requests"), map[string]any{"source_branch": src, "target_branch": dst, "title": title, "description": req.Description}
	case PRProviderBitbucket:
		path, payload = c.repoPath("/pull-requests"), map[string]any{"title": title, "description": req.Description, "fromRef": map[string]string{"id": "refs/heads/" + src}, "toRef": map[string]string{"id": "refs/heads/" + dst}}
	case PRProviderGitHub:
		path, payload = c.repoPath("/pulls"), map[string]any{"title": title, "body": req.Description, "head": src, "base": dst, "draft": req.Draft}
	default:
		return PRInfo{}, fmt.Errorf("unsupported PR provider %q", c.remote.Provider)
	}
	if err := c.doJSON(ctx, http.MethodPost, path, payload, &r); err != nil {
		return PRInfo{}, err
	}
	num, webURL := r.ID, firstNonEmpty(r.WebURL, r.HTMLURL)
	if r.IID > 0 {
		num = r.IID
	} else if r.Number > 0 {
		num = r.Number
	}
	if len(r.Links.Self) > 0 {
		webURL = r.Links.Self[0].Href
	}
	return PRInfo{Provider: string(c.remote.Provider), ID: strconv.Itoa(r.ID), Number: num, State: normalizePRState(r.State, r.Merged), Title: r.Title, WebURL: webURL, SourceBranch: firstNonEmpty(r.SourceBranch, src), TargetBranch: firstNonEmpty(r.TargetBranch, dst)}, nil
}

// GetPRStatus fetches live state, approval count, CI status, and web URL for a PR/MR.
func (c *PRProviderClient) GetPRStatus(ctx context.Context, ref PRRef) (PRStatus, error) {
	idStr, num, err := ref.idString()
	if err != nil {
		return PRStatus{}, err
	}
	suffix := map[PRProvider]string{PRProviderGitLab: "/merge_requests/", PRProviderBitbucket: "/pull-requests/", PRProviderGitHub: "/pulls/"}[c.remote.Provider]
	var pr prWireResp
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath(suffix+idStr), nil, &pr); err != nil {
		return PRStatus{}, err
	}
	approvals, ci, webURL := 0, "unknown", firstNonEmpty(pr.WebURL, pr.HTMLURL)
	if len(pr.Links.Self) > 0 {
		webURL = pr.Links.Self[0].Href
	}
	switch c.remote.Provider {
	case PRProviderGitLab:
		if pr.HeadPipeline != nil {
			ci = firstNonEmpty(prCIStatusMap[strings.ToLower(strings.TrimSpace(pr.HeadPipeline.Status))], "unknown")
		}
		var app struct {
			ApprovedBy []json.RawMessage `json:"approved_by"`
		}
		_ = c.doJSON(ctx, http.MethodGet, c.repoPath("/merge_requests/"+idStr+"/approvals"), nil, &app)
		approvals = len(app.ApprovedBy)
	case PRProviderBitbucket:
		for _, r := range pr.Reviewers {
			if r.Approved || strings.EqualFold(r.Status, "APPROVED") {
				approvals++
			}
		}
		if sha := strings.TrimSpace(pr.FromRef.LatestCommit); sha != "" {
			var builds struct{ Values []struct{ State string } }
			if c.doJSON(ctx, http.MethodGet, "/rest/build-status/1.0/commits/"+url.PathEscape(sha), nil, &builds) == nil {
				for _, b := range builds.Values {
					if st := firstNonEmpty(prCIStatusMap[strings.ToLower(strings.TrimSpace(b.State))], "unknown"); st == "failed" || (st == "running" && ci != "failed") || (st == "success" && ci == "unknown") {
						ci = st
					}
				}
			}
		}
	case PRProviderGitHub:
		var reviews []struct {
			State string
			User  struct{ Login string }
		}
		if c.doJSON(ctx, http.MethodGet, c.repoPath("/pulls/"+idStr+"/reviews"), nil, &reviews) == nil {
			latest := make(map[string]string, len(reviews))
			for _, rev := range reviews {
				if st := strings.ToUpper(strings.TrimSpace(rev.State)); st == "APPROVED" || st == "CHANGES_REQUESTED" || st == "DISMISSED" {
					latest[strings.ToLower(rev.User.Login)] = st
				}
			}
			for _, st := range latest {
				if st == "APPROVED" {
					approvals++
				}
			}
		}
		if sha := strings.TrimSpace(pr.Head.SHA); sha != "" {
			var combined struct{ State string }
			if c.doJSON(ctx, http.MethodGet, c.repoPath("/commits/"+url.PathEscape(sha)+"/status"), nil, &combined) == nil {
				ci = firstNonEmpty(prCIStatusMap[strings.ToLower(strings.TrimSpace(combined.State))], "unknown")
			}
		}
	}
	return PRStatus{Provider: string(c.remote.Provider), Number: num, State: normalizePRState(pr.State, pr.Merged), Approvals: approvals, CIStatus: ci, WebURL: webURL, Title: pr.Title}, nil
}

// ListPRComments fetches reviewer comments and inline review notes for a PR/MR.
func (c *PRProviderClient) ListPRComments(ctx context.Context, ref PRRef) ([]PRReviewComment, error) {
	idStr, _, err := ref.idString()
	if err != nil {
		return nil, err
	}
	out, seen := make([]PRReviewComment, 0), make(map[int64]bool)
	var walk func(n *prCommentWire, fp string, ln int)
	walk = func(n *prCommentWire, fp string, ln int) {
		if n == nil || n.System || len(out) >= 200 || (n.ID != 0 && seen[n.ID]) {
			return
		}
		seen[n.ID] = true
		if n.Position != nil {
			if fp, ln = firstNonEmpty(n.Position.NewPath, n.Position.OldPath), n.Position.NewLine; ln == 0 {
				ln = n.Position.OldLine
			}
		} else if fp = firstNonEmpty(fp, n.Path); ln == 0 {
			if ln = int(n.Line); ln == 0 {
				ln = int(n.OriginalLine)
			}
		}
		created := n.CreatedAt
		if created == "" && n.CreatedDate > 0 {
			created = time.UnixMilli(n.CreatedDate).UTC().Format(time.RFC3339)
		}
		out = append(out, PRReviewComment{CommentID: strconv.FormatInt(n.ID, 10), Author: firstNonEmpty(n.Author.Username, n.Author.Slug, n.Author.Name, n.Author.DisplayName, n.User.Login), FilePath: fp, Line: ln, Body: firstNonEmpty(n.Body, n.Text), CreatedAt: created})
		for i := range n.Comments {
			walk(&n.Comments[i], fp, ln)
		}
	}
	switch c.remote.Provider {
	case PRProviderGitLab:
		var discs []struct{ Notes []prCommentWire }
		if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/merge_requests/"+idStr+"/discussions"), nil, &discs); err != nil {
			return nil, err
		}
		for i := range discs {
			for j := range discs[i].Notes {
				walk(&discs[i].Notes[j], "", 0)
			}
		}
	case PRProviderBitbucket:
		var resp struct {
			Values []struct {
				Action                 string
				Comment, CommentAnchor *prCommentWire
			}
		}
		if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/pull-requests/"+idStr+"/activities"), nil, &resp); err != nil {
			return nil, err
		}
		for _, act := range resp.Values {
			if strings.EqualFold(act.Action, "COMMENTED") && act.Comment != nil {
				fp, ln := "", 0
				if act.CommentAnchor != nil {
					fp, ln = act.CommentAnchor.Path, int(act.CommentAnchor.Line)
				}
				walk(act.Comment, fp, ln)
			}
		}
	case PRProviderGitHub:
		var rev, iss []prCommentWire
		if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/pulls/"+idStr+"/comments"), nil, &rev); err != nil {
			return nil, err
		}
		_ = c.doJSON(ctx, http.MethodGet, c.repoPath("/issues/"+idStr+"/comments"), nil, &iss)
		for i, all := 0, append(rev, iss...); i < len(all); i++ {
			walk(&all[i], "", 0)
		}
	}
	return out, nil
}
func normalizePRState(raw string, merged bool) string {
	if merged {
		return "merged"
	}
	return firstNonEmpty(prStateMap[strings.ToLower(strings.TrimSpace(raw))], "unknown")
}
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

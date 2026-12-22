package prpublish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type prWireResp struct {
	ID, IID, Number int
	Merged          bool
	State, Title    string
	WebURL          string                   `json:"web_url"`
	HTMLURL         string                   `json:"html_url"`
	SourceBranch    string                   `json:"source_branch"`
	TargetBranch    string                   `json:"target_branch"`
	HeadPipeline    *struct{ Status string } `json:"head_pipeline"`
	Head            struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	FromRef   struct{ LatestCommit string }
	Reviewers []struct {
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
	User                  struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	Position *struct {
		NewPath string `json:"new_path"`
		OldPath string `json:"old_path"`
		NewLine int    `json:"new_line"`
		OldLine int    `json:"old_line"`
	}
	Comments []prCommentWire
}

// UpdatePRRequest describes fields that can be updated on an existing pull/merge request.
type UpdatePRRequest struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	State       string `json:"state,omitempty"`
	Target      string `json:"target_branch,omitempty"`
}

// ListPRsOptions filters pull/merge requests returned by ListPRs.
type ListPRsOptions struct {
	State        string
	SourceBranch string
	TargetBranch string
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
	case PRProviderGitea:
		if req.Draft && !strings.HasPrefix(strings.ToLower(title), "wip:") {
			title = "WIP: " + title
		}
		path, payload = c.repoPath("/pulls"), map[string]any{"title": title, "body": req.Description, "head": src, "base": dst}
	default:
		return PRInfo{}, fmt.Errorf("unsupported PR provider %q", c.remote.Provider)
	}
	if err := c.doJSON(ctx, http.MethodPost, path, payload, &r); err != nil {
		return PRInfo{}, err
	}
	return c.prInfoFromWire(r, src, dst), nil
}

// UpdatePR updates title, description, target branch, or state on an existing pull/merge request.
func (c *PRProviderClient) UpdatePR(ctx context.Context, ref PRRef, req UpdatePRRequest) (PRInfo, error) {
	idStr, _, err := ref.idString()
	if err != nil {
		return PRInfo{}, err
	}
	title, desc := strings.TrimSpace(req.Title), req.Description
	state, target := strings.ToLower(strings.TrimSpace(req.State)), strings.TrimSpace(req.Target)
	if strings.ContainsAny(title+state+target, "\r\n\x00") {
		return PRInfo{}, errors.New("invalid pull request update fields")
	}
	method, path, payload := http.MethodPatch, "", map[string]any{}
	switch c.remote.Provider {
	case PRProviderGitHub, PRProviderGitea:
		path = c.repoPath("/pulls/" + idStr)
		if title != "" {
			payload["title"] = title
		}
		if desc != "" {
			payload["body"] = desc
		}
		if state != "" {
			payload["state"] = state
		}
		if target != "" {
			payload["base"] = target
		}
	case PRProviderGitLab:
		method, path = http.MethodPut, c.repoPath("/merge_requests/"+idStr)
		if title != "" {
			payload["title"] = title
		}
		if desc != "" {
			payload["description"] = desc
		}
		if target != "" {
			payload["target_branch"] = target
		}
		switch state {
		case "closed":
			payload["state_event"] = "close"
		case "open":
			payload["state_event"] = "reopen"
		}
	default:
		return PRInfo{}, fmt.Errorf("unsupported PR provider %q", c.remote.Provider)
	}
	if len(payload) == 0 {
		return PRInfo{}, errors.New("at least one PR field is required for update")
	}
	var r prWireResp
	if err := c.doJSON(ctx, method, path, payload, &r); err != nil {
		return PRInfo{}, err
	}
	return c.prInfoFromWire(r, "", target), nil
}

// ListPRs lists pull/merge requests on the remote repository with optional branch/state filters.
func (c *PRProviderClient) ListPRs(ctx context.Context, opts ListPRsOptions) ([]PRInfo, error) {
	state := strings.ToLower(strings.TrimSpace(opts.State))
	src := strings.TrimSpace(opts.SourceBranch)
	dst := strings.TrimSpace(opts.TargetBranch)
	q := url.Values{}
	var path string
	switch c.remote.Provider {
	case PRProviderGitea, PRProviderGitHub:
		if state == "" {
			state = "open"
		}
		q.Set("state", state)
		if c.remote.Provider == PRProviderGitHub {
			if src != "" {
				q.Set("head", c.remote.Namespace+":"+src)
			}
			if dst != "" {
				q.Set("base", dst)
			}
		}
		path = c.repoPath("/pulls") + "?" + q.Encode()
	case PRProviderGitLab:
		if state == "" || state == "open" {
			q.Set("state", "opened")
		} else {
			q.Set("state", state)
		}
		if src != "" {
			q.Set("source_branch", src)
		}
		if dst != "" {
			q.Set("target_branch", dst)
		}
		path = c.repoPath("/merge_requests") + "?" + q.Encode()
	default:
		return nil, fmt.Errorf("unsupported PR provider %q", c.remote.Provider)
	}
	var raw []prWireResp
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]PRInfo, 0, len(raw))
	for _, item := range raw {
		info := c.prInfoFromWire(item, "", "")
		if src != "" && info.SourceBranch != "" && info.SourceBranch != src {
			continue
		}
		if dst != "" && info.TargetBranch != "" && info.TargetBranch != dst {
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

func (c *PRProviderClient) prInfoFromWire(r prWireResp, fallbackSrc, fallbackDst string) PRInfo {
	num, webURL := r.ID, firstNonEmpty(r.WebURL, r.HTMLURL)
	if r.IID > 0 {
		num = r.IID
	} else if r.Number > 0 {
		num = r.Number
	}
	if len(r.Links.Self) > 0 {
		webURL = r.Links.Self[0].Href
	}
	return PRInfo{
		Provider:     string(c.remote.Provider),
		ID:           strconv.Itoa(r.ID),
		Number:       num,
		State:        normalizePRState(r.State, r.Merged),
		Title:        r.Title,
		WebURL:       webURL,
		SourceBranch: firstNonEmpty(r.SourceBranch, r.Head.Ref, fallbackSrc),
		TargetBranch: firstNonEmpty(r.TargetBranch, r.Base.Ref, fallbackDst),
	}
}

// GetPRStatus fetches live state, approval count, CI status, and web URL for a PR/MR.
func (c *PRProviderClient) GetPRStatus(ctx context.Context, ref PRRef) (PRStatus, error) {
	idStr, num, err := ref.idString()
	if err != nil {
		return PRStatus{}, err
	}
	suffix := prStatusPathSuffix(c.remote.Provider)
	var pr prWireResp
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath(suffix+idStr), nil, &pr); err != nil {
		return PRStatus{}, err
	}
	webURL := firstNonEmpty(pr.WebURL, pr.HTMLURL)
	if len(pr.Links.Self) > 0 {
		webURL = pr.Links.Self[0].Href
	}
	approvals, ci := c.fetchPRStatusDetails(ctx, idStr, pr)
	return PRStatus{
		Provider:  string(c.remote.Provider),
		Number:    num,
		State:     normalizePRState(pr.State, pr.Merged),
		Approvals: approvals,
		CIStatus:  ci,
		WebURL:    webURL,
		Title:     pr.Title,
	}, nil
}

func prStatusPathSuffix(provider PRProvider) string {
	switch provider {
	case PRProviderGitLab:
		return "/merge_requests/"
	case PRProviderBitbucket:
		return "/pull-requests/"
	case PRProviderGitHub, PRProviderGitea:
		return "/pulls/"
	default:
		return ""
	}
}

func (c *PRProviderClient) fetchPRStatusDetails(ctx context.Context, idStr string, pr prWireResp) (int, string) {
	switch c.remote.Provider {
	case PRProviderGitLab:
		return c.getGitLabPRStatus(ctx, idStr, pr)
	case PRProviderBitbucket:
		return c.getBitbucketPRStatus(ctx, pr)
	case PRProviderGitHub, PRProviderGitea:
		return c.getGitHubLikePRStatus(ctx, idStr, pr)
	default:
		return 0, "unknown"
	}
}

func (c *PRProviderClient) getGitLabPRStatus(ctx context.Context, idStr string, pr prWireResp) (int, string) {
	ci := "unknown"
	if pr.HeadPipeline != nil {
		ci = normalizeCIStatus(pr.HeadPipeline.Status)
	}
	var app struct {
		ApprovedBy []json.RawMessage `json:"approved_by"`
	}
	_ = c.doJSON(ctx, http.MethodGet, c.repoPath("/merge_requests/"+idStr+"/approvals"), nil, &app)
	return len(app.ApprovedBy), ci
}

func (c *PRProviderClient) getBitbucketPRStatus(ctx context.Context, pr prWireResp) (int, string) {
	approvals := 0
	for _, r := range pr.Reviewers {
		if r.Approved || strings.EqualFold(r.Status, "APPROVED") {
			approvals++
		}
	}
	ci := "unknown"
	sha := strings.TrimSpace(pr.FromRef.LatestCommit)
	if sha == "" {
		return approvals, ci
	}
	var builds struct{ Values []struct{ State string } }
	if c.doJSON(ctx, http.MethodGet, "/rest/build-status/1.0/commits/"+url.PathEscape(sha), nil, &builds) != nil {
		return approvals, ci
	}
	for _, b := range builds.Values {
		ci = combineCIStatus(ci, normalizeCIStatus(b.State))
	}
	return approvals, ci
}

type githubLikeReviewWire struct {
	State string
	User  struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
}

func (c *PRProviderClient) getGitHubLikePRStatus(ctx context.Context, idStr string, pr prWireResp) (int, string) {
	approvals := 0
	var reviews []githubLikeReviewWire
	if c.doJSON(ctx, http.MethodGet, c.repoPath("/pulls/"+idStr+"/reviews"), nil, &reviews) == nil {
		approvals = countGitHubLikeApprovals(reviews)
	}
	ci := "unknown"
	if sha := strings.TrimSpace(pr.Head.SHA); sha != "" {
		var combined struct{ State string }
		if c.doJSON(ctx, http.MethodGet, c.repoPath("/commits/"+url.PathEscape(sha)+"/status"), nil, &combined) == nil {
			ci = normalizeCIStatus(combined.State)
		}
	}
	return approvals, ci
}

func countGitHubLikeApprovals(reviews []githubLikeReviewWire) int {
	latest := make(map[string]string, len(reviews))
	for _, rev := range reviews {
		st := strings.ToUpper(strings.TrimSpace(rev.State))
		if st != "APPROVED" && st != "CHANGES_REQUESTED" && st != "REQUEST_CHANGES" && st != "DISMISSED" {
			continue
		}
		if user := strings.ToLower(firstNonEmpty(rev.User.Login, rev.User.Username)); user != "" {
			latest[user] = st
		}
	}
	approvals := 0
	for _, st := range latest {
		if st == "APPROVED" {
			approvals++
		}
	}
	return approvals
}

func normalizeCIStatus(raw string) string {
	return firstNonEmpty(prCIStatusMap[strings.ToLower(strings.TrimSpace(raw))], "unknown")
}

func combineCIStatus(current, next string) string {
	if next == "failed" || (next == "running" && current != "failed") || (next == "success" && current == "unknown") {
		return next
	}
	return current
}

type prCommentCollector struct {
	out  []PRReviewComment
	seen map[int64]bool
}

func newPRCommentCollector() *prCommentCollector {
	return &prCommentCollector{
		out:  make([]PRReviewComment, 0),
		seen: make(map[int64]bool),
	}
}

func (col *prCommentCollector) walk(n *prCommentWire, fp string, ln int) {
	if n == nil || n.System || len(col.out) >= 200 || (n.ID != 0 && col.seen[n.ID]) {
		return
	}
	col.seen[n.ID] = true
	fp, ln = resolveCommentLocation(n, fp, ln)
	created := n.CreatedAt
	if created == "" && n.CreatedDate > 0 {
		created = time.UnixMilli(n.CreatedDate).UTC().Format(time.RFC3339)
	}
	col.out = append(col.out, PRReviewComment{
		CommentID: strconv.FormatInt(n.ID, 10),
		Author:    firstNonEmpty(n.Author.Username, n.Author.Slug, n.Author.Name, n.Author.DisplayName, n.User.Login, n.User.Username),
		FilePath:  fp,
		Line:      ln,
		Body:      firstNonEmpty(n.Body, n.Text),
		CreatedAt: created,
	})
	for i := range n.Comments {
		col.walk(&n.Comments[i], fp, ln)
	}
}

func resolveCommentLocation(n *prCommentWire, fp string, ln int) (string, int) {
	if n.Position != nil {
		fp = firstNonEmpty(n.Position.NewPath, n.Position.OldPath)
		ln = n.Position.NewLine
		if ln == 0 {
			ln = n.Position.OldLine
		}
		return fp, ln
	}
	fp = firstNonEmpty(fp, n.Path)
	if ln == 0 {
		ln = int(n.Line)
	}
	if ln == 0 {
		ln = int(n.OriginalLine)
	}
	return fp, ln
}

// ListPRComments fetches reviewer comments and inline review notes for a PR/MR.
func (c *PRProviderClient) ListPRComments(ctx context.Context, ref PRRef) ([]PRReviewComment, error) {
	idStr, _, err := ref.idString()
	if err != nil {
		return nil, err
	}
	col := newPRCommentCollector()
	switch c.remote.Provider {
	case PRProviderGitLab:
		err = c.listGitLabPRComments(ctx, idStr, col)
	case PRProviderBitbucket:
		err = c.listBitbucketPRComments(ctx, idStr, col)
	case PRProviderGitHub:
		err = c.listGitHubPRComments(ctx, idStr, col)
	case PRProviderGitea:
		err = c.listGiteaPRComments(ctx, idStr, col)
	}
	if err != nil {
		return nil, err
	}
	return col.out, nil
}

func (c *PRProviderClient) listGitLabPRComments(ctx context.Context, idStr string, col *prCommentCollector) error {
	var discs []struct{ Notes []prCommentWire }
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/merge_requests/"+idStr+"/discussions"), nil, &discs); err != nil {
		return err
	}
	for i := range discs {
		for j := range discs[i].Notes {
			col.walk(&discs[i].Notes[j], "", 0)
		}
	}
	return nil
}

func (c *PRProviderClient) listBitbucketPRComments(ctx context.Context, idStr string, col *prCommentCollector) error {
	var resp struct {
		Values []struct {
			Action                 string
			Comment, CommentAnchor *prCommentWire
		}
	}
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/pull-requests/"+idStr+"/activities"), nil, &resp); err != nil {
		return err
	}
	for _, act := range resp.Values {
		if !strings.EqualFold(act.Action, "COMMENTED") || act.Comment == nil {
			continue
		}
		fp, ln := "", 0
		if act.CommentAnchor != nil {
			fp, ln = act.CommentAnchor.Path, int(act.CommentAnchor.Line)
		}
		col.walk(act.Comment, fp, ln)
	}
	return nil
}

func (c *PRProviderClient) listGitHubPRComments(ctx context.Context, idStr string, col *prCommentCollector) error {
	var rev, iss []prCommentWire
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/pulls/"+idStr+"/comments"), nil, &rev); err != nil {
		return err
	}
	_ = c.doJSON(ctx, http.MethodGet, c.repoPath("/issues/"+idStr+"/comments"), nil, &iss)
	for i := range rev {
		col.walk(&rev[i], "", 0)
	}
	for i := range iss {
		col.walk(&iss[i], "", 0)
	}
	return nil
}

func (c *PRProviderClient) listGiteaPRComments(ctx context.Context, idStr string, col *prCommentCollector) error {
	var iss []prCommentWire
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("/issues/"+idStr+"/comments"), nil, &iss); err != nil {
		return err
	}
	for i := range iss {
		col.walk(&iss[i], "", 0)
	}
	return nil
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

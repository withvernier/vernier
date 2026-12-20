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

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// User represents a minimal GitHub user actor returned by REST v3.
type User struct {
	Login string `json:"login"`
	Type  string `json:"type,omitempty"`
}

// Label represents a GitHub issue label.
type Label struct {
	Name string `json:"name"`
}

// Issue represents a GitHub Issue returned by REST API v3.
type Issue struct {
	ID          int64           `json:"id"`
	Number      int             `json:"number"`
	State       string          `json:"state"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	HTMLURL     string          `json:"html_url,omitempty"`
	User        *User           `json:"user,omitempty"`
	Labels      []Label         `json:"labels,omitempty"`
	Assignees   []User          `json:"assignees,omitempty"`
	Comments    int             `json:"comments,omitempty"`
	CreatedAt   string          `json:"created_at,omitempty"`
	UpdatedAt   string          `json:"updated_at,omitempty"`
	ClosedAt    string          `json:"closed_at,omitempty"`
	PullRequest json.RawMessage `json:"pull_request,omitempty"`
}

// IsPullRequest reports whether this item from /issues is actually a pull request.
func (i Issue) IsPullRequest() bool {
	return len(i.PullRequest) > 0 && string(i.PullRequest) != "null"
}

// LabelNames returns the slice of label names on i.
func (i Issue) LabelNames() []string {
	if len(i.Labels) == 0 {
		return nil
	}
	out := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		if name := strings.TrimSpace(l.Name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// Comment represents a GitHub Issue comment returned by REST API v3.
type Comment struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	HTMLURL   string `json:"html_url,omitempty"`
	User      *User  `json:"user,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ListIssuesOptions configures GET /repos/{owner}/{repo}/issues.
type ListIssuesOptions struct {
	Repository string
	State      string
	Labels     string
	Since      string
	Sort       string
	Direction  string
	Page       int
	PerPage    int
}

// ListCommentsOptions configures GET /repos/{owner}/{repo}/issues/{number}/comments.
type ListCommentsOptions struct {
	Since   string
	Page    int
	PerPage int
}

// CreateIssueRequest configures POST /repos/{owner}/{repo}/issues.
type CreateIssueRequest struct {
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
}

// UpdateIssueRequest configures PATCH /repos/{owner}/{repo}/issues/{number}.
type UpdateIssueRequest struct {
	Title     *string  `json:"title,omitempty"`
	Body      *string  `json:"body,omitempty"`
	State     *string  `json:"state,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
}

// SearchIssuesResult represents GET /search/issues output.
type SearchIssuesResult struct {
	TotalCount        int     `json:"total_count"`
	IncompleteResults bool    `json:"incomplete_results,omitempty"`
	Items             []Issue `json:"items"`
}

// ListIssues fetches non-PR issues for a repository.
func (c *Client) ListIssues(ctx context.Context, opts ListIssuesOptions) ([]Issue, error) {
	owner, repo, err := c.resolveRepo(opts.Repository)
	if err != nil {
		return nil, err
	}
	state := strings.ToLower(strings.TrimSpace(opts.State))
	if state == "" {
		state = "open"
	}
	if state != "open" && state != "closed" && state != "all" {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "state должен быть open, closed или all"}
	}
	q := url.Values{}
	q.Set("state", state)
	if labels := strings.TrimSpace(opts.Labels); labels != "" {
		q.Set("labels", labels)
	}
	if since := strings.TrimSpace(opts.Since); since != "" {
		q.Set("since", since)
	}
	if sortBy := strings.TrimSpace(opts.Sort); sortBy != "" {
		q.Set("sort", sortBy)
	}
	if dir := strings.TrimSpace(opts.Direction); dir != "" {
		q.Set("direction", dir)
	}
	if opts.Page > 0 {
		q.Set("page", strconv.Itoa(opts.Page))
	}
	perPage := clampPerPage(opts.PerPage, 30)
	q.Set("per_page", strconv.Itoa(perPage))

	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?%s", c.base, url.PathEscape(owner), url.PathEscape(repo), q.Encode())
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return nil, err
	}
	var raw []Issue
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать список GitHub issues"}
	}
	issues := make([]Issue, 0, len(raw))
	for _, it := range raw {
		if !it.IsPullRequest() {
			issues = append(issues, it)
		}
	}
	return issues, nil
}

// GetIssue fetches one issue by repository and number.
func (c *Client) GetIssue(ctx context.Context, repository string, number int) (Issue, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return Issue{}, err
	}
	if number <= 0 {
		return Issue{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.base, url.PathEscape(owner), url.PathEscape(repo), number)
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return Issue{}, err
	}
	var issue Issue
	if err := json.Unmarshal(data, &issue); err != nil || issue.Number <= 0 {
		return Issue{}, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать GitHub issue"}
	}
	return issue, nil
}

// ListComments fetches comments for one issue.
func (c *Client) ListComments(ctx context.Context, repository string, number int, opts ListCommentsOptions) ([]Comment, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	q := url.Values{}
	if since := strings.TrimSpace(opts.Since); since != "" {
		q.Set("since", since)
	}
	if opts.Page > 0 {
		q.Set("page", strconv.Itoa(opts.Page))
	}
	q.Set("per_page", strconv.Itoa(clampPerPage(opts.PerPage, 50)))

	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments?%s", c.base, url.PathEscape(owner), url.PathEscape(repo), number, q.Encode())
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return nil, err
	}
	var comments []Comment
	if err := json.Unmarshal(data, &comments); err != nil {
		return nil, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать комментарии GitHub issue"}
	}
	return comments, nil
}

// SearchIssues queries GET /search/issues scoped to the configured or overridden repository.
func (c *Client) SearchIssues(ctx context.Context, repository, query string, page, perPage int) (SearchIssuesResult, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return SearchIssuesResult{}, err
	}
	if err := validateText(query, "query", 512, false); err != nil {
		return SearchIssuesResult{}, err
	}
	fullQuery := strings.TrimSpace(query)
	if !strings.Contains(fullQuery, "repo:") {
		fullQuery = fmt.Sprintf("repo:%s/%s is:issue %s", owner, repo, fullQuery)
	} else if !strings.Contains(fullQuery, "is:issue") && !strings.Contains(fullQuery, "is:pr") {
		fullQuery = "is:issue " + fullQuery
	}
	q := url.Values{}
	q.Set("q", fullQuery)
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	q.Set("per_page", strconv.Itoa(clampPerPage(perPage, 25)))

	endpoint := fmt.Sprintf("%s/search/issues?%s", c.base, q.Encode())
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return SearchIssuesResult{}, err
	}
	var res SearchIssuesResult
	if err := json.Unmarshal(data, &res); err != nil {
		return SearchIssuesResult{}, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать результаты поиска GitHub"}
	}
	return res, nil
}

// CreateIssue creates a new GitHub issue via POST /repos/{owner}/{repo}/issues.
func (c *Client) CreateIssue(ctx context.Context, repository string, req CreateIssueRequest) (Issue, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return Issue{}, err
	}
	if err := validateText(req.Title, "title", maxTitleBytes, false); err != nil {
		return Issue{}, err
	}
	if err := validateText(req.Body, "body", maxBodyBytes, true); err != nil {
		return Issue{}, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", c.base, url.PathEscape(owner), url.PathEscape(repo))
	data, _, err := c.doJSON(ctx, http.MethodPost, endpoint, req, []int{http.StatusCreated}, maxResponseBytes, true)
	if err != nil {
		return Issue{}, err
	}
	var created Issue
	if err := json.Unmarshal(data, &created); err != nil || created.Number <= 0 {
		return Issue{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusCreated,
			Message:    "GitHub сообщил о создании issue, проверьте его номер перед повтором",
		}
	}
	return created, nil
}

// UpdateIssue updates an existing GitHub issue via PATCH /repos/{owner}/{repo}/issues/{number}.
func (c *Client) UpdateIssue(ctx context.Context, repository string, number int, req UpdateIssueRequest) (Issue, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return Issue{}, err
	}
	if number <= 0 {
		return Issue{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	if req.Title != nil {
		if err := validateText(*req.Title, "title", maxTitleBytes, false); err != nil {
			return Issue{}, err
		}
	}
	if req.Body != nil {
		if err := validateText(*req.Body, "body", maxBodyBytes, true); err != nil {
			return Issue{}, err
		}
	}
	if req.State != nil {
		st := strings.ToLower(strings.TrimSpace(*req.State))
		if st != "open" && st != "closed" {
			return Issue{}, &APIError{Kind: ErrorKindValidation, Message: "state должен быть open или closed"}
		}
		req.State = &st
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.base, url.PathEscape(owner), url.PathEscape(repo), number)
	data, _, err := c.doJSON(ctx, http.MethodPatch, endpoint, req, []int{http.StatusOK}, maxResponseBytes, true)
	if err != nil {
		return Issue{}, err
	}
	var updated Issue
	if err := json.Unmarshal(data, &updated); err != nil || updated.Number <= 0 {
		return Issue{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusOK,
			Message:    "GitHub сообщил об обновлении issue, но ответ некорректен",
		}
	}
	return updated, nil
}

// PostComment publishes a comment to a GitHub issue via POST /repos/{owner}/{repo}/issues/{number}/comments.
func (c *Client) PostComment(ctx context.Context, repository string, number int, body string) (Comment, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return Comment{}, err
	}
	if number <= 0 {
		return Comment{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	if err := validateText(body, "body", maxBodyBytes, false); err != nil {
		return Comment{}, err
	}
	payload := struct {
		Body string `json:"body"`
	}{Body: body}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", c.base, url.PathEscape(owner), url.PathEscape(repo), number)
	data, _, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, []int{http.StatusCreated}, maxCommentRespBytes, true)
	if err != nil {
		return Comment{}, err
	}
	var created Comment
	if err := json.Unmarshal(data, &created); err != nil || created.ID <= 0 || !commentIDRe.MatchString(strconv.FormatInt(created.ID, 10)) {
		return Comment{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusCreated,
			Message:    "GitHub сообщил о создании комментария, проверьте его идентификатор перед повтором",
		}
	}
	return created, nil
}

// SetLabels replaces all labels on a GitHub issue via PUT /repos/{owner}/{repo}/issues/{number}/labels.
func (c *Client) SetLabels(ctx context.Context, repository string, number int, labels []string) ([]Label, error) {
	owner, repo, err := c.resolveRepo(repository)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	cleaned := make([]string, 0, len(labels))
	for _, raw := range labels {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if err := validateText(name, "label", 128, false); err != nil {
			return nil, err
		}
		cleaned = append(cleaned, name)
	}
	payload := struct {
		Labels []string `json:"labels"`
	}{Labels: cleaned}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/labels", c.base, url.PathEscape(owner), url.PathEscape(repo), number)
	data, _, err := c.doJSON(ctx, http.MethodPut, endpoint, payload, []int{http.StatusOK}, maxResponseBytes, true)
	if err != nil {
		return nil, err
	}
	var updated []Label
	if err := json.Unmarshal(data, &updated); err != nil {
		return nil, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusOK,
			Message:    "GitHub сообщил об обновлении меток, но ответ некорректен",
		}
	}
	return updated, nil
}

func clampPerPage(v, def int) int {
	if v <= 0 {
		return def
	}
	if v > 100 {
		return 100
	}
	return v
}

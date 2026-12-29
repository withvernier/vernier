package github

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// SignalV1Schema is the canonical Signal v1 schema version expected by Vernier Core.
	SignalV1Schema = "signal.v1"
	// SignalV1Observe records or updates an external GitHub observation.
	SignalV1Observe = "observe"
	// SignalV1Withdraw records deletion or withdrawal of a previously observed GitHub item.
	SignalV1Withdraw = "withdraw"

	maxSignalTitleRunes  = 180
	maxSignalTextRunes   = 4000
	maxSignalAuthorRunes = 128
)

var (
	htmlScriptStyleRe = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
	htmlCommentRe     = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlDoctypeRe     = regexp.MustCompile(`(?is)<!doctype[^>]*>`)
	htmlTagRe         = regexp.MustCompile(`(?s)</?[a-zA-Z!/?][^>]*>`)
	htmlTagPrefixRe   = regexp.MustCompile(`<([a-zA-Z/!?])`)
	multiSpaceRe      = regexp.MustCompile(`[ \t]{2,}`)
	multiNewlineRe    = regexp.MustCompile(`\n{3,}`)
)

// SignalV1Author mirrors Vernier Core's Signal v1 author object.
type SignalV1Author struct {
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"`
}

// SignalV1 mirrors Vernier Core's Signal v1 envelope contract (schema: "signal.v1").
type SignalV1 struct {
	Schema   string         `json:"schema"`
	Op       string         `json:"op"`
	Item     string         `json:"item"`
	Revision string         `json:"revision"`
	Replaces string         `json:"replaces"`
	Thread   string         `json:"thread,omitempty"`
	Title    string         `json:"title,omitempty"`
	Text     string         `json:"text,omitempty"`
	Author   SignalV1Author `json:"author,omitzero"`
	Path     string         `json:"path,omitempty"`
}

// GitHubIssueSignalInput describes an inbound GitHub issue to convert into Signal v1.
type GitHubIssueSignalInput struct {
	Repository  string `json:"repository"`
	IssueNumber int    `json:"issue_number"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	State       string `json:"state,omitempty"`
	AuthorLabel string `json:"author_label,omitempty"`
	AuthorKind  string `json:"author_kind,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Replaces    string `json:"replaces,omitempty"`
}

// GitHubCommentSignalInput describes an inbound GitHub issue comment to convert into Signal v1.
type GitHubCommentSignalInput struct {
	Repository  string `json:"repository"`
	IssueNumber int    `json:"issue_number"`
	IssueTitle  string `json:"issue_title,omitempty"`
	CommentID   string `json:"comment_id"`
	Body        string `json:"body"`
	AuthorLabel string `json:"author_label,omitempty"`
	AuthorKind  string `json:"author_kind,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Replaces    string `json:"replaces,omitempty"`
}

// GitHubWithdrawInput describes a deleted/withdrawn GitHub issue or comment.
type GitHubWithdrawInput struct {
	Repository  string `json:"repository"`
	IssueNumber int    `json:"issue_number"`
	CommentID   string `json:"comment_id,omitempty"`
	Replaces    string `json:"replaces"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

// SignalMapGitHubParams is the JSON-RPC request payload for signal/map_github.
type SignalMapGitHubParams struct {
	Op                  string                    `json:"op,omitempty"`
	Issue               *GitHubIssueSignalInput   `json:"issue,omitempty"`
	Comment             *GitHubCommentSignalInput `json:"comment,omitempty"`
	Withdraw            *GitHubWithdrawInput      `json:"withdraw,omitempty"`
	PublishedCommentIDs []string                  `json:"published_comment_ids,omitempty"`
}

// SignalMapGitHubResult is the JSON-RPC response payload for signal/map_github.
type SignalMapGitHubResult struct {
	Skipped    bool      `json:"skipped,omitempty"`
	SkipReason string    `json:"skip_reason,omitempty"`
	Signal     *SignalV1 `json:"signal,omitempty"`
}

// FlexLabels accepts either a JSON string ("a,b") or string array (["a","b"]).
type FlexLabels []string

// UnmarshalJSON decodes a string or []string into FlexLabels.
func (f *FlexLabels) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if strings.TrimSpace(s) == "" {
			*f = nil
			return nil
		}
		parts := strings.Split(s, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		*f = out
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	out := make([]string, 0, len(list))
	for _, p := range list {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	*f = out
	return nil
}

// String joins labels as a comma-separated query parameter.
func (f FlexLabels) String() string { return joinCleanLabels(f) }

// PollIssuesParams is the JSON-RPC request payload for github/poll_issues.
type PollIssuesParams struct {
	Repository          string     `json:"repository,omitempty"`
	Since               string     `json:"since,omitempty"`
	Labels              FlexLabels `json:"labels,omitempty"`
	State               string     `json:"state,omitempty"`
	PerPage             int        `json:"per_page,omitempty"`
	Limit               int        `json:"limit,omitempty"`
	IncludeComments     *bool      `json:"include_comments,omitempty"`
	PublishedCommentIDs []string   `json:"published_comment_ids,omitempty"`
}

// PollIssuesResult is the JSON-RPC response payload for github/poll_issues.
type PollIssuesResult struct {
	Repository  string     `json:"repository"`
	Signals     []SignalV1 `json:"signals"`
	Issues      []Issue    `json:"issues"`
	NextSince   string     `json:"next_since,omitempty"`
	Skipped     int        `json:"skipped,omitempty"`
	SkippedEcho int        `json:"skipped_echo,omitempty"`
}

// ShouldSkipEcho reports whether commentID was published by Vernier itself.
func ShouldSkipEcho(commentID string, publishedIDs []string) bool {
	target := strings.TrimSpace(commentID)
	if target == "" {
		return false
	}
	for _, id := range publishedIDs {
		if strings.TrimSpace(id) == target {
			return true
		}
	}
	return false
}

// GitHubIssueItemID builds the canonical Signal v1 item identifier for a GitHub issue.
func GitHubIssueItemID(owner, repo string, number int) string {
	return fmt.Sprintf("github:%s/%s:issue:%d", owner, repo, number)
}

// GitHubCommentItemID builds the canonical Signal v1 item identifier for a GitHub comment.
func GitHubCommentItemID(owner, repo string, number int, commentID string) string {
	return fmt.Sprintf("github:%s/%s:issue:%d:comment:%s", owner, repo, number, commentID)
}

// MapGitHubIssueToSignalV1 converts an inbound GitHub issue into a Signal v1 "observe" envelope.
func MapGitHubIssueToSignalV1(in GitHubIssueSignalInput) (SignalV1, error) {
	owner, repo, err := ParseRepo(in.Repository)
	if err != nil {
		return SignalV1{}, errors.New("github signal: invalid repository")
	}
	if in.IssueNumber <= 0 {
		return SignalV1{}, errors.New("github signal: invalid issue_number")
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}
	cleanTitle := sanitizeSingleLine(in.Title)
	text := sanitizePlainText(in.Body)
	if text == "" {
		text = cleanTitle
	}
	text = clampRunes(text, maxSignalTextRunes)
	if text == "" {
		return SignalV1{}, errors.New("github signal: empty text after sanitization")
	}
	title := clampRunes(fmt.Sprintf("%s/%s#%d: %s", owner, repo, in.IssueNumber, cleanTitle), maxSignalTitleRunes)
	if cleanTitle == "" {
		title = clampRunes(fmt.Sprintf("%s/%s#%d", owner, repo, in.IssueNumber), maxSignalTitleRunes)
	}
	authorLabel := clampRunes(sanitizeSingleLine(in.AuthorLabel), maxSignalAuthorRunes)
	if authorLabel == "" {
		authorLabel = "GitHub User"
	}
	authorKind := normalizeAuthorKind(in.AuthorKind)
	item := GitHubIssueItemID(owner, repo, in.IssueNumber)
	thread := fmt.Sprintf("github:%s/%s#%d", owner, repo, in.IssueNumber)
	relPath := fmt.Sprintf("%s/%s/issues/%d", owner, repo, in.IssueNumber)
	revision := computeSignalRevision(SignalV1Observe, item, replaces, strings.TrimSpace(in.UpdatedAt), strings.TrimSpace(in.State), title, text, authorLabel, authorKind)

	return SignalV1{
		Schema:   SignalV1Schema,
		Op:       SignalV1Observe,
		Item:     item,
		Revision: revision,
		Replaces: replaces,
		Thread:   thread,
		Title:    title,
		Text:     text,
		Author:   SignalV1Author{Label: authorLabel, Kind: authorKind},
		Path:     relPath,
	}, nil
}

// MapGitHubCommentToSignalV1 converts an inbound GitHub comment into a Signal v1 "observe" envelope.
func MapGitHubCommentToSignalV1(in GitHubCommentSignalInput) (SignalV1, error) {
	owner, repo, err := ParseRepo(in.Repository)
	if err != nil {
		return SignalV1{}, errors.New("github signal: invalid repository")
	}
	if in.IssueNumber <= 0 {
		return SignalV1{}, errors.New("github signal: invalid issue_number")
	}
	cid := strings.TrimSpace(in.CommentID)
	if !commentIDRe.MatchString(cid) {
		return SignalV1{}, errors.New("github signal: invalid comment_id")
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}
	text := clampRunes(sanitizePlainText(in.Body), maxSignalTextRunes)
	if text == "" {
		return SignalV1{}, errors.New("github signal: empty comment text after sanitization")
	}
	cleanSummary := sanitizeSingleLine(in.IssueTitle)
	var title string
	if cleanSummary != "" {
		title = clampRunes(fmt.Sprintf("%s/%s#%d: %s", owner, repo, in.IssueNumber, cleanSummary), maxSignalTitleRunes)
	} else {
		title = clampRunes(fmt.Sprintf("%s/%s#%d comment #%s", owner, repo, in.IssueNumber, cid), maxSignalTitleRunes)
	}
	authorLabel := clampRunes(sanitizeSingleLine(in.AuthorLabel), maxSignalAuthorRunes)
	if authorLabel == "" {
		authorLabel = "GitHub User"
	}
	authorKind := normalizeAuthorKind(in.AuthorKind)
	item := GitHubCommentItemID(owner, repo, in.IssueNumber, cid)
	thread := fmt.Sprintf("github:%s/%s#%d", owner, repo, in.IssueNumber)
	relPath := fmt.Sprintf("%s/%s/issues/%d#issuecomment-%s", owner, repo, in.IssueNumber, cid)
	revision := computeSignalRevision(SignalV1Observe, item, replaces, strings.TrimSpace(in.UpdatedAt), title, text, authorLabel, authorKind)

	return SignalV1{
		Schema:   SignalV1Schema,
		Op:       SignalV1Observe,
		Item:     item,
		Revision: revision,
		Replaces: replaces,
		Thread:   thread,
		Title:    title,
		Text:     text,
		Author:   SignalV1Author{Label: authorLabel, Kind: authorKind},
		Path:     relPath,
	}, nil
}

// MapGitHubWithdrawToSignalV1 builds a Signal v1 "withdraw" tombstone envelope.
func MapGitHubWithdrawToSignalV1(in GitHubWithdrawInput) (SignalV1, error) {
	owner, repo, err := ParseRepo(in.Repository)
	if err != nil {
		return SignalV1{}, errors.New("github signal: invalid repository")
	}
	if in.IssueNumber <= 0 {
		return SignalV1{}, errors.New("github signal: invalid issue_number")
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}
	cid := strings.TrimSpace(in.CommentID)
	var item, relPath string
	if cid != "" {
		if !commentIDRe.MatchString(cid) {
			return SignalV1{}, errors.New("github signal: invalid comment_id")
		}
		item = GitHubCommentItemID(owner, repo, in.IssueNumber, cid)
		relPath = fmt.Sprintf("%s/%s/issues/%d#issuecomment-%s", owner, repo, in.IssueNumber, cid)
	} else {
		item = GitHubIssueItemID(owner, repo, in.IssueNumber)
		relPath = fmt.Sprintf("%s/%s/issues/%d", owner, repo, in.IssueNumber)
	}
	thread := fmt.Sprintf("github:%s/%s#%d", owner, repo, in.IssueNumber)
	revision := computeSignalRevision(SignalV1Withdraw, item, replaces, strings.TrimSpace(in.UpdatedAt))

	return SignalV1{
		Schema:   SignalV1Schema,
		Op:       SignalV1Withdraw,
		Item:     item,
		Revision: revision,
		Replaces: replaces,
		Thread:   thread,
		Path:     relPath,
	}, nil
}

// MapGitHubSignalRPC executes signal/map_github with anti-echo suppression.
func MapGitHubSignalRPC(params SignalMapGitHubParams, defaultRepo string) (SignalMapGitHubResult, error) {
	op := strings.TrimSpace(params.Op)
	if op == "" {
		if params.Withdraw != nil && params.Issue == nil && params.Comment == nil {
			op = SignalV1Withdraw
		} else {
			op = SignalV1Observe
		}
	}
	switch op {
	case SignalV1Observe:
		if params.Comment != nil {
			if ShouldSkipEcho(params.Comment.CommentID, params.PublishedCommentIDs) {
				return SignalMapGitHubResult{Skipped: true, SkipReason: "echo"}, nil
			}
			in := *params.Comment
			if strings.TrimSpace(in.Repository) == "" {
				in.Repository = defaultRepo
			}
			sig, err := MapGitHubCommentToSignalV1(in)
			if err != nil {
				return SignalMapGitHubResult{}, err
			}
			return SignalMapGitHubResult{Signal: &sig}, nil
		}
		if params.Issue != nil {
			in := *params.Issue
			if strings.TrimSpace(in.Repository) == "" {
				in.Repository = defaultRepo
			}
			sig, err := MapGitHubIssueToSignalV1(in)
			if err != nil {
				return SignalMapGitHubResult{}, err
			}
			return SignalMapGitHubResult{Signal: &sig}, nil
		}
		return SignalMapGitHubResult{}, errors.New("github signal: issue or comment payload is required for observe")
	case SignalV1Withdraw:
		if params.Withdraw == nil {
			return SignalMapGitHubResult{}, errors.New("github signal: withdraw payload is required for withdraw")
		}
		in := *params.Withdraw
		if strings.TrimSpace(in.Repository) == "" {
			in.Repository = defaultRepo
		}
		sig, err := MapGitHubWithdrawToSignalV1(in)
		if err != nil {
			return SignalMapGitHubResult{}, err
		}
		return SignalMapGitHubResult{Signal: &sig}, nil
	default:
		return SignalMapGitHubResult{}, fmt.Errorf("github signal: unsupported op %q", op)
	}
}

func normalizeAuthorKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "human", "user":
		return "human"
	case "bot", "external_ai":
		return "external_ai"
	default:
		return "unknown"
	}
}

func sanitizeSignalIdentifier(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.TrimSpace(raw) == "" || strings.ContainsFunc(raw, unicode.IsControl) || strings.ContainsRune(raw, '<') {
		return "", errors.New("github signal: invalid identifier")
	}
	return raw, nil
}

func computeSignalRevision(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s|", len(p), p)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))[:32]
}

func sanitizePlainText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = stripHTMLMarkup(s)
	s = html.UnescapeString(s)
	s = stripHTMLMarkup(s)
	s = htmlTagPrefixRe.ReplaceAllString(s, " $1")

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 0 || !utf8.ValidRune(r) {
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := multiSpaceRe.ReplaceAllString(b.String(), " ")
	lines := strings.Split(cleaned, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	cleaned = strings.Join(lines, "\n")
	cleaned = multiNewlineRe.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}

func sanitizeSingleLine(raw string) string {
	s := sanitizePlainText(raw)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func stripHTMLMarkup(s string) string {
	s = htmlScriptStyleRe.ReplaceAllString(s, " ")
	s = htmlCommentRe.ReplaceAllString(s, " ")
	s = htmlDoctypeRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, " ")
	return s
}

func clampRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return strings.TrimSpace(s)
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= limit {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

package jira

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

const (
	// SignalV1Schema is the canonical Signal v1 schema version expected by Vernier Core.
	SignalV1Schema = "signal.v1"

	// SignalV1Observe records or updates an external Jira observation.
	SignalV1Observe = "observe"
	// SignalV1Withdraw records deletion or withdrawal of a previously observed Jira item.
	SignalV1Withdraw = "withdraw"

	maxSignalTitleRunes  = 180
	maxSignalTextRunes   = 4000
	maxSignalAuthorRunes = 128
)

var (
	wikiBlockTagRe  = regexp.MustCompile(`\{(?:code|noformat|quote|panel|color)(?::[^}]*)?\}`)
	wikiLinkLabelRe = regexp.MustCompile(`\[([^|\[\]\r\n]+)\|([^\[\]\r\n]+)\]`)
	wikiLinkBareRe  = regexp.MustCompile(`\[(https?://[^\[\]\r\n]+)\]`)
	wikiHeadingRe   = regexp.MustCompile(`(?m)^h[1-6]\.\s+`)
	wikiEmbedRe     = regexp.MustCompile(`![^\s!\r\n][^!\r\n]{0,120}!`)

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
// Replaces is intentionally serialized even when empty because Core requires the field.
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

// JiraCommentInput describes an inbound Jira issue comment to convert into Signal v1.
type JiraCommentInput struct {
	IssueKey     string `json:"issue_key"`
	IssueSummary string `json:"issue_summary,omitempty"`
	CommentID    string `json:"comment_id"`
	Body         string `json:"body"`
	AuthorLabel  string `json:"author_label,omitempty"`
	AuthorKind   string `json:"author_kind,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	Replaces     string `json:"replaces,omitempty"`
	BasePath     string `json:"base_path,omitempty"`
}

// JiraWithdrawInput describes a deleted/withdrawn Jira comment to convert into Signal v1.
type JiraWithdrawInput struct {
	IssueKey  string `json:"issue_key"`
	CommentID string `json:"comment_id"`
	Replaces  string `json:"replaces"`
	UpdatedAt string `json:"updated_at,omitempty"`
	BasePath  string `json:"base_path,omitempty"`
}

// SignalMapJiraParams is the JSON-RPC request payload for signal/map_jira.
type SignalMapJiraParams struct {
	Op                  string             `json:"op,omitempty"`
	Comment             *JiraCommentInput  `json:"comment,omitempty"`
	Withdraw            *JiraWithdrawInput `json:"withdraw,omitempty"`
	PublishedCommentIDs []string           `json:"published_comment_ids,omitempty"`
}

// SignalMapJiraResult is the JSON-RPC response payload for signal/map_jira.
type SignalMapJiraResult struct {
	Skipped    bool      `json:"skipped,omitempty"`
	SkipReason string    `json:"skip_reason,omitempty"`
	Signal     *SignalV1 `json:"signal,omitempty"`
}

// ShouldSkipEcho reports whether commentID was published by Vernier itself
// and must be suppressed to prevent inbound/outbound echo loops.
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

// JiraCommentItemID builds the canonical stable Signal v1 item identifier.
func JiraCommentItemID(issueKey, commentID string) string {
	return "jira:" + issueKey + ":comment:" + commentID
}

// MapJiraCommentToSignalV1 converts an inbound Jira comment into a plain-text,
// rune-clamped Signal v1 "observe" envelope compatible with Core's ParseSignalV1.
func MapJiraCommentToSignalV1(in JiraCommentInput) (SignalV1, error) {
	issue := strings.TrimSpace(in.IssueKey)
	cid := strings.TrimSpace(in.CommentID)
	if !ValidIssue(issue) {
		return SignalV1{}, errors.New("jira signal: invalid issue_key")
	}
	if !commentIDRe.MatchString(cid) || len(cid) > 32 {
		return SignalV1{}, errors.New("jira signal: invalid comment_id")
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}

	text := clampRunes(sanitizePlainText(in.Body), maxSignalTextRunes)
	if text == "" {
		return SignalV1{}, errors.New("jira signal: empty text after sanitization")
	}

	title := buildSignalTitle(issue, cid, in.IssueSummary)
	authorLabel := clampRunes(sanitizeSingleLine(in.AuthorLabel), maxSignalAuthorRunes)
	if authorLabel == "" {
		authorLabel = "Jira User"
	}
	authorKind := normalizeAuthorKind(in.AuthorKind)

	item := JiraCommentItemID(issue, cid)
	thread := "jira:" + issue
	path := buildSignalRelativePath(in.BasePath, issue)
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
		Author: SignalV1Author{
			Label: authorLabel,
			Kind:  authorKind,
		},
		Path: path,
	}, nil
}

// MapJiraWithdrawToSignalV1 builds a Signal v1 "withdraw" tombstone envelope for a deleted Jira comment.
func MapJiraWithdrawToSignalV1(in JiraWithdrawInput) (SignalV1, error) {
	issue := strings.TrimSpace(in.IssueKey)
	cid := strings.TrimSpace(in.CommentID)
	if !ValidIssue(issue) {
		return SignalV1{}, errors.New("jira signal: invalid issue_key")
	}
	if !commentIDRe.MatchString(cid) || len(cid) > 32 {
		return SignalV1{}, errors.New("jira signal: invalid comment_id")
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}

	item := JiraCommentItemID(issue, cid)
	thread := "jira:" + issue
	path := buildSignalRelativePath(in.BasePath, issue)
	revision := computeSignalRevision(SignalV1Withdraw, item, replaces, strings.TrimSpace(in.UpdatedAt), "", "", "", "")

	return SignalV1{
		Schema:   SignalV1Schema,
		Op:       SignalV1Withdraw,
		Item:     item,
		Revision: revision,
		Replaces: replaces,
		Thread:   thread,
		Path:     path,
	}, nil
}

// MapJiraSignalRPC executes signal/map_jira with anti-echo suppression.
func MapJiraSignalRPC(params SignalMapJiraParams, defaultBasePath string) (SignalMapJiraResult, error) {
	op := strings.TrimSpace(params.Op)
	if op == "" {
		if params.Withdraw != nil && params.Comment == nil {
			op = SignalV1Withdraw
		} else {
			op = SignalV1Observe
		}
	}
	switch op {
	case SignalV1Observe:
		if params.Comment == nil {
			return SignalMapJiraResult{}, errors.New("jira signal: comment payload is required for observe")
		}
		if ShouldSkipEcho(params.Comment.CommentID, params.PublishedCommentIDs) {
			return SignalMapJiraResult{Skipped: true, SkipReason: "echo"}, nil
		}
		in := *params.Comment
		if strings.TrimSpace(in.BasePath) == "" {
			in.BasePath = defaultBasePath
		}
		sig, err := MapJiraCommentToSignalV1(in)
		if err != nil {
			return SignalMapJiraResult{}, err
		}
		return SignalMapJiraResult{Signal: &sig}, nil
	case SignalV1Withdraw:
		if params.Withdraw == nil {
			return SignalMapJiraResult{}, errors.New("jira signal: withdraw payload is required for withdraw")
		}
		in := *params.Withdraw
		if strings.TrimSpace(in.BasePath) == "" {
			in.BasePath = defaultBasePath
		}
		sig, err := MapJiraWithdrawToSignalV1(in)
		if err != nil {
			return SignalMapJiraResult{}, err
		}
		return SignalMapJiraResult{Signal: &sig}, nil
	default:
		return SignalMapJiraResult{}, fmt.Errorf("jira signal: unsupported op %q", op)
	}
}

func buildSignalTitle(issue, cid, summary string) string {
	cleanSummary := sanitizeSingleLine(summary)
	if cleanSummary == "" {
		return clampRunes(fmt.Sprintf("%s comment #%s", issue, cid), maxSignalTitleRunes)
	}
	return clampRunes(issue+": "+cleanSummary, maxSignalTitleRunes)
}

func buildSignalRelativePath(basePath, issue string) string {
	trimmed := strings.Trim(strings.TrimSpace(basePath), "/")
	if trimmed != "" && contextPathRe.MatchString("/"+trimmed) {
		return trimmed + "/browse/" + issue
	}
	return "browse/" + issue
}

func normalizeAuthorKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "human":
		return "human"
	case "external_ai":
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
		return "", errors.New("jira signal: invalid identifier")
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

// sanitizePlainText strips Jira wiki markup, HTML tags/comments, and control chars
// while preserving readable text and safe math comparisons like "a < b".
func sanitizePlainText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	// Strip Jira wiki formatting while retaining human-readable text.
	s = wikiBlockTagRe.ReplaceAllString(s, "\n")
	s = wikiLinkLabelRe.ReplaceAllString(s, "$1")
	s = wikiLinkBareRe.ReplaceAllString(s, "$1")
	s = wikiHeadingRe.ReplaceAllString(s, "")
	s = wikiEmbedRe.ReplaceAllString(s, "")

	// Strip HTML markup, unescape entities, and re-strip to neutralize double-encoded tags.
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

// Plugin wires the Jira REST v2 client and Signal v1 mapper to a pluginapi.Server.
type Plugin struct {
	server    *pluginapi.Server
	fdSecrets map[string]string

	mu     sync.RWMutex
	client *Client
}

// NewPlugin constructs a configured Plugin with lifecycle and capability RPC handlers.
func NewPlugin(fdSecrets map[string]string) (*Plugin, error) {
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	p := &Plugin{fdSecrets: cloneSecretMap(fdSecrets)}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
		Secrets:      cloneSecretMap(fdSecrets),
		OnInitialize: p.onInitialize,
		OnHealth:     p.onHealth,
		OnShutdown:   p.onShutdown,
	})
	if err != nil {
		return nil, err
	}
	if err := srv.Handle(pluginapi.MethodCommentPublish, p.handleCommentPublish); err != nil {
		return nil, err
	}
	if err := srv.Handle(MethodSignalMapJira, p.handleSignalMapJira); err != nil {
		return nil, err
	}
	p.server = srv
	return p, nil
}

// Server returns the underlying pluginapi.Server.
func (p *Plugin) Server() *pluginapi.Server { return p.server }

// Client returns the initialized Jira Client (nil before plugin/initialize).
func (p *Plugin) Client() *Client {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client
}

func (p *Plugin) onInitialize(_ context.Context, init pluginapi.InitContext) error {
	cfg, err := ConfigFromInit(init, p.fdSecrets)
	if err != nil {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	client, err := NewClient(cfg)
	if err != nil {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	p.mu.Lock()
	p.client = client
	p.fdSecrets = nil
	p.mu.Unlock()
	return nil
}

func (p *Plugin) onHealth(_ context.Context) (pluginapi.HealthResult, error) {
	if p.Client() == nil {
		return pluginapi.HealthResult{
			Status:  pluginapi.HealthStatusDegraded,
			Message: "jira client not initialized",
		}, nil
	}
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Message: "ready",
		Details: map[string]any{"configured": true},
	}, nil
}

func (p *Plugin) onShutdown(_ context.Context) error {
	p.mu.Lock()
	c := p.client
	p.client = nil
	p.fdSecrets = nil
	p.mu.Unlock()
	if c != nil {
		c.CloseIdleConnections()
	}
	return nil
}

func (p *Plugin) handleCommentPublish(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.CommentPublishParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid comment/publish params")
	}
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "jira client not initialized")
	}
	id, err := c.PostComment(ctx, params.IssueKey, params.Body)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return pluginapi.CommentPublishResult{
		CommentID: id,
		URL:       c.CommentURL(params.IssueKey, id),
	}, nil
}

func (p *Plugin) handleSignalMapJira(_ context.Context, raw json.RawMessage) (any, error) {
	var params SignalMapJiraParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid signal/map_jira params")
	}
	basePath := ""
	if c := p.Client(); c != nil {
		basePath = c.BasePath()
	}
	res, err := MapJiraSignalRPC(params, basePath)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	return res, nil
}

func cloneSecretMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

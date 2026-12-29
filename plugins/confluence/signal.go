package confluence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// SignalV1Schema is the canonical Signal v1 schema version expected by Vernier Core.
	SignalV1Schema = "signal.v1"
	// SignalV1Observe records or updates an external Confluence observation.
	SignalV1Observe = "observe"
	// SignalV1Withdraw records deletion or withdrawal of a previously observed Confluence item.
	SignalV1Withdraw = "withdraw"

	maxSignalTitleRunes  = 180
	maxSignalTextRunes   = 4000
	maxSignalAuthorRunes = 128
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

// ConfluencePageSignalInput describes an inbound Confluence page update for Signal v1.
type ConfluencePageSignalInput struct {
	SpaceKey    string `json:"space_key"`
	PageID      string `json:"page_id"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Version     int    `json:"version,omitempty"`
	AuthorLabel string `json:"author_label,omitempty"`
	AuthorKind  string `json:"author_kind,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Replaces    string `json:"replaces,omitempty"`
	BasePath    string `json:"base_path,omitempty"`
}

// ConfluenceCommentSignalInput describes an inbound Confluence comment for Signal v1.
type ConfluenceCommentSignalInput struct {
	SpaceKey    string `json:"space_key,omitempty"`
	PageID      string `json:"page_id"`
	PageTitle   string `json:"page_title,omitempty"`
	CommentID   string `json:"comment_id"`
	Body        string `json:"body"`
	AuthorLabel string `json:"author_label,omitempty"`
	AuthorKind  string `json:"author_kind,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Replaces    string `json:"replaces,omitempty"`
	BasePath    string `json:"base_path,omitempty"`
}

// ConfluenceWithdrawInput describes a deleted/withdrawn Confluence page or comment.
type ConfluenceWithdrawInput struct {
	SpaceKey  string `json:"space_key,omitempty"`
	PageID    string `json:"page_id"`
	CommentID string `json:"comment_id,omitempty"`
	Replaces  string `json:"replaces"`
	UpdatedAt string `json:"updated_at,omitempty"`
	BasePath  string `json:"base_path,omitempty"`
}

// SignalMapConfluenceParams is the JSON-RPC request payload for signal/map_confluence.
type SignalMapConfluenceParams struct {
	Op                  string                        `json:"op,omitempty"`
	Page                *ConfluencePageSignalInput    `json:"page,omitempty"`
	Comment             *ConfluenceCommentSignalInput `json:"comment,omitempty"`
	Withdraw            *ConfluenceWithdrawInput      `json:"withdraw,omitempty"`
	PublishedCommentIDs []string                      `json:"published_comment_ids,omitempty"`
}

// SignalMapConfluenceResult is the JSON-RPC response payload for signal/map_confluence.
type SignalMapConfluenceResult struct {
	Skipped    bool      `json:"skipped,omitempty"`
	SkipReason string    `json:"skip_reason,omitempty"`
	Signal     *SignalV1 `json:"signal,omitempty"`
}

// FlexStringList accepts either a comma-separated JSON string or a JSON string array.
type FlexStringList []string

// UnmarshalJSON decodes a string or []string into FlexStringList.
func (f *FlexStringList) UnmarshalJSON(data []byte) error {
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
		*f = extractStringList(s)
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*f = extractStringList(list)
	return nil
}

// PollUpdatesParams is the JSON-RPC request payload for confluence/poll_updates.
type PollUpdatesParams struct {
	SpaceKeys           FlexStringList `json:"space_keys,omitempty"`
	Spaces              FlexStringList `json:"spaces,omitempty"`
	Since               string         `json:"since,omitempty"`
	CQLFilter           string         `json:"cql_filter,omitempty"`
	IncludeComments     *bool          `json:"include_comments,omitempty"`
	PublishedCommentIDs []string       `json:"published_comment_ids,omitempty"`
	Limit               int            `json:"limit,omitempty"`
	PerPage             int            `json:"per_page,omitempty"`
}

// PollUpdatesResult is the JSON-RPC response payload for confluence/poll_updates.
type PollUpdatesResult struct {
	SpaceKeys   []string   `json:"space_keys,omitempty"`
	Signals     []SignalV1 `json:"signals"`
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

// ConfluencePageItemID builds the canonical Signal v1 item identifier for a Confluence page.
func ConfluencePageItemID(spaceKey, pageID string) string {
	sk := strings.TrimSpace(spaceKey)
	if sk == "" {
		sk = "default"
	}
	return fmt.Sprintf("confluence:%s:page:%s", sk, strings.TrimSpace(pageID))
}

// ConfluenceCommentItemID builds the canonical Signal v1 item identifier for a Confluence comment.
func ConfluenceCommentItemID(spaceKey, pageID, commentID string) string {
	sk := strings.TrimSpace(spaceKey)
	if sk == "" {
		sk = "default"
	}
	return fmt.Sprintf("confluence:%s:page:%s:comment:%s", sk, strings.TrimSpace(pageID), strings.TrimSpace(commentID))
}

// MapConfluencePageToSignalV1 converts an inbound Confluence page update into Signal v1.
func MapConfluencePageToSignalV1(in ConfluencePageSignalInput) (SignalV1, error) {
	pid := strings.TrimSpace(in.PageID)
	if !ValidContentID(pid) {
		return SignalV1{}, errors.New("confluence signal: invalid page_id")
	}
	sk := strings.TrimSpace(in.SpaceKey)
	if sk != "" && !ValidSpaceKey(sk) {
		return SignalV1{}, errors.New("confluence signal: invalid space_key")
	}
	if sk == "" {
		sk = "default"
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
		return SignalV1{}, errors.New("confluence signal: empty text after sanitization")
	}
	title := clampRunes(fmt.Sprintf("%s/%s: %s", sk, pid, cleanTitle), maxSignalTitleRunes)
	if cleanTitle == "" {
		title = clampRunes(fmt.Sprintf("%s/%s", sk, pid), maxSignalTitleRunes)
	}
	authorLabel := clampRunes(sanitizeSingleLine(in.AuthorLabel), maxSignalAuthorRunes)
	if authorLabel == "" {
		authorLabel = "Confluence User"
	}
	authorKind := normalizeAuthorKind(in.AuthorKind)
	item := ConfluencePageItemID(sk, pid)
	thread := fmt.Sprintf("confluence:%s:%s", sk, pid)
	relPath := buildConfluenceRelativePath(in.BasePath, pid)
	revision := computeSignalRevision(SignalV1Observe, item, replaces, fmt.Sprintf("v%d", in.Version), strings.TrimSpace(in.UpdatedAt), title, text, authorLabel, authorKind)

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

// MapConfluenceCommentToSignalV1 converts an inbound Confluence comment into Signal v1.
func MapConfluenceCommentToSignalV1(in ConfluenceCommentSignalInput) (SignalV1, error) {
	pid := strings.TrimSpace(in.PageID)
	cid := strings.TrimSpace(in.CommentID)
	if !ValidContentID(pid) {
		return SignalV1{}, errors.New("confluence signal: invalid page_id")
	}
	if !ValidContentID(cid) {
		return SignalV1{}, errors.New("confluence signal: invalid comment_id")
	}
	sk := strings.TrimSpace(in.SpaceKey)
	if sk != "" && !ValidSpaceKey(sk) {
		return SignalV1{}, errors.New("confluence signal: invalid space_key")
	}
	if sk == "" {
		sk = "default"
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}
	text := clampRunes(sanitizePlainText(in.Body), maxSignalTextRunes)
	if text == "" {
		return SignalV1{}, errors.New("confluence signal: empty comment text after sanitization")
	}
	cleanSummary := sanitizeSingleLine(in.PageTitle)
	title := clampRunes(fmt.Sprintf("%s/%s comment #%s", sk, pid, cid), maxSignalTitleRunes)
	if cleanSummary != "" {
		title = clampRunes(fmt.Sprintf("%s/%s: %s", sk, pid, cleanSummary), maxSignalTitleRunes)
	}
	authorLabel := clampRunes(sanitizeSingleLine(in.AuthorLabel), maxSignalAuthorRunes)
	if authorLabel == "" {
		authorLabel = "Confluence User"
	}
	authorKind := normalizeAuthorKind(in.AuthorKind)
	item := ConfluenceCommentItemID(sk, pid, cid)
	thread := fmt.Sprintf("confluence:%s:%s", sk, pid)
	relPath := buildConfluenceRelativePath(in.BasePath, pid)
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

// MapConfluenceWithdrawToSignalV1 builds a Signal v1 "withdraw" tombstone envelope.
func MapConfluenceWithdrawToSignalV1(in ConfluenceWithdrawInput) (SignalV1, error) {
	pid := strings.TrimSpace(in.PageID)
	if !ValidContentID(pid) {
		return SignalV1{}, errors.New("confluence signal: invalid page_id")
	}
	sk := strings.TrimSpace(in.SpaceKey)
	if sk != "" && !ValidSpaceKey(sk) {
		return SignalV1{}, errors.New("confluence signal: invalid space_key")
	}
	if sk == "" {
		sk = "default"
	}
	replaces, err := sanitizeSignalIdentifier(in.Replaces)
	if err != nil {
		return SignalV1{}, err
	}
	cid := strings.TrimSpace(in.CommentID)
	var item string
	if cid != "" {
		if !ValidContentID(cid) {
			return SignalV1{}, errors.New("confluence signal: invalid comment_id")
		}
		item = ConfluenceCommentItemID(sk, pid, cid)
	} else {
		item = ConfluencePageItemID(sk, pid)
	}
	thread := fmt.Sprintf("confluence:%s:%s", sk, pid)
	relPath := buildConfluenceRelativePath(in.BasePath, pid)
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

// MapConfluenceSignalRPC executes signal/map_confluence with anti-echo suppression.
func MapConfluenceSignalRPC(params SignalMapConfluenceParams, defaultBasePath string) (SignalMapConfluenceResult, error) {
	op := strings.TrimSpace(params.Op)
	if op == "" {
		if params.Withdraw != nil && params.Page == nil && params.Comment == nil {
			op = SignalV1Withdraw
		} else {
			op = SignalV1Observe
		}
	}
	switch op {
	case SignalV1Observe:
		if params.Comment != nil {
			if ShouldSkipEcho(params.Comment.CommentID, params.PublishedCommentIDs) {
				return SignalMapConfluenceResult{Skipped: true, SkipReason: "echo"}, nil
			}
			in := *params.Comment
			if strings.TrimSpace(in.BasePath) == "" {
				in.BasePath = defaultBasePath
			}
			sig, err := MapConfluenceCommentToSignalV1(in)
			if err != nil {
				return SignalMapConfluenceResult{}, err
			}
			return SignalMapConfluenceResult{Signal: &sig}, nil
		}
		if params.Page != nil {
			in := *params.Page
			if strings.TrimSpace(in.BasePath) == "" {
				in.BasePath = defaultBasePath
			}
			sig, err := MapConfluencePageToSignalV1(in)
			if err != nil {
				return SignalMapConfluenceResult{}, err
			}
			return SignalMapConfluenceResult{Signal: &sig}, nil
		}
		return SignalMapConfluenceResult{}, errors.New("confluence signal: page or comment payload is required for observe")
	case SignalV1Withdraw:
		if params.Withdraw == nil {
			return SignalMapConfluenceResult{}, errors.New("confluence signal: withdraw payload is required for withdraw")
		}
		in := *params.Withdraw
		if strings.TrimSpace(in.BasePath) == "" {
			in.BasePath = defaultBasePath
		}
		sig, err := MapConfluenceWithdrawToSignalV1(in)
		if err != nil {
			return SignalMapConfluenceResult{}, err
		}
		return SignalMapConfluenceResult{Signal: &sig}, nil
	default:
		return SignalMapConfluenceResult{}, fmt.Errorf("confluence signal: unsupported op %q", op)
	}
}

func buildConfluenceRelativePath(basePath, pageID string) string {
	trimmed := strings.Trim(strings.TrimSpace(basePath), "/")
	if trimmed != "" && contextPathRe.MatchString("/"+trimmed) {
		return trimmed + "/pages/" + pageID
	}
	return "pages/" + pageID
}

func normalizeAuthorKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "human", "known", "user":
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
		return "", errors.New("confluence signal: invalid identifier")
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

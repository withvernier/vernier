package mail

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"vernier/pkg/pluginapi"
)

// ErrorKind categorizes mail plugin errors for structured JSON-RPC responses.
type ErrorKind string

const (
	ErrorKindValidation ErrorKind = "validation"
	ErrorKindAuth       ErrorKind = "auth"
	ErrorKindForbidden  ErrorKind = "forbidden"
	ErrorKindNotFound   ErrorKind = "not_found"
	ErrorKindLimit      ErrorKind = "limit"
	ErrorKindUpstream   ErrorKind = "upstream"
)

// APIError is a sanitized, user-facing error produced by the mail client.
type APIError struct {
	Kind       ErrorKind
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("mail (%s, HTTP %d): %s", e.Kind, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("mail (%s): %s", e.Kind, e.Message)
}

// DistinguishedFolderIDs lists standard Exchange folder identifiers accepted directly by OWA.
var DistinguishedFolderIDs = map[string]struct{}{
	"inbox":         {},
	"sentitems":     {},
	"drafts":        {},
	"deleteditems":  {},
	"junkemail":     {},
	"msgfolderroot": {},
	"calendar":      {},
}

// Mailbox represents a sender, recipient, or calendar organizer.
type Mailbox struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
}

// Folder describes a mailbox folder returned by FindFolder.
type Folder struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Total  int    `json:"total"`
	Unread int    `json:"unread"`
}

// MessageSummary describes a message row from FindItem (recent/search).
type MessageSummary struct {
	ID             string  `json:"id"`
	ReceivedAt     string  `json:"received_at,omitempty"`
	From           Mailbox `json:"from,omitzero"`
	Subject        string  `json:"subject,omitempty"`
	HasAttachments bool    `json:"has_attachments,omitempty"`
	IsRead         bool    `json:"is_read,omitempty"`
	ConversationID string  `json:"conversation_id,omitempty"`
}

// AttachmentMeta describes one attachment on a message without downloading its bytes.
type AttachmentMeta struct {
	ID          string `json:"attachment_id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	IsInline    bool   `json:"is_inline,omitempty"`
}

// MessageDetail describes a full message returned by GetItem (plain text body).
type MessageDetail struct {
	ID             string           `json:"id"`
	ReceivedAt     string           `json:"received_at,omitempty"`
	From           Mailbox          `json:"from,omitzero"`
	To             []Mailbox        `json:"to,omitempty"`
	Cc             []Mailbox        `json:"cc,omitempty"`
	Subject        string           `json:"subject,omitempty"`
	BodyText       string           `json:"body_text,omitempty"`
	BodyTruncated  bool             `json:"body_truncated,omitempty"`
	ConversationID string           `json:"conversation_id,omitempty"`
	Attachments    []AttachmentMeta `json:"attachments,omitempty"`
}

// CalendarEvent describes a calendar appointment returned by CalendarPageView.
type CalendarEvent struct {
	ID             string `json:"id"`
	Start          string `json:"start,omitempty"`
	End            string `json:"end,omitempty"`
	Subject        string `json:"subject,omitempty"`
	Organizer      string `json:"organizer,omitempty"`
	Location       string `json:"location,omitempty"`
	IsCancelled    bool   `json:"is_cancelled,omitempty"`
	MyResponseType string `json:"my_response_type,omitempty"`
}

// FetchAttachmentResult describes an attachment staged inside scratchDir as a FileRef.
type FetchAttachmentResult struct {
	ItemID        string             `json:"item_id"`
	AttachmentID  string             `json:"attachment_id"`
	Meta          AttachmentMeta     `json:"meta"`
	File          *pluginapi.FileRef `json:"file"`
	TextContent   string             `json:"text_content,omitempty"`
	TextTruncated bool               `json:"text_truncated,omitempty"`
	ExtractHint   string             `json:"extract_hint,omitempty"`
}

// SaveAttachmentResult describes an attachment saved inside attachment_export_dir.
type SaveAttachmentResult struct {
	ItemID       string `json:"item_id"`
	AttachmentID string `json:"attachment_id"`
	Path         string `json:"path"`
	Filename     string `json:"filename"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"size_bytes"`
	MIMEType     string `json:"mime_type,omitempty"`
}

// MailClient defines the provider-agnostic read-only mailbox contract implemented by OWAClient.
type MailClient interface {
	ListFolders(ctx context.Context) ([]Folder, error)
	ListRecent(ctx context.Context, folder string, limit, offset int) ([]MessageSummary, error)
	SearchMessages(ctx context.Context, folder, query, searchIn string, limit int) ([]MessageSummary, error)
	GetMessage(ctx context.Context, itemID string) (MessageDetail, error)
	ListCalendar(ctx context.Context, startDate, endDate string) ([]CalendarEvent, error)
	FetchAttachment(ctx context.Context, itemID, attachmentID, scratchDir string, includeInline bool) (FetchAttachmentResult, error)
	SaveAttachment(ctx context.Context, itemID, attachmentID string, includeInline bool) (SaveAttachmentResult, error)
}

func owaProp(fieldURI string) map[string]any {
	return map[string]any{"__type": "PropertyUri:#Exchange", "FieldURI": fieldURI}
}

func parseMailbox(m map[string]any) Mailbox {
	return Mailbox{
		Name:  sanitizeInlineText(asString(m["Name"]), 200),
		Email: sanitizeInlineText(asString(m["EmailAddress"]), 254),
	}
}

func parseMailboxes(raw any) []Mailbox {
	items := asSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]Mailbox, 0, len(items))
	for _, r := range items {
		mb := parseMailbox(asMap(r))
		if mb.Name != "" || mb.Email != "" {
			out = append(out, mb)
		}
	}
	return out
}

func parseAttachments(raw any) []AttachmentMeta {
	items := asSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]AttachmentMeta, 0, len(items))
	for _, r := range items {
		am := asMap(r)
		aid := asString(asMap(am["AttachmentId"])["Id"])
		if aid == "" {
			continue
		}
		out = append(out, AttachmentMeta{
			ID:          aid,
			Name:        sanitizeAttachmentFilename(asString(am["Name"])),
			ContentType: sanitizeInlineText(asString(am["ContentType"]), 128),
			SizeBytes:   int64(asInt(am["Size"])),
			IsInline:    asBool(am["IsInline"]),
		})
	}
	return out
}

func sanitizeInlineText(s string, maxRunes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxRunes))
	count := 0
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if unicode.IsControl(r) || r == '\u200b' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func sanitizeBodyText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' {
			continue
		}
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func truncateUTF8Bytes(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut], true
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asInt(v any) int {
	n, _ := toInt64(v)
	return int(n)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func decodeMessageSummaries(items []any) []MessageSummary {
	out := make([]MessageSummary, 0, len(items))
	for _, raw := range items {
		it := asMap(raw)
		id := asString(asMap(it["ItemId"])["Id"])
		if id == "" {
			continue
		}
		out = append(out, MessageSummary{
			ID:             id,
			ReceivedAt:     asString(it["DateTimeReceived"]),
			From:           parseMailbox(asMap(asMap(it["From"])["Mailbox"])),
			Subject:        sanitizeInlineText(asString(it["Subject"]), 300),
			HasAttachments: asBool(it["HasAttachments"]),
			IsRead:         asBool(it["IsRead"]),
			ConversationID: asString(asMap(it["ConversationId"])["Id"]),
		})
	}
	return out
}

func decodeMessageDetail(it map[string]any, fallbackID string, maxBodyBytes int) MessageDetail {
	rawBody := sanitizeBodyText(asString(asMap(it["Body"])["Value"]))
	bodyText, truncated := truncateUTF8Bytes(rawBody, maxBodyBytes)
	return MessageDetail{
		ID:             firstNonEmpty(asString(asMap(it["ItemId"])["Id"]), fallbackID),
		ReceivedAt:     asString(it["DateTimeReceived"]),
		From:           parseMailbox(asMap(asMap(it["From"])["Mailbox"])),
		To:             parseMailboxes(it["ToRecipients"]),
		Cc:             parseMailboxes(it["CcRecipients"]),
		Subject:        sanitizeInlineText(asString(it["Subject"]), 300),
		BodyText:       bodyText,
		BodyTruncated:  truncated,
		ConversationID: asString(asMap(it["ConversationId"])["Id"]),
		Attachments:    parseAttachments(it["Attachments"]),
	}
}

func decodeCalendarEvents(items []any) []CalendarEvent {
	out := make([]CalendarEvent, 0, len(items))
	for _, raw := range items {
		it := asMap(raw)
		loc := ""
		switch lv := it["Location"].(type) {
		case string:
			loc = lv
		case map[string]any:
			loc = asString(lv["DisplayName"])
		}
		out = append(out, CalendarEvent{
			ID:             asString(asMap(it["ItemId"])["Id"]),
			Start:          asString(it["Start"]),
			End:            asString(it["End"]),
			Subject:        sanitizeInlineText(asString(it["Subject"]), 300),
			Organizer:      sanitizeInlineText(asString(asMap(asMap(it["Organizer"])["Mailbox"])["Name"]), 200),
			Location:       sanitizeInlineText(loc, 200),
			IsCancelled:    asBool(it["IsCancelled"]),
			MyResponseType: sanitizeInlineText(asString(it["MyResponseType"]), 64),
		})
	}
	return out
}

package mail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

// FormatMessageSourceURI builds a canonical mail://message/<base64url(item_id)> URI.
func FormatMessageSourceURI(itemID string) string {
	return "mail://message/" + base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(itemID)))
}

// FormatAttachmentSourceURI builds a canonical mail://attachment/<base64url(item_id)>/<base64url(attachment_id)> URI.
func FormatAttachmentSourceURI(itemID, attachmentID string) string {
	return "mail://attachment/" +
		base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(itemID))) + "/" +
		base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(attachmentID)))
}

// ParseMailSourceURI parses mail://message/<encItemID> or mail://attachment/<encItemID>/<encAttID>.
func ParseMailSourceURI(uri string) (kind, itemID, attachmentID string, err error) {
	if err := pluginapi.ValidateSourceURI(uri); err != nil {
		return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректный URI источника mail"}
	}
	rest, ok := strings.CutPrefix(uri, "mail://")
	if !ok {
		return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "URI источника должен начинаться с mail://"}
	}
	parts := strings.Split(rest, "/")
	switch parts[0] {
	case "message":
		if len(parts) != 2 || parts[1] == "" {
			return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "ожидается URI вида mail://message/<id>"}
		}
		raw, decErr := base64.RawURLEncoding.DecodeString(parts[1])
		if decErr != nil || len(raw) == 0 {
			return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор письма в URI"}
		}
		return "message", string(raw), "", nil
	case "attachment":
		if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
			return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "ожидается URI вида mail://attachment/<item_id>/<attachment_id>"}
		}
		rawItem, err1 := base64.RawURLEncoding.DecodeString(parts[1])
		rawAtt, err2 := base64.RawURLEncoding.DecodeString(parts[2])
		if err1 != nil || err2 != nil || len(rawItem) == 0 || len(rawAtt) == 0 {
			return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор вложения в URI"}
		}
		return "attachment", string(rawItem), string(rawAtt), nil
	default:
		return "", "", "", &APIError{Kind: ErrorKindValidation, Message: "неподдерживаемый тип URI источника mail"}
	}
}

func (p *Plugin) handleSourceList(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.SourceListParams
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid source/list params")
		}
	}
	if err := params.Validate(); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	client, cfg, _ := p.runtimeState()
	if client == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "mail client not initialized")
	}
	offset := 0
	if strings.TrimSpace(params.Cursor) != "" {
		n, pErr := strconv.Atoi(strings.TrimSpace(params.Cursor))
		if pErr != nil || n < 0 {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid pagination cursor")
		}
		offset = n
	}
	limit := params.Limit
	if limit <= 0 || limit > maxRecentLimit {
		limit = 30
	}
	folders := cfg.SourceFolders
	if len(folders) == 0 {
		folders = []string{"inbox"}
	}
	items := make([]pluginapi.SourceItem, 0, limit)
	for _, folder := range folders {
		if len(items) >= limit {
			break
		}
		msgs, err := client.ListRecent(ctx, folder, limit-len(items), offset)
		if err != nil {
			return nil, ToRPCError(err)
		}
		for _, m := range msgs {
			uri := FormatMessageSourceURI(m.ID)
			if params.Prefix != "" && !strings.HasPrefix(uri, params.Prefix) {
				continue
			}
			sum := sha256.Sum256([]byte(m.ID + "|" + m.ReceivedAt + "|" + m.Subject))
			items = append(items, pluginapi.SourceItem{
				URI:       uri,
				Title:     sanitizeInlineText(m.Subject, 180),
				MIMEType:  "text/markdown",
				UpdatedAt: m.ReceivedAt,
				Digest:    "sha256:" + hex.EncodeToString(sum[:]),
			})
		}
	}
	nextCursor := ""
	if len(items) == limit {
		nextCursor = strconv.Itoa(offset + limit)
	}
	return pluginapi.SourceListResult{Items: items, NextCursor: nextCursor}, nil
}

func (p *Plugin) handleSourceFetch(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.SourceFetchParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid source/fetch params")
	}
	if err := params.Validate(); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	client, _, scratchDir := p.runtimeState()
	if client == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "mail client not initialized")
	}
	kind, itemID, attID, err := ParseMailSourceURI(params.URI)
	if err != nil {
		return nil, ToRPCError(err)
	}
	if kind == "attachment" {
		res, fErr := client.FetchAttachment(ctx, itemID, attID, scratchDir, false)
		if fErr != nil {
			return nil, ToRPCError(fErr)
		}
		var warnings []string
		if res.TextTruncated {
			warnings = append(warnings, "content_truncated")
		}
		if res.ExtractHint != "" {
			warnings = append(warnings, "extract_hint:"+res.ExtractHint)
		}
		return pluginapi.SourceFetchResult{
			Item: pluginapi.SourceItem{
				URI:       params.URI,
				Title:     res.Meta.Name,
				MIMEType:  res.File.MIMEType,
				Digest:    "sha256:" + res.File.SHA256,
				SizeBytes: res.File.SizeBytes,
			},
			Content:  res.TextContent,
			File:     res.File,
			Warnings: warnings,
		}, nil
	}

	detail, err := client.GetMessage(ctx, itemID)
	if err != nil {
		return nil, ToRPCError(err)
	}
	md := renderMessageMarkdown(detail)
	limit := int(params.MaxBytes)
	if limit <= 0 || limit > pluginapi.MaxToolOutputBytes {
		limit = pluginapi.MaxToolOutputBytes
	}
	var warnings []string
	if len(md) > limit {
		md, _ = truncateUTF8Bytes(md, limit)
		warnings = append(warnings, "content_truncated")
	}
	sum := sha256.Sum256([]byte(md))
	return pluginapi.SourceFetchResult{
		Item: pluginapi.SourceItem{
			URI:       params.URI,
			Title:     sanitizeInlineText(detail.Subject, 180),
			MIMEType:  "text/markdown",
			UpdatedAt: detail.ReceivedAt,
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
			SizeBytes: int64(len(md)),
		},
		Content:  md,
		Warnings: warnings,
	}, nil
}

func renderMessageMarkdown(d MessageDetail) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", firstNonEmpty(d.Subject, "(без темы)"))
	fmt.Fprintf(&b, "- **From:** %s\n", formatMailbox(d.From))
	if len(d.To) > 0 {
		fmt.Fprintf(&b, "- **To:** %s\n", formatMailboxList(d.To))
	}
	if len(d.Cc) > 0 {
		fmt.Fprintf(&b, "- **Cc:** %s\n", formatMailboxList(d.Cc))
	}
	if d.ReceivedAt != "" {
		fmt.Fprintf(&b, "- **Date:** %s\n", d.ReceivedAt)
	}
	b.WriteString("\n")
	b.WriteString(strings.TrimSpace(d.BodyText))
	if len(d.Attachments) > 0 {
		b.WriteString("\n\n### Вложения\n")
		for _, a := range d.Attachments {
			inline := ""
			if a.IsInline {
				inline = " (inline)"
			}
			fmt.Fprintf(&b, "- **%s** (`%d` байт%s) · URI: `%s` (`attachment_id=%s`)\n",
				a.Name, a.SizeBytes, inline, FormatAttachmentSourceURI(d.ID, a.ID), a.ID)
		}
	}
	return strings.TrimSpace(b.String())
}

func formatMailbox(m Mailbox) string {
	if m.Name != "" && m.Email != "" {
		return fmt.Sprintf("%s <%s>", m.Name, m.Email)
	}
	return firstNonEmpty(m.Name, m.Email, "unknown")
}

func formatMailboxList(list []Mailbox) string {
	parts := make([]string, 0, len(list))
	for _, m := range list {
		parts = append(parts, formatMailbox(m))
	}
	return strings.Join(parts, ", ")
}

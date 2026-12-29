package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/pkg/pluginapi"
)

// ToolSpecs returns the deterministic, alphabetically sorted tool catalog for tools/list.
func ToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{
			Name:        "mail.fetch_attachment",
			Description: "Download a message attachment into an isolated host scratchDir and return a verified FileRef (plus inline text for text formats or vernier.office extract hint for PDF/Office; read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"item_id", "attachment_id"},
				"properties": map[string]any{
					"item_id":        map[string]any{"type": "string", "minLength": 1},
					"attachment_id":  map[string]any{"type": "string", "minLength": 1},
					"include_inline": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name:        "mail.get_message",
			Description: "Read one email message in plain text along with recipient lists and attachment metadata without downloading attachment bytes (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"item_id"},
				"properties": map[string]any{
					"item_id": map[string]any{"type": "string", "minLength": 1},
				},
			},
		},
		{
			Name:        "mail.list_calendar",
			Description: "List expanded Exchange calendar appointments for a date range YYYY-MM-DD..YYYY-MM-DD (max 90 days; read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"start_date", "end_date"},
				"properties": map[string]any{
					"start_date": map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
					"end_date":   map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
				},
			},
		},
		{
			Name:        "mail.list_folders",
			Description: "List mailbox folders with total and unread counts filtered by allowed_folders (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "mail.list_recent",
			Description: "List recent messages in a mailbox folder ordered by received timestamp descending (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"folder": map[string]any{"type": "string"},
					"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"offset": map[string]any{"type": "integer", "minimum": 0},
				},
			},
		},
		{
			Name:        "mail.save_attachment",
			Description: "Save one verified attachment strictly inside configured attachment_export_dir without overwriting existing files (requires write approval and attachment_export_dir).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"item_id", "attachment_id"},
				"properties": map[string]any{
					"item_id":        map[string]any{"type": "string", "minLength": 1},
					"attachment_id":  map[string]any{"type": "string", "minLength": 1},
					"include_inline": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name:        "mail.search",
			Description: "Search messages in a mailbox folder by substring in subject (default) or sender (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"query":     map[string]any{"type": "string", "minLength": 1},
					"folder":    map[string]any{"type": "string"},
					"search_in": map[string]any{"type": "string", "enum": []string{"subject", "from"}},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
	}
}

func (p *Plugin) handleToolsList(_ context.Context, _ json.RawMessage) (any, error) {
	return pluginapi.ToolsListResult{Tools: ToolSpecs()}, nil
}

func (p *Plugin) handleToolsCall(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ToolCallParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid tools/call params")
	}
	client, _, scratchDir := p.runtimeState()
	if client == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "mail client not initialized")
	}
	args := params.Arguments
	if args == nil {
		args = map[string]any{}
	}
	switch params.Name {
	case "mail.list_folders":
		return callListFolders(ctx, client)
	case "mail.list_recent":
		return callListRecent(ctx, client, args)
	case "mail.search":
		return callSearch(ctx, client, args)
	case "mail.get_message":
		return callGetMessage(ctx, client, args)
	case "mail.fetch_attachment":
		return callFetchAttachment(ctx, client, args, scratchDir)
	case "mail.save_attachment":
		return callSaveAttachment(ctx, client, args)
	case "mail.list_calendar":
		return callListCalendar(ctx, client, args)
	default:
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeMethodNotFound, fmt.Sprintf("unknown mail tool %q", params.Name))
	}
}

func callListFolders(ctx context.Context, client MailClient) (pluginapi.ToolCallResult, error) {
	folders, err := client.ListFolders(ctx)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	var b strings.Builder
	b.WriteString("## Папки почтового ящика\n")
	for _, f := range folders {
		fmt.Fprintf(&b, "- **%s** (всего: %d, непрочитано: %d)\n", f.Name, f.Total, f.Unread)
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"folders": folders, "count": len(folders)},
	}, nil
}

func callListRecent(ctx context.Context, client MailClient, args map[string]any) (pluginapi.ToolCallResult, error) {
	folder := stringField(args, "folder")
	limit, err := intField(args, "limit", defaultRecentLimit, 1, maxRecentLimit)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	offset, err := intField(args, "offset", 0, 0, 10000)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	items, err := client.ListRecent(ctx, folder, limit, offset)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	return formatMessagesResult("Последние письма", items), nil
}

func callSearch(ctx context.Context, client MailClient, args map[string]any) (pluginapi.ToolCallResult, error) {
	query := stringField(args, "query")
	folder := stringField(args, "folder")
	searchIn := stringField(args, "search_in")
	limit, err := intField(args, "limit", defaultRecentLimit, 1, maxRecentLimit)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	items, err := client.SearchMessages(ctx, folder, query, searchIn, limit)
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	return formatMessagesResult("Результаты поиска", items), nil
}

func callGetMessage(ctx context.Context, client MailClient, args map[string]any) (pluginapi.ToolCallResult, error) {
	detail, err := client.GetMessage(ctx, stringField(args, "item_id"))
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	md := renderMessageMarkdown(detail)
	var warnings []string
	if detail.BodyTruncated {
		warnings = append(warnings, "body_truncated")
	}
	return pluginapi.ToolCallResult{
		Content:    md,
		Structured: map[string]any{"message": detail},
		Truncated:  detail.BodyTruncated,
		Warnings:   warnings,
	}, nil
}

func callFetchAttachment(ctx context.Context, client MailClient, args map[string]any, scratchDir string) (pluginapi.ToolCallResult, error) {
	res, err := client.FetchAttachment(ctx, stringField(args, "item_id"), stringField(args, "attachment_id"), scratchDir, boolField(args, "include_inline", false))
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Вложение **%s** загружено в scratchDir (`%d` байт, `sha256:%s`).", res.Meta.Name, res.Meta.SizeBytes, res.File.SHA256)
	if res.ExtractHint != "" {
		fmt.Fprintf(&b, "\nДля извлечения текста передайте `file` в `%s` (`document.extract`).", res.ExtractHint)
	}
	if res.TextContent != "" {
		b.WriteString("\n\n```text\n")
		b.WriteString(res.TextContent)
		b.WriteString("\n```")
	}
	var warnings []string
	if res.TextTruncated {
		warnings = append(warnings, "text_truncated")
	}
	return pluginapi.ToolCallResult{
		Content:    b.String(),
		Structured: map[string]any{"attachment": res},
		Truncated:  res.TextTruncated,
		Warnings:   warnings,
	}, nil
}

func callSaveAttachment(ctx context.Context, client MailClient, args map[string]any) (pluginapi.ToolCallResult, error) {
	res, err := client.SaveAttachment(ctx, stringField(args, "item_id"), stringField(args, "attachment_id"), boolField(args, "include_inline", false))
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Вложение сохранено: `%s` (%d байт, `sha256:%s`).", res.Filename, res.SizeBytes, res.SHA256),
		Structured: map[string]any{"saved": res},
	}, nil
}

func callListCalendar(ctx context.Context, client MailClient, args map[string]any) (pluginapi.ToolCallResult, error) {
	events, err := client.ListCalendar(ctx, stringField(args, "start_date"), stringField(args, "end_date"))
	if err != nil {
		return pluginapi.ToolCallResult{}, ToRPCError(err)
	}
	var b strings.Builder
	b.WriteString("## Встречи календаря\n")
	for _, ev := range events {
		status := ev.MyResponseType
		if ev.IsCancelled {
			status = "отменена"
		}
		fmt.Fprintf(&b, "- `%s` .. `%s` · **%s** (орг.: %s, место: %s, ответ: %s)\n",
			ev.Start, ev.End, ev.Subject, ev.Organizer, ev.Location, status)
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"events": events, "count": len(events)},
	}, nil
}

func formatMessagesResult(heading string, items []MessageSummary) pluginapi.ToolCallResult {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s (%d)\n", heading, len(items))
	for _, it := range items {
		att := ""
		if it.HasAttachments {
			att = " [вложения]"
		}
		fmt.Fprintf(&b, "- `%s` · %s · **%s**%s (`id=%s`)\n", it.ReceivedAt, formatMailbox(it.From), it.Subject, att, it.ID)
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"messages": items, "count": len(items)},
	}
}

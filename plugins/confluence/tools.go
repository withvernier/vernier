package confluence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/pkg/pluginapi"
)

// ToolSpecs returns the deterministic, sorted catalog of Confluence tools exposed via tools/list.
func ToolSpecs() []pluginapi.PluginToolSpec {
	var all []pluginapi.PluginToolSpec
	all = append(all, readOnlyToolSpecs()...)
	all = append(all, writeToolSpecs()...)
	for i := 1; i < len(all); i++ {
		for j := i; j > 0 && all[j].Name < all[j-1].Name; j-- {
			all[j], all[j-1] = all[j-1], all[j]
		}
	}
	return all
}

func readOnlyToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{
			Name:        "confluence.get_page",
			Description: "Fetch a Confluence page by ID and convert its storage XHTML body to Markdown (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"page_id"},
				"properties": map[string]any{
					"page_id": map[string]any{"type": "string", "minLength": 1},
				},
			},
		},
		{
			Name:        "confluence.list_children",
			Description: "List direct child pages of a Confluence page (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"page_id"},
				"properties": map[string]any{
					"page_id": map[string]any{"type": "string", "minLength": 1},
					"start":   map[string]any{"type": "integer", "minimum": 0},
					"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "confluence.list_comments",
			Description: "List comments on a Confluence page converted to Markdown (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"page_id"},
				"properties": map[string]any{
					"page_id": map[string]any{"type": "string", "minLength": 1},
					"start":   map[string]any{"type": "integer", "minimum": 0},
					"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "confluence.list_pages",
			Description: "List Confluence pages in an optional space (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"space_key": map[string]any{"type": "string"},
					"start":     map[string]any{"type": "integer", "minimum": 0},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "confluence.search_cql",
			Description: "Search Confluence Server/DC content using CQL (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"cql"},
				"properties": map[string]any{
					"cql":   map[string]any{"type": "string", "minLength": 1},
					"start": map[string]any{"type": "integer", "minimum": 0},
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
	}
}

func writeToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{
			Name:        "confluence.add_comment",
			Description: "Publish a comment on a Confluence page (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"page_id", "body"},
				"properties": map[string]any{
					"page_id": map[string]any{"type": "string", "minLength": 1},
					"body":    map[string]any{"type": "string", "minLength": 1},
				},
			},
		},
		{
			Name:        "confluence.create_page",
			Description: "Create a new Confluence page in a space (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"space_key", "title", "body"},
				"properties": map[string]any{
					"space_key":   map[string]any{"type": "string", "minLength": 1},
					"title":       map[string]any{"type": "string", "minLength": 1},
					"body":        map[string]any{"type": "string"},
					"parent_id":   map[string]any{"type": "string"},
					"raw_storage": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name:        "confluence.update_page",
			Description: "Update an existing Confluence page with automatic or explicit version increment (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"page_id", "body"},
				"properties": map[string]any{
					"page_id":         map[string]any{"type": "string", "minLength": 1},
					"title":           map[string]any{"type": "string"},
					"body":            map[string]any{"type": "string", "minLength": 1},
					"version_number":  map[string]any{"type": "integer", "minimum": 1},
					"version_message": map[string]any{"type": "string"},
					"raw_storage":     map[string]any{"type": "boolean"},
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
	if err := params.Validate(); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "confluence client not initialized")
	}
	if isWriteTool(params.Name) && strings.EqualFold(strings.TrimSpace(params.CallerRole), "agent") {
		if !hex64Re.MatchString(strings.TrimSpace(params.BoundApprovalDigest)) {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeCapabilityDenied, "write tool requires 64-hex bound_approval_digest for agent callers")
		}
	}
	res, err := dispatchToolCall(ctx, c, params.Name, params.Arguments)
	if err != nil {
		return nil, ToRPCError(err)
	}
	if len(res.Content) > pluginapi.MaxToolOutputBytes {
		res.Content = truncateBytesUTF8(res.Content, pluginapi.MaxToolOutputBytes)
		res.Truncated = true
	}
	return res, nil
}

func isWriteTool(name string) bool {
	switch name {
	case "confluence.add_comment", "confluence.create_page", "confluence.update_page":
		return true
	default:
		return false
	}
}

func dispatchToolCall(ctx context.Context, c *Client, name string, args map[string]any) (pluginapi.ToolCallResult, error) {
	switch name {
	case "confluence.search_cql":
		return callSearchCQLTool(ctx, c, args)
	case "confluence.list_pages":
		return callListPagesTool(ctx, c, args)
	case "confluence.get_page":
		return callGetPageTool(ctx, c, args)
	case "confluence.list_children":
		return callListChildrenTool(ctx, c, args)
	case "confluence.list_comments":
		return callListCommentsTool(ctx, c, args)
	case "confluence.create_page":
		return callCreatePageTool(ctx, c, args)
	case "confluence.update_page":
		return callUpdatePageTool(ctx, c, args)
	case "confluence.add_comment":
		return callAddCommentTool(ctx, c, args)
	default:
		return pluginapi.ToolCallResult{}, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("неизвестный инструмент %q", name)}
	}
}

func callSearchCQLTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	res, err := c.SearchCQL(ctx, argString(args, "cql"), argInt(args, "start"), argInt(args, "limit"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return formatContentListToolResult(res), nil
}

func callListPagesTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	spaceKey := argString(args, "space_key")
	if spaceKey == "" {
		if keys := c.SpaceKeys(); len(keys) == 1 {
			spaceKey = keys[0]
		}
	}
	res, err := c.ListPages(ctx, spaceKey, argInt(args, "start"), argInt(args, "limit"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return formatContentListToolResult(res), nil
}

func callGetPageTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	page, err := c.GetPage(ctx, argString(args, "page_id"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    renderPageMarkdown(c, page, nil),
		Structured: map[string]any{"page": page},
	}, nil
}

func callListChildrenTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	res, err := c.ListChildren(ctx, argString(args, "page_id"), argInt(args, "start"), argInt(args, "limit"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return formatContentListToolResult(res), nil
}

func callListCommentsTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	res, err := c.ListComments(ctx, argString(args, "page_id"), argInt(args, "start"), argInt(args, "limit"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	var b strings.Builder
	for _, cm := range res.Results {
		_, _ = fmt.Fprintf(&b, "### Comment #%s by %s (%s)\n%s\n\n", cm.ID, cm.AuthorLabel(), cm.UpdatedAt(), StorageXHTMLToMarkdown(cm.StorageHTML()))
	}
	if b.Len() == 0 {
		b.WriteString("No comments found.")
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"count": len(res.Results), "comments": res.Results},
	}, nil
}

func callCreatePageTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	created, err := c.CreatePage(ctx, CreatePageRequest{
		SpaceKey:   argString(args, "space_key"),
		Title:      argString(args, "title"),
		Body:       argString(args, "body"),
		ParentID:   argString(args, "parent_id"),
		RawStorage: argBool(args, "raw_storage"),
	})
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Created page #%s: %s", created.ID, sanitizeSingleLine(created.Title)),
		Structured: map[string]any{"page": created},
	}, nil
}

func callUpdatePageTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	updated, err := c.UpdatePage(ctx, argString(args, "page_id"), UpdatePageRequest{
		Title:          argString(args, "title"),
		Body:           argString(args, "body"),
		VersionNumber:  argInt(args, "version_number"),
		VersionMessage: argString(args, "version_message"),
		RawStorage:     argBool(args, "raw_storage"),
	})
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	ver := 0
	if updated.Version != nil {
		ver = updated.Version.Number
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Updated page #%s (v%d): %s", updated.ID, ver, sanitizeSingleLine(updated.Title)),
		Structured: map[string]any{"page": updated},
	}, nil
}

func callAddCommentTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	cm, err := c.PostComment(ctx, argString(args, "page_id"), argString(args, "body"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Published comment #%s", cm.ID),
		Structured: map[string]any{"comment": cm},
	}, nil
}

func formatContentListToolResult(res ContentListResponse) pluginapi.ToolCallResult {
	var b strings.Builder
	for _, it := range res.Results {
		space := it.SpaceKey()
		if space == "" {
			space = "default"
		}
		_, _ = fmt.Fprintf(&b, "- [%s/%s] %s (%s)\n", space, it.ID, sanitizeSingleLine(it.Title), it.UpdatedAt())
	}
	if b.Len() == 0 {
		b.WriteString("No matching pages found.")
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"count": len(res.Results), "results": res.Results},
	}
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	s, _ := args[key].(string)
	return s
}

func argInt(args map[string]any, key string) int {
	if args == nil {
		return 0
	}
	n, _ := extractPositiveInt(args[key])
	return n
}

func argBool(args map[string]any, key string) bool {
	if args == nil {
		return false
	}
	b, _ := args[key].(bool)
	return b
}

func truncateBytesUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/pkg/pluginapi"
)

// ToolSpecs returns the deterministic, sorted catalog of GitHub Issues tools exposed via tools/list.
func ToolSpecs() []pluginapi.PluginToolSpec {
	var all []pluginapi.PluginToolSpec
	all = append(all, writeToolSpecs()...)
	all = append(all, readOnlyToolSpecs()...)
	// Keep deterministic lexicographical order by tool name.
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
			Name:        "github.get_issue",
			Description: "Fetch full details of a GitHub issue by number (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"number"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"number":     map[string]any{"type": "integer", "minimum": 1},
				},
			},
		},
		{
			Name:        "github.list_comments",
			Description: "List comments on a GitHub issue (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"number"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"number":     map[string]any{"type": "integer", "minimum": 1},
					"since":      map[string]any{"type": "string"},
					"page":       map[string]any{"type": "integer", "minimum": 1},
					"per_page":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "github.list_issues",
			Description: "List non-PR GitHub issues in a repository with optional state, labels, and since filters (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"state":      map[string]any{"type": "string", "enum": []string{"open", "closed", "all"}},
					"labels":     map[string]any{"type": "string"},
					"since":      map[string]any{"type": "string"},
					"page":       map[string]any{"type": "integer", "minimum": 1},
					"per_page":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "github.search_issues",
			Description: "Search GitHub issues in the repository using GitHub search syntax (read-only).",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"query":      map[string]any{"type": "string", "minLength": 1},
					"page":       map[string]any{"type": "integer", "minimum": 1},
					"per_page":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
	}
}

func writeToolSpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{
			Name:        "github.add_comment",
			Description: "Publish a comment to a GitHub issue (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"number", "body"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string", "description": "Optional owner/repo override"},
					"number":     map[string]any{"type": "integer", "minimum": 1},
					"body":       map[string]any{"type": "string", "minLength": 1},
				},
			},
		},
		{
			Name:        "github.create_issue",
			Description: "Create a new GitHub issue (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"title":      map[string]any{"type": "string", "minLength": 1},
					"body":       map[string]any{"type": "string"},
					"labels":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"assignees":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Name:        "github.set_labels",
			Description: "Replace labels on a GitHub issue (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"number", "labels"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"number":     map[string]any{"type": "integer", "minimum": 1},
					"labels":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Name:        "github.update_issue",
			Description: "Update title, body, state, labels, or assignees of a GitHub issue (requires bound human approval for agents).",
			ReadOnly:    false,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"number"},
				"properties": map[string]any{
					"repository": map[string]any{"type": "string"},
					"number":     map[string]any{"type": "integer", "minimum": 1},
					"title":      map[string]any{"type": "string"},
					"body":       map[string]any{"type": "string"},
					"state":      map[string]any{"type": "string", "enum": []string{"open", "closed"}},
					"labels":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"assignees":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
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
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "github client not initialized")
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
	case "github.add_comment", "github.create_issue", "github.set_labels", "github.update_issue":
		return true
	default:
		return false
	}
}

func dispatchToolCall(ctx context.Context, c *Client, name string, args map[string]any) (pluginapi.ToolCallResult, error) {
	switch name {
	case "github.list_issues":
		return callListIssuesTool(ctx, c, args)
	case "github.get_issue":
		return callGetIssueTool(ctx, c, args)
	case "github.list_comments":
		return callListCommentsTool(ctx, c, args)
	case "github.search_issues":
		return callSearchIssuesTool(ctx, c, args)
	case "github.create_issue":
		return callCreateIssueTool(ctx, c, args)
	case "github.update_issue":
		return callUpdateIssueTool(ctx, c, args)
	case "github.add_comment":
		return callAddCommentTool(ctx, c, args)
	case "github.set_labels":
		return callSetLabelsTool(ctx, c, args)
	default:
		return pluginapi.ToolCallResult{}, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("неизвестный инструмент %q", name)}
	}
}

func callListIssuesTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	opts := ListIssuesOptions{
		Repository: argString(args, "repository"),
		State:      argString(args, "state"),
		Labels:     argString(args, "labels"),
		Since:      argString(args, "since"),
		Page:       argInt(args, "page"),
		PerPage:    argInt(args, "per_page"),
	}
	if opts.Labels == "" {
		opts.Labels = c.DefaultLabels()
	}
	issues, err := c.ListIssues(ctx, opts)
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	var b strings.Builder
	for _, it := range issues {
		_, _ = fmt.Fprintf(&b, "- #%d [%s] %s\n", it.Number, it.State, sanitizeSingleLine(it.Title))
	}
	if b.Len() == 0 {
		b.WriteString("No matching issues found.")
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"count": len(issues), "issues": issues},
	}, nil
}

func callGetIssueTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	num := argInt(args, "number")
	issue, err := c.GetIssue(ctx, argString(args, "repository"), num)
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	repoName := effectiveRepoLabel(c, argString(args, "repository"))
	return pluginapi.ToolCallResult{
		Content:    renderIssueMarkdown(repoName, issue, nil),
		Structured: map[string]any{"issue": issue},
	}, nil
}

func callListCommentsTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	num := argInt(args, "number")
	comments, err := c.ListComments(ctx, argString(args, "repository"), num, ListCommentsOptions{
		Since:   argString(args, "since"),
		Page:    argInt(args, "page"),
		PerPage: argInt(args, "per_page"),
	})
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	var b strings.Builder
	for _, cm := range comments {
		author := userLogin(cm.User)
		_, _ = fmt.Fprintf(&b, "### Comment #%d by %s (%s)\n%s\n\n", cm.ID, author, cm.UpdatedAt, strings.TrimSpace(cm.Body))
	}
	if b.Len() == 0 {
		b.WriteString("No comments found.")
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"count": len(comments), "comments": comments},
	}, nil
}

func callSearchIssuesTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	res, err := c.SearchIssues(ctx, argString(args, "repository"), argString(args, "query"), argInt(args, "page"), argInt(args, "per_page"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Total: %d\n", res.TotalCount)
	for _, it := range res.Items {
		_, _ = fmt.Fprintf(&b, "- #%d [%s] %s\n", it.Number, it.State, sanitizeSingleLine(it.Title))
	}
	return pluginapi.ToolCallResult{
		Content:    strings.TrimSpace(b.String()),
		Structured: map[string]any{"total_count": res.TotalCount, "items": res.Items},
	}, nil
}

func callCreateIssueTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	created, err := c.CreateIssue(ctx, argString(args, "repository"), CreateIssueRequest{
		Title:     argString(args, "title"),
		Body:      argString(args, "body"),
		Labels:    argStringSlice(args, "labels"),
		Assignees: argStringSlice(args, "assignees"),
	})
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Created issue #%d: %s", created.Number, sanitizeSingleLine(created.Title)),
		Structured: map[string]any{"issue": created},
	}, nil
}

func callUpdateIssueTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	req := UpdateIssueRequest{}
	if _, ok := args["title"]; ok {
		v := argString(args, "title")
		req.Title = &v
	}
	if _, ok := args["body"]; ok {
		v := argString(args, "body")
		req.Body = &v
	}
	if _, ok := args["state"]; ok {
		v := argString(args, "state")
		req.State = &v
	}
	if _, ok := args["labels"]; ok {
		req.Labels = argStringSlice(args, "labels")
	}
	if _, ok := args["assignees"]; ok {
		req.Assignees = argStringSlice(args, "assignees")
	}
	updated, err := c.UpdateIssue(ctx, argString(args, "repository"), argInt(args, "number"), req)
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Updated issue #%d [%s]: %s", updated.Number, updated.State, sanitizeSingleLine(updated.Title)),
		Structured: map[string]any{"issue": updated},
	}, nil
}

func callAddCommentTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	cm, err := c.PostComment(ctx, argString(args, "repository"), argInt(args, "number"), argString(args, "body"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Published comment #%d", cm.ID),
		Structured: map[string]any{"comment": cm},
	}, nil
}

func callSetLabelsTool(ctx context.Context, c *Client, args map[string]any) (pluginapi.ToolCallResult, error) {
	labels, err := c.SetLabels(ctx, argString(args, "repository"), argInt(args, "number"), argStringSlice(args, "labels"))
	if err != nil {
		return pluginapi.ToolCallResult{}, err
	}
	names := make([]string, 0, len(labels))
	for _, l := range labels {
		names = append(names, l.Name)
	}
	return pluginapi.ToolCallResult{
		Content:    fmt.Sprintf("Labels updated: %s", strings.Join(names, ", ")),
		Structured: map[string]any{"labels": names},
	}, nil
}

func renderIssueMarkdown(repoSlug string, issue Issue, comments []Comment) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "# %s#%d: %s\n\n", repoSlug, issue.Number, sanitizeSingleLine(issue.Title))
	_, _ = fmt.Fprintf(&b, "- **State:** %s\n", issue.State)
	_, _ = fmt.Fprintf(&b, "- **Author:** %s\n", userLogin(issue.User))
	if labels := issue.LabelNames(); len(labels) > 0 {
		_, _ = fmt.Fprintf(&b, "- **Labels:** %s\n", strings.Join(labels, ", "))
	}
	if issue.UpdatedAt != "" {
		_, _ = fmt.Fprintf(&b, "- **Updated:** %s\n", issue.UpdatedAt)
	}
	if issue.HTMLURL != "" {
		_, _ = fmt.Fprintf(&b, "- **URL:** %s\n", issue.HTMLURL)
	}
	b.WriteString("\n")
	if body := strings.TrimSpace(issue.Body); body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	if len(comments) > 0 {
		b.WriteString("\n## Comments\n\n")
		for _, cm := range comments {
			_, _ = fmt.Fprintf(&b, "### Comment #%d by %s (%s)\n\n%s\n\n", cm.ID, userLogin(cm.User), cm.UpdatedAt, strings.TrimSpace(cm.Body))
		}
	}
	return strings.TrimSpace(b.String())
}

func effectiveRepoLabel(c *Client, override string) string {
	if strings.TrimSpace(override) != "" {
		return strings.TrimSpace(override)
	}
	return c.DefaultRepository()
}

func userLogin(u *User) string {
	if u == nil || strings.TrimSpace(u.Login) == "" {
		return "unknown"
	}
	return strings.TrimSpace(u.Login)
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

func argStringSlice(args map[string]any, key string) []string {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch xs := raw.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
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

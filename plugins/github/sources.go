package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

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
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "github client not initialized")
	}
	repoOverride, err := repoFromSourcePrefix(params.Prefix)
	if err != nil {
		return nil, ToRPCError(err)
	}
	owner, repo, err := c.resolveRepo(repoOverride)
	if err != nil {
		return nil, ToRPCError(err)
	}
	page := 1
	if strings.TrimSpace(params.Cursor) != "" {
		n, pErr := strconv.Atoi(strings.TrimSpace(params.Cursor))
		if pErr != nil || n <= 0 {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid pagination cursor")
		}
		page = n
	}
	perPage := clampPerPage(params.Limit, 30)
	issues, err := c.ListIssues(ctx, ListIssuesOptions{
		Repository: owner + "/" + repo,
		State:      "all",
		Labels:     c.DefaultLabels(),
		Sort:       "updated",
		Direction:  "desc",
		Page:       page,
		PerPage:    perPage,
	})
	if err != nil {
		return nil, ToRPCError(err)
	}
	items := make([]pluginapi.SourceItem, 0, len(issues))
	for _, it := range issues {
		uri := FormatSourceURI(owner, repo, it.Number)
		if params.Prefix != "" && !strings.HasPrefix(uri, params.Prefix) {
			continue
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s", it.Number, it.State, it.UpdatedAt, it.Title)))
		items = append(items, pluginapi.SourceItem{
			URI:       uri,
			Title:     fmt.Sprintf("#%d: %s", it.Number, sanitizeSingleLine(it.Title)),
			MIMEType:  "text/markdown",
			UpdatedAt: it.UpdatedAt,
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
		})
	}
	nextCursor := ""
	if len(issues) == perPage {
		nextCursor = strconv.Itoa(page + 1)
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
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "github client not initialized")
	}
	owner, repo, num, err := ParseSourceURI(params.URI)
	if err != nil {
		return nil, ToRPCError(err)
	}
	repoSlug := owner + "/" + repo
	issue, err := c.GetIssue(ctx, repoSlug, num)
	if err != nil {
		return nil, ToRPCError(err)
	}
	comments, err := c.ListComments(ctx, repoSlug, num, ListCommentsOptions{PerPage: 100})
	if err != nil {
		return nil, ToRPCError(err)
	}
	md := renderIssueMarkdown(repoSlug, issue, comments)
	limit := int(params.MaxBytes)
	if limit <= 0 || limit > pluginapi.MaxToolOutputBytes {
		limit = pluginapi.MaxToolOutputBytes
	}
	var warnings []string
	if len(md) > limit {
		md = truncateBytesUTF8(md, limit)
		warnings = append(warnings, "content_truncated")
	}
	sum := sha256.Sum256([]byte(md))
	return pluginapi.SourceFetchResult{
		Item: pluginapi.SourceItem{
			URI:       FormatSourceURI(owner, repo, num),
			Title:     fmt.Sprintf("#%d: %s", issue.Number, sanitizeSingleLine(issue.Title)),
			MIMEType:  "text/markdown",
			UpdatedAt: issue.UpdatedAt,
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
			SizeBytes: int64(len(md)),
		},
		Content:  md,
		Warnings: warnings,
	}, nil
}

func repoFromSourcePrefix(prefix string) (string, error) {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" || trimmed == "gh://" {
		return "", nil
	}
	rest, ok := strings.CutPrefix(trimmed, "gh://")
	if !ok {
		return "", &APIError{Kind: ErrorKindValidation, Message: "префикс источника должен начинаться с gh://"}
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) >= 2 {
		owner, repo, err := ParseRepo(parts[0] + "/" + parts[1])
		if err != nil {
			return "", err
		}
		return owner + "/" + repo, nil
	}
	return "", nil
}

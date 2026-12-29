package confluence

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
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "confluence client not initialized")
	}
	spaceKey, err := spaceFromSourcePrefix(params.Prefix)
	if err != nil {
		return nil, ToRPCError(err)
	}
	if spaceKey == "" {
		if keys := c.SpaceKeys(); len(keys) == 1 {
			spaceKey = keys[0]
		}
	}
	start := 0
	if strings.TrimSpace(params.Cursor) != "" {
		n, pErr := strconv.Atoi(strings.TrimSpace(params.Cursor))
		if pErr != nil || n < 0 {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid pagination cursor")
		}
		start = n
	}
	limit := clampLimit(params.Limit, 30)
	res, err := c.ListPages(ctx, spaceKey, start, limit)
	if err != nil {
		return nil, ToRPCError(err)
	}
	items := make([]pluginapi.SourceItem, 0, len(res.Results))
	for _, it := range res.Results {
		sk := it.SpaceKey()
		if sk == "" {
			sk = spaceKey
		}
		uri := FormatSourceURI(sk, it.ID)
		if params.Prefix != "" && !strings.HasPrefix(uri, params.Prefix) {
			continue
		}
		ver := 0
		if it.Version != nil {
			ver = it.Version.Number
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s|%s", it.ID, ver, it.UpdatedAt(), it.Title)))
		items = append(items, pluginapi.SourceItem{
			URI:       uri,
			Title:     sanitizeSingleLine(it.Title),
			MIMEType:  "text/markdown",
			UpdatedAt: it.UpdatedAt(),
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
		})
	}
	nextCursor := ""
	if len(res.Results) == limit {
		nextCursor = strconv.Itoa(start + limit)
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
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "confluence client not initialized")
	}
	spaceKey, pageID, err := ParseSourceURI(params.URI)
	if err != nil {
		return nil, ToRPCError(err)
	}
	page, err := c.GetPage(ctx, pageID)
	if err != nil {
		return nil, ToRPCError(err)
	}
	commentsResp, err := c.ListComments(ctx, pageID, 0, 50)
	if err != nil {
		return nil, ToRPCError(err)
	}
	md := renderPageMarkdown(c, page, commentsResp.Results)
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
	if sk := page.SpaceKey(); sk != "" {
		spaceKey = sk
	}
	return pluginapi.SourceFetchResult{
		Item: pluginapi.SourceItem{
			URI:       FormatSourceURI(spaceKey, page.ID),
			Title:     sanitizeSingleLine(page.Title),
			MIMEType:  "text/markdown",
			UpdatedAt: page.UpdatedAt(),
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
			SizeBytes: int64(len(md)),
		},
		Content:  md,
		Warnings: warnings,
	}, nil
}

func spaceFromSourcePrefix(prefix string) (string, error) {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" || trimmed == "confluence://" {
		return "", nil
	}
	rest, ok := strings.CutPrefix(trimmed, "confluence://")
	if !ok {
		return "", &APIError{Kind: ErrorKindValidation, Message: "префикс источника должен начинаться с confluence://"}
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) >= 1 && parts[0] != "" {
		if !ValidSpaceKey(parts[0]) {
			return "", &APIError{Kind: ErrorKindValidation, Message: "некорректный ключ пространства в префиксе источника"}
		}
		return parts[0], nil
	}
	return "", nil
}

func renderPageMarkdown(c *Client, page Content, comments []Content) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "# %s\n\n", sanitizeSingleLine(page.Title))
	if sk := page.SpaceKey(); sk != "" {
		_, _ = fmt.Fprintf(&b, "- **Space:** %s\n", sk)
	}
	_, _ = fmt.Fprintf(&b, "- **Page ID:** %s\n", page.ID)
	if page.Version != nil && page.Version.Number > 0 {
		_, _ = fmt.Fprintf(&b, "- **Version:** %d\n", page.Version.Number)
	}
	_, _ = fmt.Fprintf(&b, "- **Author:** %s\n", page.AuthorLabel())
	if updated := page.UpdatedAt(); updated != "" {
		_, _ = fmt.Fprintf(&b, "- **Updated:** %s\n", updated)
	}
	if link := c.PageURL(page.ID); link != "" {
		_, _ = fmt.Fprintf(&b, "- **URL:** %s\n", link)
	}
	b.WriteString("\n")
	if mdBody := StorageXHTMLToMarkdown(page.StorageHTML()); mdBody != "" {
		b.WriteString(mdBody)
		b.WriteString("\n")
	}
	if len(comments) > 0 {
		b.WriteString("\n## Comments\n\n")
		for _, cm := range comments {
			_, _ = fmt.Fprintf(&b, "### Comment #%s by %s (%s)\n\n%s\n\n", cm.ID, cm.AuthorLabel(), cm.UpdatedAt(), StorageXHTMLToMarkdown(cm.StorageHTML()))
		}
	}
	return strings.TrimSpace(b.String())
}

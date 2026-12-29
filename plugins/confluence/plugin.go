package confluence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"vernier/pkg/pluginapi"
)

// Plugin wires the Confluence Server/DC REST v1 client, tools, sources,
// comment publishing, and Signal v1 mapper/poller to a pluginapi.Server.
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
	handlers := map[string]pluginapi.HandlerFunc{
		pluginapi.MethodToolsList:      p.handleToolsList,
		pluginapi.MethodToolsCall:      p.handleToolsCall,
		pluginapi.MethodSourceList:     p.handleSourceList,
		pluginapi.MethodSourceFetch:    p.handleSourceFetch,
		pluginapi.MethodCommentPublish: p.handleCommentPublish,
		MethodSignalMapConfluence:      p.handleSignalMapConfluence,
		MethodConfluencePollUpdates:    p.handlePollUpdates,
	}
	for method, fn := range handlers {
		if err := srv.Handle(method, fn); err != nil {
			return nil, err
		}
	}
	p.server = srv
	return p, nil
}

// Server returns the underlying pluginapi.Server.
func (p *Plugin) Server() *pluginapi.Server { return p.server }

// Client returns the initialized Confluence Client (nil before plugin/initialize).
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
		return ToRPCError(err)
	}
	p.mu.Lock()
	p.client = client
	p.fdSecrets = nil
	p.mu.Unlock()
	return nil
}

func (p *Plugin) onHealth(_ context.Context) (pluginapi.HealthResult, error) {
	c := p.Client()
	if c == nil {
		return pluginapi.HealthResult{
			Status:  pluginapi.HealthStatusDegraded,
			Message: "confluence client not initialized",
		}, nil
	}
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Message: "ready",
		Details: map[string]any{"configured": true, "space_keys": c.SpaceKeys()},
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
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "confluence client not initialized")
	}
	_, pageID, err := ParseContentRef(params.IssueKey)
	if err != nil {
		return nil, ToRPCError(err)
	}
	created, err := c.PostComment(ctx, pageID, params.Body)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return pluginapi.CommentPublishResult{
		CommentID: created.ID,
		URL:       c.PageURL(pageID),
	}, nil
}

func (p *Plugin) handleSignalMapConfluence(_ context.Context, raw json.RawMessage) (any, error) {
	var params SignalMapConfluenceParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid signal/map_confluence params")
	}
	basePath := ""
	if c := p.Client(); c != nil {
		basePath = c.BasePath()
	}
	res, err := MapConfluenceSignalRPC(params, basePath)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	return res, nil
}

func (p *Plugin) handlePollUpdates(ctx context.Context, raw json.RawMessage) (any, error) {
	var params PollUpdatesParams
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid confluence/poll_updates params")
		}
	}
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "confluence client not initialized")
	}
	spaces := resolvePollSpaces(c, params)
	cql, err := buildPollCQL(spaces, params.Since, firstNonEmpty(params.CQLFilter, c.CQLFilter()))
	if err != nil {
		return nil, ToRPCError(err)
	}
	limit := params.Limit
	if limit <= 0 {
		limit = params.PerPage
	}
	resp, err := c.SearchCQL(ctx, cql, 0, clampLimit(limit, 30))
	if err != nil {
		return nil, ToRPCError(err)
	}
	includeComments := true
	if params.IncludeComments != nil {
		includeComments = *params.IncludeComments
	}
	signals, nextSince, skippedEcho, err := collectPollSignals(ctx, c, resp.Results, params.Since, includeComments, params.PublishedCommentIDs)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return PollUpdatesResult{
		SpaceKeys:   spaces,
		Signals:     signals,
		NextSince:   nextSince,
		Skipped:     skippedEcho,
		SkippedEcho: skippedEcho,
	}, nil
}

func resolvePollSpaces(c *Client, params PollUpdatesParams) []string {
	if len(params.SpaceKeys) > 0 {
		return params.SpaceKeys
	}
	if len(params.Spaces) > 0 {
		return params.Spaces
	}
	return c.SpaceKeys()
}

func buildPollCQL(spaces []string, since, extraFilter string) (string, error) {
	clauses := []string{"type = page"}
	if len(spaces) > 0 {
		quoted := make([]string, 0, len(spaces))
		for _, sk := range spaces {
			if !ValidSpaceKey(sk) {
				return "", &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("некорректный ключ пространства %q", sk)}
			}
			quoted = append(quoted, `"`+sk+`"`)
		}
		clauses = append(clauses, "space in ("+strings.Join(quoted, ", ")+")")
	}
	if s := formatCQLSince(since); s != "" {
		clauses = append(clauses, fmt.Sprintf(`lastModified >= "%s"`, s))
	}
	if extra := strings.TrimSpace(extraFilter); extra != "" {
		clauses = append(clauses, "("+extra+")")
	}
	return strings.Join(clauses, " AND ") + " ORDER BY lastModified ASC", nil
}

func formatCQLSince(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Confluence Server CQL accepts "yyyy-MM-dd HH:mm"; normalize ISO-8601 timestamps safely.
	s = strings.ReplaceAll(s, "T", " ")
	if len(s) >= 16 && s[4] == '-' && s[7] == '-' && s[10] == ' ' && s[13] == ':' {
		return s[:16]
	}
	return ""
}

func collectPollSignals(ctx context.Context, c *Client, pages []Content, since string, includeComments bool, publishedIDs []string) ([]SignalV1, string, int, error) {
	signals := make([]SignalV1, 0, len(pages))
	nextSince := strings.TrimSpace(since)
	skippedEcho := 0
	for _, page := range pages {
		updated := page.UpdatedAt()
		if updated > nextSince {
			nextSince = updated
		}
		ver := 0
		if page.Version != nil {
			ver = page.Version.Number
		}
		if sig, err := MapConfluencePageToSignalV1(ConfluencePageSignalInput{
			SpaceKey:    page.SpaceKey(),
			PageID:      page.ID,
			Title:       page.Title,
			Body:        page.StorageHTML(),
			Version:     ver,
			AuthorLabel: page.AuthorLabel(),
			AuthorKind:  "human",
			UpdatedAt:   updated,
			BasePath:    c.BasePath(),
		}); err == nil {
			signals = append(signals, sig)
		}
		if !includeComments {
			continue
		}
		comments, err := c.ListComments(ctx, page.ID, 0, 50)
		if err != nil {
			return nil, "", 0, err
		}
		for _, cm := range comments.Results {
			cmUpdated := cm.UpdatedAt()
			if cmUpdated > nextSince {
				nextSince = cmUpdated
			}
			if ShouldSkipEcho(cm.ID, publishedIDs) {
				skippedEcho++
				continue
			}
			if sig, err := MapConfluenceCommentToSignalV1(ConfluenceCommentSignalInput{
				SpaceKey:    page.SpaceKey(),
				PageID:      page.ID,
				PageTitle:   page.Title,
				CommentID:   cm.ID,
				Body:        cm.StorageHTML(),
				AuthorLabel: cm.AuthorLabel(),
				AuthorKind:  "human",
				UpdatedAt:   cmUpdated,
				BasePath:    c.BasePath(),
			}); err == nil {
				signals = append(signals, sig)
			}
		}
	}
	return signals, nextSince, skippedEcho, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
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

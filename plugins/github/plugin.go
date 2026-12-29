package github

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"vernier/pkg/pluginapi"
)

// Plugin wires the GitHub Issues REST v3 client, tools, sources, comment publishing,
// and Signal v1 mapper/poller to a pluginapi.Server.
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
		MethodSignalMapGitHub:          p.handleSignalMapGitHub,
		MethodGitHubPollIssues:         p.handlePollIssues,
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

// Client returns the initialized GitHub Client (nil before plugin/initialize).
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
			Message: "github client not initialized",
		}, nil
	}
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Message: "ready",
		Details: map[string]any{"configured": true, "repository": c.DefaultRepository()},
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
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "github client not initialized")
	}
	owner, repo, num, err := ParseIssueRef(params.IssueKey, c.DefaultRepository())
	if err != nil {
		return nil, ToRPCError(err)
	}
	created, err := c.PostComment(ctx, owner+"/"+repo, num, params.Body)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return pluginapi.CommentPublishResult{
		CommentID: strconv.FormatInt(created.ID, 10),
		URL:       created.HTMLURL,
	}, nil
}

func (p *Plugin) handleSignalMapGitHub(_ context.Context, raw json.RawMessage) (any, error) {
	var params SignalMapGitHubParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid signal/map_github params")
	}
	defaultRepo := ""
	if c := p.Client(); c != nil {
		defaultRepo = c.DefaultRepository()
	}
	res, err := MapGitHubSignalRPC(params, defaultRepo)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	return res, nil
}

func (p *Plugin) handlePollIssues(ctx context.Context, raw json.RawMessage) (any, error) {
	var params PollIssuesParams
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid github/poll_issues params")
		}
	}
	c := p.Client()
	if c == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "github client not initialized")
	}
	owner, repo, err := c.resolveRepo(params.Repository)
	if err != nil {
		return nil, ToRPCError(err)
	}
	repoSlug := owner + "/" + repo
	labels := params.Labels.String()
	if labels == "" {
		labels = c.DefaultLabels()
	}
	state := strings.TrimSpace(params.State)
	if state == "" {
		state = "all"
	}
	perPage := params.PerPage
	if perPage <= 0 {
		perPage = params.Limit
	}
	issues, err := c.ListIssues(ctx, ListIssuesOptions{
		Repository: repoSlug,
		State:      state,
		Labels:     labels,
		Since:      params.Since,
		Sort:       "updated",
		Direction:  "asc",
		PerPage:    clampPerPage(perPage, 30),
	})
	if err != nil {
		return nil, ToRPCError(err)
	}
	includeComments := true
	if params.IncludeComments != nil {
		includeComments = *params.IncludeComments
	}
	signals, nextSince, skippedEcho, err := collectPollSignals(ctx, c, repoSlug, issues, params.Since, includeComments, params.PublishedCommentIDs)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return PollIssuesResult{
		Repository:  repoSlug,
		Signals:     signals,
		Issues:      issues,
		NextSince:   nextSince,
		Skipped:     skippedEcho,
		SkippedEcho: skippedEcho,
	}, nil
}

func collectPollSignals(ctx context.Context, c *Client, repoSlug string, issues []Issue, since string, includeComments bool, publishedIDs []string) ([]SignalV1, string, int, error) {
	signals := make([]SignalV1, 0, len(issues))
	nextSince := strings.TrimSpace(since)
	skippedEcho := 0
	for _, it := range issues {
		if it.UpdatedAt > nextSince {
			nextSince = it.UpdatedAt
		}
		authorLabel, authorKind := extractAuthor(it.User)
		if sig, err := MapGitHubIssueToSignalV1(GitHubIssueSignalInput{
			Repository:  repoSlug,
			IssueNumber: it.Number,
			Title:       it.Title,
			Body:        it.Body,
			State:       it.State,
			AuthorLabel: authorLabel,
			AuthorKind:  authorKind,
			UpdatedAt:   it.UpdatedAt,
		}); err == nil {
			signals = append(signals, sig)
		}
		if !includeComments || it.Comments == 0 {
			continue
		}
		comments, err := c.ListComments(ctx, repoSlug, it.Number, ListCommentsOptions{Since: since, PerPage: 50})
		if err != nil {
			return nil, "", 0, err
		}
		for _, cm := range comments {
			if cm.UpdatedAt > nextSince {
				nextSince = cm.UpdatedAt
			}
			cid := strconv.FormatInt(cm.ID, 10)
			if ShouldSkipEcho(cid, publishedIDs) {
				skippedEcho++
				continue
			}
			cAuthor, cKind := extractAuthor(cm.User)
			if sig, err := MapGitHubCommentToSignalV1(GitHubCommentSignalInput{
				Repository:  repoSlug,
				IssueNumber: it.Number,
				IssueTitle:  it.Title,
				CommentID:   cid,
				Body:        cm.Body,
				AuthorLabel: cAuthor,
				AuthorKind:  cKind,
				UpdatedAt:   cm.UpdatedAt,
			}); err == nil {
				signals = append(signals, sig)
			}
		}
	}
	return signals, nextSince, skippedEcho, nil
}

func extractAuthor(u *User) (string, string) {
	if u == nil {
		return "", ""
	}
	return u.Login, u.Type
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

// Package hindsight implements the out-of-process Vernier Hindsight memory index
// plugin over NDJSON JSON-RPC 2.0 (capability "memory.index").
package hindsight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/pkg/pluginapi"
)

const (
	// ActiveTag marks indexed documents eligible for recall ranking.
	ActiveTag = "vrn-active"
	// StaleTag marks invalidated documents preserved for audit.
	StaleTag = "vrn-stale-input"

	// DefaultRecallTimeout bounds memory/rank HTTP requests.
	DefaultRecallTimeout = 750 * time.Millisecond
	// DefaultWriteTimeout bounds memory/retain and memory/invalidate HTTP requests.
	DefaultWriteTimeout = 5 * time.Second

	// DefaultRecallQuery is used when memory/rank omits an explicit query.
	DefaultRecallQuery = "project decisions, work in progress, and lessons from prior runs"
	// DefaultRecallBudget is the default Hindsight recall budget.
	DefaultRecallBudget = "low"
	// DefaultRecallMaxTokens is the default Hindsight recall token cap.
	DefaultRecallMaxTokens = 1024
	// DefaultTagsMatch is the default strict tag filter mode.
	DefaultTagsMatch = "all_strict"
	// DefaultObservationScopes is the default retain observation scope mode.
	DefaultObservationScopes = "combined"

	maxResponseBodyBytes   = 2 << 20
	maxResponseHeaderBytes = 32 << 10
	maxSecretsFDBytes      = 64 << 10
	invalidatePageSize     = 100
)

// ErrUnavailable identifies a redacted external Hindsight failure.
var ErrUnavailable = errors.New("Hindsight unavailable")

// Config configures the Hindsight HTTP API client.
// Zero timeouts default to 750ms for recall and 5s for writes.
type Config struct {
	BaseURL       string
	APIKey        string
	Client        *http.Client
	RecallTimeout time.Duration
	WriteTimeout  time.Duration
}

// Client communicates with the Hindsight HTTP API for memory.index operations.
type Client struct {
	baseURL       string
	apiKey        string
	recallTimeout time.Duration
	writeTimeout  time.Duration
	http          http.Client
}

// NewClient validates cfg and constructs a Hindsight HTTP client.
func NewClient(cfg Config) (*Client, error) {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	base, err := url.Parse(rawURL)
	if err != nil || rawURL == "" || strings.ContainsAny(rawURL, " \t\r\n\x00\\") ||
		base.Hostname() == "" || (base.Scheme != "https" && base.Scheme != "http") ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("Hindsight requires an absolute HTTP(S) base URL without credentials, query, or fragment")
	}
	if strings.ContainsAny(cfg.APIKey, "\r\n\x00") {
		return nil, errors.New("Hindsight api_key contains invalid control characters")
	}
	if cfg.RecallTimeout < 0 || cfg.WriteTimeout < 0 {
		return nil, errors.New("Hindsight requires non-negative timeouts")
	}
	recallTimeout := cfg.RecallTimeout
	if recallTimeout == 0 {
		recallTimeout = DefaultRecallTimeout
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout == 0 {
		writeTimeout = DefaultWriteTimeout
	}

	var hc http.Client
	if cfg.Client != nil {
		hc = *cfg.Client
	} else {
		hc.Transport = &http.Transport{
			MaxResponseHeaderBytes: maxResponseHeaderBytes,
			IdleConnTimeout:        30 * time.Second,
		}
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{
		baseURL:       strings.TrimRight(base.String(), "/"),
		apiKey:        cfg.APIKey,
		recallTimeout: recallTimeout,
		writeTimeout:  writeTimeout,
		http:          hc,
	}, nil
}

// BaseURL returns the normalized Hindsight base URL without trailing slash.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.baseURL
}

// CloseIdleConnections releases idle HTTP transport connections.
func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	c.http.CloseIdleConnections()
}

// Rank queries Hindsight recall for a bank and returns canonical SHA-256 document IDs only.
func (c *Client) Rank(ctx context.Context, params pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.MemoryRankResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return pluginapi.MemoryRankResult{}, err
	}

	reqBody := buildRankRequest(params)
	var reply struct {
		Results []struct {
			DocumentID string `json:"document_id"`
		} `json:"results"`
	}

	rankCtx, cancel := context.WithTimeout(ctx, c.recallTimeout)
	defer cancel()
	status, err := c.doJSON(rankCtx, http.MethodPost, bankPath(params.Bank)+"/memories/recall", reqBody, &reply)
	if status == http.StatusNotFound {
		return pluginapi.MemoryRankResult{DocumentIDs: []string{}}, nil
	}
	if err != nil {
		return pluginapi.MemoryRankResult{}, err
	}
	if reply.Results == nil {
		return pluginapi.MemoryRankResult{}, fmt.Errorf("%w: recall response lacks results", ErrUnavailable)
	}

	var allowed map[string]struct{}
	if len(params.DocumentIDs) > 0 {
		allowed = make(map[string]struct{}, len(params.DocumentIDs))
		for _, id := range params.DocumentIDs {
			allowed[id] = struct{}{}
		}
	}

	ranked := make([]string, 0, min(len(reply.Results), pluginapi.MaxMemoryRankCandidates))
	seen := make(map[string]struct{}, len(reply.Results))
	for _, match := range reply.Results {
		if pluginapi.ValidateMemoryDocumentID(match.DocumentID) != nil {
			continue
		}
		if allowed != nil {
			if _, ok := allowed[match.DocumentID]; !ok {
				continue
			}
		}
		if _, dup := seen[match.DocumentID]; dup {
			continue
		}
		seen[match.DocumentID] = struct{}{}
		ranked = append(ranked, match.DocumentID)
		if len(ranked) >= pluginapi.MaxMemoryRankCandidates {
			break
		}
	}
	return pluginapi.MemoryRankResult{DocumentIDs: ranked}, nil
}

// Retain indexes one public shared-context document into the target Hindsight bank.
func (c *Client) Retain(ctx context.Context, params pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.MemoryRetainResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return pluginapi.MemoryRetainResult{}, err
	}

	tags := ensureActiveTag(params.Tags)
	scopes := params.ObservationScopes
	if scopes == "" {
		scopes = DefaultObservationScopes
	}
	async := true
	if params.Async != nil {
		async = *params.Async
	}

	type retainItem struct {
		Content           string   `json:"content"`
		DocumentID        string   `json:"document_id"`
		Tags              []string `json:"tags"`
		ObservationScopes string   `json:"observation_scopes"`
	}
	reqBody := struct {
		Items []retainItem `json:"items"`
		Async bool         `json:"async"`
	}{
		Items: []retainItem{{
			Content:           params.Content,
			DocumentID:        params.DocumentID,
			Tags:              tags,
			ObservationScopes: scopes,
		}},
		Async: async,
	}
	var reply struct {
		Success bool `json:"success"`
		Count   int  `json:"items_count"`
	}

	writeCtx, cancel := context.WithTimeout(ctx, c.writeTimeout)
	defer cancel()
	if _, err := c.doJSON(writeCtx, http.MethodPost, bankPath(params.Bank)+"/memories", reqBody, &reply); err != nil {
		return pluginapi.MemoryRetainResult{}, err
	}
	if !reply.Success || reply.Count != 1 {
		return pluginapi.MemoryRetainResult{}, fmt.Errorf("%w: retain did not acknowledge the entry", ErrUnavailable)
	}
	return pluginapi.MemoryRetainResult{Retained: true}, nil
}

// Invalidate paginates active documents matching source_tag in a bank and replaces
// vrn-active with vrn-stale-input while leaving source tags intact for audit.
func (c *Client) Invalidate(ctx context.Context, params pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.MemoryInvalidateResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return pluginapi.MemoryInvalidateResult{}, err
	}

	writeCtx, cancel := context.WithTimeout(ctx, c.writeTimeout)
	defer cancel()

	bank := bankPath(params.Bank)
	filters := url.Values{
		"tags":       {ActiveTag, params.SourceTag},
		"tags_match": {DefaultTagsMatch},
		"limit":      {strconv.Itoa(invalidatePageSize)},
	}
	patched := make(map[string]struct{})
	invalidated := 0

	for {
		var page struct {
			Items []struct {
				ID   string   `json:"id"`
				Tags []string `json:"tags"`
			} `json:"items"`
		}
		status, err := c.doJSON(writeCtx, http.MethodGet, bank+"/documents?"+filters.Encode(), nil, &page)
		if status == http.StatusNotFound {
			return pluginapi.MemoryInvalidateResult{Invalidated: invalidated}, nil
		}
		if err != nil {
			return pluginapi.MemoryInvalidateResult{}, err
		}
		if page.Items == nil || len(page.Items) > invalidatePageSize {
			return pluginapi.MemoryInvalidateResult{}, fmt.Errorf("%w: invalid document page", ErrUnavailable)
		}
		for _, item := range page.Items {
			if pluginapi.ValidateMemoryDocumentID(item.ID) != nil ||
				!slices.Contains(item.Tags, params.SourceTag) ||
				!slices.Contains(item.Tags, ActiveTag) {
				return pluginapi.MemoryInvalidateResult{}, fmt.Errorf("%w: invalid document for invalidation", ErrUnavailable)
			}
			if _, seen := patched[item.ID]; seen {
				return pluginapi.MemoryInvalidateResult{}, fmt.Errorf("%w: invalidation pagination did not advance", ErrUnavailable)
			}
			n, err := c.markDocumentStale(writeCtx, bank, item.ID)
			if err != nil {
				return pluginapi.MemoryInvalidateResult{}, err
			}
			patched[item.ID] = struct{}{}
			invalidated += n
		}
		if len(page.Items) < invalidatePageSize {
			return pluginapi.MemoryInvalidateResult{Invalidated: invalidated}, nil
		}
	}
}

func (c *Client) markDocumentStale(ctx context.Context, bank, docID string) (int, error) {
	patch := struct {
		AddTags    []string `json:"add_tags"`
		RemoveTags []string `json:"remove_tags"`
	}{
		AddTags:    []string{StaleTag},
		RemoveTags: []string{ActiveTag},
	}
	var reply struct {
		Success bool `json:"success"`
	}
	status, err := c.doJSON(ctx, http.MethodPatch, bank+"/documents/"+docID, patch, &reply)
	if status == http.StatusNotFound {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !reply.Success {
		return 0, fmt.Errorf("%w: document update was not acknowledged", ErrUnavailable)
	}
	return 1, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, input, output any) (int, error) {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return 0, fmt.Errorf("%w: encode request", ErrUnavailable)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return 0, fmt.Errorf("%w: build request", ErrUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, errors.Join(ErrUnavailable, ctx.Err())
		}
		return 0, fmt.Errorf("%w: HTTP request failed", ErrUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	if err != nil && ctx.Err() != nil {
		return resp.StatusCode, errors.Join(ErrUnavailable, ctx.Err())
	}
	if err != nil || len(data) > maxResponseBodyBytes || json.Unmarshal(data, output) != nil {
		return resp.StatusCode, fmt.Errorf("%w: invalid HTTP response", ErrUnavailable)
	}
	return resp.StatusCode, nil
}

type recallRequest struct {
	Query     string   `json:"query"`
	Budget    string   `json:"budget"`
	MaxTokens int      `json:"max_tokens"`
	Tags      []string `json:"tags"`
	TagsMatch string   `json:"tags_match"`
}

func buildRankRequest(params pluginapi.MemoryRankParams) recallRequest {
	query := params.Query
	if query == "" {
		query = DefaultRecallQuery
	}
	budget := params.Budget
	if budget == "" {
		budget = DefaultRecallBudget
	}
	maxTokens := params.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultRecallMaxTokens
	}
	tags := params.Tags
	if len(tags) == 0 {
		tags = []string{ActiveTag}
	}
	tagsMatch := params.TagsMatch
	if tagsMatch == "" {
		tagsMatch = DefaultTagsMatch
	}
	return recallRequest{
		Query:     query,
		Budget:    budget,
		MaxTokens: maxTokens,
		Tags:      tags,
		TagsMatch: tagsMatch,
	}
}

func bankPath(bank string) string {
	if strings.HasPrefix(bank, "/") {
		return bank
	}
	return "/v1/default/banks/" + bank
}

func ensureActiveTag(in []string) []string {
	if slices.Contains(in, ActiveTag) {
		return slices.Clone(in)
	}
	out := make([]string, 0, len(in)+1)
	out = append(out, ActiveTag)
	out = append(out, in...)
	return out
}

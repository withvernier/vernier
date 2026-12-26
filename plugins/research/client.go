package research

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

var (
	// ErrPaperNotFound indicates that the requested paper ID was not found upstream.
	ErrPaperNotFound = errors.New("research paper not found")
	// ErrInvalidPaperID indicates an unrecognized or malformed paper identifier.
	ErrInvalidPaperID = errors.New("invalid research paper identifier")
	// ErrInvalidQuery indicates an empty or malformed search query or source list.
	ErrInvalidQuery = errors.New("invalid research search parameters")
	// ErrOfflineMode indicates network access was skipped because offline=true was requested.
	ErrOfflineMode = errors.New("offline mode: upstream network lookup disabled")

	errUpstreamNotFound = errors.New("upstream 404")

	arxivNewIDRe = regexp.MustCompile(`^\d{4}\.\d{4,5}(?:v\d+)?$`)
	arxivOldIDRe = regexp.MustCompile(`^[a-z-]+(?:\.[A-Z]{2})?/\d{7}(?:v\d+)?$`)
	openAlexIDRe = regexp.MustCompile(`^[Ww]\d{3,}$`)
	doiRe        = regexp.MustCompile(`^10\.\d{4,9}/\S+$`)
)

// Manifest parses and validates the embedded Manifest v1 for vrn-plugin-research.
func Manifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// Config configures the production SSRF-hardened scientific research client.
// Endpoint overrides and loopback access are intentionally excluded from production Config.
type Config struct {
	Timeout          time.Duration
	MaxResponseBytes int64
	Mailto           string
	UserAgent        string
	RateLimit        time.Duration
	rateLimitSet     bool
}

// Client queries allowlisted academic APIs (arXiv, OpenAlex) with SSRF/redirect/XXE guards
// and per-source polite rate limiting.
type Client struct {
	arxivBaseURL         string
	openAlexBaseURL      string
	maxResponseBytes     int64
	userAgent            string
	allowLoopbackForTest bool
	httpClient           *http.Client

	rateLimit   time.Duration
	rateMu      sync.Mutex
	nextAllowed map[string]time.Time
}

// NewClient constructs a production Client pinned strictly to official arXiv and OpenAlex HTTPS origins.
func NewClient(cfg Config) (*Client, error) {
	return newClientWithEndpoints(cfg, DefaultArxivBaseURL, DefaultOpenAlexBaseURL, false)
}

func newClientWithEndpoints(cfg Config, arxivBaseURL, openAlexBaseURL string, allowLoopbackForTest bool) (*Client, error) {
	arxivURL := strings.TrimSpace(arxivBaseURL)
	if arxivURL == "" {
		arxivURL = DefaultArxivBaseURL
	}
	openAlexURL := strings.TrimSpace(openAlexBaseURL)
	if openAlexURL == "" {
		openAlexURL = DefaultOpenAlexBaseURL
	}
	if _, err := ValidateTargetURL(arxivURL, allowLoopbackForTest); err != nil {
		return nil, fmt.Errorf("invalid arxiv base url: %w", err)
	}
	if _, err := ValidateTargetURL(openAlexURL, allowLoopbackForTest); err != nil {
		return nil, fmt.Errorf("invalid openalex base url: %w", err)
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = MaxResponseBytes
	}
	rateLimit := cfg.RateLimit
	if !cfg.rateLimitSet && rateLimit == 0 {
		rateLimit = DefaultRateLimit
	}
	if rateLimit < 0 {
		rateLimit = 0
	}

	ua := buildUserAgent(cfg.UserAgent, cfg.Mailto)
	transport := &http.Transport{
		DialContext:           safeDialContext(allowLoopbackForTest, timeout),
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Client{
		arxivBaseURL:         arxivURL,
		openAlexBaseURL:      openAlexURL,
		maxResponseBytes:     maxBytes,
		userAgent:            ua,
		allowLoopbackForTest: allowLoopbackForTest,
		rateLimit:            rateLimit,
		nextAllowed:          make(map[string]time.Time, 2),
		httpClient: &http.Client{
			Timeout:       timeout,
			Transport:     transport,
			CheckRedirect: noRedirectPolicy,
		},
	}, nil
}

func buildUserAgent(customUA, mailto string) string {
	if ua := strings.TrimSpace(customUA); ua != "" {
		return ua
	}
	email := strings.TrimSpace(mailto)
	if email != "" && !strings.ContainsAny(email, "\r\n\x00 ") {
		return fmt.Sprintf("Vernier-Research-Plugin/1.0 (mailto:%s)", email)
	}
	return "Vernier-Research-Plugin/1.0"
}

// ConfigFromInitContext extracts validated plugin configuration from plugin/initialize.
func ConfigFromInitContext(init pluginapi.InitContext) Config {
	var cfg Config
	if rawMailto, ok := init.Config["mailto"].(string); ok {
		cfg.Mailto = strings.TrimSpace(rawMailto)
	}
	if sec, ok := intFromAny(init.Config["request_timeout_seconds"]); ok && sec > 0 {
		cfg.Timeout = time.Duration(sec) * time.Second
	}
	if ms, ok := intFromAny(init.Config["rate_limit_ms"]); ok && ms >= 0 {
		cfg.RateLimit = time.Duration(ms) * time.Millisecond
		cfg.rateLimitSet = true
	}
	return cfg
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

// NewPluginServer creates a configured pluginapi.Server wired with research/search and research/fetch.
func NewPluginServer() (*pluginapi.Server, error) {
	return newPluginServer(NewClient)
}

func newPluginServer(factory func(Config) (*Client, error)) (*pluginapi.Server, error) {
	manifest, err := Manifest()
	if err != nil {
		return nil, err
	}

	var (
		mu     sync.RWMutex
		client *Client
	)
	getClient := func() (*Client, error) {
		mu.RLock()
		c := client
		mu.RUnlock()
		if c == nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "research client not initialized")
		}
		return c, nil
	}

	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
		OnInitialize: func(_ context.Context, init pluginapi.InitContext) error {
			c, err := factory(ConfigFromInitContext(init))
			if err != nil {
				return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
			}
			mu.Lock()
			client = c
			mu.Unlock()
			return nil
		},
		OnHealth: func(_ context.Context) (pluginapi.HealthResult, error) {
			mu.RLock()
			ready := client != nil
			mu.RUnlock()
			if !ready {
				return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK, Message: "awaiting initialize"}, nil
			}
			return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK, Message: "ready"}, nil
		},
		OnShutdown: func(_ context.Context) error {
			mu.Lock()
			c := client
			client = nil
			mu.Unlock()
			if c != nil && c.httpClient != nil {
				c.httpClient.CloseIdleConnections()
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}

	if err := srv.Handle(pluginapi.MethodResearchSearch, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params pluginapi.ResearchSearchParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid search params: %v", err))
		}
		c, err := getClient()
		if err != nil {
			return nil, err
		}
		res, err := c.Search(ctx, params)
		if err != nil {
			return nil, mapResearchRPCError(err)
		}
		return res, nil
	}); err != nil {
		return nil, err
	}

	if err := srv.Handle(pluginapi.MethodResearchFetch, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params pluginapi.ResearchFetchParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid fetch params: %v", err))
		}
		c, err := getClient()
		if err != nil {
			return nil, err
		}
		res, err := c.Fetch(ctx, params)
		if err != nil {
			return nil, mapResearchRPCError(err)
		}
		return res, nil
	}); err != nil {
		return nil, err
	}

	return srv, nil
}

func mapResearchRPCError(err error) error {
	switch {
	case errors.Is(err, ErrInvalidQuery), errors.Is(err, ErrInvalidPaperID):
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	case errors.Is(err, ErrOfflineMode), errors.Is(err, ErrPaperNotFound):
		return pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	case errors.Is(err, ErrResponseTooLarge):
		return pluginapi.NewRPCError(pluginapi.ErrCodePayloadTooLarge, err.Error())
	default:
		return err
	}
}

func (c *Client) waitRateLimit(ctx context.Context, source string) error {
	if c.rateLimit <= 0 {
		return nil
	}
	c.rateMu.Lock()
	now := time.Now()
	next := c.nextAllowed[source]
	if next.Before(now) {
		next = now
	}
	wait := next.Sub(now)
	c.nextAllowed[source] = next.Add(c.rateLimit)
	c.rateMu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) doGET(ctx context.Context, source, rawURL, accept string) ([]byte, error) {
	u, err := ValidateTargetURL(rawURL, c.allowLoopbackForTest)
	if err != nil {
		return nil, err
	}
	if err := c.waitRateLimit(ctx, source); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrRedirectBlocked, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, errUpstreamNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	return readLimitedBody(resp.Body, c.maxResponseBytes)
}

// NormalizeSources validates and deduplicates requested research sources.
func NormalizeSources(sources []string) ([]string, error) {
	if len(sources) == 0 {
		return []string{SourceArxiv, SourceOpenAlex}, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(sources))
	for _, raw := range sources {
		for _, part := range strings.Split(raw, ",") {
			s := strings.ToLower(strings.TrimSpace(part))
			if s == "" {
				continue
			}
			if s != SourceArxiv && s != SourceOpenAlex {
				return nil, fmt.Errorf("%w: unsupported research source %q (allowed: arxiv, openalex)", ErrInvalidQuery, s)
			}
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	if len(out) == 0 {
		return []string{SourceArxiv, SourceOpenAlex}, nil
	}
	slices.Sort(out)
	return out, nil
}

// NormalizeLimit clamps limit into [1, MaxLimit] using DefaultLimit when <= 0.
func NormalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

func isValidArxivID(id string) bool {
	return arxivNewIDRe.MatchString(id) || arxivOldIDRe.MatchString(id)
}

// NormalizePaperID parses an arXiv ID, OpenAlex work ID, or DOI into canonical form.
func NormalizePaperID(raw string) (canonicalID, source, upstreamID string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", fmt.Errorf("%w: empty paper id", ErrInvalidPaperID)
	}
	if rest, ok := trimPrefixFold(s, "paper:"); ok {
		s = strings.TrimSpace(rest)
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "arxiv:") ||
		strings.HasPrefix(lower, "https://arxiv.org/abs/") ||
		strings.HasPrefix(lower, "http://arxiv.org/abs/") ||
		strings.HasPrefix(lower, "https://export.arxiv.org/abs/") ||
		strings.HasPrefix(lower, "http://export.arxiv.org/abs/"):
		id := extractArxivID(s)
		if !isValidArxivID(id) {
			return "", "", "", fmt.Errorf("%w: malformed arXiv id %q", ErrInvalidPaperID, raw)
		}
		return "arxiv:" + id, SourceArxiv, id, nil
	case strings.HasPrefix(lower, "openalex:") ||
		strings.HasPrefix(lower, "https://openalex.org/") ||
		strings.HasPrefix(lower, "http://openalex.org/") ||
		strings.HasPrefix(lower, "https://api.openalex.org/works/") ||
		strings.HasPrefix(lower, "http://api.openalex.org/works/") ||
		openAlexIDRe.MatchString(s):
		id := strings.ToUpper(extractOpenAlexID(s))
		if !openAlexIDRe.MatchString(id) {
			return "", "", "", fmt.Errorf("%w: malformed OpenAlex id %q", ErrInvalidPaperID, raw)
		}
		return "openalex:" + id, SourceOpenAlex, id, nil
	case strings.HasPrefix(lower, "doi:") ||
		strings.HasPrefix(lower, "https://doi.org/") ||
		strings.HasPrefix(lower, "http://doi.org/") ||
		strings.HasPrefix(lower, "https://dx.doi.org/") ||
		strings.HasPrefix(lower, "http://dx.doi.org/") ||
		doiRe.MatchString(s):
		doi := NormalizeDOI(s)
		if !doiRe.MatchString(doi) {
			return "", "", "", fmt.Errorf("%w: malformed DOI %q", ErrInvalidPaperID, raw)
		}
		return "doi:" + doi, SourceOpenAlex, doi, nil
	case isValidArxivID(s):
		return "arxiv:" + s, SourceArxiv, s, nil
	default:
		return "", "", "", fmt.Errorf("%w: unrecognized identifier %q", ErrInvalidPaperID, raw)
	}
}

// Search queries the selected allowlisted sources, normalizes all records, deduplicates by DOI/PaperID,
// and degrades gracefully with warnings when one upstream source fails.
func (c *Client) Search(ctx context.Context, params pluginapi.ResearchSearchParams) (pluginapi.ResearchSearchResult, error) {
	if params.Offline {
		return pluginapi.ResearchSearchResult{}, ErrOfflineMode
	}
	query := strings.TrimSpace(params.Query)
	if query == "" {
		return pluginapi.ResearchSearchResult{}, fmt.Errorf("%w: research search query must not be empty", ErrInvalidQuery)
	}
	sources, err := NormalizeSources(params.Sources)
	if err != nil {
		return pluginapi.ResearchSearchResult{}, err
	}
	limit := NormalizeLimit(params.Limit)

	var combined []pluginapi.ResearchPaper
	var warnings []string
	var errs []error
	for _, src := range sources {
		var batch []pluginapi.ResearchPaper
		var srcErr error
		switch src {
		case SourceArxiv:
			batch, srcErr = c.searchArxiv(ctx, query, limit)
		case SourceOpenAlex:
			batch, srcErr = c.searchOpenAlex(ctx, query, limit)
		}
		if srcErr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src, srcErr))
			warnings = append(warnings, fmt.Sprintf("%s unavailable: %v", src, srcErr))
			continue
		}
		combined = append(combined, batch...)
	}
	if len(combined) == 0 && len(errs) == len(sources) {
		return pluginapi.ResearchSearchResult{}, errors.Join(errs...)
	}

	return pluginapi.ResearchSearchResult{
		Query:    query,
		Sources:  sources,
		Papers:   deduplicatePapers(combined, limit),
		Warnings: warnings,
	}, nil
}

// Fetch retrieves a single paper by arXiv ID, OpenAlex work ID, or DOI.
func (c *Client) Fetch(ctx context.Context, params pluginapi.ResearchFetchParams) (pluginapi.ResearchFetchResult, error) {
	if params.Offline {
		return pluginapi.ResearchFetchResult{}, ErrOfflineMode
	}
	_, source, upstreamID, err := NormalizePaperID(params.PaperID)
	if err != nil {
		return pluginapi.ResearchFetchResult{}, err
	}
	var paper pluginapi.ResearchPaper
	var found bool
	switch source {
	case SourceArxiv:
		paper, found, err = c.fetchArxivByID(ctx, upstreamID)
	case SourceOpenAlex:
		paper, found, err = c.fetchOpenAlexWork(ctx, upstreamID)
	}
	if err != nil {
		return pluginapi.ResearchFetchResult{}, err
	}
	if !found {
		return pluginapi.ResearchFetchResult{}, fmt.Errorf("%w: %s", ErrPaperNotFound, params.PaperID)
	}
	return pluginapi.ResearchFetchResult{Paper: paper}, nil
}

func deduplicatePapers(papers []pluginapi.ResearchPaper, limit int) []pluginapi.ResearchPaper {
	if len(papers) == 0 {
		return []pluginapi.ResearchPaper{}
	}
	byKey := make(map[string]int, len(papers))
	out := make([]pluginapi.ResearchPaper, 0, min(len(papers), limit))
	for _, p := range papers {
		key := strings.ToLower(p.PaperID)
		if normDOI := NormalizeDOI(p.DOI); normDOI != "" {
			key = "doi:" + normDOI
		}
		if idx, exists := byKey[key]; exists {
			mergePaperMetadata(&out[idx], p)
			continue
		}
		if len(out) >= limit {
			continue
		}
		byKey[key] = len(out)
		out = append(out, p)
	}
	return out
}

func mergePaperMetadata(dst *pluginapi.ResearchPaper, src pluginapi.ResearchPaper) {
	if src.Citations > dst.Citations {
		dst.Citations = src.Citations
	}
	if strings.TrimSpace(dst.Title) == "" && strings.TrimSpace(src.Title) != "" {
		dst.Title = src.Title
	}
	if len(dst.Authors) == 0 && len(src.Authors) > 0 {
		dst.Authors = slices.Clone(src.Authors)
	}
	if dst.Year <= 0 && src.Year > 0 {
		dst.Year = src.Year
	}
	if dst.Venue == "" && src.Venue != "" {
		dst.Venue = src.Venue
	}
	if dst.DOI == "" && src.DOI != "" {
		dst.DOI = src.DOI
	}
	if dst.Abstract == "" && src.Abstract != "" {
		dst.Abstract = src.Abstract
	}
}

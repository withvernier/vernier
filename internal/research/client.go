package research

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	"vernier/internal/security"
)

var (
	// ErrPaperNotFound indicates that the requested paper ID was not found upstream.
	ErrPaperNotFound = errors.New("research paper not found")
	// ErrInvalidPaperID indicates an unrecognized or malformed paper identifier.
	ErrInvalidPaperID = errors.New("invalid research paper identifier")

	errUpstreamNotFound = errors.New("upstream 404")

	arxivNewIDRe = regexp.MustCompile(`^\d{4}\.\d{4,5}(?:v\d+)?$`)
	arxivOldIDRe = regexp.MustCompile(`^[a-z-]+(?:\.[A-Z]{2})?/\d{7}(?:v\d+)?$`)
	openAlexIDRe = regexp.MustCompile(`^[Ww]\d{3,}$`)
	doiRe        = regexp.MustCompile(`^10\.\d{4,9}/\S+$`)
)

// Config configures the SSRF-hardened scientific research HTTP client.
type Config struct {
	ArxivBaseURL         string
	OpenAlexBaseURL      string
	Timeout              time.Duration
	MaxResponseBytes     int64
	UserAgent            string
	AllowLoopbackForTest bool
}

// Client queries allowlisted academic APIs (arXiv, OpenAlex) with SSRF/redirect/XXE guards.
type Client struct {
	arxivBaseURL         string
	openAlexBaseURL      string
	maxResponseBytes     int64
	userAgent            string
	allowLoopbackForTest bool
	httpClient           *http.Client
}

// NewClient validates endpoints against the SSRF allowlist and constructs a hardened Client.
func NewClient(cfg Config) (*Client, error) {
	arxivURL := strings.TrimSpace(cfg.ArxivBaseURL)
	if arxivURL == "" {
		arxivURL = DefaultArxivBaseURL
	}
	openAlexURL := strings.TrimSpace(cfg.OpenAlexBaseURL)
	if openAlexURL == "" {
		openAlexURL = DefaultOpenAlexBaseURL
	}
	if _, err := ValidateTargetURL(arxivURL, cfg.AllowLoopbackForTest); err != nil {
		return nil, fmt.Errorf("invalid arxiv base url: %w", err)
	}
	if _, err := ValidateTargetURL(openAlexURL, cfg.AllowLoopbackForTest); err != nil {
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
	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = "Vernier-Research-Gateway/1.0 (mailto:vernier@localhost)"
	}

	transport := &http.Transport{
		DialContext:           safeDialContext(cfg.AllowLoopbackForTest, timeout),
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
		allowLoopbackForTest: cfg.AllowLoopbackForTest,
		httpClient: &http.Client{
			Timeout:       timeout,
			Transport:     transport,
			CheckRedirect: blockRedirects,
		},
	}, nil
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
				return nil, fmt.Errorf("unsupported research source %q (allowed: arxiv, openalex)", s)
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

// ComputeQueryHash produces a deterministic cache key for (query, sources, limit).
func ComputeQueryHash(query string, sources []string, limit int) string {
	normQ := strings.ToLower(strings.TrimSpace(multiSpaceRe.ReplaceAllString(query, " ")))
	normSrc := slices.Clone(sources)
	slices.Sort(normSrc)
	raw := fmt.Sprintf("v1|q=%s|s=%s|l=%d", normQ, strings.Join(normSrc, ","), NormalizeLimit(limit))
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// NormalizeDOI removes URL/scheme prefixes and lowercases a DOI.
func NormalizeDOI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	isURL := false
	for _, pfx := range []string{"https://doi.org/", "http://doi.org/", "https://dx.doi.org/", "http://dx.doi.org/"} {
		if rest, ok := trimPrefixFold(s, pfx); ok {
			s = strings.TrimSpace(rest)
			isURL = true
			break
		}
	}
	if !isURL {
		if rest, ok := trimPrefixFold(s, "doi:"); ok {
			s = strings.TrimSpace(rest)
		}
	}
	if isURL {
		if idx := strings.IndexAny(s, "?#"); idx >= 0 {
			s = s[:idx]
		}
		if decoded, err := url.PathUnescape(s); err == nil {
			s = decoded
		}
		s = strings.TrimSpace(s)
	}
	return strings.ToLower(trimDOIPunctuation(s))
}

func trimPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

func trimDOIPunctuation(s string) string {
	s = strings.TrimLeft(s, ".,;)")
	for len(s) > 0 {
		last := s[len(s)-1]
		if last == '.' || last == ',' || last == ';' {
			s = s[:len(s)-1]
			continue
		}
		if last == ')' && trailingClosingParenUnmatched(s) {
			s = s[:len(s)-1]
			continue
		}
		break
	}
	return s
}

func trailingClosingParenUnmatched(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			} else if i == len(s)-1 {
				return true
			}
		}
	}
	return false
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

// Search queries the selected allowlisted sources, sanitizes all records, and deduplicates results.
func (c *Client) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return SearchResult{}, errors.New("research search query must not be empty")
	}
	sources, err := NormalizeSources(req.Sources)
	if err != nil {
		return SearchResult{}, err
	}
	limit := NormalizeLimit(req.Limit)
	qHash := ComputeQueryHash(query, sources, limit)

	var combined []Paper
	var warnings []string
	var errs []error
	for _, src := range sources {
		var batch []Paper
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
		return SearchResult{}, errors.Join(errs...)
	}

	deduped := deduplicatePapers(combined, limit)
	return SearchResult{
		Query:     query,
		QueryHash: qHash,
		Sources:   sources,
		Papers:    deduped,
		Warnings:  warnings,
		IFC:       aggregateIFCLabels(deduped),
	}, nil
}

// Fetch retrieves a single paper by arXiv ID, OpenAlex work ID, or DOI.
func (c *Client) Fetch(ctx context.Context, rawID string) (FetchResult, error) {
	_, source, upstreamID, err := NormalizePaperID(rawID)
	if err != nil {
		return FetchResult{}, err
	}
	var paper Paper
	var found bool
	switch source {
	case SourceArxiv:
		paper, found, err = c.fetchArxivByID(ctx, upstreamID)
	case SourceOpenAlex:
		paper, found, err = c.fetchOpenAlexWork(ctx, upstreamID)
	}
	if err != nil {
		return FetchResult{}, err
	}
	if !found {
		return FetchResult{}, fmt.Errorf("%w: %s", ErrPaperNotFound, rawID)
	}
	return FetchResult{
		Paper: paper,
		IFC:   paper.IFC,
	}, nil
}

func deduplicatePapers(papers []Paper, limit int) []Paper {
	if len(papers) == 0 {
		return []Paper{}
	}
	byKey := make(map[string]int, len(papers))
	out := make([]Paper, 0, min(len(papers), limit))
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

func mergePaperMetadata(dst *Paper, src Paper) {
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
	if src.IFC.Tainted {
		dst.IFC.Tainted = true
	}
	if src.IFC.AuditBlocked {
		dst.IFC.AuditBlocked = true
	}
}

func sanitizePaperWithOptions(ctx context.Context, p Paper, unescapeHTML bool) Paper {
	flagSet := map[string]bool{}
	blockedAny := false
	mergeFlags := func(flags []string, blk bool) {
		for _, fl := range flags {
			flagSet[fl] = true
		}
		if blk {
			blockedAny = true
		}
	}

	var fl []string
	var blk bool
	p.Title, fl, blk = sanitizeSourceText(ctx, p.PaperID+"/title", p.Title, MaxTitleRunes, unescapeHTML)
	mergeFlags(fl, blk)

	p.Abstract, fl, blk = sanitizeSourceText(ctx, p.PaperID+"/abstract", p.Abstract, MaxAbstractRunes, unescapeHTML)
	mergeFlags(fl, blk)

	p.Venue, fl, blk = sanitizeSourceText(ctx, p.PaperID+"/venue", p.Venue, 200, unescapeHTML)
	mergeFlags(fl, blk)

	cleanAuthors := make([]string, 0, len(p.Authors))
	for i, a := range p.Authors {
		if i >= 25 {
			break
		}
		ca, afl, ablk := sanitizeSourceText(ctx, fmt.Sprintf("%s/author[%d]", p.PaperID, i), a, 120, unescapeHTML)
		mergeFlags(afl, ablk)
		if ca != "" {
			cleanAuthors = append(cleanAuthors, ca)
		}
	}
	p.Authors = cleanAuthors
	p.DOI = NormalizeDOI(p.DOI)
	p.URL = sanitizePaperURL(p.URL)
	if p.Citations < 0 {
		p.Citations = 0
	}
	if p.Year < 0 {
		p.Year = 0
	}

	flags := sortedKeys(flagSet)
	p.IFC = IFCLabels{
		Integrity:       IFCIntegrityUntrusted,
		Confidentiality: IFCConfidentialityPublic,
		TrustLevel:      TrustLevelUntrustedExternal,
		Tainted:         len(flags) > 0,
		Sanitized:       true,
		AuditBlocked:    blockedAny,
		AuditFlags:      flags,
	}
	return p
}

func sanitizeSourceText(ctx context.Context, fieldPath, raw string, maxRunes int, unescapeHTML bool) (cleaned string, flags []string, blocked bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	flagSet := map[string]bool{}
	highDetected := auditTextInto(ctx, fieldPath+":raw", raw, flagSet)

	s := stripSafeHTML(raw)
	if unescapeHTML {
		s = stripSafeHTML(html.UnescapeString(s))
	}
	s, removedUnicode := security.StripIngressUnicode(s)
	if removedUnicode > 0 {
		flagSet["unicode-stripped"] = true
	}
	s = strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
	if maxRunes > 0 {
		s = ClampRunes(s, maxRunes)
	}

	highDetected = auditTextInto(ctx, fieldPath+":normalized", s, flagSet) || highDetected
	if !unescapeHTML {
		if shadow := html.UnescapeString(s); shadow != s {
			shadow = stripSafeHTML(shadow)
			shadow, _ = security.StripIngressUnicode(shadow)
			shadow = strings.TrimSpace(multiSpaceRe.ReplaceAllString(shadow, " "))
			highDetected = auditTextInto(ctx, fieldPath+":unescaped", shadow, flagSet) || highDetected
		}
	}

	flags = sortedKeys(flagSet)
	if highDetected && hasBlockingRule(flagSet) {
		return fmt.Sprintf("[REDACTED_BY_IFC_AUDIT: %s]", strings.Join(flags, ",")), flags, true
	}
	return s, flags, false
}

func stripSafeHTML(s string) string {
	if !strings.ContainsAny(s, "<>") {
		return s
	}
	z := xhtml.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	b.Grow(len(s))
	for {
		switch tt := z.Next(); tt {
		case xhtml.ErrorToken:
			return b.String()
		case xhtml.TextToken:
			b.Write(z.Raw())
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			raw := bytes.Clone(z.Raw())
			tok := z.Token()
			if len(tok.Attr) > 0 && !bytes.Contains(raw, []byte{'='}) {
				b.Write(raw)
			} else {
				b.WriteByte(' ')
			}
		case xhtml.EndTagToken, xhtml.CommentToken, xhtml.DoctypeToken:
			b.WriteByte(' ')
		}
	}
}

func auditTextInto(ctx context.Context, path, text string, flagSet map[string]bool) bool {
	rep, err := security.AuditText(ctx, path, text)
	if err != nil {
		flagSet["audit-error"] = true
		return true
	}
	return collectAuditFlags(rep, flagSet)
}

func aggregateIFCLabels(papers []Paper) IFCLabels {
	ifc := DefaultIFCLabels()
	flagSet := map[string]bool{}
	for _, p := range papers {
		if p.IFC.Tainted {
			ifc.Tainted = true
		}
		if p.IFC.AuditBlocked {
			ifc.AuditBlocked = true
		}
		for _, f := range p.IFC.AuditFlags {
			flagSet[f] = true
		}
	}
	ifc.AuditFlags = sortedKeys(flagSet)
	return ifc
}

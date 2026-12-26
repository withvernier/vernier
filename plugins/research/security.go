package research

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"vernier/pkg/pluginapi"
)

const (
	// DefaultArxivBaseURL is the official arXiv Atom API origin.
	DefaultArxivBaseURL = "https://export.arxiv.org"
	// DefaultOpenAlexBaseURL is the official OpenAlex REST API origin.
	DefaultOpenAlexBaseURL = "https://api.openalex.org"

	// SourceArxiv identifies records sourced from arXiv.
	SourceArxiv = "arxiv"
	// SourceOpenAlex identifies records sourced from OpenAlex.
	SourceOpenAlex = "openalex"

	// MaxAbstractRunes enforces the strict upper bound on returned paper abstracts.
	MaxAbstractRunes = 1200
	// MaxTitleRunes caps paper titles to a safe length.
	MaxTitleRunes = 400
	// MaxVenueRunes caps publication venue names to a safe length.
	MaxVenueRunes = 200
	// MaxAuthorRunes caps individual author display names to a safe length.
	MaxAuthorRunes = 120
	// MaxAuthorsPerPaper caps the number of authors retained per paper.
	MaxAuthorsPerPaper = 25
	// MaxResponseBytes caps upstream HTTP response bodies to prevent memory abuse (2 MiB).
	MaxResponseBytes int64 = 2 << 20
	// DefaultTimeout is the upstream HTTP client timeout.
	DefaultTimeout = 10 * time.Second
	// DefaultRateLimit is the default polite delay between consecutive upstream requests per source.
	DefaultRateLimit = 200 * time.Millisecond
	// DefaultLimit is the default result count for search queries.
	DefaultLimit = 5
	// MaxLimit is the maximum result count for search queries.
	MaxLimit = 20
)

var (
	// ErrSSRFBlocked indicates that a URL or resolved IP failed SSRF allowlist validation.
	ErrSSRFBlocked = errors.New("SSRF guard: host, scheme, or IP address is not allowed")
	// ErrRedirectBlocked indicates that an upstream HTTP redirect was refused.
	ErrRedirectBlocked = errors.New("SSRF guard: HTTP redirects are blocked")
	// ErrUnsafeXML indicates that an XML payload contained forbidden DTD/ENTITY directives.
	ErrUnsafeXML = errors.New("XXE guard: forbidden DTD or ENTITY declaration in XML")
	// ErrResponseTooLarge indicates an upstream HTTP response exceeded MaxResponseBytes.
	ErrResponseTooLarge = errors.New("response guard: upstream body exceeds size limit")

	allowedAcademicHosts = map[string]bool{
		"export.arxiv.org": true,
		"api.openalex.org": true,
	}

	multiSpaceRe = regexp.MustCompile(`\s+`)
	unsafeXMLRe  = regexp.MustCompile(`(?i)<!\s*(?:doctype|entity|element|attlist)\b`)
	cgnatPrefix  = netip.MustParsePrefix("100.64.0.0/10")
	benchPrefix  = netip.MustParsePrefix("198.18.0.0/15")
)

// ValidateTargetURL enforces the strict academic host allowlist and HTTPS:443-only policy.
// When allowLoopbackForTest is true (test-only hook), localhost / 127.0.0.1 / ::1 HTTP(S) servers are permitted.
func ValidateTargetURL(rawURL string, allowLoopbackForTest bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrSSRFBlocked)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: parse url: %v", ErrSSRFBlocked, err)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo is forbidden", ErrSSRFBlocked)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, fmt.Errorf("%w: empty host", ErrSSRFBlocked)
	}
	if allowLoopbackForTest && isLoopbackHost(host) {
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("%w: unsupported scheme %q", ErrSSRFBlocked, scheme)
		}
		return u, nil
	}
	if scheme != "https" {
		return nil, fmt.Errorf("%w: only https is allowed (got %q)", ErrSSRFBlocked, scheme)
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, fmt.Errorf("%w: non-443 port %q is forbidden", ErrSSRFBlocked, port)
	}
	if !allowedAcademicHosts[host] {
		return nil, fmt.Errorf("%w: host %q is not in academic allowlist", ErrSSRFBlocked, host)
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// IsDisallowedIP reports whether addr belongs to private, loopback, link-local,
// multicast, unspecified, CGNAT, benchmark, or cloud-metadata address ranges.
func IsDisallowedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) ||
		benchPrefix.Contains(addr)
}

func safeDialContext(allowLoopbackForTest bool, timeout time.Duration) func(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid address %q", ErrSSRFBlocked, address)
		}
		cleanHost := strings.ToLower(strings.TrimSuffix(host, "."))
		if allowLoopbackForTest && isLoopbackHost(cleanHost) {
			return dialer.DialContext(ctx, network, address)
		}
		if !allowedAcademicHosts[cleanHost] {
			return nil, fmt.Errorf("%w: dial host %q not allowlisted", ErrSSRFBlocked, cleanHost)
		}
		if port != "443" {
			return nil, fmt.Errorf("%w: dial port %q not allowlisted", ErrSSRFBlocked, port)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", cleanHost)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("%w: dns lookup failed for %q", ErrSSRFBlocked, cleanHost)
		}
		for _, ip := range ips {
			if IsDisallowedIP(ip) {
				return nil, fmt.Errorf("%w: resolved disallowed IP %s for %q", ErrSSRFBlocked, ip.String(), cleanHost)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
}

func noRedirectPolicy(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// RejectUnsafeXML fails closed if an XML document contains DTD or ENTITY declarations.
func RejectUnsafeXML(raw []byte) error {
	if unsafeXMLRe.Match(raw) {
		return ErrUnsafeXML
	}
	return nil
}

// NewSafeXMLDecoder returns a strict XML decoder with empty custom entity expansion
// after rejecting any DTD/ENTITY directives.
func NewSafeXMLDecoder(raw []byte) (*xml.Decoder, error) {
	if err := RejectUnsafeXML(raw); err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	dec.Entity = map[string]string{}
	return dec, nil
}

// StripSafeHTML removes HTML tags and comments while preserving plain mathematical
// inequalities such as "p<0.05" or "a < b and c > d".
func StripSafeHTML(s string) string {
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

// CleanText strips HTML markup, invisible/control Unicode characters, normalizes whitespace,
// and clamps the output to at most maxRunes Unicode runes.
func CleanText(raw string, maxRunes int, unescapeHTML bool) string {
	s := StripSafeHTML(raw)
	if unescapeHTML {
		s = StripSafeHTML(html.UnescapeString(s))
	}
	s = stripControlRunes(s)
	s = strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
	if maxRunes > 0 {
		s = ClampRunes(s, maxRunes)
	}
	return s
}

func stripControlRunes(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r == 0 || unicode.Is(unicode.Cf, r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func sanitizePaperURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	u.User = nil
	return u.String()
}

// ClampRunes truncates s to at most maxRunes Unicode runes without splitting multi-byte UTF-8.
func ClampRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:idx])
		}
		count++
	}
	return s
}

func readLimitedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxResponseBytes
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrResponseTooLarge, maxBytes)
	}
	return raw, nil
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

func normalizePaper(p pluginapi.ResearchPaper, unescapeHTML bool) pluginapi.ResearchPaper {
	p.Title = CleanText(p.Title, MaxTitleRunes, unescapeHTML)
	p.Abstract = CleanText(p.Abstract, MaxAbstractRunes, unescapeHTML)
	p.Venue = CleanText(p.Venue, MaxVenueRunes, unescapeHTML)

	cleanAuthors := make([]string, 0, min(len(p.Authors), MaxAuthorsPerPaper))
	for i, a := range p.Authors {
		if i >= MaxAuthorsPerPaper {
			break
		}
		if ca := CleanText(a, MaxAuthorRunes, unescapeHTML); ca != "" {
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
	return p
}

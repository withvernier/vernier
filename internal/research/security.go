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
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/security"
)

var (
	// ErrSSRFBlocked indicates that a URL or resolved IP failed SSRF allowlist validation.
	ErrSSRFBlocked = errors.New("SSRF guard: host, scheme, or IP address is not allowed")
	// ErrRedirectBlocked indicates that an upstream HTTP redirect was refused.
	ErrRedirectBlocked = errors.New("SSRF guard: HTTP redirects are blocked")
	// ErrUnsafeXML indicates that an XML payload contained forbidden DTD/ENTITY directives.
	ErrUnsafeXML = errors.New("XXE guard: forbidden DTD or ENTITY declaration in XML")

	allowedAcademicHosts = map[string]bool{
		"export.arxiv.org": true,
		"api.openalex.org": true,
	}

	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlTagRe     = regexp.MustCompile(`<[^>]+>`)
	multiSpaceRe  = regexp.MustCompile(`\s+`)
	unsafeXMLRe   = regexp.MustCompile(`(?i)<!\s*(?:doctype|entity|element|attlist)\b`)
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	benchPrefix   = netip.MustParsePrefix("198.18.0.0/15")
)

// ValidateTargetURL enforces the strict academic host allowlist and HTTPS-only policy.
// When allowLoopbackForTest is true, localhost / 127.0.0.1 / ::1 HTTP(S) test servers are permitted.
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
// multicast, unspecified, or cloud-metadata address ranges.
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

func blockRedirects(_ *http.Request, _ []*http.Request) error {
	return ErrRedirectBlocked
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

// SanitizeText performs a two-pass security.AuditText inspection around HTML/Unicode
// normalization so obfuscated prompt injections, invisible Unicode, and secrets are
// caught both before and after unescaping/stripping.
func SanitizeText(ctx context.Context, fieldPath, raw string, maxRunes int) (cleaned string, flags []string, blocked bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	flagSet := map[string]bool{}
	highDetected := false

	// Pass 1: audit raw ingress payload before any HTML/Unicode stripping.
	if rep1, err := security.AuditText(ctx, fieldPath+":raw", raw); err == nil {
		highDetected = collectAuditFlags(rep1, flagSet) || highDetected
	} else {
		flagSet["audit-error"] = true
		highDetected = true
	}

	// Normalization: remove HTML comments/tags, unescape entities, strip hidden Unicode, normalize whitespace.
	s := htmlCommentRe.ReplaceAllString(raw, " ")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	// Strip tags again in case entities decoded into tags (e.g. &lt;script&gt;).
	s = htmlCommentRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s, removedUnicode := security.StripIngressUnicode(s)
	if removedUnicode > 0 {
		flagSet["unicode-stripped"] = true
	}
	s = strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
	if maxRunes > 0 {
		s = ClampRunes(s, maxRunes)
	}

	// Pass 2: audit normalized text to catch injections revealed after unescaping or zero-width removal.
	if rep2, err := security.AuditText(ctx, fieldPath+":normalized", s); err == nil {
		highDetected = collectAuditFlags(rep2, flagSet) || highDetected
	} else {
		flagSet["audit-error"] = true
		highDetected = true
	}

	flags = sortedKeys(flagSet)
	if highDetected && hasBlockingRule(flagSet) {
		return fmt.Sprintf("[REDACTED_BY_IFC_AUDIT: %s]", strings.Join(flags, ",")), flags, true
	}
	return s, flags, false
}

func collectAuditFlags(rep security.AuditReport, dst map[string]bool) bool {
	high := false
	for _, f := range rep.Findings {
		rule := strings.TrimSpace(f.RuleID)
		if rule != "" {
			dst[rule] = true
		}
		if f.Severity == security.SeverityHigh {
			high = true
		}
	}
	return high
}

func hasBlockingRule(flagSet map[string]bool) bool {
	for rule := range flagSet {
		if rule == security.RulePromptInjection || rule == "audit-error" || rule == "secret" || strings.HasPrefix(rule, "secret-") {
			return true
		}
	}
	return false
}

// SanitizePaper applies two-pass AuditText sanitization, abstract rune clamping (<= 1200),
// and mandatory IFC labels (integrity=untrusted, confidentiality=public) to a Paper.
func SanitizePaper(ctx context.Context, p Paper) Paper {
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
	p.Title, fl, blk = SanitizeText(ctx, p.PaperID+"/title", p.Title, MaxTitleRunes)
	mergeFlags(fl, blk)

	p.Abstract, fl, blk = SanitizeText(ctx, p.PaperID+"/abstract", p.Abstract, MaxAbstractRunes)
	mergeFlags(fl, blk)

	p.Venue, fl, blk = SanitizeText(ctx, p.PaperID+"/venue", p.Venue, 200)
	mergeFlags(fl, blk)

	cleanAuthors := make([]string, 0, len(p.Authors))
	for i, a := range p.Authors {
		if i >= 25 {
			break
		}
		ca, afl, ablk := SanitizeText(ctx, fmt.Sprintf("%s/author[%d]", p.PaperID, i), a, 120)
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
		return nil, fmt.Errorf("upstream response exceeds %d byte limit", maxBytes)
	}
	return raw, nil
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

package research

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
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

	multiSpaceRe = regexp.MustCompile(`\s+`)
	unsafeXMLRe  = regexp.MustCompile(`(?i)<!\s*(?:doctype|entity|element|attlist)\b`)
	cgnatPrefix  = netip.MustParsePrefix("100.64.0.0/10")
	benchPrefix  = netip.MustParsePrefix("198.18.0.0/15")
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
	return sanitizeSourceText(ctx, fieldPath, raw, maxRunes, true)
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
	return sanitizePaperWithOptions(ctx, p, true)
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

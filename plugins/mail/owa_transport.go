package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"

	"github.com/Azure/go-ntlmssp"
)

const (
	maxLoginRedirects      = 5
	maxTransportDetailRune = 240
	maxLocationDiagRune    = 160
)

type owaRawResponse struct {
	StatusCode int
	Body       []byte
	Location   string
	OWAError   string
}

type owaRedirectKind string

const (
	owaRedirectInvalid           owaRedirectKind = "invalid"
	owaRedirectLanguageSelection owaRedirectKind = "language_selection"
	owaRedirectFBA               owaRedirectKind = "fba"
	owaRedirectSameHost          owaRedirectKind = "same_host"
	owaRedirectCrossHost         owaRedirectKind = "cross_host"
)

type owaRedirectTarget struct {
	Kind         owaRedirectKind
	RequestPath  string
	SafeLocation string
}

type authChallengeKind int

const (
	authChallengeNTLMWithData authChallengeKind = iota
	authChallengeNegotiateWithData
	authChallengeNTLMBare
	authChallengeNegotiateBare
	authChallengeOther
)

// owaAuthNormalizingTransport normalizes WWW-Authenticate headers before go-ntlmssp
// inspects them, working around authheader.GetData returning nil/error when Negotiate
// or Basic appears before an NTLM Type 2 challenge.
type owaAuthNormalizingTransport struct {
	base http.RoundTripper
}

func newOWARoundTripper(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return ntlmssp.Negotiator{
		RoundTripper: &owaAuthNormalizingTransport{base: base},
	}
}

func (t *owaAuthNormalizingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if raw := resp.Header.Values("WWW-Authenticate"); len(raw) > 0 {
			if normalized := normalizeWWWAuthenticate(raw); len(normalized) > 0 {
				resp.Header.Del("WWW-Authenticate")
				for _, h := range normalized {
					resp.Header.Add("WWW-Authenticate", h)
				}
			}
		}
	}
	return resp, nil
}

// normalizeWWWAuthenticate splits multi-challenge WWW-Authenticate headers, canonicalizes
// scheme prefixes expected by go-ntlmssp, and orders NTLM/Negotiate challenge tokens first.
func normalizeWWWAuthenticate(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	var ntlmData, negData, ntlmBare, negBare, other []string
	seen := make(map[string]struct{}, len(values))

	for _, rawVal := range values {
		for _, challenge := range splitWWWAuthenticate(rawVal) {
			canon, kind := canonicalizeAuthChallenge(challenge)
			if canon == "" {
				continue
			}
			if _, dup := seen[canon]; dup {
				continue
			}
			seen[canon] = struct{}{}
			switch kind {
			case authChallengeNTLMWithData:
				ntlmData = append(ntlmData, canon)
			case authChallengeNegotiateWithData:
				negData = append(negData, canon)
			case authChallengeNTLMBare:
				ntlmBare = append(ntlmBare, canon)
			case authChallengeNegotiateBare:
				negBare = append(negBare, canon)
			default:
				other = append(other, canon)
			}
		}
	}

	out := make([]string, 0, len(seen))
	switch {
	case len(ntlmData) > 0:
		out = append(out, ntlmData...)
		out = append(out, negData...)
		out = append(out, ntlmBare...)
		out = append(out, negBare...)
		out = append(out, other...)
	case len(negData) > 0:
		// Omit bare NTLM when only a Negotiate challenge arrived so go-ntlmssp replies with Negotiate.
		out = append(out, negData...)
		out = append(out, negBare...)
		out = append(out, other...)
	default:
		out = append(out, ntlmBare...)
		out = append(out, negBare...)
		out = append(out, other...)
	}
	return out
}

func splitWWWAuthenticate(headerVal string) []string {
	trimmed := strings.TrimSpace(headerVal)
	if trimmed == "" {
		return nil
	}
	var rawParts []string
	start := 0
	inQuotes := false
	escaped := false

	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuotes {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inQuotes = false
			}
			continue
		}
		if ch == '"' {
			inQuotes = true
		} else if ch == ',' {
			if seg := strings.TrimSpace(trimmed[start:i]); seg != "" {
				rawParts = append(rawParts, seg)
			}
			start = i + 1
		}
	}
	if tail := strings.TrimSpace(trimmed[start:]); tail != "" {
		rawParts = append(rawParts, tail)
	}

	challenges := make([]string, 0, len(rawParts))
	for _, seg := range rawParts {
		if len(challenges) > 0 && isAuthParamContinuation(seg) {
			challenges[len(challenges)-1] += ", " + seg
			continue
		}
		challenges = append(challenges, seg)
	}
	return challenges
}

func isAuthParamContinuation(seg string) bool {
	eq := strings.IndexByte(seg, '=')
	if eq == -1 {
		return false
	}
	sp := strings.IndexAny(seg, " \t")
	if sp == -1 || eq < sp {
		return true
	}
	return strings.TrimSpace(seg[sp:eq]) == ""
}

func canonicalizeAuthChallenge(raw string) (string, authChallengeKind) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", authChallengeOther
	}
	scheme := trimmed
	rest := ""
	if sp := strings.IndexAny(trimmed, " \t"); sp >= 0 {
		scheme = trimmed[:sp]
		rest = strings.TrimSpace(trimmed[sp+1:])
	}
	switch strings.ToLower(scheme) {
	case "ntlm":
		if rest != "" {
			return "NTLM " + rest, authChallengeNTLMWithData
		}
		return "NTLM", authChallengeNTLMBare
	case "negotiate":
		if rest != "" {
			return "Negotiate " + rest, authChallengeNegotiateWithData
		}
		return "Negotiate", authChallengeNegotiateBare
	case "basic":
		if rest != "" {
			return "Basic " + rest, authChallengeOther
		}
		return "Basic", authChallengeOther
	default:
		return trimmed, authChallengeOther
	}
}

func classifyOWATransportError(err error, stage string, statusCode int, secrets ...string) *APIError {
	class := classifyTransportKind(err)
	detail := sanitizeTransportDetail(unwrapURLError(err).Error(), secrets...)
	if detail == "" {
		detail = class
	}
	return &APIError{
		Kind:       ErrorKindUpstream,
		StatusCode: statusCode,
		Message:    fmt.Sprintf("ошибка %s (%s): %s", stage, class, detail),
	}
}

func classifyTransportKind(err error) string {
	if isX509Error(err) {
		return "x509"
	}
	if isTLSError(err) {
		return "tls"
	}
	if isTimeoutError(err) {
		return "timeout"
	}
	if isEOFError(err) {
		return "eof"
	}
	if isDialError(err) {
		return "dial"
	}
	lower := strings.ToLower(unwrapURLError(err).Error())
	if strings.Contains(lower, "ntlm") || strings.Contains(lower, "illegal base64") {
		return "ntlm"
	}
	return "transport"
}

func isX509Error(err error) bool {
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	var sysRoots x509.SystemRootsError
	var unhandledCrit x509.UnhandledCriticalExtension
	var constraintErr x509.ConstraintViolationError
	var certVerifyErr *tls.CertificateVerificationError
	return errors.As(err, &unknownAuth) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &sysRoots) ||
		errors.As(err, &unhandledCrit) ||
		errors.As(err, &constraintErr) ||
		errors.As(err, &certVerifyErr)
}

func isTLSError(err error) bool {
	var recErr tls.RecordHeaderError
	var alertErr tls.AlertError
	if errors.As(err, &recErr) || errors.As(err, &alertErr) {
		return true
	}
	lower := strings.ToLower(unwrapURLError(err).Error())
	return strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "tls handshake") ||
		strings.Contains(lower, "http response to https client")
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isEOFError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	lower := strings.ToLower(unwrapURLError(err).Error())
	return strings.Contains(lower, "unexpected eof") || strings.HasSuffix(lower, ": eof") || lower == "eof"
}

func isDialError(err error) bool {
	var dnsErr *net.DNSError
	var addrErr *net.AddrError
	if errors.As(err, &dnsErr) || errors.As(err, &addrErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Op == "dial" ||
			errors.Is(opErr.Err, syscall.ECONNREFUSED) ||
			errors.Is(opErr.Err, syscall.EHOSTUNREACH) ||
			errors.Is(opErr.Err, syscall.ENETUNREACH) {
			return true
		}
	}
	return false
}

func unwrapURLError(err error) error {
	var urlErr *url.Error
	for errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	return err
}

func sanitizeTransportDetail(raw string, secrets ...string) string {
	scrubbed := NewSecretScrubber(nil, secrets...).Scrub(raw)
	return sanitizeInlineText(scrubbed, maxTransportDetailRune)
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func classifyOWARedirect(baseURL *url.URL, currentPath, rawLocation string, secrets ...string) owaRedirectTarget {
	safeLoc := sanitizeDiagnosticLocation(rawLocation, secrets...)
	trimmed := strings.TrimSpace(rawLocation)
	if trimmed == "" || baseURL == nil {
		return owaRedirectTarget{Kind: owaRedirectInvalid, SafeLocation: safeLoc}
	}
	cur := *baseURL
	if parsedCur, err := baseURL.Parse(currentPath); err == nil {
		cur = *parsedCur
	}
	targetURL, err := cur.Parse(trimmed)
	if err != nil || targetURL.Host == "" {
		return owaRedirectTarget{Kind: owaRedirectInvalid, SafeLocation: safeLoc}
	}
	if !isSameHostURL(baseURL, targetURL) {
		return owaRedirectTarget{Kind: owaRedirectCrossHost, SafeLocation: safeLoc}
	}
	reqPath := targetURL.RequestURI()
	lowerPath := strings.ToLower(targetURL.Path)
	switch {
	case strings.Contains(lowerPath, "languageselection"):
		return owaRedirectTarget{
			Kind:         owaRedirectLanguageSelection,
			RequestPath:  reqPath,
			SafeLocation: safeLoc,
		}
	case isFBALogonPath(lowerPath):
		return owaRedirectTarget{
			Kind:         owaRedirectFBA,
			RequestPath:  reqPath,
			SafeLocation: safeLoc,
		}
	default:
		return owaRedirectTarget{
			Kind:         owaRedirectSameHost,
			RequestPath:  reqPath,
			SafeLocation: safeLoc,
		}
	}
}

func isFBALogonPath(lowerPath string) bool {
	return strings.Contains(lowerPath, "/auth/logon") ||
		strings.Contains(lowerPath, "logon.aspx") ||
		strings.Contains(lowerPath, "fbalogon") ||
		strings.Contains(lowerPath, "/cookieauth.dll") ||
		strings.Contains(lowerPath, "/auth/expiredpassword")
}

func isSameHostURL(base, target *url.URL) bool {
	if base == nil || target == nil {
		return false
	}
	return strings.EqualFold(base.Scheme, target.Scheme) &&
		strings.EqualFold(base.Hostname(), target.Hostname()) &&
		effectiveURLPort(base) == effectiveURLPort(target)
}

func effectiveURLPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "http") {
		return "80"
	}
	return "443"
}

// sanitizeDiagnosticLocation strips userinfo, query parameters, fragments, and known secrets
// from a Location header before including it in user-facing APIError diagnostics.
func sanitizeDiagnosticLocation(raw string, secrets ...string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := trimmed
	if u, err := url.Parse(trimmed); err == nil {
		u.User = nil
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		cleaned = u.String()
	} else {
		if idx := strings.IndexAny(cleaned, "?#"); idx >= 0 {
			cleaned = cleaned[:idx]
		}
		if schemeIdx := strings.Index(cleaned, "://"); schemeIdx >= 0 {
			rest := cleaned[schemeIdx+3:]
			if at := strings.IndexByte(rest, '@'); at >= 0 {
				slash := strings.IndexByte(rest, '/')
				if slash == -1 || at < slash {
					cleaned = cleaned[:schemeIdx+3] + rest[at+1:]
				}
			}
		}
	}
	scrubbed := NewSecretScrubber(nil, secrets...).Scrub(cleaned)
	return sanitizeInlineText(scrubbed, maxLocationDiagRune)
}

func formatLoginDiagnosticError(kind ErrorKind, statusCode int, rawLocation string, hasCanary bool, reason string, secrets ...string) *APIError {
	if kind == "" {
		kind = ErrorKindUpstream
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
			kind = ErrorKindAuth
		}
	}
	safeLoc := sanitizeDiagnosticLocation(rawLocation, secrets...)
	if safeLoc == "" {
		safeLoc = "-"
	}
	prefix := "не удалось открыть сессию OWA и получить X-OWA-CANARY"
	if strings.TrimSpace(reason) != "" {
		prefix += ": " + strings.TrimSpace(reason)
	}
	msg := fmt.Sprintf("%s (HTTP %d, location=%s, has_canary=%t)", prefix, statusCode, safeLoc, hasCanary)
	return &APIError{
		Kind:       kind,
		StatusCode: statusCode,
		Message:    msg,
	}
}

func (c *OWAClient) handleLoginRedirectLocked(ctx context.Context, currentPath string, res owaRawResponse, hop int, langSubmitted *bool, visited *map[string]struct{}) (string, error) {
	hasCanary := c.canaryLocked() != ""
	target := classifyOWARedirect(c.cfg.BaseURL, currentPath, res.Location, c.cfg.Password)
	switch target.Kind {
	case owaRedirectLanguageSelection:
		if *langSubmitted {
			return "", formatLoginDiagnosticError(ErrorKindUpstream, res.StatusCode, res.Location, hasCanary, "повторный редирект на languageselection после отправки lang.owa", c.cfg.Password)
		}
		*langSubmitted = true
		if err := c.completeLanguageSelectionLocked(ctx, target.RequestPath); err != nil {
			return "", err
		}
		*visited = map[string]struct{}{"/owa/": {}}
		return "/owa/", nil
	case owaRedirectSameHost:
		if hop == maxLoginRedirects {
			return "", formatLoginDiagnosticError(ErrorKindUpstream, res.StatusCode, res.Location, hasCanary, "превышен лимит редиректов OWA", c.cfg.Password)
		}
		if _, seen := (*visited)[target.RequestPath]; target.RequestPath == "" || seen {
			return "", formatLoginDiagnosticError(ErrorKindUpstream, res.StatusCode, res.Location, hasCanary, "циклический редирект OWA", c.cfg.Password)
		}
		(*visited)[target.RequestPath] = struct{}{}
		return target.RequestPath, nil
	case owaRedirectFBA:
		return "", formatLoginDiagnosticError(ErrorKindAuth, res.StatusCode, res.Location, hasCanary, "сервер OWA перенаправил на форму входа FBA (требуется NTLM/Integrated Auth)", c.cfg.Password)
	case owaRedirectCrossHost:
		return "", formatLoginDiagnosticError(ErrorKindUpstream, res.StatusCode, res.Location, hasCanary, "редирект OWA на внешний хост запрещён", c.cfg.Password)
	default:
		return "", formatLoginDiagnosticError(ErrorKindUpstream, res.StatusCode, res.Location, hasCanary, "редирект OWA без корректного Location", c.cfg.Password)
	}
}

func (c *OWAClient) completeLanguageSelectionLocked(ctx context.Context, langPath string) error {
	if strings.TrimSpace(langPath) == "" {
		langPath = "/owa/languageselection.aspx"
	}
	langRes, err := c.doRaw(ctx, http.MethodGet, langPath, nil, nil, true)
	if err != nil {
		return err
	}
	if langRes.StatusCode != http.StatusOK {
		if isRedirectStatus(langRes.StatusCode) && classifyOWARedirect(c.cfg.BaseURL, langPath, langRes.Location, c.cfg.Password).Kind == owaRedirectFBA {
			return formatLoginDiagnosticError(ErrorKindAuth, langRes.StatusCode, langRes.Location, c.canaryLocked() != "", "сервер OWA перенаправил на форму входа FBA (требуется NTLM/Integrated Auth)", c.cfg.Password)
		}
		return formatLoginDiagnosticError("", langRes.StatusCode, langRes.Location, c.canaryLocked() != "", "страница languageselection вернула неожиданный ответ", c.cfg.Password)
	}
	form := url.Values{
		"destination":             {""},
		"localeName":              {c.cfg.Locale},
		"tzid":                    {c.cfg.Timezone},
		"saveLanguageAndTimezone": {"1"},
		owaCanaryCookieName:       {c.canaryLocked()},
	}
	postRes, err := c.doRaw(ctx, http.MethodPost, "/owa/lang.owa", []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}, true)
	if err != nil {
		return err
	}
	if postRes.StatusCode != http.StatusOK && !isRedirectStatus(postRes.StatusCode) {
		return formatLoginDiagnosticError("", postRes.StatusCode, postRes.Location, c.canaryLocked() != "", "сохранение локали lang.owa завершилось ошибкой", c.cfg.Password)
	}
	if isRedirectStatus(postRes.StatusCode) && classifyOWARedirect(c.cfg.BaseURL, "/owa/lang.owa", postRes.Location, c.cfg.Password).Kind == owaRedirectFBA {
		return formatLoginDiagnosticError(ErrorKindAuth, postRes.StatusCode, postRes.Location, c.canaryLocked() != "", "сервер OWA перенаправил на форму входа FBA (требуется NTLM/Integrated Auth)", c.cfg.Password)
	}
	return nil
}

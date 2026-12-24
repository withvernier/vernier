package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	nativeOAuthCodeTTL  = 60 * time.Second
	maxNativeOAuthCodes = 1024
	nativeOAuthFormType = "application/x-www-form-urlencoded"
)

type nativeOAuthRequest struct {
	state     string
	challenge string
	profile   string
}

func parseNativeOAuthRequest(q url.Values, profile string) (nativeOAuthRequest, bool) {
	st := nativeOAuthRequest{state: q.Get("state"), challenge: q.Get("code_challenge"), profile: profile}
	if profile == "" || len(q["state"]) != 1 || len(q["code_challenge"]) != 1 ||
		len(q["code_challenge_method"]) != 1 || q.Get("code_challenge_method") != "S256" ||
		q.Has("code_verifier") || !validOAuthUnreserved(st.state, 1, 128) || !validS256Challenge(st.challenge) {
		return nativeOAuthRequest{}, false
	}
	return st, true
}

// sealTarget embeds the native transaction inside the existing sealed provider state.
// ValidateOAuthRedirectTarget rejects this internal form if sent as a login redirect.
func (st nativeOAuthRequest) sealTarget() string {
	q := url.Values{
		"state":          {st.state},
		"code_challenge": {st.challenge},
		"profile":        {st.profile},
	}
	return NativeAuthCallbackURL + "?" + q.Encode()
}

func openNativeOAuthTarget(target string) (nativeOAuthRequest, bool) {
	raw, ok := strings.CutPrefix(target, NativeAuthCallbackURL+"?")
	if !ok {
		return nativeOAuthRequest{}, false
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nativeOAuthRequest{}, false
	}
	return nativeOAuthRequest{state: q.Get("state"), challenge: q.Get("code_challenge"), profile: q.Get("profile")}, true
}

func nativeOAuthProfile(r *http.Request, cfg ServerConfig) string {
	publicURL := strings.TrimRight(strings.TrimSpace(cfg.PublicOrigin), "/")
	// PublicOrigin describes the deployment. Require TLS or a trusted proxy's
	// HTTPS indication for this particular request.
	cfg.PublicOrigin = ""
	if !IsRequestHTTPS(r, cfg) {
		return ""
	}
	host := EffectiveHost(r, cfg)
	if publicURL == "" {
		publicURL = "https://" + strings.ToLower(host)
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || !strings.EqualFold(u.Host, host) {
		return ""
	}
	return publicURL
}

func validS256Challenge(challenge string) bool {
	if !validOAuthUnreserved(challenge, 43, 43) {
		return false
	}
	digest, err := base64.RawURLEncoding.Strict().DecodeString(challenge)
	return err == nil && len(digest) == sha256.Size
}

func validOAuthUnreserved(value string, min, max int) bool {
	if len(value) < min || len(value) > max {
		return false
	}
	for _, c := range value {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '-', c == '.', c == '_', c == '~':
		default:
			return false
		}
	}
	return true
}

type nativeOAuthGrant struct {
	request   nativeOAuthRequest
	store     *IdentityStore
	projectID string
	subject   oauthSessionSubject
	expiresAt time.Time
}

func (g nativeOAuthGrant) matches(form url.Values, profile string, store *IdentityStore) bool {
	for _, key := range []string{"code", "state", "redirect_uri", "code_verifier"} {
		if len(form[key]) != 1 {
			return false
		}
	}
	verifier := form.Get("code_verifier")
	return profile == g.request.profile && store != nil && store == g.store && store.currentProjectID() == g.projectID &&
		form.Get("redirect_uri") == NativeAuthCallbackURL && constantTimeEqual(g.request.state, form.Get("state")) &&
		validOAuthUnreserved(verifier, 43, 128) && constantTimeEqual(g.request.challenge, ComputePKCEChallenge(verifier))
}

type nativeOAuthCodeKey struct {
	owner  *Credentials
	digest string
}

type nativeOAuthCodeStore struct {
	mu     sync.Mutex
	grants map[nativeOAuthCodeKey]nativeOAuthGrant
}

var nativeOAuthCodes = nativeOAuthCodeStore{grants: make(map[nativeOAuthCodeKey]nativeOAuthGrant)}

func (s *nativeOAuthCodeStore) issue(owner *Credentials, grant nativeOAuthGrant, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, existing := range s.grants {
		if !now.Before(existing.expiresAt) {
			delete(s.grants, key)
		}
	}
	if len(s.grants) >= maxNativeOAuthCodes {
		return ""
	}
	code := randomURLSafeToken(32)
	key := nativeOAuthCodeKey{owner: owner, digest: HashToken(code)}
	grant.expiresAt = now.Add(nativeOAuthCodeTTL)
	s.grants[key] = grant
	return code
}

// take removes the grant before validating the exchange, including failed attempts.
func (s *nativeOAuthCodeStore) take(owner *Credentials, code string, now time.Time) (nativeOAuthGrant, bool) {
	key := nativeOAuthCodeKey{owner: owner, digest: HashToken(code)}
	s.mu.Lock()
	grant, found := s.grants[key]
	delete(s.grants, key)
	s.mu.Unlock()
	return grant, found && now.Before(grant.expiresAt)
}

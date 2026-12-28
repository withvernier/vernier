package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"vernier/internal/runtimeconfig"
)

const (
	// OAuthStateCookieName stores the short-lived AEAD-sealed PKCE/state/nonce cookie.
	OAuthStateCookieName = "vrn_oauth_state"
	oauthStateCookieTTL  = 10 * time.Minute
	oauthMaxResponseSize = 1 << 20

	// NativeAuthCallbackURL is the macOS ASWebAuthenticationSession callback URI.
	NativeAuthCallbackURL = "vernier://auth-callback"
)

// OAuthProviderConfig configures a single Git OAuth2/OIDC provider.
type OAuthProviderConfig struct {
	Name         string
	BaseURL      string
	APIBaseURL   string
	ClientID     string
	ClientSecret string
}

// OAuthConfig configures GitHub, GitLab, and Gitea OAuth2/OIDC sign-in.
type OAuthConfig struct {
	GitHub                   *OAuthProviderConfig
	GitLab                   *OAuthProviderConfig
	Gitea                    *OAuthProviderConfig
	IssuerAllowlist          []string
	DefaultRole              string
	SessionTTL               time.Duration
	HTTPClient               *http.Client
	AllowInsecureHTTPForTest bool
}

// LoadOAuthConfig builds OAuthConfig from preloaded runtimeconfig.Auth and an optional
// env lookup function for provider client credentials and self-hosted endpoints.
func LoadOAuthConfig(authCfg runtimeconfig.Auth, lookup func(string) string) OAuthConfig {
	get := func(key string) string {
		if lookup == nil {
			return ""
		}
		return strings.TrimSpace(lookup(key))
	}
	allowlist := mergeUniqueStrings(nil, authCfg.AllowedOAuthIssuers)
	if rawAllowlist := get("VRN_OAUTH_ISSUER_ALLOWLIST"); rawAllowlist != "" {
		allowlist = mergeUniqueStrings(ParseCSVList(rawAllowlist), allowlist)
	}
	defaultRole := normalizeProjectRole(authCfg.OAuthDefaultRole)
	if defaultRole == "" {
		defaultRole = normalizeProjectRole(get("VRN_OAUTH_DEFAULT_ROLE"))
	}
	cfg := OAuthConfig{
		IssuerAllowlist: allowlist,
		DefaultRole:     defaultRole,
		SessionTTL:      authCfg.SessionTTL,
	}
	if id, sec := get("VRN_OAUTH_GITHUB_CLIENT_ID"), get("VRN_OAUTH_GITHUB_CLIENT_SECRET"); id != "" && sec != "" {
		base := strings.TrimRight(get("VRN_OAUTH_GITHUB_URL"), "/")
		apiBase := strings.TrimRight(get("VRN_OAUTH_GITHUB_API_URL"), "/")
		if base == "" {
			base = "https://github.com"
		}
		if apiBase == "" {
			if strings.EqualFold(base, "https://github.com") {
				apiBase = "https://api.github.com"
			} else {
				apiBase = base + "/api/v3"
			}
		}
		cfg.GitHub = &OAuthProviderConfig{Name: "github", BaseURL: base, APIBaseURL: apiBase, ClientID: id, ClientSecret: sec}
	}
	if id, sec := get("VRN_OAUTH_GITLAB_CLIENT_ID"), get("VRN_OAUTH_GITLAB_CLIENT_SECRET"); id != "" && sec != "" {
		base := strings.TrimRight(get("VRN_OAUTH_GITLAB_URL"), "/")
		if base == "" {
			base = "https://gitlab.com"
		}
		cfg.GitLab = &OAuthProviderConfig{Name: "gitlab", BaseURL: base, APIBaseURL: base, ClientID: id, ClientSecret: sec}
	}
	if id, sec := get("VRN_OAUTH_GITEA_CLIENT_ID"), get("VRN_OAUTH_GITEA_CLIENT_SECRET"); id != "" && sec != "" {
		base := strings.TrimRight(get("VRN_OAUTH_GITEA_URL"), "/")
		if base != "" {
			cfg.Gitea = &OAuthProviderConfig{Name: "gitea", BaseURL: base, APIBaseURL: base, ClientID: id, ClientSecret: sec}
		}
	}
	return cfg
}

// LoadOAuthConfigFromEnv reads OAuth provider settings via the centralized runtimeconfig
// loader and provider credential environment variables.
func LoadOAuthConfigFromEnv() OAuthConfig {
	return LoadOAuthConfig(loadAuthRuntimeConfig(), os.Getenv)
}

// EnabledProviders returns sorted names of all valid, allowlisted configured providers.
func (c OAuthConfig) EnabledProviders() []string {
	out := make([]string, 0, 3)
	for _, name := range []string{"github", "gitlab", "gitea"} {
		if _, err := c.ResolveProvider(name); err == nil {
			out = append(out, name)
		}
	}
	return out
}

// ResolveProvider validates and returns the configuration for provider.
func (c OAuthConfig) ResolveProvider(provider string) (OAuthProviderConfig, error) {
	name := strings.ToLower(strings.TrimSpace(provider))
	var p *OAuthProviderConfig
	switch name {
	case "github":
		p = c.GitHub
	case "gitlab":
		p = c.GitLab
	case "gitea":
		p = c.Gitea
	default:
		return OAuthProviderConfig{}, fmt.Errorf("unsupported oauth provider %q", provider)
	}
	if p == nil || strings.TrimSpace(p.ClientID) == "" || strings.TrimSpace(p.ClientSecret) == "" {
		return OAuthProviderConfig{}, fmt.Errorf("oauth provider %q is not configured", name)
	}
	resolved := *p
	resolved.Name = name
	resolved.BaseURL = strings.TrimRight(strings.TrimSpace(resolved.BaseURL), "/")
	resolved.APIBaseURL = strings.TrimRight(strings.TrimSpace(resolved.APIBaseURL), "/")
	if resolved.BaseURL == "" {
		switch name {
		case "github":
			resolved.BaseURL = "https://github.com"
		case "gitlab":
			resolved.BaseURL = "https://gitlab.com"
		default:
			return OAuthProviderConfig{}, fmt.Errorf("oauth provider %q requires base URL", name)
		}
	}
	if resolved.APIBaseURL == "" {
		if name == "github" && strings.EqualFold(resolved.BaseURL, "https://github.com") {
			resolved.APIBaseURL = "https://api.github.com"
		} else {
			resolved.APIBaseURL = resolved.BaseURL
		}
	}
	if err := c.validateIssuerURL(name, resolved.BaseURL); err != nil {
		return OAuthProviderConfig{}, err
	}
	if err := c.validateIssuerURL(name, resolved.APIBaseURL); err != nil {
		return OAuthProviderConfig{}, err
	}
	return resolved, nil
}

func (c OAuthConfig) validateIssuerURL(provider, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid oauth issuer URL %q", rawURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && (!c.AllowInsecureHTTPForTest || scheme != "http") {
		return fmt.Errorf("oauth issuer %q requires https", rawURL)
	}
	host := strings.ToLower(u.Hostname())
	isDefaultPublic := (provider == "github" && (host == "github.com" || host == "api.github.com")) ||
		(provider == "gitlab" && host == "gitlab.com")
	if len(c.IssuerAllowlist) == 0 {
		if isDefaultPublic || c.AllowInsecureHTTPForTest {
			return nil
		}
		return fmt.Errorf("self-hosted oauth issuer %q is not in VRN_OAUTH_ISSUER_ALLOWLIST", rawURL)
	}
	if isAllowlistedIssuer(u, c.IssuerAllowlist) {
		return nil
	}
	return fmt.Errorf("oauth issuer %q is not in VRN_OAUTH_ISSUER_ALLOWLIST", rawURL)
}

func isAllowlistedIssuer(target *url.URL, allowlist []string) bool {
	targetOrigin := strings.ToLower(target.Scheme + "://" + target.Host)
	targetHost := strings.ToLower(target.Host)
	targetHostname := strings.ToLower(target.Hostname())
	for _, raw := range allowlist {
		entry := strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
		if entry == "" {
			continue
		}
		if entry == targetOrigin || entry == targetHost || entry == targetHostname {
			return true
		}
		if parsed, err := url.Parse(entry); err == nil && parsed.Host != "" {
			if strings.EqualFold(parsed.Scheme+"://"+parsed.Host, targetOrigin) {
				return true
			}
		}
	}
	return false
}

// ComputePKCEChallenge returns the RFC 7636 S256 code_challenge for verifier.
func ComputePKCEChallenge(verifier string) string {
	return oauth2.S256ChallengeFromVerifier(verifier)
}

func randomURLSafeToken(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ValidateOAuthRedirectTarget allows only local relative paths or the native macOS callback URI.
func ValidateOAuthRedirectTarget(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "/", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\t\x00\\") {
		return "", errors.New("invalid redirect target")
	}
	if trimmed == NativeAuthCallbackURL {
		return NativeAuthCallbackURL, nil
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return trimmed, nil
	}
	return "", fmt.Errorf("disallowed redirect target %q", raw)
}

type oauthStatePayload struct {
	Provider     string `json:"p"`
	Issuer       string `json:"i,omitempty"`
	State        string `json:"s"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	Redirect     string `json:"r"`
	ExpiresAt    int64  `json:"e"`
}

func oauthStateKey(sessionSecret []byte) []byte {
	h := sha256.New()
	h.Write([]byte("vrn-oauth-state-v1:"))
	h.Write(sessionSecret)
	return h.Sum(nil)
}

func sealOAuthState(secret []byte, payload oauthStatePayload) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(oauthStateKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, raw, []byte("vrn-oauth-state-v1"))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func openOAuthState(secret []byte, cookieValue string) (oauthStatePayload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cookieValue))
	if err != nil {
		return oauthStatePayload{}, errors.New("invalid oauth state encoding")
	}
	block, err := aes.NewCipher(oauthStateKey(secret))
	if err != nil {
		return oauthStatePayload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return oauthStatePayload{}, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return oauthStatePayload{}, errors.New("invalid oauth state length")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("vrn-oauth-state-v1"))
	if err != nil {
		return oauthStatePayload{}, errors.New("oauth state authentication failed")
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return oauthStatePayload{}, err
	}
	if time.Now().UTC().Unix() > payload.ExpiresAt {
		return oauthStatePayload{}, errors.New("oauth state expired")
	}
	return payload, nil
}

func (c OAuthConfig) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

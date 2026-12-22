package auth

import (
	"context"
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
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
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

var (
	// Minimal identity-only OAuth scopes (ADR-0052: never request repo/write_repository at AuthN).
	githubIdentityScopes = []string{"read:user", "user:email"}
	gitlabIdentityScopes = []string{"openid", "profile", "email", "read_user"}
	giteaIdentityScopes  = []string{"read:user", "read:email"}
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

// LoadOAuthConfigFromEnv reads OAuth provider settings from standard VRN_OAUTH_* env vars
// and runtimeconfig (auth.allowed_oauth_issuers and auth.session_ttl / VRN_AUTH_SESSION_TTL).
func LoadOAuthConfigFromEnv() OAuthConfig {
	allowlist := ParseCSVList(os.Getenv("VRN_OAUTH_ISSUER_ALLOWLIST"))
	var sessionTTL time.Duration
	if rc, err := runtimeconfig.Load(); err == nil {
		allowlist = mergeUniqueStrings(allowlist, rc.Auth.AllowedOAuthIssuers)
		if rc.Auth.SessionTTL > 0 {
			sessionTTL = rc.Auth.SessionTTL
		}
	} else if rawTTL := strings.TrimSpace(os.Getenv("VRN_AUTH_SESSION_TTL")); rawTTL != "" {
		if d, pErr := time.ParseDuration(rawTTL); pErr == nil && d > 0 {
			sessionTTL = d
		}
	}
	cfg := OAuthConfig{
		IssuerAllowlist: allowlist,
		DefaultRole:     normalizeProjectRole(os.Getenv("VRN_OAUTH_DEFAULT_ROLE")),
		SessionTTL:      sessionTTL,
	}
	if id, sec := strings.TrimSpace(os.Getenv("VRN_OAUTH_GITHUB_CLIENT_ID")), strings.TrimSpace(os.Getenv("VRN_OAUTH_GITHUB_CLIENT_SECRET")); id != "" && sec != "" {
		base := strings.TrimRight(strings.TrimSpace(os.Getenv("VRN_OAUTH_GITHUB_URL")), "/")
		apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("VRN_OAUTH_GITHUB_API_URL")), "/")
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
	if id, sec := strings.TrimSpace(os.Getenv("VRN_OAUTH_GITLAB_CLIENT_ID")), strings.TrimSpace(os.Getenv("VRN_OAUTH_GITLAB_CLIENT_SECRET")); id != "" && sec != "" {
		base := strings.TrimRight(strings.TrimSpace(os.Getenv("VRN_OAUTH_GITLAB_URL")), "/")
		if base == "" {
			base = "https://gitlab.com"
		}
		cfg.GitLab = &OAuthProviderConfig{Name: "gitlab", BaseURL: base, APIBaseURL: base, ClientID: id, ClientSecret: sec}
	}
	if id, sec := strings.TrimSpace(os.Getenv("VRN_OAUTH_GITEA_CLIENT_ID")), strings.TrimSpace(os.Getenv("VRN_OAUTH_GITEA_CLIENT_SECRET")); id != "" && sec != "" {
		base := strings.TrimRight(strings.TrimSpace(os.Getenv("VRN_OAUTH_GITEA_URL")), "/")
		if base != "" {
			cfg.Gitea = &OAuthProviderConfig{Name: "gitea", BaseURL: base, APIBaseURL: base, ClientID: id, ClientSecret: sec}
		}
	}
	return cfg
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

func providerEndpoints(p OAuthProviderConfig) (authURL, tokenURL string, scopes []string) {
	switch p.Name {
	case "github":
		return p.BaseURL + "/login/oauth/authorize", p.BaseURL + "/login/oauth/access_token", slices.Clone(githubIdentityScopes)
	case "gitlab":
		return p.BaseURL + "/oauth/authorize", p.BaseURL + "/oauth/token", slices.Clone(gitlabIdentityScopes)
	case "gitea":
		return p.BaseURL + "/login/oauth/authorize", p.BaseURL + "/login/oauth/access_token", slices.Clone(giteaIdentityScopes)
	default:
		return "", "", nil
	}
}

// ComputePKCEChallenge returns the RFC 7636 S256 code_challenge for verifier.
func ComputePKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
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

func (c OAuthConfig) exchangeOAuthCode(ctx context.Context, p OAuthProviderConfig, code, codeVerifier, redirectURI string) (string, error) {
	_, tokenURL, _ := providerEndpoints(p)
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {p.ClientID},
		"client_secret": {p.ClientSecret},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("oauth token exchange failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, oauthMaxResponseSize))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("oauth token endpoint returned HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("decode oauth token response: %w", err)
	}
	if tok.Error != "" || strings.TrimSpace(tok.AccessToken) == "" {
		return "", errors.New("oauth provider did not return an access_token")
	}
	return strings.TrimSpace(tok.AccessToken), nil
}

func (c OAuthConfig) fetchGitUserProfile(ctx context.Context, p OAuthProviderConfig, accessToken string) (GitUserProfile, error) {
	parsedBase, err := url.Parse(p.BaseURL)
	if err != nil || parsedBase.Host == "" {
		return GitUserProfile{}, fmt.Errorf("invalid provider base URL %q", p.BaseURL)
	}
	host := strings.ToLower(parsedBase.Host)
	switch p.Name {
	case "github":
		return c.fetchGitHubProfile(ctx, p, host, accessToken)
	case "gitlab":
		return c.fetchGitLabProfile(ctx, p, host, accessToken)
	case "gitea":
		return c.fetchGiteaProfile(ctx, p, host, accessToken)
	default:
		return GitUserProfile{}, fmt.Errorf("unsupported oauth provider %q", p.Name)
	}
}

func (c OAuthConfig) doProviderGET(ctx context.Context, endpoint, accessToken string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "vernier-desk")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, oauthMaxResponseSize))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("provider endpoint returned HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, dst)
}

func (c OAuthConfig) fetchGitHubProfile(ctx context.Context, p OAuthProviderConfig, host, accessToken string) (GitUserProfile, error) {
	var user struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := c.doProviderGET(ctx, p.APIBaseURL+"/user", accessToken, &user); err != nil {
		return GitUserProfile{}, fmt.Errorf("github /user: %w", err)
	}
	if user.ID <= 0 {
		return GitUserProfile{}, errors.New("github user response missing numeric id")
	}
	email := strings.TrimSpace(user.Email)
	verified := false
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := c.doProviderGET(ctx, p.APIBaseURL+"/user/emails", accessToken, &emails); err == nil {
		email, verified = selectGitHubVerifiedEmail(emails, email)
	}
	return GitUserProfile{
		Provider:          "github",
		Host:              host,
		ExternalSubjectID: strconv.FormatInt(user.ID, 10),
		Login:             strings.TrimSpace(user.Login),
		Email:             email,
		EmailVerified:     verified,
		DisplayName:       strings.TrimSpace(user.Name),
		AvatarURL:         strings.TrimSpace(user.AvatarURL),
	}, nil
}

func selectGitHubVerifiedEmail(emails []struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}, fallback string) (string, bool) {
	for _, e := range emails {
		if e.Primary && e.Verified && strings.TrimSpace(e.Email) != "" {
			return strings.TrimSpace(e.Email), true
		}
	}
	for _, e := range emails {
		if e.Verified && strings.TrimSpace(e.Email) != "" {
			return strings.TrimSpace(e.Email), true
		}
	}
	return strings.TrimSpace(fallback), false
}

func (c OAuthConfig) fetchGitLabProfile(ctx context.Context, p OAuthProviderConfig, host, accessToken string) (GitUserProfile, error) {
	var user struct {
		ID            int64  `json:"id"`
		Username      string `json:"username"`
		Name          string `json:"name"`
		Email         string `json:"email"`
		AvatarURL     string `json:"avatar_url"`
		ConfirmedAt   string `json:"confirmed_at"`
		EmailVerified *bool  `json:"email_verified"`
	}
	if err := c.doProviderGET(ctx, p.APIBaseURL+"/api/v4/user", accessToken, &user); err != nil {
		return GitUserProfile{}, fmt.Errorf("gitlab /api/v4/user: %w", err)
	}
	if user.ID <= 0 {
		return GitUserProfile{}, errors.New("gitlab user response missing numeric id")
	}
	email := strings.TrimSpace(user.Email)
	verified := email != "" && strings.TrimSpace(user.ConfirmedAt) != ""
	if user.EmailVerified != nil {
		verified = email != "" && *user.EmailVerified
	}
	return GitUserProfile{
		Provider:          "gitlab",
		Host:              host,
		ExternalSubjectID: strconv.FormatInt(user.ID, 10),
		Login:             strings.TrimSpace(user.Username),
		Email:             email,
		EmailVerified:     verified,
		DisplayName:       strings.TrimSpace(user.Name),
		AvatarURL:         strings.TrimSpace(user.AvatarURL),
	}, nil
}

func (c OAuthConfig) fetchGiteaProfile(ctx context.Context, p OAuthProviderConfig, host, accessToken string) (GitUserProfile, error) {
	var user struct {
		ID            int64  `json:"id"`
		Login         string `json:"login"`
		FullName      string `json:"full_name"`
		Email         string `json:"email"`
		AvatarURL     string `json:"avatar_url"`
		Active        bool   `json:"active"`
		ProhibitLogin bool   `json:"prohibit_login"`
		EmailVerified *bool  `json:"email_verified"`
	}
	if err := c.doProviderGET(ctx, p.APIBaseURL+"/api/v1/user", accessToken, &user); err != nil {
		return GitUserProfile{}, fmt.Errorf("gitea /api/v1/user: %w", err)
	}
	if user.ID <= 0 {
		return GitUserProfile{}, errors.New("gitea user response missing numeric id")
	}
	email := strings.TrimSpace(user.Email)
	verified := email != "" && user.Active && !user.ProhibitLogin
	if user.EmailVerified != nil {
		verified = email != "" && *user.EmailVerified
	}
	return GitUserProfile{
		Provider:          "gitea",
		Host:              host,
		ExternalSubjectID: strconv.FormatInt(user.ID, 10),
		Login:             strings.TrimSpace(user.Login),
		Email:             email,
		EmailVerified:     verified,
		DisplayName:       strings.TrimSpace(user.FullName),
		AvatarURL:         strings.TrimSpace(user.AvatarURL),
	}, nil
}

func callerCanMintTokenRole(p deskkit.Principal, prefix, role string) bool {
	if !p.IsOperator() {
		return false
	}
	if p.CanAdmin() {
		return true
	}
	switch prefix {
	case TokenPrefixConnector:
		return false
	case TokenPrefixAgent:
		return p.CanReviewOrMerge()
	case TokenPrefixPAT:
		callerRank := projectRoleRank(p.ProjectRole)
		if callerRank == 0 && strings.TrimSpace(p.ActorID) == "" {
			return true
		}
		return projectRoleRank(role) > 0 && projectRoleRank(role) <= callerRank
	default:
		return false
	}
}

package auth

import (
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

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

var (
	// Minimal identity-only OAuth scopes (ADR-0052: never request repo/write_repository at AuthN).
	githubIdentityScopes = []string{"read:user", "user:email"}
	gitlabIdentityScopes = []string{oidc.ScopeOpenID, "profile", "email", "read_user"}
	giteaIdentityScopes  = []string{"read:user", "read:email"}
)

func providerEndpoints(p OAuthProviderConfig) (authURL, tokenURL string, scopes []string) {
	switch p.Name {
	case "github":
		return p.BaseURL + "/login/oauth/authorize", p.BaseURL + "/login/oauth/access_token", slices.Clone(githubIdentityScopes)
	case "gitlab":
		return "", "", slices.Clone(gitlabIdentityScopes)
	case "gitea":
		return p.BaseURL + "/login/oauth/authorize", p.BaseURL + "/login/oauth/access_token", slices.Clone(giteaIdentityScopes)
	default:
		return "", "", nil
	}
}

func (c OAuthConfig) providerContext(ctx context.Context, p OAuthProviderConfig) context.Context {
	client := c.httpClient()
	if p.Name != "gitlab" {
		return oidc.ClientContext(ctx, client)
	}
	issuerClient := *client
	issuerClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// Keep discovery and JWKS requests, and any token exchange credentials, at the issuer.
		if !sameOIDCOrigin(via[0].URL, req.URL) {
			return http.ErrUseLastResponse
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return oidc.ClientContext(ctx, &issuerClient)
}

func providerOAuthConfig(ctx context.Context, p OAuthProviderConfig, redirectURI string) (oauth2.Config, *oidc.Provider, error) {
	authURL, tokenURL, scopes := providerEndpoints(p)
	cfg := oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		RedirectURL:  redirectURI,
		Scopes:       scopes,
		Endpoint:     oauth2.Endpoint{AuthURL: authURL, TokenURL: tokenURL},
	}
	var discovered *oidc.Provider
	if p.Name == "gitlab" {
		var err error
		discovered, err = discoverGitLab(ctx, p.BaseURL)
		if err != nil {
			return oauth2.Config{}, nil, err
		}
		cfg.Endpoint = discovered.Endpoint()
	}
	// These providers accept OAuth application credentials in the request body.
	style := oauth2.AuthStyleInParams
	cfg.Endpoint.AuthStyle = style
	return cfg, discovered, nil
}

func discoverGitLab(ctx context.Context, issuer string) (*oidc.Provider, error) {
	base, err := url.Parse(issuer)
	if err != nil || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("invalid GitLab OIDC issuer URL")
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, err
	}
	var metadata oidc.ProviderConfig
	if err := provider.Claims(&metadata); err != nil {
		return nil, err
	}
	for _, raw := range []string{metadata.AuthURL, metadata.TokenURL, metadata.JWKSURL} {
		endpoint, err := url.Parse(raw)
		if err != nil || !sameOIDCOrigin(base, endpoint) || endpoint.Fragment != "" {
			return nil, errors.New("GitLab OIDC endpoint is outside the configured issuer origin or invalid")
		}
	}
	return provider, nil
}

func sameOIDCOrigin(base, endpoint *url.URL) bool {
	return endpoint.User == nil && strings.EqualFold(base.Scheme, endpoint.Scheme) && strings.EqualFold(base.Host, endpoint.Host)
}

func verifyGitLabIDToken(ctx context.Context, provider *oidc.Provider, clientID string, token *oauth2.Token, nonce string) (string, error) {
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return "", errors.New("GitLab did not return an ID token")
	}
	verified, err := provider.VerifierContext(ctx, &oidc.Config{ClientID: clientID}).Verify(ctx, raw)
	if err != nil {
		return "", err
	}
	if nonce == "" || !constantTimeEqual(verified.Nonce, nonce) {
		return "", errors.New("GitLab ID token nonce does not match the login attempt")
	}
	var claims struct {
		AuthorizedParty string `json:"azp"`
	}
	if err := verified.Claims(&claims); err != nil {
		return "", err
	}
	if (len(verified.Audience) > 1 || claims.AuthorizedParty != "") && claims.AuthorizedParty != clientID {
		return "", errors.New("GitLab ID token has an invalid authorized party")
	}
	if verified.AccessTokenHash != "" {
		if err := verified.VerifyAccessToken(token.AccessToken); err != nil {
			return "", err
		}
	}
	if verified.Subject == "" {
		return "", errors.New("GitLab ID token has no subject")
	}
	return verified.Subject, nil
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

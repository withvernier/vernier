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
)

var (
	// Minimal identity-only OAuth scopes (ADR-0052: never request repo/write_repository at AuthN).
	githubIdentityScopes = []string{"read:user", "user:email"}
	gitlabIdentityScopes = []string{"openid", "profile", "email", "read_user"}
	giteaIdentityScopes  = []string{"read:user", "read:email"}
)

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

package integrations

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
	"vernier/internal/runtimeconfig"
)

type ProviderConfig struct {
	BaseURL, Token, RemoteURL, Provider string
	Client                              *http.Client
}

func (a *PRService) Connect(ctx context.Context, reqRemoteURL, reqProvider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
	ov := a.Provider
	hasOverride := ov != nil
	remoteURL := strings.TrimSpace(reqRemoteURL)
	provider := strings.TrimSpace(reqProvider)
	if remoteURL == "" && hasOverride {
		remoteURL = strings.TrimSpace(ov.RemoteURL)
	}
	if provider == "" && hasOverride {
		provider = strings.TrimSpace(ov.Provider)
	}
	var originURL string
	if a != nil && a.Project != "" {
		if repo, ok := a.Repos[a.Project]; ok {
			originURL, _ = repo.RemoteURL(ctx, "origin")
		}
	}
	if remoteURL == "" {
		remoteURL = originURL
	}
	if remoteURL == "" {
		return nil, gitcheck.PRAPIRemoteInfo{}, huma.NewError(http.StatusBadRequest, "Remote URL is required or repository origin remote must be configured.")
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return nil, gitcheck.PRAPIRemoteInfo{}, huma.NewError(http.StatusInternalServerError, err.Error())
	}
	remote, err := gitcheck.ParsePRRemoteWithProfile(remoteURL, provider, profile.Integrations)
	if err != nil {
		return nil, gitcheck.PRAPIRemoteInfo{}, huma.NewError(http.StatusBadRequest, err.Error())
	}

	var token string
	if hasOverride && ov.Token != "" {
		token = ov.Token
	} else {
		origin, _ := gitcheck.ParsePRRemoteWithProfile(originURL, "", profile.Integrations)
		tok, tokErr := gitcheck.LoadOperatorPRTokenForRemote(remote.Host, origin.Host)
		if errors.Is(tokErr, gitcheck.ErrPRTokenNotConfigured) {
			return nil, remote, nil
		}
		if tokErr != nil {
			return nil, remote, huma.NewError(http.StatusForbidden, tokErr.Error())
		}
		token = tok
	}

	cfg := gitcheck.PRProviderClientConfig{Timeout: profile.Integrations.PRTimeout}
	if hasOverride {
		cfg.BaseURL = ov.BaseURL
		cfg.HTTPClient = ov.Client
		cfg.AllowHTTPForTest = true
	}
	client, err := gitcheck.NewPRProviderClient(remote, token, cfg)
	if err != nil {
		return nil, remote, huma.NewError(http.StatusBadRequest, err.Error())
	}
	return client, remote, nil
}

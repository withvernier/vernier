package desk

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
	"vernier/internal/runtimeconfig"
)

var (
	prRemoteOverrideMu sync.RWMutex
	prRemoteOverrides  = map[*App]prRemoteTestOverride{}
)

type prRemoteTestOverride struct {
	baseURL   string
	token     string
	client    *http.Client
	remoteURL string
	provider  string
}

func setPRRemoteTestOverride(a *App, ov prRemoteTestOverride) func() {
	prRemoteOverrideMu.Lock()
	prRemoteOverrides[a] = ov
	prRemoteOverrideMu.Unlock()
	return func() {
		prRemoteOverrideMu.Lock()
		delete(prRemoteOverrides, a)
		prRemoteOverrideMu.Unlock()
	}
}

func getPRRemoteTestOverride(a *App) (prRemoteTestOverride, bool) {
	prRemoteOverrideMu.RLock()
	ov, ok := prRemoteOverrides[a]
	prRemoteOverrideMu.RUnlock()
	return ov, ok
}

func init() {
	operatorOnly := []PrincipalRole{RoleOperator}
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/remote/create", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/pr/remote/status", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/remote/import-comments", AllowedRoles: operatorOnly})
}

func (a *App) buildPRProviderClient(ctx context.Context, reqRemoteURL, reqProvider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
	ov, hasOverride := getPRRemoteTestOverride(a)
	remoteURL := strings.TrimSpace(reqRemoteURL)
	provider := strings.TrimSpace(reqProvider)
	if remoteURL == "" && hasOverride {
		remoteURL = strings.TrimSpace(ov.remoteURL)
	}
	if provider == "" && hasOverride {
		provider = strings.TrimSpace(ov.provider)
	}
	var originURL string
	if a != nil && a.project != "" {
		if repo, ok := a.repos[a.project]; ok {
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
	if hasOverride && ov.token != "" {
		token = ov.token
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
		cfg.BaseURL = ov.baseURL
		cfg.HTTPClient = ov.client
		cfg.AllowHTTPForTest = true
	}
	client, err := gitcheck.NewPRProviderClient(remote, token, cfg)
	if err != nil {
		return nil, remote, huma.NewError(http.StatusBadRequest, err.Error())
	}
	return client, remote, nil
}

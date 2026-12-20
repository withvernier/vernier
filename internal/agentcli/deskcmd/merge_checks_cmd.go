package deskcmd

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"vernier/internal/agentcli/deskclient"
)

type mergeChecksListResponse struct {
	Repo                    string   `json:"repo,omitempty"`
	Names                   []string `json:"names"`
	HasWildcard             bool     `json:"has_wildcard"`
	AcceptVerifiedScenarios bool     `json:"accept_verified_scenarios,omitempty"`
	ConfigError             string   `json:"config_error,omitempty"`
}

func RunMergeChecksList(c deskclient.Client, ctx context.Context, repoKey string) (object, error) {
	repoKey = strings.TrimSpace(repoKey)
	path := "/api/agent/merge-checks"
	if repoKey != "" {
		q := url.Values{}
		q.Set("repo", repoKey)
		path += "?" + q.Encode()
	}
	var resp mergeChecksListResponse
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	names := resp.Names
	if names == nil {
		names = []string{}
	}
	out := object{
		"names":        names,
		"has_wildcard": resp.HasWildcard,
	}
	if resp.Repo != "" {
		out["repo"] = resp.Repo
	}
	if resp.AcceptVerifiedScenarios {
		out["accept_verified_scenarios"] = true
	}
	if resp.ConfigError != "" {
		out["config_error"] = resp.ConfigError
	}
	return out, nil
}

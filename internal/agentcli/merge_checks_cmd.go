package agentcli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

func init() {
	if !slices.Contains(publicAgentCommands, "merge-checks") {
		publicAgentCommands = append(publicAgentCommands, "merge-checks")
	}
}

type mergeChecksListResponse struct {
	Repo                    string   `json:"repo,omitempty"`
	Names                   []string `json:"names"`
	HasWildcard             bool     `json:"has_wildcard"`
	AcceptVerifiedScenarios bool     `json:"accept_verified_scenarios,omitempty"`
	ConfigError             string   `json:"config_error,omitempty"`
}

func (c client) mergeChecksCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду: vrn agent merge-checks list [-repo KEY]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub != "list" {
		return nil, fmt.Errorf("неизвестная подкоманда %q (доступна только read-only подкоманда list)", args[0])
	}
	repoKey, err := parseMergeChecksListArgs(args[1:])
	if err != nil {
		return nil, err
	}
	path := "/api/agent/merge-checks"
	if repoKey != "" {
		q := url.Values{}
		q.Set("repo", repoKey)
		path += "?" + q.Encode()
	}
	var resp mergeChecksListResponse
	if err := c.requestWithProblem(ctx, http.MethodGet, path, nil, &resp); err != nil {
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

func parseMergeChecksListArgs(args []string) (string, error) {
	f := flags("merge-checks list")
	repoFlag := f.String("repo", "", "")
	valueFlags := map[string]bool{"-repo": true}
	pos, err := parseInterspersedValueFlags(f, normalizeLegacySubFlags(args), valueFlags)
	if err != nil {
		return "", err
	}
	if len(pos) > 0 {
		return "", errors.New("использование: vrn agent merge-checks list [-repo KEY]")
	}
	return strings.TrimSpace(*repoFlag), nil
}

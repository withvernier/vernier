package contextpack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

type ResearchSearchOptions struct {
	Sources string
	Limit   int
	Offline bool
	Refresh bool
	Query   []string
}

type ResearchFetchOptions struct {
	ID      string
	Offline bool
	Refresh bool
}

func RunResearchSearch(ctx context.Context, c deskclient.Client, opts ResearchSearchOptions) (deskclient.Object, error) {
	query := strings.TrimSpace(strings.Join(opts.Query, " "))
	if query == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent research search <QUERY>")
	}
	if opts.Limit <= 0 || opts.Limit > 20 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..20")
	}
	sources, err := parseResearchSourcesFlag(opts.Sources)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"query":   query,
		"sources": sources,
		"limit":   opts.Limit,
		"offline": opts.Offline,
		"refresh": opts.Refresh,
	})
	if err != nil {
		return nil, err
	}
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodPost, "/api/agent/research/search", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseResearchSourcesFlag(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{"arxiv", "openalex"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		s := strings.ToLower(strings.TrimSpace(part))
		if s == "" {
			continue
		}
		if s != "arxiv" && s != "openalex" {
			return nil, fmt.Errorf("неизвестный источник research %q (разрешены: arxiv, openalex)", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"arxiv", "openalex"}, nil
	}
	return out, nil
}

func RunResearchFetch(ctx context.Context, c deskclient.Client, opts ResearchFetchOptions) (deskclient.Object, error) {
	paperID := strings.TrimSpace(opts.ID)
	if paperID == "" {
		return nil, errors.New("укажите идентификатор статьи: vrn agent research fetch <ID>")
	}
	path := "/api/agent/research/paper/" + url.PathEscape(paperID)
	q := url.Values{}
	if opts.Offline {
		q.Set("offline", "1")
	}
	if opts.Refresh {
		q.Set("refresh", "1")
	}
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

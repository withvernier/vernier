package contextpack

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

type RAGSearchOptions struct {
	Source    string
	Authority int
	Limit     int
	Query     []string
}

type RAGReadOptions struct {
	TOC      bool
	Section  string
	MaxBytes int
	URI      string
}

func RunRAGSources(ctx context.Context, c deskclient.Client) (deskclient.Object, error) {
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/rag/sources", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunRAGSearch(ctx context.Context, c deskclient.Client, opts RAGSearchOptions) (deskclient.Object, error) {
	query := strings.TrimSpace(strings.Join(opts.Query, " "))
	if query == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent rag search <QUERY>")
	}
	if opts.Authority != 0 && (opts.Authority < 1 || opts.Authority > 4) {
		return nil, errors.New("значение -authority должно быть в диапазоне 1..4")
	}
	if opts.Limit <= 0 || opts.Limit > 50 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..50")
	}
	q := url.Values{}
	q.Set("q", query)
	q.Set("limit", strconv.Itoa(opts.Limit))
	if s := strings.TrimSpace(opts.Source); s != "" {
		q.Set("source", s)
	}
	if opts.Authority > 0 {
		q.Set("authority", strconv.Itoa(opts.Authority))
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/rag/search?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunRAGRead(ctx context.Context, c deskclient.Client, opts RAGReadOptions) (deskclient.Object, error) {
	uri := strings.TrimSpace(opts.URI)
	if uri == "" {
		return nil, errors.New("укажите URI документа: vrn agent rag read <URI>")
	}
	if opts.MaxBytes <= 0 {
		return nil, errors.New("значение -max-bytes должно быть > 0")
	}
	q := url.Values{}
	q.Set("uri", uri)
	q.Set("max_bytes", strconv.Itoa(opts.MaxBytes))
	if opts.TOC {
		q.Set("toc", "1")
	}
	if s := strings.TrimSpace(opts.Section); s != "" {
		q.Set("section", s)
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/rag/read?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

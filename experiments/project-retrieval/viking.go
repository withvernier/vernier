package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"vernier/internal/viking"
)

const scope = "viking://resources/ctx253-north/"

func resource(d viking.Document) string {
	return fmt.Sprintf("%s%s-%s.md", scope, d.Version, strings.ReplaceAll(strings.TrimSuffix(d.Path, ".md"), "/", "-"))
}

func export(w io.Writer, docs []viking.Document) error {
	archive := tar.NewWriter(w)
	for _, d := range docs {
		name := strings.TrimPrefix(resource(d), "viking://resources/")
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(d.Body))}); err != nil {
			return err
		}
		if _, err := io.WriteString(archive, d.Body); err != nil {
			return err
		}
	}
	return archive.Close()
}

type isolatedClient struct {
	baseURL string
	apiKey  string
	account string
	user    string
	http    *http.Client
}

func (c *isolatedClient) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *isolatedClient) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("X-API-Key", c.apiKey)
	}
	req.Header.Set("X-OpenViking-Account", c.account)
	req.Header.Set("X-OpenViking-User", c.user)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("isolated endpoint HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (c *isolatedClient) read(ctx context.Context, uri string) (string, error) {
	var env struct {
		Status string `json:"status"`
		Result string `json:"result"`
	}
	q := "/api/v1/content/read?uri=" + url.QueryEscape(uri) + "&offset=0&limit=-1"
	if err := c.do(ctx, http.MethodGet, q, nil, &env); err != nil {
		return "", err
	}
	if env.Status != "ok" {
		return "", fmt.Errorf("read status %q", env.Status)
	}
	return env.Result, nil
}

type isolatedFindResult struct {
	Resources []struct {
		URI string `json:"uri"`
	} `json:"resources"`
	Memories []any `json:"memories"`
	Skills   []any `json:"skills"`
}

func (c *isolatedClient) find(ctx context.Context, query string) (isolatedFindResult, error) {
	payload, err := json.Marshal(map[string]any{
		"query":              query,
		"target_uri":         scope,
		"limit":              8,
		"read_content":       false,
		"include_provenance": false,
	})
	if err != nil {
		return isolatedFindResult{}, err
	}
	var env struct {
		Status string             `json:"status"`
		Result isolatedFindResult `json:"result"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/v1/search/find", bytes.NewReader(payload), &env); err != nil {
		return isolatedFindResult{}, err
	}
	if env.Status != "ok" {
		return isolatedFindResult{}, fmt.Errorf("find status %q", env.Status)
	}
	return env.Result, nil
}

func isolated(port int) (*isolatedClient, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid isolated lab port")
	}
	return &isolatedClient{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		apiKey:  os.Getenv("CTX253_LAB_KEY"),
		account: "ctx253",
		user:    "reader",
		http: &http.Client{
			Transport:     &http.Transport{Proxy: nil},
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func semantic(client *isolatedClient, docs []viking.Document) (ranker, error) {
	allowed := map[string]string{}
	for _, d := range docs {
		uri := resource(d)
		body, err := client.read(context.Background(), uri)
		if err != nil {
			return nil, fmt.Errorf("cannot verify %s in isolated index", d.Path)
		}
		if sha256.Sum256([]byte(body)) != sha256.Sum256([]byte(d.Body)) {
			return nil, fmt.Errorf("version mismatch: %s", d.Path)
		}
		allowed[uri] = d.Path
	}
	return func(q string) ([]string, error) {
		result, err := client.find(context.Background(), q)
		if err != nil {
			return nil, fmt.Errorf("isolated find failed")
		}
		if len(result.Memories)+len(result.Skills) > 0 {
			return nil, fmt.Errorf("non-resource results from isolated index")
		}
		var paths []string
		seen := map[string]bool{}
		for _, h := range result.Resources {
			p, ok := allowed[h.URI]
			if !ok {
				return nil, fmt.Errorf("unexpected URI outside verified manifest")
			}
			if !seen[p] && len(paths) < 8 {
				paths = append(paths, p)
				seen[p] = true
			}
		}
		return paths, nil
	}, nil
}

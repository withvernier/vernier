package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"vernier/internal/runtimeconfig"
)

const (
	EmbedProviderAuto   = "auto"
	EmbedProviderOllama = "ollama"
	EmbedProviderOpenAI = "openai"

	maxEmbedBatch         = 32
	maxEmbedResponseBytes = 16 << 20
)

// HTTPEmbedderConfig configures an HTTP embedding provider (Ollama or OpenAI-compatible).
type HTTPEmbedderConfig struct {
	BaseURL           string
	Model             string
	APIKey            string
	Provider          string
	AllowInsecureHTTP bool
	HTTPClient        *http.Client
	Timeout           time.Duration
}

// HTTPEmbedder computes dense vector embeddings via Ollama (/api/embed) or OpenAI-compatible (/v1/embeddings).
type HTTPEmbedder struct {
	endpoint string
	model    string
	apiKey   string
	provider string
	client   *http.Client
}

// HTTPEmbedderFromEnv builds an HTTPEmbedder from VRN_EMBED_* environment variables.
// Returns (nil, nil) when VRN_EMBED_URL is unset so local lexical search runs without embeddings.
func HTTPEmbedderFromEnv() (*HTTPEmbedder, error) {
	baseURL := strings.TrimSpace(os.Getenv("VRN_EMBED_URL"))
	if baseURL == "" {
		return nil, nil
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return nil, err
	}
	allowHTTP := strings.EqualFold(strings.TrimSpace(os.Getenv("VRN_EMBED_ALLOW_INSECURE_HTTP")), "true") ||
		strings.TrimSpace(os.Getenv("VRN_EMBED_ALLOW_INSECURE_HTTP")) == "1"
	return NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL:           baseURL,
		Model:             strings.TrimSpace(os.Getenv("VRN_EMBED_MODEL")),
		APIKey:            strings.TrimSpace(os.Getenv("VRN_EMBED_KEY")),
		Provider:          strings.TrimSpace(os.Getenv("VRN_EMBED_PROVIDER")),
		AllowInsecureHTTP: allowHTTP,
		Timeout:           cfg.Integrations.EmbedHTTPTimeout,
	})
}

// NewHTTPEmbedder validates configuration and constructs a bounded HTTP embedding client.
func NewHTTPEmbedder(cfg HTTPEmbedderConfig) (*HTTPEmbedder, error) {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	model := strings.TrimSpace(cfg.Model)
	if rawURL == "" {
		return nil, errors.New("для эмбеддера требуется VRN_EMBED_URL")
	}
	if model == "" {
		return nil, errors.New("для эмбеддера требуется VRN_EMBED_MODEL")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("некорректный URL эмбеддера")
	}
	host := u.Hostname()
	isLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && (isLoopback || cfg.AllowInsecureHTTP)) {
		return nil, errors.New("для эмбеддера нужен HTTPS, локальный HTTP или явный VRN_EMBED_ALLOW_INSECURE_HTTP=1")
	}

	provider, endpoint, err := resolveEmbedEndpoint(u, cfg.Provider)
	if err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = runtimeconfig.Defaults().Integrations.EmbedHTTPTimeout
		}
		client = &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &HTTPEmbedder{
		endpoint: endpoint,
		model:    model,
		apiKey:   strings.TrimSpace(cfg.APIKey),
		provider: provider,
		client:   client,
	}, nil
}

// ModelID returns a stable cache key identifying both provider protocol and model name.
func (e *HTTPEmbedder) ModelID() string {
	if e == nil {
		return ""
	}
	return e.provider + ":" + e.model
}

// Provider returns the active embedding protocol ("ollama" or "openai").
func (e *HTTPEmbedder) Provider() string {
	if e == nil {
		return ""
	}
	return e.provider
}

// Embed computes embeddings for texts in bounded batches.
func (e *HTTPEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += maxEmbedBatch {
		end := min(start+maxEmbedBatch, len(texts))
		batch, err := e.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (e *HTTPEmbedder) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	payload := map[string]any{
		"model": e.model,
		"input": batch,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbedResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if len(raw) > maxEmbedResponseBytes {
		return nil, fmt.Errorf("%w: ответ эмбеддера превышает лимит размера", ErrUnavailable)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: статус эмбеддера %d", ErrUnavailable, resp.StatusCode)
	}

	var vecs [][]float32
	switch e.provider {
	case EmbedProviderOllama:
		vecs, err = decodeOllamaEmbeddings(raw, len(batch))
	default:
		vecs, err = decodeOpenAIEmbeddings(raw, len(batch))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := validateEmbeddingVectors(vecs, len(batch)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return vecs, nil
}

func resolveEmbedEndpoint(u *url.URL, rawProvider string) (string, string, error) {
	provider := strings.ToLower(strings.TrimSpace(rawProvider))
	if provider == "" {
		provider = EmbedProviderAuto
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if provider == EmbedProviderAuto {
		switch {
		case strings.HasSuffix(cleanPath, "/api/embed"):
			provider = EmbedProviderOllama
		case strings.HasSuffix(cleanPath, "/embeddings") || strings.Contains(cleanPath, "/v1"):
			provider = EmbedProviderOpenAI
		case u.Port() == "11434" || cleanPath == "":
			provider = EmbedProviderOllama
		default:
			provider = EmbedProviderOpenAI
		}
	}

	base := strings.TrimRight(u.String(), "/")
	switch provider {
	case EmbedProviderOllama:
		if strings.HasSuffix(cleanPath, "/api/embed") {
			return EmbedProviderOllama, base, nil
		}
		return EmbedProviderOllama, base + "/api/embed", nil
	case EmbedProviderOpenAI:
		if strings.HasSuffix(cleanPath, "/embeddings") {
			return EmbedProviderOpenAI, base, nil
		}
		if strings.HasSuffix(cleanPath, "/v1") {
			return EmbedProviderOpenAI, base + "/embeddings", nil
		}
		return EmbedProviderOpenAI, base + "/v1/embeddings", nil
	default:
		return "", "", fmt.Errorf("неизвестный провайдер эмбеддера %q (ожидается auto, ollama или openai)", rawProvider)
	}
}

func decodeOllamaEmbeddings(raw []byte, expected int) ([][]float32, error) {
	var resp struct {
		Embeddings [][]float32 `json:"embeddings"`
		Embedding  []float32   `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if len(resp.Embeddings) > 0 {
		return resp.Embeddings, nil
	}
	if expected == 1 && len(resp.Embedding) > 0 {
		return [][]float32{resp.Embedding}, nil
	}
	return nil, errors.New("пустой массив embeddings в ответе Ollama")
}

func decodeOpenAIEmbeddings(raw []byte, expected int) ([][]float32, error) {
	var resp struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if len(resp.Data) != expected {
		return nil, fmt.Errorf("ожидалось %d векторов, получено %d", expected, len(resp.Data))
	}
	out := make([][]float32, expected)
	seen := make([]bool, expected)
	for _, item := range resp.Data {
		if item.Index < 0 || item.Index >= expected || seen[item.Index] {
			return nil, errors.New("некорректный индекс вектора в ответе OpenAI")
		}
		seen[item.Index] = true
		out[item.Index] = item.Embedding
	}
	return out, nil
}

func validateEmbeddingVectors(vecs [][]float32, expected int) error {
	if len(vecs) != expected {
		return fmt.Errorf("ожидалось %d векторов, получено %d", expected, len(vecs))
	}
	dims := 0
	for _, vec := range vecs {
		if len(vec) == 0 {
			return errors.New("получен пустой вектор эмбеддинга")
		}
		if dims == 0 {
			dims = len(vec)
		} else if len(vec) != dims {
			return errors.New("несовпадающая размерность векторов в пакете")
		}
		for _, v := range vec {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return errors.New("вектор эмбеддинга содержит NaN или Inf")
			}
		}
	}
	return nil
}

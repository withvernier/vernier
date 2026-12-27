package rag

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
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

func loadRuntimeConfig() (runtimeconfig.Config, error) {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config, nil
	}
	return runtimeconfig.Load()
}

func loadRAGConfig() runtimeconfig.RAG {
	cfg, err := loadRuntimeConfig()
	if err != nil {
		return runtimeconfig.Defaults().RAG
	}
	return cfg.RAG
}

// HTTPEmbedderFromConfig builds an HTTPEmbedder from runtimeconfig RAG and Integrations subconfigs.
// Returns (nil, nil) when ragCfg.EmbedURL is empty so local lexical search runs without embeddings.
func HTTPEmbedderFromConfig(ragCfg runtimeconfig.RAG, intCfg runtimeconfig.Integrations) (*HTTPEmbedder, error) {
	baseURL := strings.TrimSpace(ragCfg.EmbedURL)
	if baseURL == "" {
		return nil, nil
	}
	return NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL:           baseURL,
		Model:             strings.TrimSpace(ragCfg.EmbedModel),
		APIKey:            strings.TrimSpace(ragCfg.EmbedAPIKey),
		Provider:          strings.TrimSpace(ragCfg.EmbedProvider),
		AllowInsecureHTTP: ragCfg.EmbedAllowInsecureHTTP,
		Timeout:           intCfg.EmbedHTTPTimeout,
	})
}

// HTTPEmbedderFromEnv builds an HTTPEmbedder using runtimeconfig (runtime.yaml + compat env registry).
// Returns (nil, nil) when rag.embed_url is unset so local lexical search runs without embeddings.
func HTTPEmbedderFromEnv() (*HTTPEmbedder, error) {
	cfg, err := loadRuntimeConfig()
	if err != nil {
		return nil, err
	}
	return HTTPEmbedderFromConfig(cfg.RAG, cfg.Integrations)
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
	return embedInBatches(ctx, texts, maxEmbedBatch, e.embedBatch)
}

func (e *HTTPEmbedder) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	status, raw, oversized, err := postEmbedJSON(
		ctx, e.client, e.endpoint, e.apiKey,
		embedRequest{Model: e.model, Input: batch},
		maxEmbedResponseBytes,
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if oversized {
		return nil, fmt.Errorf("%w: ответ эмбеддера превышает лимит размера", ErrUnavailable)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%w: статус эмбеддера %d", ErrUnavailable, status)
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

func isOllamaEmbedPath(cleanPath string) bool {
	lower := strings.ToLower(cleanPath)
	return strings.HasSuffix(lower, "/api/embed") || strings.HasSuffix(lower, "/api/embeddings")
}

func resolveEmbedEndpoint(u *url.URL, rawProvider string) (string, string, error) {
	provider := strings.ToLower(strings.TrimSpace(rawProvider))
	if provider == "" {
		provider = EmbedProviderAuto
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	lowerPath := strings.ToLower(cleanPath)
	if provider == EmbedProviderAuto {
		switch {
		case isOllamaEmbedPath(cleanPath):
			provider = EmbedProviderOllama
		case strings.HasSuffix(lowerPath, "/embeddings") || strings.Contains(lowerPath, "/v1"):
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
		if isOllamaEmbedPath(cleanPath) {
			return EmbedProviderOllama, base, nil
		}
		return EmbedProviderOllama, base + "/api/embed", nil
	case EmbedProviderOpenAI:
		if strings.HasSuffix(lowerPath, "/embeddings") {
			return EmbedProviderOpenAI, base, nil
		}
		if strings.HasSuffix(lowerPath, "/v1") {
			return EmbedProviderOpenAI, base + "/embeddings", nil
		}
		return EmbedProviderOpenAI, base + "/v1/embeddings", nil
	default:
		return "", "", fmt.Errorf("неизвестный провайдер эмбеддера %q (ожидается auto, ollama или openai)", provider)
	}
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

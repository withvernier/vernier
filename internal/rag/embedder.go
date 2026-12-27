package rag

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"vernier/internal/runtimeconfig"
)

const (
	// DefaultOllamaBaseURL is the built-in loopback fallback for DefaultEndpointConfig.
	DefaultOllamaBaseURL = "http://127.0.0.1:11434"
	// DefaultOllamaModel is the default lightweight multilingual embedding model.
	DefaultOllamaModel = "qwen3-embedding:0.6b"
	// DefaultOpenAIBaseURL is the built-in OpenAI-compatible host fallback for DefaultEndpointConfig.
	DefaultOpenAIBaseURL = "https://api.openai.com"
	// DefaultOpenAIModel is the default OpenAI embedding model.
	DefaultOpenAIModel = "text-embedding-3-small"
	// DefaultEmbedBatchSize bounds inputs per HTTP request.
	DefaultEmbedBatchSize = 32
	// DefaultProbeTimeout keeps unavailable checks fast for graceful degradation.
	DefaultProbeTimeout = 2 * time.Second
	// DefaultEmbedTimeout bounds a single embedding batch HTTP request.
	DefaultEmbedTimeout = 60 * time.Second
)

// EndpointConfig holds resolved default base URLs for RAG HTTP embedders and rerankers.
type EndpointConfig struct {
	OllamaBaseURL   string
	OpenAIBaseURL   string
	RerankerBaseURL string
}

// DefaultEndpointConfig returns the built-in fallback base URLs for RAG HTTP clients.
func DefaultEndpointConfig() EndpointConfig {
	return EndpointConfig{
		OllamaBaseURL:   DefaultOllamaBaseURL,
		OpenAIBaseURL:   DefaultOpenAIBaseURL,
		RerankerBaseURL: DefaultRerankerBaseURL,
	}
}

// EndpointConfigFromRAG resolves RAG HTTP base URL defaults from runtimeconfig.RAG,
// falling back to DefaultEndpointConfig for unset endpoints.
func EndpointConfigFromRAG(cfg runtimeconfig.RAG) EndpointConfig {
	endpoints := DefaultEndpointConfig()
	if embedURL := normalizeEndpointBaseURL(cfg.EmbedURL); embedURL != "" {
		switch strings.ToLower(strings.TrimSpace(cfg.EmbedProvider)) {
		case EmbedProviderOpenAI:
			endpoints.OpenAIBaseURL = embedURL
		case EmbedProviderOllama:
			endpoints.OllamaBaseURL = embedURL
		default:
			endpoints.OllamaBaseURL = embedURL
			endpoints.OpenAIBaseURL = embedURL
		}
	}
	if rerankURL := normalizeEndpointBaseURL(cfg.RerankURL); rerankURL != "" {
		endpoints.RerankerBaseURL = rerankURL
	}
	return endpoints
}

// EndpointConfigFromRuntime resolves RAG HTTP base URL defaults from the active runtimeconfig.
func EndpointConfigFromRuntime() EndpointConfig {
	return EndpointConfigFromRAG(loadRAGConfig())
}

// DefaultOllamaBaseURLFromConfig resolves the Ollama base URL from runtimeconfig.RAG.
func DefaultOllamaBaseURLFromConfig(cfg runtimeconfig.RAG) string {
	return EndpointConfigFromRAG(cfg).OllamaBaseURL
}

// DefaultOpenAIBaseURLFromConfig resolves the OpenAI-compatible base URL from runtimeconfig.RAG.
func DefaultOpenAIBaseURLFromConfig(cfg runtimeconfig.RAG) string {
	return EndpointConfigFromRAG(cfg).OpenAIBaseURL
}

func normalizeEndpointBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func resolveEndpointBaseURL(explicit string, ragCfg *runtimeconfig.RAG, pick func(EndpointConfig) string) string {
	if base := normalizeEndpointBaseURL(explicit); base != "" {
		return base
	}
	if ragCfg != nil {
		return pick(EndpointConfigFromRAG(*ragCfg))
	}
	return pick(EndpointConfigFromRuntime())
}

var (
	// ErrInvalidVectorBytes indicates an encoded float32 byte slice has invalid length.
	ErrInvalidVectorBytes = errors.New("rag: invalid encoded vector byte length")
	// ErrEmbeddingCountMismatch indicates the provider returned fewer or more vectors than inputs.
	ErrEmbeddingCountMismatch = errors.New("rag: embedding response count mismatch")
)

// Embedder computes dense normalized vectors for text inputs.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Model() string
	Provider() string
	Available(ctx context.Context) bool
}

type httpEmbedClient struct {
	baseURL      string
	model        string
	apiKey       string
	batchSize    int
	timeout      time.Duration
	probeTimeout time.Duration
	client       *http.Client
}

func newHTTPEmbedClient(baseURL, defaultBase, model, defaultModel, apiKey string, batchSize int, timeout, probeTimeout time.Duration, client *http.Client) httpEmbedClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultBase
	}
	if m := strings.TrimSpace(model); m != "" {
		model = m
	} else {
		model = defaultModel
	}
	if batchSize <= 0 {
		batchSize = DefaultEmbedBatchSize
	}
	if timeout <= 0 {
		timeout = DefaultEmbedTimeout
	}
	if probeTimeout <= 0 {
		probeTimeout = DefaultProbeTimeout
	}
	if client == nil {
		client = &http.Client{}
	}
	return httpEmbedClient{
		baseURL: base, model: model, apiKey: apiKey, batchSize: batchSize,
		timeout: timeout, probeTimeout: probeTimeout, client: client,
	}
}

func (c *httpEmbedClient) probe(ctx context.Context, path string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, c.probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return false
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

const maxEmbedClientResponseBytes = 64 << 20

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// ollamaEmbedRequest aliases embedRequest for Ollama protocol callers and tests.
type ollamaEmbedRequest = embedRequest

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Embedding  []float32   `json:"embedding"`
}

type openAIEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

func postEmbedJSON(ctx context.Context, client *http.Client, endpoint, apiKey string, payload any, maxRespBytes int64) (int, []byte, bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		return resp.StatusCode, nil, false, err
	}
	if int64(len(body)) > maxRespBytes {
		return resp.StatusCode, nil, true, nil
	}
	return resp.StatusCode, body, false, nil
}

func decodeOllamaEmbeddings(raw []byte, expected int) ([][]float32, error) {
	var parsed ollamaEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	vecs := parsed.Embeddings
	if len(vecs) == 0 && expected == 1 && len(parsed.Embedding) > 0 {
		vecs = [][]float32{parsed.Embedding}
	}
	if len(vecs) != expected {
		return nil, fmt.Errorf("%w: got %d, want %d", ErrEmbeddingCountMismatch, len(vecs), expected)
	}
	return vecs, nil
}

func decodeOpenAIEmbeddings(raw []byte, expected int) ([][]float32, error) {
	var parsed openAIEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.Data) != expected {
		return nil, fmt.Errorf("%w: got %d, want %d", ErrEmbeddingCountMismatch, len(parsed.Data), expected)
	}
	out := make([][]float32, expected)
	seen := make([]bool, expected)
	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= expected || seen[item.Index] {
			return nil, fmt.Errorf("%w: invalid embedding index %d", ErrEmbeddingCountMismatch, item.Index)
		}
		seen[item.Index] = true
		out[item.Index] = item.Embedding
	}
	return out, nil
}

func (c *httpEmbedClient) postJSON(ctx context.Context, path string, payload any) (int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	status, body, oversized, err := postEmbedJSON(reqCtx, c.client, c.baseURL+path, c.apiKey, payload, maxEmbedClientResponseBytes)
	if err != nil {
		return status, nil, err
	}
	if oversized {
		return status, nil, errors.New("rag: embedding response exceeds size limit")
	}
	return status, body, nil
}

func embedInBatches(ctx context.Context, texts []string, batchSize int, fn func(context.Context, []string) ([][]float32, error)) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := min(start+batchSize, len(texts))
		vecs, err := fn(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

// OllamaConfig configures OllamaEmbedder.
type OllamaConfig struct {
	BaseURL      string
	Model        string
	BatchSize    int
	Timeout      time.Duration
	ProbeTimeout time.Duration
	HTTPClient   *http.Client
	RAGConfig    *runtimeconfig.RAG
}

// OllamaEmbedder calls Ollama POST /api/embed and L2-normalizes returned vectors.
type OllamaEmbedder struct {
	httpEmbedClient
}

// NewOllamaEmbedder creates an OllamaEmbedder with config-layer endpoint defaults.
func NewOllamaEmbedder(cfg OllamaConfig) *OllamaEmbedder {
	baseURL := resolveEndpointBaseURL(cfg.BaseURL, cfg.RAGConfig, func(e EndpointConfig) string { return e.OllamaBaseURL })
	return &OllamaEmbedder{
		httpEmbedClient: newHTTPEmbedClient(
			baseURL, DefaultEndpointConfig().OllamaBaseURL, cfg.Model, DefaultOllamaModel, "",
			cfg.BatchSize, cfg.Timeout, cfg.ProbeTimeout, cfg.HTTPClient,
		),
	}
}

// Provider returns "ollama".
func (e *OllamaEmbedder) Provider() string { return "ollama" }

// Model returns the configured Ollama embedding model.
func (e *OllamaEmbedder) Model() string { return e.model }

// Available probes Ollama with a short timeout so offline environments degrade fast.
func (e *OllamaEmbedder) Available(ctx context.Context) bool { return e.probe(ctx, "/api/tags") }

// Embed batches inputs against POST /api/embed and returns L2-normalized vectors.
func (e *OllamaEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return embedInBatches(ctx, texts, e.batchSize, e.embedBatch)
}

func (e *OllamaEmbedder) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	status, body, err := e.postJSON(ctx, "/api/embed", embedRequest{Model: e.model, Input: batch})
	if err != nil {
		return nil, fmt.Errorf("rag: ollama embed request failed: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("rag: ollama embed status %d: %s", status, snippet(body, 200))
	}
	vecs, err := decodeOllamaEmbeddings(body, len(batch))
	if err != nil {
		return nil, fmt.Errorf("rag: decode ollama embed response: %w", err)
	}
	for i := range vecs {
		Normalize(vecs[i])
	}
	return vecs, nil
}

// OpenAIConfig configures OpenAIEmbedder.
type OpenAIConfig struct {
	BaseURL      string
	Model        string
	APIKey       string
	BatchSize    int
	Timeout      time.Duration
	ProbeTimeout time.Duration
	HTTPClient   *http.Client
	RAGConfig    *runtimeconfig.RAG
}

// OpenAIEmbedder calls POST /v1/embeddings with optional Bearer auth.
type OpenAIEmbedder struct {
	httpEmbedClient
}

// NewOpenAIEmbedder creates an OpenAI-compatible embedder with config-layer endpoint defaults.
func NewOpenAIEmbedder(cfg OpenAIConfig) *OpenAIEmbedder {
	baseURL := resolveEndpointBaseURL(cfg.BaseURL, cfg.RAGConfig, func(e EndpointConfig) string { return e.OpenAIBaseURL })
	return &OpenAIEmbedder{
		httpEmbedClient: newHTTPEmbedClient(
			baseURL, DefaultEndpointConfig().OpenAIBaseURL, cfg.Model, DefaultOpenAIModel, cfg.APIKey,
			cfg.BatchSize, cfg.Timeout, cfg.ProbeTimeout, cfg.HTTPClient,
		),
	}
}

// Provider returns "openai".
func (e *OpenAIEmbedder) Provider() string { return "openai" }

// Model returns the configured OpenAI-compatible embedding model.
func (e *OpenAIEmbedder) Model() string { return e.model }

// Available checks endpoint reachability via GET /v1/models with a short timeout.
func (e *OpenAIEmbedder) Available(ctx context.Context) bool { return e.probe(ctx, "/v1/models") }

// Embed batches inputs against POST /v1/embeddings and returns L2-normalized vectors.
func (e *OpenAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return embedInBatches(ctx, texts, e.batchSize, e.embedBatch)
}

func (e *OpenAIEmbedder) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	status, body, err := e.postJSON(ctx, "/v1/embeddings", embedRequest{Model: e.model, Input: batch})
	if err != nil {
		return nil, fmt.Errorf("rag: openai embed request failed: %w", err)
	}
	if status < 200 || status >= 300 {
		// Never include API key or raw response body that could echo credentials.
		return nil, fmt.Errorf("rag: openai embed status %d", status)
	}
	vecs, err := decodeOpenAIEmbeddings(body, len(batch))
	if err != nil {
		return nil, fmt.Errorf("rag: decode openai embed response: %w", err)
	}
	for i := range vecs {
		Normalize(vecs[i])
	}
	return vecs, nil
}

// EncodeVector serializes a float32 slice as little-endian IEEE 754 bytes for PG BYTEA storage.
func EncodeVector(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

// DecodeVector deserializes little-endian IEEE 754 bytes back into a float32 slice.
func DecodeVector(b []byte) ([]float32, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("%w: %d bytes", ErrInvalidVectorBytes, len(b))
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		v := math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, fmt.Errorf("%w: contains NaN or Inf", ErrInvalidVectorBytes)
		}
		out[i] = v
	}
	return out, nil
}

// Normalize scales v in place to unit L2 norm and returns v. Zero vectors remain unchanged.
func Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return v
}

// DotProduct computes the inner product of two equal-length float32 vectors.
// For L2-normalized vectors this equals cosine similarity.
func DotProduct(a, b []float32) float32 {
	n := len(a)
	if n == 0 || n != len(b) {
		return 0
	}
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+3 < n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	sum := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

func snippet(b []byte, limit int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > limit {
		return s[:limit] + "..."
	}
	return s
}

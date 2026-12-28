package rag

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/runtimeconfig"
)

const (
	// DefaultRerankerBaseURL is the built-in loopback fallback for DefaultEndpointConfig.
	DefaultRerankerBaseURL        = "http://127.0.0.1:8081"
	DefaultRerankerModel          = "bge-reranker-v2-m3"
	DefaultRerankTimeout          = 2 * time.Second
	DefaultRerankMaxCandidates    = 30
	DefaultRerankMaxResponseBytes = 4 * 1024 * 1024
)

// DefaultRerankerBaseURLFromConfig resolves the reranker base URL from runtimeconfig.RAG.
func DefaultRerankerBaseURLFromConfig(cfg runtimeconfig.RAG) string {
	return EndpointConfigFromRAG(cfg).RerankerBaseURL
}

var (
	ErrInvalidRerankResponse = errors.New("rag: invalid rerank response")
	ErrPDFEmptyOutput        = errors.New("rag: pdf converter returned empty output")
)

// RerankStatus describes the outcome of a Rerank call for metrics or logging.
type RerankStatus struct {
	Provider, Model, Reason string
	Fallback                bool
	Candidates, Returned    int
	Duration                time.Duration
}

// RerankStatusFunc observes the outcome of a Rerank call.
type RerankStatusFunc func(RerankStatus)

// FallbackReranker wraps any Reranker so failures degrade cleanly to input RRF order.
type FallbackReranker struct {
	Primary  Reranker
	OnStatus RerankStatusFunc
}

// NewFallbackReranker returns a Reranker that falls back to input order on primary errors.
func NewFallbackReranker(primary Reranker, onStatus RerankStatusFunc) *FallbackReranker {
	return &FallbackReranker{Primary: primary, OnStatus: onStatus}
}

// Rerank delegates to Primary and returns truncated input hits on any failure.
func (f *FallbackReranker) Rerank(ctx context.Context, query string, hits []SearchHit, topK int) ([]SearchHit, error) {
	if len(hits) == 0 {
		return nil, nil
	}
	start, err := time.Now(), errors.New("no primary reranker configured")
	var out []SearchHit
	if f != nil && f.Primary != nil {
		out, err = f.Primary.Rerank(ctx, query, hits, topK)
	}
	st := RerankStatus{Provider: "primary", Candidates: len(hits), Returned: len(out), Duration: time.Since(start)}
	if err != nil {
		out = copyTopKHits(hits, topK)
		st.Provider, st.Fallback, st.Reason, st.Returned = "fallback", true, err.Error(), len(out)
	}
	if f != nil && f.OnStatus != nil {
		f.OnStatus(st)
	}
	return out, nil
}

// LlamaRerankerConfig configures LlamaReranker for llama-server, Cohere, or Jina /v1/rerank.
type LlamaRerankerConfig struct {
	BaseURL, Model, APIKey              string
	Timeout, ProbeTimeout               time.Duration
	MaxCandidates                       int
	MaxResponseBytes                    int64
	DisableAuthorityBoost, StrictErrors bool
	OnStatus                            RerankStatusFunc
	HTTPClient                          *http.Client
	RAGConfig                           *runtimeconfig.RAG
}

// LlamaReranker calls POST <baseURL>/v1/rerank with bounded IO and graceful RRF fallback.
type LlamaReranker struct{ cfg LlamaRerankerConfig }

// NewLlamaReranker constructs a LlamaReranker with config-layer endpoint defaults.
func NewLlamaReranker(cfg LlamaRerankerConfig) *LlamaReranker {
	cfg.BaseURL = resolveEndpointBaseURL(cfg.BaseURL, cfg.RAGConfig, func(e EndpointConfig) string { return e.RerankerBaseURL })
	cfg.Model = cmp.Or(strings.TrimSpace(cfg.Model), DefaultRerankerModel)
	cfg.Timeout = cmp.Or(max(cfg.Timeout, 0), DefaultRerankTimeout)
	cfg.ProbeTimeout = cmp.Or(max(cfg.ProbeTimeout, 0), DefaultProbeTimeout)
	cfg.MaxCandidates = cmp.Or(max(cfg.MaxCandidates, 0), DefaultRerankMaxCandidates)
	cfg.MaxResponseBytes = cmp.Or(max(cfg.MaxResponseBytes, 0), int64(DefaultRerankMaxResponseBytes))
	cfg.HTTPClient = cmp.Or(cfg.HTTPClient, &http.Client{})
	return &LlamaReranker{cfg: cfg}
}

// Provider and Model expose the configured reranker identity.
func (r *LlamaReranker) Provider() string { return "llama" }
func (r *LlamaReranker) Model() string    { return r.cfg.Model }

// Available probes GET <baseURL>/health within ProbeTimeout.
func (r *LlamaReranker) Available(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	if req, err := r.newRequest(probeCtx, http.MethodGet, "/health", nil); err == nil {
		if resp, err := r.cfg.HTTPClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return resp.StatusCode >= 200 && resp.StatusCode < 300
		}
	}
	return false
}

type llamaRerankItem struct {
	Index          int      `json:"index"`
	RelevanceScore *float64 `json:"relevance_score"`
}

// Rerank rescores up to MaxCandidates hits via POST /v1/rerank and trims to topK.
// When StrictErrors is false (default), failures fall back to input RRF order without error.
func (r *LlamaReranker) Rerank(ctx context.Context, query string, hits []SearchHit, topK int) ([]SearchHit, error) {
	if len(hits) == 0 || strings.TrimSpace(query) == "" {
		return copyTopKHits(hits, topK), nil
	}
	start, candidates := time.Now(), hits[:min(len(hits), r.cfg.MaxCandidates)]
	out, err := r.rerankOnce(ctx, query, candidates, topK)
	st := RerankStatus{Provider: "llama", Model: r.cfg.Model, Candidates: len(candidates), Duration: time.Since(start)}
	var retErr error
	if err != nil {
		safeErr := r.redactErr(err)
		if st.Reason = safeErr.Error(); r.cfg.StrictErrors {
			out, retErr = nil, safeErr
		} else {
			out, st.Fallback = copyTopKHits(hits, topK), true
		}
	}
	if st.Returned = len(out); r.cfg.OnStatus != nil {
		r.cfg.OnStatus(st)
	}
	return out, retErr
}

func (r *LlamaReranker) rerankOnce(ctx context.Context, query string, candidates []SearchHit, topK int) ([]SearchHit, error) {
	docs, topN := make([]string, len(candidates)), len(candidates)
	for i, h := range candidates {
		sec, body := strings.TrimSpace(h.SectionPath), strings.TrimSpace(h.Content)
		if docs[i] = cmp.Or(body, sec, h.DocURI); sec != "" && body != "" {
			docs[i] = sec + "\n" + body
		}
	}
	if topK > 0 && topK < topN {
		topN = topK
	}
	raw, err := json.Marshal(map[string]any{"model": r.cfg.Model, "query": query, "documents": docs, "top_n": topN})
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	req, err := r.newRequest(reqCtx, http.MethodPost, "/v1/rerank", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	resp, err := r.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("rag: reranker request failed: %w", r.redactErr(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.cfg.MaxResponseBytes+1))
	if err != nil || int64(len(body)) > r.cfg.MaxResponseBytes {
		return nil, cmp.Or(err, fmt.Errorf("%w: response exceeds %d bytes", ErrInvalidRerankResponse, r.cfg.MaxResponseBytes))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never echo response bodies or headers that could leak credentials.
		return nil, fmt.Errorf("rag: reranker status %d", resp.StatusCode)
	}
	var parsed struct {
		Results []llamaRerankItem `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: decode json: %v", ErrInvalidRerankResponse, err)
	}
	return applyRerankResults(candidates, parsed.Results, topK, r.cfg.DisableAuthorityBoost)
}

func (r *LlamaReranker) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, r.cfg.BaseURL+path, body)
	if err == nil && body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err == nil && r.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	}
	return req, err
}

func applyRerankResults(candidates []SearchHit, results []llamaRerankItem, topK int, disableBoost bool) ([]SearchHit, error) {
	if len(results) == 0 {
		return nil, fmt.Errorf("%w: empty results", ErrInvalidRerankResponse)
	}
	seen, out := make([]bool, len(candidates)), make([]SearchHit, 0, len(results))
	for _, item := range results {
		if item.RelevanceScore == nil || math.IsNaN(*item.RelevanceScore) || math.IsInf(*item.RelevanceScore, 0) {
			return nil, fmt.Errorf("%w: invalid relevance_score", ErrInvalidRerankResponse)
		}
		if item.Index < 0 || item.Index >= len(candidates) || seen[item.Index] {
			continue
		}
		seen[item.Index] = true
		hit, score := candidates[item.Index], *item.RelevanceScore
		if boost := AuthorityBoost(hit.Authority); !disableBoost && score != 0 && boost > 0 && boost != 1.0 {
			if score < 0 {
				boost = 1 / boost
			}
			score *= boost
		}
		hit.Score = score
		out = append(out, hit)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no valid candidate indices", ErrInvalidRerankResponse)
	}
	sortHitsDeterministic(out)
	return copyTopKHits(out, topK), nil
}

func (r *LlamaReranker) redactErr(err error) error {
	if err == nil || r.cfg.APIKey == "" || !strings.Contains(err.Error(), r.cfg.APIKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), r.cfg.APIKey, "[REDACTED]"))
}

func copyTopKHits(hits []SearchHit, topK int) []SearchHit {
	if topK > 0 && topK < len(hits) {
		return slices.Clone(hits[:topK])
	}
	return slices.Clone(hits)
}

// DoclingPDFConverter invokes local docling CLI (or uvx when AllowUVX is true).
type DoclingPDFConverter struct {
	Binary         string
	AllowUVX       bool
	Timeout        time.Duration
	MaxOutputBytes int
}

// ConvertPDF runs docling without shell interpolation and reads bounded Markdown output.
func (c *DoclingPDFConverter) ConvertPDF(ctx context.Context, filePath string) (string, error) {
	return runPDFCLI(ctx, filePath, c.Binary, "docling", c.AllowUVX, c.Timeout, c.MaxOutputBytes, true)
}

// MarkItDownPDFConverter invokes local markitdown CLI (or uvx when AllowUVX is true).
type MarkItDownPDFConverter struct {
	Binary         string
	AllowUVX       bool
	Timeout        time.Duration
	MaxOutputBytes int
}

// ConvertPDF runs markitdown without shell interpolation and caps captured stdout.
func (c *MarkItDownPDFConverter) ConvertPDF(ctx context.Context, filePath string) (string, error) {
	return runPDFCLI(ctx, filePath, c.Binary, "markitdown", c.AllowUVX, c.Timeout, c.MaxOutputBytes, false)
}

// PDFConverterChain tries multiple PDFConverters in order, rejecting empty or oversized output.
type PDFConverterChain struct {
	Converters     []PDFConverter
	MaxOutputBytes int
}

// ChainPDFConverter builds a fallback chain of PDFConverters, defaulting to pdftotext when empty.
func ChainPDFConverter(converters ...PDFConverter) *PDFConverterChain {
	list := slices.DeleteFunc(slices.Clone(converters), func(c PDFConverter) bool { return c == nil })
	if len(list) == 0 {
		list = []PDFConverter{DefaultPDFToTextConverter()}
	}
	return &PDFConverterChain{Converters: list, MaxOutputBytes: DefaultPDFMaxOutputBytes}
}

// ConvertPDF tries each configured converter until one returns valid bounded non-empty text.
func (c *PDFConverterChain) ConvertPDF(ctx context.Context, filePath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	maxBytes, lastErr := cmp.Or(max(c.MaxOutputBytes, 0), DefaultPDFMaxOutputBytes), ErrPDFConverterUnavailable
	for _, conv := range c.Converters {
		if conv == nil {
			continue
		}
		out, err := conv.ConvertPDF(ctx, filePath)
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			lastErr = err
		} else if len(out) > maxBytes {
			lastErr = ErrPDFOutputTooLarge
		} else if strings.TrimSpace(out) == "" {
			lastErr = ErrPDFEmptyOutput
		} else {
			return out, nil
		}
	}
	return "", lastErr
}

func runPDFCLI(ctx context.Context, filePath, configured, tool string, allowUVX bool, timeout time.Duration, maxOut int, dirOut bool) (string, error) {
	p := strings.TrimSpace(filePath)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", errors.New("rag: invalid pdf path")
	}
	absPath, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	bin := cmp.Or(strings.TrimSpace(configured), tool)
	resolved, err := exec.LookPath(bin)
	var args []string
	if err != nil && allowUVX {
		resolved, err = exec.LookPath("uvx")
		args = []string{tool}
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s not found on PATH", ErrPDFConverterUnavailable, bin)
	}
	maxBytes, outDir := cmp.Or(max(maxOut, 0), DefaultPDFMaxOutputBytes), ""
	if dirOut {
		if outDir, err = os.MkdirTemp("", "vrn-"+tool+"-*"); err != nil {
			return "", err
		}
		defer os.RemoveAll(outDir)
		args = append(args, "--to", "md", "--output", outDir)
	}
	runCtx, cancel := context.WithTimeout(ctx, cmp.Or(max(timeout, 0), DefaultPDFTimeout))
	defer cancel()
	cmd := exec.CommandContext(runCtx, resolved, append(args, absPath)...)
	stdout, stderr := boundedBuffer{limit: maxBytes}, boundedBuffer{limit: 64 * 1024}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		switch {
		case stdout.exceeded:
			return "", ErrPDFOutputTooLarge
		case runCtx.Err() != nil:
			return "", fmt.Errorf("rag: %s timed out: %w", tool, runCtx.Err())
		default:
			return "", fmt.Errorf("rag: %s failed: %s (%w)", tool, cmp.Or(strings.TrimSpace(stderr.buf.String()), "exit error"), err)
		}
	}
	text := stdout.buf.String()
	if dirOut {
		if md, found, err := readBoundedDirMarkdown(outDir, absPath, maxBytes); err != nil {
			return "", err
		} else if found {
			text = md
		}
	}
	if strings.TrimSpace(text) == "" {
		return "", ErrPDFEmptyOutput
	}
	return text, nil
}

func readBoundedDirMarkdown(outDir, inputPath string, maxBytes int) (string, bool, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return "", false, err
	}
	want, chosen := strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath))+".md", ""
	for _, e := range entries {
		if !e.IsDir() && (e.Name() == want || (chosen == "" && strings.EqualFold(filepath.Ext(e.Name()), ".md"))) {
			if chosen = filepath.Join(outDir, e.Name()); e.Name() == want {
				break
			}
		}
	}
	if chosen == "" {
		return "", false, nil
	}
	f, err := os.Open(chosen)
	if err != nil {
		return "", true, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || len(data) > maxBytes {
		return "", true, cmp.Or(err, ErrPDFOutputTooLarge)
	}
	return string(data), true, nil
}

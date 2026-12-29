package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

// RAGSourceItem is the typed representation of a registered RAG source.
type RAGSourceItem struct {
	SourceKey     string   `json:"source_key"`
	Title         string   `json:"title"`
	RootPath      string   `json:"root_path"`
	Authority     int      `json:"authority"`
	Trust         string   `json:"trust"`
	IncludeGlobs  []string `json:"include_globs"`
	DocCount      int64    `json:"doc_count"`
	ChunkCount    int64    `json:"chunk_count"`
	EmbeddedCount int64    `json:"embedded_count"`
	LastIndexedAt string   `json:"last_indexed_at,omitempty"`
}

// RAGEmbedderStatus describes the active embedding provider and search mode.
type RAGEmbedderStatus struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Available bool   `json:"available"`
	Mode      string `json:"mode"`
}

// RAGSourcesListResponse represents GET /api/rag/sources in either sources-list mode
// or per-source documents pagination mode (when documents_for is provided).
type RAGSourcesListResponse struct {
	Sources   *[]RAGSourceItem     `json:"sources,omitempty"`
	Embedder  *RAGEmbedderStatus   `json:"embedder,omitempty"`
	Runtime   *RuntimeStatus       `json:"runtime,omitempty"`
	SourceKey string               `json:"source_key,omitempty"`
	Documents *[]ragSourceDocument `json:"documents,omitempty"`
	Total     *int64               `json:"total,omitempty"`
	Limit     *int                 `json:"limit,omitempty"`
	Offset    *int                 `json:"offset,omitempty"`
}

// RAGUpsertSourceRequest is the JSON body for POST /api/rag/sources.
type RAGUpsertSourceRequest struct {
	SourceKey    string   `json:"source_key"`
	Title        string   `json:"title,omitempty"`
	RootPath     string   `json:"root_path"`
	Authority    int      `json:"authority"`
	Trust        string   `json:"trust,omitempty"`
	IncludeGlobs []string `json:"include_globs,omitempty"`
}

// RAGUpsertSourceResponse is returned by POST /api/rag/sources.
type RAGUpsertSourceResponse struct {
	Source RAGSourceItem `json:"source"`
}

// RAGDeleteSourceResponse is returned by DELETE /api/rag/sources/{key}.
type RAGDeleteSourceResponse struct {
	Deleted bool `json:"deleted"`
}

// RAGReindexRequest is the optional JSON body for POST /api/rag/reindex.
type RAGReindexRequest struct {
	SourceKey string `json:"source_key,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

// RAGSearchHitItem is one ranked search hit from GET /api/rag/search.
type RAGSearchHitItem struct {
	URI           string  `json:"uri"`
	SourceKey     string  `json:"source_key"`
	Title         string  `json:"title"`
	SectionPath   string  `json:"section_path"`
	Authority     int     `json:"authority"`
	Trust         string  `json:"trust"`
	Score         float64 `json:"score"`
	ContentSHA256 string  `json:"content_sha256"`
	Snippet       string  `json:"snippet"`
}

// RAGSearchResponse is returned by GET /api/rag/search.
type RAGSearchResponse struct {
	Mode string             `json:"mode"`
	Hits []RAGSearchHitItem `json:"hits"`
}

// RAGReadResponse is returned by GET /api/rag/read.
type RAGReadResponse struct {
	URI           string         `json:"uri"`
	Title         string         `json:"title"`
	ContentSHA256 string         `json:"content_sha256"`
	Authority     int            `json:"authority"`
	Trust         string         `json:"trust"`
	Tainted       bool           `json:"tainted"`
	TOC           []rag.TOCEntry `json:"toc"`
	Content       string         `json:"content"`
}

// RAGPullModelRequest is the optional JSON body for POST /api/rag/models/pull.
type RAGPullModelRequest struct {
	Role string `json:"role,omitempty" doc:"Model role: embed or rerank"`
}

// RAGPullModelInfo describes the pulled llama.cpp model file.
type RAGPullModelInfo struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	SizeMB    int    `json:"size_mb"`
}

// RAGPullModelResponse is returned by POST /api/rag/models/pull.
type RAGPullModelResponse struct {
	Role     string            `json:"role"`
	Model    RAGPullModelInfo  `json:"model"`
	Embedder RAGEmbedderStatus `json:"embedder"`
	Runtime  RuntimeStatus     `json:"runtime"`
}

// RAGIngestResponse is returned by RAG ingest and docs sync endpoints.
type RAGIngestResponse struct {
	Source  *RAGSourceItem   `json:"source,omitempty"`
	Sources *[]RAGSourceItem `json:"sources,omitempty"`
	RAGReindexResponse
}

// RAGDocsIngestRequest is the JSON body for POST /api/rag/ingest/docs.
type RAGDocsIngestRequest = ragDocsIngestRequest

// RAGSyncDocsRequest is the optional JSON body for POST /api/rag/sync/docs.
type RAGSyncDocsRequest = ragSyncDocsRequest

// RAGFolderIngestRequest is the JSON body for POST /api/rag/ingest/folder.
type RAGFolderIngestRequest = ragFolderIngestRequest

const (
	// RAGSyncDocsMaxBody is the byte limit for docs sync requests.
	RAGSyncDocsMaxBody = ragSyncDocsMaxBody
	// RAGIngestMaxBody is the byte limit for folder ingest uploads.
	RAGIngestMaxBody = ragIngestMaxBody
)

// KnowledgeHTTPResult holds a buffered response from an internal knowledge HTTP handler.
type KnowledgeHTTPResult struct {
	Header http.Header
	Status int
	Body   []byte
	Detail string
}

type knowledgeBufferWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *knowledgeBufferWriter) Header() http.Header         { return b.header }
func (b *knowledgeBufferWriter) WriteHeader(statusCode int)  { b.status = statusCode }
func (b *knowledgeBufferWriter) Write(p []byte) (int, error) { return b.body.Write(p) }

// InvokeKnowledgeHTTP executes a knowledge http.HandlerFunc against a synthetic request
// and returns the buffered status, headers, body, and parsed problem detail.
func InvokeKnowledgeHTTP(ctx context.Context, method, path, rawQuery string, pathVals map[string]string, body []byte, fn http.HandlerFunc) KnowledgeHTTPResult {
	target := path
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req, _ := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	for k, v := range pathVals {
		req.SetPathValue(k, v)
	}
	rec := &knowledgeBufferWriter{header: make(http.Header), status: http.StatusOK}
	fn(rec, req)
	res := KnowledgeHTTPResult{
		Header: rec.header,
		Status: rec.status,
		Body:   rec.body.Bytes(),
	}
	if res.Status >= http.StatusBadRequest {
		var prob struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(res.Body, &prob)
		res.Detail = strings.TrimSpace(prob.Detail)
		if res.Detail == "" {
			res.Detail = http.StatusText(res.Status)
		}
	}
	return res
}

// DecodeKnowledgeJSON decodes a buffered JSON response or returns an internal error detail.
func DecodeKnowledgeJSON[T any](res KnowledgeHTTPResult) (T, int, string) {
	var out T
	if res.Status >= http.StatusBadRequest {
		return out, res.Status, res.Detail
	}
	if err := json.Unmarshal(res.Body, &out); err != nil {
		return out, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage
	}
	return out, res.Status, ""
}

// BuildQueryString encodes non-empty key/value pairs into a URL query string.
func BuildQueryString(pairs map[string]string) string {
	q := url.Values{}
	for k, v := range pairs {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

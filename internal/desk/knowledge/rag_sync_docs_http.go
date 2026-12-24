package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

const ragSyncDocsMaxBody = 64 << 10

type ragSyncDocsRequest struct {
	SourceKey string `json:"source_key"`
}

// SyncDocsBatch handles POST /api/rag/sync/docs for a single docs-* source_key
// or, when omitted, all synced docs-* sources that have a crawl manifest.
func (h *RAGIngestHandler) SyncDocsBatch(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRAGSyncDocsRequest(w, r)
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	if req.SourceKey != "" {
		if !isValidRAGDocsSourceKey(req.SourceKey) {
			writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Invalid documentation source key."})
			return
		}
		h.ingest(w, r, req.SourceKey, "", true, h.syncDocsFromManifest)
		return
	}
	h.syncAllDocs(w, r)
}

func decodeRAGSyncDocsRequest(w http.ResponseWriter, r *http.Request) (ragSyncDocsRequest, error) {
	var req ragSyncDocsRequest
	if r.Body == nil {
		return req, nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ragSyncDocsMaxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return req, ragIngestError{http.StatusRequestEntityTooLarge, "Ingest request body exceeds the byte limit."}
		}
		return req, ragIngestError{http.StatusBadRequest, "Expected a single JSON request object."}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return req, nil
	}
	if trimmed[0] != '{' {
		return req, ragIngestError{http.StatusBadRequest, "Expected a single JSON request object."}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, ragIngestError{http.StatusBadRequest, "Expected a single JSON request object."}
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return req, ragIngestError{http.StatusBadRequest, "Expected a single JSON request object."}
	}
	req.SourceKey = strings.TrimSpace(req.SourceKey)
	return req, nil
}

func isValidRAGDocsSourceKey(key string) bool {
	slug, ok := strings.CutPrefix(key, "docs-")
	return ok && ragIngestSlugRE.MatchString(slug)
}

func (h *RAGIngestHandler) syncDocsFromManifest(ctx context.Context, stage string) error {
	var manifest rag.WebManifest
	data, err := os.ReadFile(filepath.Join(stage, ragDocsManifest))
	if errors.Is(err, fs.ErrNotExist) {
		return ragIngestError{http.StatusNotFound, "Documentation source has no crawl manifest."}
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	return h.crawlDocumentation(ctx, stage, manifest.EntryURL, manifest.Prefix)
}

func (h *RAGIngestHandler) syncAllDocs(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ragReindexWriteTimeout))
	ctx, cancel := context.WithTimeout(r.Context(), ragReindexWriteTimeout)
	defer cancel()
	if !filepath.IsAbs(h.DataDir) || h.RAGHandler == nil || h.Service == nil || h.Service.db == nil {
		writeRAGIngestError(w, r, errors.New("RAG ingest storage is unavailable"))
		return
	}
	rows, err := dbgen.New(h.Service.db).RagListSources(ctx)
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	targets := filterSyncableDocsSources(h.DataDir, rows)
	if len(targets) == 0 {
		writeRAGIngestError(w, r, ragIngestError{http.StatusNotFound, "No synced documentation sources were found."})
		return
	}
	synced := make([]map[string]any, 0, len(targets))
	total := RAGReindexResponse{Mode: "lexical_only"}
	allHybrid := true
	for _, key := range targets {
		src, stats, err := h.ingestSource(ctx, key, "", true, h.syncDocsFromManifest)
		if err != nil {
			writeRAGIngestError(w, r, err)
			return
		}
		synced = append(synced, ragSourceToMap(src))
		mergeRAGReindexStats(&total, stats)
		if stats.Mode != "hybrid" {
			allHybrid = false
		}
	}
	if allHybrid {
		total.Mode = "hybrid"
	}
	deskkit.WriteJSON(w, http.StatusOK, struct {
		Sources []map[string]any `json:"sources"`
		RAGReindexResponse
	}{Sources: synced, RAGReindexResponse: total})
}

func filterSyncableDocsSources(dataDir string, rows []dbgen.RagListSourcesRow) []string {
	cache := filepath.Join(dataDir, "rag-cache")
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		if !isValidRAGDocsSourceKey(row.SourceKey) {
			continue
		}
		dest := filepath.Join(cache, row.SourceKey)
		if row.RootPath != dest {
			continue
		}
		if !hasRAGDocsManifest(dest) {
			continue
		}
		keys = append(keys, row.SourceKey)
	}
	return keys
}

func hasRAGDocsManifest(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	manifestInfo, err := os.Lstat(filepath.Join(dir, ragDocsManifest))
	return err == nil && manifestInfo.Mode().IsRegular()
}

func mergeRAGReindexStats(dst *RAGReindexResponse, src RAGReindexResponse) {
	dst.IndexedDocs += src.IndexedDocs
	dst.IndexedChunks += src.IndexedChunks
	dst.EmbeddedChunks += src.EmbeddedChunks
	dst.SkippedEmbedChunks += src.SkippedEmbedChunks
	dst.SkippedUnchanged += src.SkippedUnchanged
	dst.SkippedTooLarge += src.SkippedTooLarge
	dst.SkippedExcluded += src.SkippedExcluded
	dst.SkippedExtractor += src.SkippedExtractor
	dst.SkippedPDFTimeout += src.SkippedPDFTimeout
	if dst.EmbeddingError == "" && src.EmbeddingError != "" {
		dst.EmbeddingError = src.EmbeddingError
	}
}

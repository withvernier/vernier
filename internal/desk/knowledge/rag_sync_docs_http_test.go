package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestRAGSyncDocsRejectsInvalidRequests(t *testing.T) {
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{}, DataDir: t.TempDir()}
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"malformed json", `{bad`, http.StatusBadRequest},
		{"json null", `null`, http.StatusBadRequest},
		{"json array", `[]`, http.StatusBadRequest},
		{"json string", `"docs-guide"`, http.StatusBadRequest},
		{"unknown field", `{"unknown":true}`, http.StatusBadRequest},
		{"trailing json", `{}{}`, http.StatusBadRequest},
		{"missing docs prefix", `{"source_key":"guide"}`, http.StatusBadRequest},
		{"non docs prefix", `{"source_key":"drop-local"}`, http.StatusBadRequest},
		{"path traversal key", `{"source_key":"docs-../escape"}`, http.StatusBadRequest},
		{"uppercase key", `{"source_key":"docs-Guide"}`, http.StatusBadRequest},
		{"empty docs slug", `{"source_key":"docs-"}`, http.StatusBadRequest},
		{"body too large", `{"source_key":"` + strings.Repeat("a", ragSyncDocsMaxBody+1) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", tc.body, tc.want)
			if w.Code != tc.want || w.Body.Len() == 0 {
				t.Fatalf("got status %d, body %q; want status %d with error body", w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

func TestRAGSyncDocsReturnsNotFoundWithoutDocsSources(t *testing.T) {
	service := NewRAGService(openIngestDatabase(t))
	service.SetRAGEmbedder(offlineIngestEmbedder{})
	dataDir := t.TempDir()
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: dataDir}

	ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", "", http.StatusNotFound)
	ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{}`, http.StatusNotFound)
	ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{"source_key":"docs-missing"}`, http.StatusNotFound)

	q := dbgen.New(service.db)
	dropDir := filepath.Join(dataDir, "rag-cache", "drop-notes")
	writeIngestFixture(t, dropDir, "note.md", "# Note\n\nLocal folder.")
	if _, err := q.RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: "drop-notes", Title: "Notes", RootPath: dropDir,
		Authority: rag.AuthorityProduct, Trust: "untrusted", IncludeGlobs: json.RawMessage(`[]`),
	}); err != nil {
		t.Fatal(err)
	}

	noManifestDir := filepath.Join(dataDir, "rag-cache", "docs-nomanifest")
	writeIngestFixture(t, noManifestDir, "intro.md", "# No manifest\n\nNo crawl state.")
	if _, err := q.RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: "docs-nomanifest", Title: "No Manifest", RootPath: noManifestDir,
		Authority: rag.AuthorityProduct, Trust: "untrusted", IncludeGlobs: json.RawMessage(`["*.md"]`),
	}); err != nil {
		t.Fatal(err)
	}

	ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{}`, http.StatusNotFound)
	ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{"source_key":"docs-nomanifest"}`, http.StatusNotFound)
}

func TestRAGSyncDocsSingleKeyAndBulk(t *testing.T) {
	service := NewRAGService(openIngestDatabase(t))
	service.SetRAGEmbedder(offlineIngestEmbedder{})
	dataDir := t.TempDir()
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: dataDir}

	const (
		alphaEntry = "https://alpha.example.com/docs/"
		betaEntry  = "https://beta.example.com/ref/"
	)
	crawled := map[string]int{}
	h.crawlWeb = func(_ context.Context, rawURL string, opts rag.WebIngestOptions) (*rag.WebManifest, error) {
		crawled[rawURL]++
		n := crawled[rawURL]
		manifest := &rag.WebManifest{EntryURL: rawURL, Prefix: opts.Prefix, Pages: map[string]rag.WebPage{
			rawURL: {File: "index.md", ETag: `"v1"`},
		}}
		if n == 1 {
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			writeIngestFixture(t, opts.OutputDir, ragDocsManifest, string(data))
			writeIngestFixture(t, opts.OutputDir, "index.md", "# Initial\n\nVersion 1 for "+rawURL)
			return manifest, nil
		}
		if _, err := os.Stat(filepath.Join(opts.OutputDir, ragDocsManifest)); err != nil {
			t.Fatalf("sync missing prior manifest for %s: %v", rawURL, err)
		}
		if rawURL == alphaEntry && n == 2 {
			writeIngestFixture(t, opts.OutputDir, "index.md", "# Alpha Updated\n\nVersion 2 for alpha.")
		}
		if rawURL == betaEntry && n == 2 {
			writeIngestFixture(t, opts.OutputDir, "index.md", "# Beta Updated\n\nVersion 2 for beta.")
		}
		return manifest, nil
	}

	w := ingestRequest(t, h.IngestDocs, "/api/rag/ingest/docs",
		`{"url":"`+alphaEntry+`","slug":"alpha","title":"Alpha","prefix":"/docs","trust":"untrusted"}`, http.StatusOK)
	assertIngestSource(t, h, w, "docs-alpha", 1, 0)

	w = ingestRequest(t, h.IngestDocs, "/api/rag/ingest/docs",
		`{"url":"`+betaEntry+`","slug":"beta","title":"Beta","prefix":"/ref","trust":"untrusted"}`, http.StatusOK)
	assertIngestSource(t, h, w, "docs-beta", 1, 0)

	// Register a docs-* source without manifest to ensure bulk sync skips it.
	orphanDir := filepath.Join(dataDir, "rag-cache", "docs-orphan")
	writeIngestFixture(t, orphanDir, "orphan.md", "# Orphan")
	if _, err := dbgen.New(service.db).RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: "docs-orphan", Title: "Orphan", RootPath: orphanDir,
		Authority: rag.AuthorityProduct, Trust: "untrusted", IncludeGlobs: json.RawMessage(`["*.md"]`),
	}); err != nil {
		t.Fatal(err)
	}

	// Single-key sync updates only docs-alpha.
	w = ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{"source_key":"docs-alpha"}`, http.StatusOK)
	assertIngestSource(t, h, w, "docs-alpha", 1, 0)
	if crawled[alphaEntry] != 2 || crawled[betaEntry] != 1 {
		t.Fatalf("unexpected single-key crawl counts: %v", crawled)
	}

	// Bulk sync with {} updates docs-beta (1 indexed) and keeps docs-alpha unchanged (1 skipped).
	w = ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", `{}`, http.StatusOK)
	assertBulkSyncResponse(t, w, []string{"docs-alpha", "docs-beta"}, 1, 1)
	if crawled[alphaEntry] != 3 || crawled[betaEntry] != 2 {
		t.Fatalf("unexpected bulk crawl counts: %v", crawled)
	}

	// Bulk sync with empty body keeps both unchanged.
	w = ingestRequest(t, h.SyncDocsBatch, "/api/rag/sync/docs", "", http.StatusOK)
	assertBulkSyncResponse(t, w, []string{"docs-alpha", "docs-beta"}, 0, 2)
	if crawled[alphaEntry] != 4 || crawled[betaEntry] != 3 {
		t.Fatalf("unexpected second bulk crawl counts: %v", crawled)
	}

	doc, err := dbgen.New(service.db).RagGetDocumentByURI(t.Context(), "rag://docs-beta/index.md")
	if err != nil || !strings.Contains(doc.RawMarkdown, "Version 2 for beta") {
		t.Fatalf("updated beta document = %q, err = %v", doc.RawMarkdown, err)
	}
}

func assertBulkSyncResponse(t *testing.T, w *httptest.ResponseRecorder, wantKeys []string, indexed, unchanged int) {
	t.Helper()
	var resp struct {
		Sources []struct {
			Key string `json:"source_key"`
		} `json:"sources"`
		RAGReindexResponse
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	gotKeys := make([]string, 0, len(resp.Sources))
	for _, src := range resp.Sources {
		gotKeys = append(gotKeys, src.Key)
	}
	slices.Sort(gotKeys)
	if !slices.Equal(gotKeys, wantKeys) || resp.IndexedDocs != indexed ||
		resp.SkippedUnchanged != unchanged || resp.Mode != "lexical_only" {
		t.Fatalf("unexpected bulk sync response: %s", w.Body)
	}
}

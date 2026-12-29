package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk/dbgen"
)

type stubPluginSourceProvider struct {
	mu           sync.Mutex
	listFn       func(ctx context.Context, pluginID, prefix, cursor string, limit int) (PluginSourceListResult, error)
	fetchFn      func(ctx context.Context, pluginID, uri string, maxBytes int64) (PluginSourceFetchResult, error)
	listCalls    []string
	fetchCalls   []string
	lastPrefix   string
	lastPluginID string
}

func (s *stubPluginSourceProvider) ListSources(ctx context.Context, pluginID, prefix, cursor string, limit int) (PluginSourceListResult, error) {
	s.mu.Lock()
	s.lastPluginID = pluginID
	s.lastPrefix = prefix
	s.listCalls = append(s.listCalls, cursor)
	fn := s.listFn
	s.mu.Unlock()
	if fn == nil {
		return PluginSourceListResult{}, nil
	}
	return fn(ctx, pluginID, prefix, cursor, limit)
}

func (s *stubPluginSourceProvider) FetchSource(ctx context.Context, pluginID, uri string, maxBytes int64) (PluginSourceFetchResult, error) {
	s.mu.Lock()
	s.fetchCalls = append(s.fetchCalls, uri)
	fn := s.fetchFn
	s.mu.Unlock()
	if fn == nil {
		return PluginSourceFetchResult{}, nil
	}
	return fn(ctx, pluginID, uri, maxBytes)
}

func (s *stubPluginSourceProvider) resetCalls() {
	s.mu.Lock()
	s.listCalls = nil
	s.fetchCalls = nil
	s.mu.Unlock()
}

func (s *stubPluginSourceProvider) fetchedURIs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.fetchCalls))
	copy(out, s.fetchCalls)
	return out
}

func sha256Digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func decodePluginIngestResp(t *testing.T, w *httptest.ResponseRecorder) RAGPluginIngestResponse {
	t.Helper()
	var resp RAGPluginIngestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode plugin ingest response: %v: %s", err, w.Body)
	}
	return resp
}

func TestRAGIngestPluginValidationAndErrors(t *testing.T) {
	t.Run("request validation", func(t *testing.T) {
		h := &RAGIngestHandler{
			RAGHandler:    &RAGHandler{},
			DataDir:       t.TempDir(),
			PluginSources: &stubPluginSourceProvider{},
		}
		for _, tc := range []struct {
			name string
			body string
			want int
		}{
			{"empty json", `{}`, http.StatusBadRequest},
			{"unknown field", `{"plugin_id":"demo","extra":1}`, http.StatusBadRequest},
			{"trailing json", `{"plugin_id":"demo"}{}`, http.StatusBadRequest},
			{"short plugin id", `{"plugin_id":"a"}`, http.StatusBadRequest},
			{"uppercase plugin id", `{"plugin_id":"Demo"}`, http.StatusBadRequest},
			{"traversal plugin id", `{"plugin_id":"../escape"}`, http.StatusBadRequest},
			{"dotdot plugin id", `{"plugin_id":"a..b"}`, http.StatusBadRequest},
			{"slash plugin id", `{"plugin_id":"a/b"}`, http.StatusBadRequest},
			{"trusted rejected", `{"plugin_id":"demo","trust":"trusted"}`, http.StatusBadRequest},
			{"prefix traversal", `{"plugin_id":"demo","prefix":"docs://kb/../../etc"}`, http.StatusBadRequest},
			{"prefix encoded traversal", `{"plugin_id":"demo","prefix":"docs://kb/%2e%2e/secret"}`, http.StatusBadRequest},
			{"prefix backslash", `{"plugin_id":"demo","prefix":"docs://kb\\a"}`, http.StatusBadRequest},
			{"prefix space", `{"plugin_id":"demo","prefix":"docs://kb/a b"}`, http.StatusBadRequest},
			{"negative max items", `{"plugin_id":"demo","max_items":-1}`, http.StatusBadRequest},
			{"too many max items", fmt.Sprintf(`{"plugin_id":"demo","max_items":%d}`, ragPluginHardMaxItems+1), http.StatusBadRequest},
			{"negative max bytes", `{"plugin_id":"demo","max_bytes":-5}`, http.StatusBadRequest},
			{"too many max bytes", fmt.Sprintf(`{"plugin_id":"demo","max_bytes":%d}`, ragPluginHardMaxBytes+1), http.StatusBadRequest},
			{"title too long", fmt.Sprintf(`{"plugin_id":"demo","title":%q}`, strings.Repeat("x", 513)), http.StatusBadRequest},
			{"title with nul", `{"plugin_id":"demo","title":"bad\u0000title"}`, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", tc.body, tc.want)
			})
		}
	})

	t.Run("missing provider returns 503", func(t *testing.T) {
		h := &RAGIngestHandler{RAGHandler: &RAGHandler{}, DataDir: t.TempDir()}
		ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"demo"}`, http.StatusServiceUnavailable)
	})

	t.Run("provider error mapping", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			want int
		}{
			{"not found", fmt.Errorf("wrap: %w", &PluginSourceError{Status: http.StatusNotFound, Message: "Plugin was not found."}), http.StatusNotFound},
			{"unavailable", fmt.Errorf("wrap: %w", &PluginSourceError{Status: http.StatusConflict, Message: "Plugin disabled."}), http.StatusConflict},
			{"invalid request", &PluginSourceError{Status: http.StatusBadRequest, Message: "Bad prefix."}, http.StatusBadRequest},
			{"timeout", context.DeadlineExceeded, http.StatusGatewayTimeout},
			{"upstream failure", errors.New("rpc boom"), http.StatusBadGateway},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mapped := mapPluginSourceError(tc.err)
				var ingestErr ragIngestError
				if !errors.As(mapped, &ingestErr) || ingestErr.status != tc.want {
					t.Fatalf("mapPluginSourceError(%v) = %v, want status %d", tc.err, mapped, tc.want)
				}
			})
		}
	})

	t.Run("malicious plugin URI and cursor fail closed", func(t *testing.T) {
		provider := &stubPluginSourceProvider{
			listFn: func(context.Context, string, string, string, int) (PluginSourceListResult, error) {
				return PluginSourceListResult{
					Items: []PluginSourceItem{{URI: "docs://kb/../../etc/passwd", Title: "evil"}},
				}, nil
			},
		}
		h := &RAGIngestHandler{DataDir: t.TempDir(), PluginSources: provider}
		_, err := h.populatePluginStage(t.Context(), filepath.Join(h.DataDir, ragPluginCacheDir, "evil"), t.TempDir(), normalizedPluginIngestReq{
			pluginID: "evil", maxItems: 10, maxBytes: ragPluginDefaultMaxBytes,
		})
		var ingestErr ragIngestError
		if !errors.As(err, &ingestErr) || ingestErr.status != http.StatusBadGateway {
			t.Fatalf("expected 502 for traversal URI, got %v", err)
		}

		provider.listFn = func(context.Context, string, string, string, int) (PluginSourceListResult, error) {
			return PluginSourceListResult{
				Items:      []PluginSourceItem{{URI: "docs://kb/ok.md", Title: "ok"}},
				NextCursor: "bad\x00cursor",
			}, nil
		}
		_, err = h.populatePluginStage(t.Context(), filepath.Join(h.DataDir, ragPluginCacheDir, "evil"), t.TempDir(), normalizedPluginIngestReq{
			pluginID: "evil", maxItems: 10, maxBytes: ragPluginDefaultMaxBytes,
		})
		if !errors.As(err, &ingestErr) || ingestErr.status != http.StatusBadGateway {
			t.Fatalf("expected 502 for bad cursor, got %v", err)
		}
	})
}

func TestRAGIngestPluginPaginationIncrementalAndLimits(t *testing.T) {
	service := NewRAGService(openIngestDatabase(t))
	service.SetRAGEmbedder(offlineIngestEmbedder{})
	dataDir := t.TempDir()

	t.Run("pagination incremental digest cache and pruning", func(t *testing.T) {
		testRAGPluginPaginationIncremental(t, service, dataDir)
	})
	t.Run("max_items, max_bytes and cursor loop limits", func(t *testing.T) {
		testRAGPluginLimits(t, service, dataDir)
	})
	t.Run("symlink staging dir rejected fail-closed", func(t *testing.T) {
		cache := filepath.Join(dataDir, ragPluginCacheDir)
		if err := os.MkdirAll(cache, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(cache, "linked-plugin")); err != nil {
			t.Fatal(err)
		}
		h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: dataDir, PluginSources: &stubPluginSourceProvider{}}
		ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"linked-plugin"}`, http.StatusInternalServerError)
	})
}

func testRAGPluginPaginationIncremental(t *testing.T, service *RAGService, dataDir string) {
	t.Helper()
	fileBody := "Attached file text from a sandboxed FileRef."
	filePath := filepath.Join(t.TempDir(), "attachment.txt")
	if err := os.WriteFile(filePath, []byte(fileBody), 0600); err != nil {
		t.Fatal(err)
	}
	fileSum := sha256.Sum256([]byte(fileBody))
	fileHex := hex.EncodeToString(fileSum[:])

	pages := map[string]PluginSourceListResult{
		"": {
			Items: []PluginSourceItem{
				{URI: "confluence://ARCH/1", Title: "Architecture Overview", Digest: sha256Digest("v1-page-1"), UpdatedAt: "2026-12-01T10:00:00Z"},
				{URI: "confluence://ARCH/2", Title: "Security Model", Digest: sha256Digest("v1-page-2"), UpdatedAt: "2026-12-01T11:00:00Z"},
			},
			NextCursor: "cursor-2",
		},
		"cursor-2": {
			Items: []PluginSourceItem{
				{URI: "confluence://ARCH/2", Title: "Duplicate Ignored", Digest: sha256Digest("v1-page-2")},
				{URI: "confluence://ARCH/3", Title: "FileRef Note", Digest: sha256Digest("v1-page-3"), MIMEType: "text/plain"},
			},
		},
	}
	bodies := map[string]PluginSourceFetchResult{
		"confluence://ARCH/1": {
			Item:    PluginSourceItem{URI: "confluence://ARCH/1", Title: "Architecture Overview", Digest: sha256Digest("body-1")},
			Content: "# Architecture Overview\n\nCore platform components and boundaries.",
		},
		"confluence://ARCH/2": {
			Item:    PluginSourceItem{URI: "confluence://ARCH/2", Title: "Security Model", Digest: sha256Digest("body-2")},
			Content: "Information flow control marks external sources untrusted.",
		},
		"confluence://ARCH/3": {
			Item: PluginSourceItem{URI: "confluence://ARCH/3", Title: "FileRef Note", MIMEType: "text/plain"},
			File: &PluginSourceFileRef{Path: filePath, SHA256: fileHex, SizeBytes: int64(len(fileBody))},
		},
	}
	provider := &stubPluginSourceProvider{
		listFn: func(_ context.Context, _, _, cursor string, _ int) (PluginSourceListResult, error) {
			return pages[cursor], nil
		},
		fetchFn: func(_ context.Context, _, uri string, _ int64) (PluginSourceFetchResult, error) {
			res, ok := bodies[uri]
			if !ok {
				return PluginSourceFetchResult{}, &PluginSourceError{Status: http.StatusNotFound, Message: "item not found"}
			}
			return res, nil
		},
	}
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: dataDir, PluginSources: provider}

	// Run 1: initial multi-page ingest.
	w := ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin",
		`{"plugin_id":"confluence","prefix":"confluence://ARCH/","title":"Confluence ARCH","trust":"untrusted"}`, http.StatusOK)
	resp := decodePluginIngestResp(t, w)
	wantRoot := filepath.Join(dataDir, ragPluginCacheDir, "confluence")
	if resp.PluginID != "confluence" || resp.Source == nil || resp.Source.SourceKey != "plugin-confluence" ||
		resp.Source.Title != "Confluence ARCH" || resp.Source.RootPath != wantRoot ||
		resp.Source.Trust != "untrusted" || resp.Source.Authority != 3 || resp.Source.DocCount != 3 ||
		resp.FetchedItems != 3 || resp.SkippedItems != 0 || resp.IndexedDocs != 3 || resp.SkippedUnchanged != 0 {
		t.Fatalf("unexpected run 1 response: %+v (body=%s)", resp, w.Body)
	}
	if provider.lastPrefix != "confluence://ARCH/" || len(provider.fetchedURIs()) != 3 {
		t.Fatalf("unexpected provider calls: prefix=%q fetched=%v", provider.lastPrefix, provider.fetchedURIs())
	}
	if _, err := os.Stat(filepath.Join(wantRoot, ragPluginManifestFile)); err != nil {
		t.Fatalf("manifest missing in staging dir: %v", err)
	}
	doc3, err := dbgen.New(service.db).RagGetDocumentByURI(t.Context(), "rag://plugin-confluence/"+pluginItemFilename("confluence://ARCH/3"))
	if err != nil || !strings.Contains(doc3.RawMarkdown, fileBody) {
		t.Fatalf("expected FileRef content in RAG doc, got %q err=%v", doc3.RawMarkdown, err)
	}

	// Run 2: identical digests -> 0 FetchSource calls, all 3 skipped from cache and unchanged in RAG.
	provider.resetCalls()
	w = ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"confluence","prefix":"confluence://ARCH/"}`, http.StatusOK)
	resp = decodePluginIngestResp(t, w)
	if len(provider.fetchedURIs()) != 0 || resp.FetchedItems != 0 || resp.SkippedItems != 3 ||
		resp.IndexedDocs != 0 || resp.SkippedUnchanged != 3 || resp.Source.DocCount != 3 {
		t.Fatalf("unexpected run 2 incremental response: fetched=%v resp=%+v", provider.fetchedURIs(), resp)
	}

	// Run 3: tampered cache triggers re-fetch, updated digest re-fetches, removed item pruned, new item added.
	if err := os.WriteFile(filepath.Join(wantRoot, pluginItemFilename("confluence://ARCH/1")), []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	pages = map[string]PluginSourceListResult{
		"": {
			Items: []PluginSourceItem{
				{URI: "confluence://ARCH/1", Title: "Architecture Overview", Digest: sha256Digest("v1-page-1")},
				{URI: "confluence://ARCH/2", Title: "Security Model v2", Digest: sha256Digest("v2-page-2")},
				{URI: "confluence://ARCH/4", Title: "New Runbook", Digest: sha256Digest("v1-page-4")},
			},
		},
	}
	bodies["confluence://ARCH/2"] = PluginSourceFetchResult{
		Item:    PluginSourceItem{URI: "confluence://ARCH/2", Title: "Security Model v2", Digest: sha256Digest("body-2-v2")},
		Content: "Updated security policy enforcing 2D IFC quarantine.",
	}
	bodies["confluence://ARCH/4"] = PluginSourceFetchResult{
		Item:    PluginSourceItem{URI: "confluence://ARCH/4", Title: "New Runbook", Digest: sha256Digest("body-4")},
		Content: "Step-by-step incident response checklist.",
	}
	provider.resetCalls()
	w = ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"confluence"}`, http.StatusOK)
	resp = decodePluginIngestResp(t, w)
	if len(provider.fetchedURIs()) != 3 || resp.FetchedItems != 3 || resp.SkippedItems != 0 || resp.Source.DocCount != 3 {
		t.Fatalf("unexpected run 3 response: fetched=%v resp=%+v", provider.fetchedURIs(), resp)
	}
	if _, err := os.Stat(filepath.Join(wantRoot, pluginItemFilename("confluence://ARCH/3"))); !os.IsNotExist(err) {
		t.Fatalf("removed item file should be pruned from staging dir, err=%v", err)
	}
	doc2, err := dbgen.New(service.db).RagGetDocumentByURI(t.Context(), "rag://plugin-confluence/"+pluginItemFilename("confluence://ARCH/2"))
	if err != nil || !strings.Contains(doc2.RawMarkdown, "2D IFC quarantine") {
		t.Fatalf("expected updated page 2 in RAG, got %q err=%v", doc2.RawMarkdown, err)
	}
}

func testRAGPluginLimits(t *testing.T, service *RAGService, dataDir string) {
	t.Helper()
	provider := &stubPluginSourceProvider{
		listFn: func(_ context.Context, _, _, cursor string, _ int) (PluginSourceListResult, error) {
			switch cursor {
			case "":
				return PluginSourceListResult{
					Items: []PluginSourceItem{
						{URI: "mail://inbox/1", Title: "Mail 1", Digest: sha256Digest("m1")},
						{URI: "mail://inbox/2", Title: "Mail 2", Digest: sha256Digest("m2")},
					},
					NextCursor: "p2",
				}, nil
			case "p2":
				return PluginSourceListResult{
					Items: []PluginSourceItem{
						{URI: "mail://inbox/3", Title: "Mail 3", Digest: sha256Digest("m3")},
						{URI: "mail://inbox/4", Title: "Mail 4", Digest: sha256Digest("m4")},
					},
					NextCursor: "p2",
				}, nil
			default:
				return PluginSourceListResult{}, nil
			}
		},
		fetchFn: func(_ context.Context, _, uri string, _ int64) (PluginSourceFetchResult, error) {
			return PluginSourceFetchResult{
				Item:    PluginSourceItem{URI: uri, Title: "Body for " + uri},
				Content: strings.Repeat("word ", 60),
			}, nil
		},
	}
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: dataDir, PluginSources: provider}

	w := ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"mail-items","max_items":3}`, http.StatusOK)
	resp := decodePluginIngestResp(t, w)
	if resp.FetchedItems != 3 || resp.Source.DocCount != 3 || resp.Source.Trust != "untrusted" {
		t.Fatalf("max_items=3 failed: %+v", resp)
	}

	provider.resetCalls()
	w = ingestRequest(t, h.IngestPlugin, "/api/rag/ingest/plugin", `{"plugin_id":"mail-bytes","max_items":4,"max_bytes":600}`, http.StatusOK)
	resp = decodePluginIngestResp(t, w)
	if resp.FetchedItems != 1 || resp.SkippedItems != 3 || resp.Source.DocCount != 1 {
		t.Fatalf("max_bytes=600 failed: %+v", resp)
	}
}

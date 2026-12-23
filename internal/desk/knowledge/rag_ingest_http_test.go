package knowledge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func TestRAGIngestRejectsInvalidRequests(t *testing.T) {
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{}}
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"missing input", `{}`, http.StatusBadRequest},
		{"both inputs", `{"root_path":"/tmp","files":[]}`, http.StatusBadRequest},
		{"relative root", `{"root_path":"docs"}`, http.StatusBadRequest},
		{"absolute path", `{"files":[{"relative_path":"/tmp/doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"traversal", `{"files":[{"relative_path":"docs/../doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"backslash traversal", `{"files":[{"relative_path":"..\\doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"browser path traversal", `{"files":[{"path":"../doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"conflicting paths", `{"files":[{"relative_path":"doc.md","path":"other.md","content_base64":""}]}`, http.StatusBadRequest},
		{"windows path", `{"files":[{"relative_path":"C:/doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"directory collision", `{"files":[{"relative_path":"docs","content_base64":""},{"relative_path":"docs/doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"missing content", `{"files":[{"relative_path":"doc.md"}]}`, http.StatusBadRequest},
		{"invalid slug", `{"slug":"../docs","files":[{"relative_path":"doc.md","content_base64":""}]}`, http.StatusBadRequest},
		{"too many files", `{"files":[` + strings.Repeat(`{},`, ragIngestMaxFiles) + `{}]}`, http.StatusRequestEntityTooLarge},
		{"trailing JSON", `{}{}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ingestRequest(t, h.IngestFolder, "/api/rag/ingest/folder", tc.body, tc.want)
		})
	}
	ingestRequest(t, h.IngestDocs, "/api/rag/ingest/docs", `{"url":"file:///tmp/docs"}`, http.StatusBadRequest)
	ingestRequest(t, h.IngestPackages, "/api/rag/ingest/packages", "", http.StatusConflict)
	t.Run("body size", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`+strings.Repeat(" ", 32)))
		var dst ragDocsIngestRequest
		var ingestErr ragIngestError
		if err := decodeRAGIngest(w, req, &dst, 16); !errors.As(err, &ingestErr) || ingestErr.status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected body limit error, got %v", err)
		}
	})
}

func TestRAGIngestRemoteFolderPolicy(t *testing.T) {
	allowed, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(allowed, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{}}
	for _, root := range []string{outside, link} {
		w := httptest.NewRecorder()
		data, err := json.Marshal(ragFolderIngestRequest{RootPath: root})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/rag/ingest/folder", strings.NewReader(string(data)))
		r = r.WithContext(WithRAGPathPolicy(r.Context(), RAGPathPolicy{Remote: true, RepoRoot: allowed}))
		h.IngestFolder(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("root %s: got %d, want 403: %s", root, w.Code, w.Body)
		}
	}
}

func TestRAGIngestUploadLimits(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(make([]byte, ragIngestMaxFile+3))
	files := []ragUploadFile{{RelativePath: "large.md", ContentBase64: &encoded}}
	assertIngestTooLarge(t, normalizeRAGUploads(files))
	encoded = base64.StdEncoding.EncodeToString(make([]byte, ragIngestMaxFile+1))
	assertIngestTooLarge(t, writeRAGUploads(t.Context(), t.TempDir(), files))

	encoded = base64.StdEncoding.EncodeToString(make([]byte, ragIngestMaxFile))
	files = []ragUploadFile{
		{RelativePath: "first.md", ContentBase64: &encoded},
		{RelativePath: "second.md", ContentBase64: &encoded},
		{RelativePath: "third.md", ContentBase64: &encoded},
		{RelativePath: "fourth.md", ContentBase64: &encoded},
	}
	assertIngestTooLarge(t, writeRAGUploads(t.Context(), t.TempDir(), files))
}

func assertIngestTooLarge(t *testing.T, err error) {
	t.Helper()
	var ingestErr ragIngestError
	if !errors.As(err, &ingestErr) || ingestErr.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected size limit error, got %v", err)
	}
}

func TestRAGIngestSnapshotRollback(t *testing.T) {
	cache := t.TempDir()
	dest := filepath.Join(cache, "drop-snapshot")
	populate := func(body string) func(string) error {
		return func(stage string) error {
			return os.WriteFile(filepath.Join(stage, "readme.md"), []byte(body), 0600)
		}
	}
	if err := publishRAGSnapshot(cache, dest, false, populate("old"), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("registration failed")
	if err := publishRAGSnapshot(cache, dest, false, populate("new"), func() error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("registration error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "readme.md"))
	if err != nil || string(data) != "old" {
		t.Fatalf("snapshot contents = %q, error = %v", data, err)
	}
	outside := t.TempDir()
	linked := filepath.Join(cache, "drop-linked")
	if err := os.Symlink(outside, linked); err != nil {
		t.Fatal(err)
	}
	if err := publishRAGSnapshot(cache, linked, false, populate("unsafe"), func() error { return nil }); err == nil {
		t.Fatal("accepted a symlink destination")
	}
}

func TestRAGIngestIndexesSources(t *testing.T) {
	service := NewRAGService(openIngestDatabase(t))
	service.SetRAGEmbedder(offlineIngestEmbedder{})
	h := &RAGIngestHandler{RAGHandler: &RAGHandler{Service: service}, DataDir: t.TempDir()}
	t.Run("docs and sync", func(t *testing.T) { testRAGDocsIngest(t, h) })
	t.Run("dependency docs", func(t *testing.T) {
		repo := t.TempDir()
		writeIngestFixture(t, repo, "package.json", `{"dependencies":{"demo":"1.0.0"}}`)
		writeIngestFixture(t, repo, "node_modules/demo/package.json", `{"name":"demo","version":"1.0.0"}`)
		writeIngestFixture(t, repo, "node_modules/demo/README.md", "# Demo\n\nUse the dependency from a package.")
		h.ActiveRepo = func() (gitcheck.Repository, bool) { return gitcheck.Repository{Key: "demo", Path: repo}, true }
		w := ingestRequest(t, h.IngestPackages, "/api/rag/ingest/packages", "", http.StatusOK)
		assertIngestSource(t, h, w, "pkg-demo", 1, 0)
	})
	t.Run("local folder", func(t *testing.T) {
		dir := t.TempDir()
		writeIngestFixture(t, dir, "nested/local.md", "# Local\n\nIndex this documentation.")
		h.Policy = &RAGPathPolicy{Remote: true, AllowedRoots: []string{dir}}
		h.ActiveRepo = func() (gitcheck.Repository, bool) { return gitcheck.Repository{Key: "local", Path: dir}, true }
		defer func() { h.Policy, h.ActiveRepo = nil, nil }()
		w := ingestRequest(t, h.IngestFolder, "/api/rag/ingest/folder", `{"root_path":"nested/","slug":"local"}`, http.StatusOK)
		assertIngestSource(t, h, w, "drop-local", 1, 0)
		body, err := json.Marshal(ragFolderIngestRequest{
			RootPath: filepath.Join(dir, "nested"), ragIngestIdentity: ragIngestIdentity{Slug: "local"},
		})
		if err != nil {
			t.Fatal(err)
		}
		w = ingestRequest(t, h.IngestFolder, "/api/rag/ingest/folder", string(body), http.StatusOK)
		assertIngestSource(t, h, w, "drop-local", 0, 1)
	})
	t.Run("upload and replace", func(t *testing.T) {
		const target = "/api/rag/ingest/folder"
		upload := func(field, name string) string {
			data := base64.StdEncoding.EncodeToString([]byte("# Uploaded\n\nDocumentation from a browser."))
			return `{"slug":"browser","files":[{"` + field + `":"` + name + `","content_base64":"` + data + `"}]}`
		}
		w := ingestRequest(t, h.IngestFolder, target, upload("relative_path", "nested/first.md"), http.StatusOK)
		assertIngestSource(t, h, w, "drop-browser", 1, 0)
		badBody := `{"slug":"browser","files":[{"relative_path":"bad.md","content_base64":"!"}]}`
		ingestRequest(t, h.IngestFolder, target, badBody, http.StatusBadRequest)
		oldPath := filepath.Join(h.DataDir, "rag-cache", "drop-browser", "nested", "first.md")
		if _, err := os.Stat(oldPath); err != nil {
			t.Fatal(err)
		}
		w = ingestRequest(t, h.IngestFolder, target, upload("path", "second.md"), http.StatusOK)
		assertIngestSource(t, h, w, "drop-browser", 1, 0)
		if _, err := os.Stat(oldPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("old file remains after replacement: %v", err)
		}
	})
}

func testRAGDocsIngest(t *testing.T, h *RAGIngestHandler) {
	const entry = "https://docs.example.com/guide/"
	const key = "docs-guide"
	const target = "/api/rag/ingest/docs"
	syncHandler := func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("key", key)
		h.SyncDocs(w, r)
	}
	ingestRequest(t, syncHandler, target+"/"+key+"/sync", "", http.StatusNotFound)
	ingestRequest(t, h.IngestDocs, target, `{"url":"http://127.0.0.1/","slug":"blocked"}`, http.StatusBadGateway)

	calls := 0
	h.crawlWeb = func(_ context.Context, rawURL string, opts rag.WebIngestOptions) (*rag.WebManifest, error) {
		if rawURL != entry || opts.Prefix != "/guide" {
			t.Fatalf("crawl URL = %q, prefix = %q", rawURL, opts.Prefix)
		}
		manifest := &rag.WebManifest{EntryURL: entry, Prefix: opts.Prefix, Pages: map[string]rag.WebPage{
			entry: {File: "intro.md", ETag: `"v1"`},
		}}
		calls++
		if calls == 1 {
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			writeIngestFixture(t, opts.OutputDir, ragDocsManifest, string(data))
			writeIngestFixture(t, opts.OutputDir, "intro.md", "# Intro\n\nA unique piece of documentation.")
		} else {
			data, err := os.ReadFile(filepath.Join(opts.OutputDir, ragDocsManifest))
			var cached rag.WebManifest
			if err != nil || json.Unmarshal(data, &cached) != nil || cached.Pages[entry].ETag != `"v1"` {
				t.Fatalf("sync had no prior crawl state: %s, %v", data, err)
			}
			if calls == 3 {
				writeIngestFixture(t, opts.OutputDir, "intro.md", "# Updated\n\nDocumentation for a new version.")
			}
		}
		return manifest, nil
	}
	defer func() { h.crawlWeb = nil }()
	w := ingestRequest(t, h.IngestDocs, target, `{"url":"`+entry+`","slug":"guide","title":"Guide","prefix":"/guide","trust":"untrusted"}`, http.StatusOK)
	assertIngestSource(t, h, w, key, 1, 0)
	w = ingestRequest(t, syncHandler, target+"/"+key+"/sync", "", http.StatusOK)
	assertIngestSource(t, h, w, key, 0, 1)
	w = ingestRequest(t, syncHandler, target+"/"+key+"/sync", "", http.StatusOK)
	assertIngestSource(t, h, w, key, 1, 0)
	doc, err := dbgen.New(h.Service.db).RagGetDocumentByURI(t.Context(), "rag://docs-guide/intro.md")
	if err != nil || !strings.Contains(doc.RawMarkdown, "new version") {
		t.Fatalf("updated document = %q, error = %v", doc.RawMarkdown, err)
	}
}

func assertIngestSource(t *testing.T, h *RAGIngestHandler, w *httptest.ResponseRecorder, key string, indexed, unchanged int) {
	t.Helper()
	var response struct {
		Source struct {
			Key       string `json:"source_key"`
			DocCount  int    `json:"doc_count"`
			RootPath  string `json:"root_path"`
			Authority int    `json:"authority"`
			Trust     string `json:"trust"`
		} `json:"source"`
		RAGReindexResponse
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	src := response.Source
	if src.Key != key || src.RootPath != filepath.Join(h.DataDir, "rag-cache", key) ||
		src.Authority != 3 || src.Trust != "untrusted" || src.DocCount != 1 ||
		response.IndexedDocs != indexed || response.SkippedUnchanged != unchanged || response.Mode != "lexical_only" {
		t.Fatalf("unexpected ingest response: %s", w.Body)
	}
}

func ingestRequest(t *testing.T, handler http.HandlerFunc, target, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
	if w.Code != status {
		t.Fatalf("%s: got %d, want %d: %s", target, w.Code, status, w.Body)
	}
	return w
}

func writeIngestFixture(t *testing.T, dir, name, data string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

type offlineIngestEmbedder struct{}

func (offlineIngestEmbedder) Available(context.Context) bool { return false }
func (offlineIngestEmbedder) Provider() string               { return "test" }
func (offlineIngestEmbedder) Model() string                  { return "test" }
func (offlineIngestEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("offline embedder")
}

func openIngestDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	runtime, err := pgops.ResolveLocal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// PostgreSQL Unix socket paths have a platform-dependent length limit.
	dir, err := os.MkdirTemp("/tmp", "vrn-rag-ingest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := pgops.Server{Root: dir, PGResolution: runtime}
	if err := server.StartContext(t.Context(), pgops.WriteFileDurable, pgops.LogNonFatalErr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(pgops.LocalDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = dir, nil
	cfg.ConnConfig.RuntimeParams["search_path"] = "ctx_next,pg_catalog"
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), "CREATE SCHEMA ctx_next; CREATE EXTENSION pg_trgm WITH SCHEMA ctx_next"); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../sql/migrations/extra/030_rag_store.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
	return pool
}

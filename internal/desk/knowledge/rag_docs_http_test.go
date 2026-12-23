package knowledge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestRAGSourceDocuments(t *testing.T) {
	pool := openIngestDatabase(t)
	service := NewRAGService(pool)
	service.SetRAGEmbedder(offlineIngestEmbedder{})
	h := &RAGHandler{Service: service}
	q := dbgen.New(pool)
	for _, key := range []string{"manuals", "other", "empty"} {
		if _, err := q.RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
			SourceKey: key, Title: key, RootPath: t.TempDir(), Authority: 2, Trust: "untrusted", IncludeGlobs: json.RawMessage("[]"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	const firstURI = "rag://manuals/guide/01 intro.md"
	syntheticSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	markdown := "# Release 100%_complete\n\nThis text is indexed.\n\napi_token=" + syntheticSecret
	addRAGSourceDocument(t, q, "manuals", "z.md", "API Guide", "# API Guide", 0)
	addRAGSourceDocument(t, q, "manuals", "middle.md", "Reference", "# Reference", 0)
	addRAGSourceDocument(t, q, "manuals", "guide/01 intro.md", "Release 100%_complete", markdown, 2)
	addRAGSourceDocument(t, q, "other", "guide/01 intro.md", "Other Guide", "# Other Guide", 1)

	const base = "/api/rag/sources"
	t.Run("source list", func(t *testing.T) {
		w := getRAGDocumentsResponse(t, h.ListSources, base, http.StatusOK)
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp) != 3 || resp["sources"] == nil || resp["embedder"] == nil || resp["runtime"] == nil {
			t.Fatalf("unexpected source list: %s", w.Body)
		}
	})
	t.Run("document metadata and order", func(t *testing.T) {
		resp := getRAGDocumentPage(t, h, base+"?documents_for=manuals")
		if resp.SourceKey != "manuals" || resp.Total != 3 || resp.Limit != 50 || resp.Offset != 0 || len(resp.Documents) != 3 {
			t.Fatalf("unexpected page: %+v", resp)
		}
		first := resp.Documents[0]
		if first.URI != firstURI || first.RelPath != "guide/01 intro.md" || first.Title != "Release 100%_complete" ||
			first.ByteSize != int64(len(markdown)) || first.ChunkCount != 2 || first.EmbeddedCount != 1 ||
			first.Trust != "untrusted" || first.Authority != 2 {
			t.Fatalf("unexpected document metadata: %+v", first)
		}
		if _, err := time.Parse(time.RFC3339, first.IndexedAt); err != nil {
			t.Fatalf("invalid indexed_at %q: %v", first.IndexedAt, err)
		}
		second, last := resp.Documents[1], resp.Documents[2]
		if second.RelPath != "middle.md" || second.ChunkCount != 0 || second.EmbeddedCount != 0 || last.RelPath != "z.md" {
			t.Fatalf("unexpected second or last document: %+v, %+v", second, last)
		}
	})
	t.Run("filter and paginate", func(t *testing.T) {
		const filtered = base + "?documents_for=manuals&q=GuIdE&limit=1"
		byPath := getRAGDocumentPage(t, h, filtered)
		if byPath.Total != 2 || len(byPath.Documents) != 1 || byPath.Documents[0].URI != firstURI {
			t.Fatalf("unexpected path match: %+v", byPath)
		}
		byTitle := getRAGDocumentPage(t, h, filtered+"&offset=1")
		if byTitle.Total != 2 || byTitle.Limit != 1 || byTitle.Offset != 1 ||
			len(byTitle.Documents) != 1 || byTitle.Documents[0].RelPath != "z.md" {
			t.Fatalf("unexpected title match: %+v", byTitle)
		}
		literal := getRAGDocumentPage(t, h, base+"?documents_for=manuals&q=%25_")
		if literal.Total != 1 || len(literal.Documents) != 1 || literal.Documents[0].URI != firstURI {
			t.Fatalf("unexpected literal match: %+v", literal)
		}
	})
	t.Run("empty pages", func(t *testing.T) {
		for _, tc := range []struct {
			query string
			total int64
		}{
			{"documents_for=empty", 0},
			{"documents_for=manuals&q=no-match", 0},
			{"documents_for=manuals&q=guide&offset=2", 2},
		} {
			resp := getRAGDocumentPage(t, h, base+"?"+tc.query)
			if resp.Total != tc.total || resp.Documents == nil || len(resp.Documents) != 0 {
				t.Fatalf("%s: unexpected empty page: %+v", tc.query, resp)
			}
		}
		getRAGDocumentsResponse(t, h.ListSources, base+"?documents_for=unknown", http.StatusNotFound)
	})
	t.Run("open listed document", func(t *testing.T) {
		page := getRAGDocumentPage(t, h, base+"?documents_for=manuals&limit=1")
		if len(page.Documents) != 1 {
			t.Fatalf("expected one document, got %+v", page)
		}
		w := getRAGDocumentsResponse(t, h.Read, "/api/rag/read?uri="+url.QueryEscape(page.Documents[0].URI), http.StatusOK)
		var doc struct {
			URI     string         `json:"uri"`
			Content string         `json:"content"`
			TOC     []rag.TOCEntry `json:"toc"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.URI != firstURI || !strings.Contains(doc.Content, "This text is indexed.") ||
			strings.Contains(doc.Content, syntheticSecret) || !strings.Contains(doc.Content, "[REDACTED:") ||
			len(doc.TOC) != 1 || doc.TOC[0].Heading != "Release 100%_complete" {
			t.Fatal("expected the listed URI to return document text with redaction and a table of contents")
		}
	})
}

func TestRAGSourceDocumentsValidation(t *testing.T) {
	h := &RAGHandler{}
	for _, query := range []string{
		"documents_for=",
		"documents_for=../manuals",
		"documents_for=%ZZ",
		"documents_for=manuals&documents_for=other",
		"documents_for=manuals&limit=0",
		"documents_for=manuals&limit=201",
		"documents_for=manuals&offset=-1",
		"documents_for=manuals&offset=bad",
		"documents_for=manuals&q=%00",
		"documents_for=manuals&q=%FF",
		"documents_for=manuals&q=%ZZ",
	} {
		t.Run(query, func(t *testing.T) {
			getRAGDocumentsResponse(t, h.ListSources, "/api/rag/sources?"+query, http.StatusBadRequest)
		})
	}
}

func addRAGSourceDocument(t *testing.T, q *dbgen.Queries, key, path, title, markdown string, chunkCount int) {
	t.Helper()
	_, headings := rag.BuildSectionsAndTOC(markdown)
	toc, err := json.Marshal(headings)
	if err != nil {
		t.Fatal(err)
	}
	id, err := q.RagUpsertDocument(t.Context(), dbgen.RagUpsertDocumentParams{
		SourceKey: key, RelPath: path, Uri: "rag://" + key + "/" + path, Title: title,
		SizeBytes: int64(len(markdown)), TocJson: toc, RawMarkdown: markdown,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range chunkCount {
		chunk := dbgen.RagInsertChunkParams{DocID: id, SourceKey: key, ChunkIdx: int32(i), Content: markdown}
		if i == 0 {
			chunk.Embedding = rag.EncodeVector([]float32{1})
			chunk.EmbeddingDim = 1
			chunk.EmbeddingModel = "test"
		}
		if _, err := q.RagInsertChunk(t.Context(), chunk); err != nil {
			t.Fatal(err)
		}
	}
}

func getRAGDocumentPage(t *testing.T, h *RAGHandler, target string) ragSourceDocumentsResponse {
	t.Helper()
	w := getRAGDocumentsResponse(t, h.ListSources, target, http.StatusOK)
	var resp ragSourceDocumentsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func getRAGDocumentsResponse(t *testing.T, handle http.HandlerFunc, target string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handle(w, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != status {
		t.Fatalf("%s: got status %d, want %d: %s", target, w.Code, status, w.Body)
	}
	return w
}

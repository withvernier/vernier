package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
)

func TestVernierURIHTTP(t *testing.T) {
	const (
		path      = "docs/guide.md"
		body      = "# URI guide\n\nRead this project document.\n"
		foreignID = "44444444-4444-4444-8444-444444444444"
		legacyRAG = "rag://Manuals/" + path
	)
	a := featureProject(t, "")
	repo := a.repos[a.project]
	writeAndCommit(t, repo.Path, map[string]string{path: body}, "docs: add URI guide")
	seedVernierURIRAGDocument(t, a, path, body, legacyRAG)

	base := "vernier://s-" + a.identity.ProjectID + "/id/" + a.identity.ProjectID + "/-/"
	fileURI := base + "repos/" + a.identity.RepositoryID + "/files/" + path
	legacyFileURI := "vernier://resources/git/" + repo.Key + "/" + path
	ragURI := base + "knowledge/sources/manuals/" + path
	client := client{handler: a.Handler(testHost)}
	client.ensureSession(t)
	for _, tc := range []struct {
		name, endpoint, param, value, wantURI string
		status                                int
	}{
		{"path", "knowledge/doc", "path", path, legacyFileURI, http.StatusOK},
		{"viking git", "knowledge/doc", "uri", "viking://resources/git/" + repo.Key + "/" + path, legacyFileURI, http.StatusOK},
		{"viking local", "knowledge/doc", "uri", "viking://resources/local/" + path, legacyFileURI, http.StatusOK},
		{"legacy Vernier", "knowledge/doc", "uri", legacyFileURI, legacyFileURI, http.StatusOK},
		{"self and this", "knowledge/doc", "uri", "vernier://self/this/-/files/" + path, fileURI, http.StatusOK},
		{"canonical file", "knowledge/doc", "uri", fileURI, fileURI, http.StatusOK},
		{"foreign viking repo", "knowledge/doc", "uri", "viking://resources/git/other-repo/" + path, "", http.StatusForbidden},
		{"foreign repo", "knowledge/doc", "uri", "vernier://self/this/-/repos/" + foreignID + "/files/" + path, "", http.StatusNotFound},
		{"legacy RAG", "rag/read", "uri", legacyRAG, legacyRAG, http.StatusOK},
		{"self RAG", "rag/read", "uri", "vernier://self/this/-/knowledge/sources/manuals/" + path, ragURI, http.StatusOK},
		{"foreign RAG project", "rag/read", "uri", "vernier://self/id/" + foreignID + "/-/knowledge/sources/manuals/" + path, "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := url.Values{tc.param: {tc.value}}
			req := httptest.NewRequest(http.MethodGet, origin+"/api/"+tc.endpoint+"?"+query.Encode(), nil)
			req.Header.Set("X-VRN-Desk", "1")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.AddCookie(client.cookie)
			rec := httptest.NewRecorder()
			client.handler.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("HTTP %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status != http.StatusOK {
				if strings.Contains(rec.Body.String(), "Read this project document.") {
					t.Fatalf("denied response exposed document content: %s", rec.Body)
				}
				return
			}
			var doc struct{ Path, URI, Body, Content string }
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if tc.endpoint == "knowledge/doc" && (doc.Path != path || doc.Body != body) {
				t.Fatalf("unexpected Git document: %+v", doc)
			}
			if tc.endpoint == "rag/read" && doc.Content != body {
				t.Fatalf("unexpected RAG document: %+v", doc)
			}
			if doc.URI != tc.wantURI {
				t.Fatalf("URI = %q, want %q", doc.URI, tc.wantURI)
			}
		})
	}
}

func seedVernierURIRAGDocument(t *testing.T, a *App, path, body, uri string) {
	t.Helper()
	const key = "Manuals"
	q := dbgen.New(a.db)
	if _, err := q.RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: key, Title: key, RootPath: t.TempDir(), Authority: 2, Trust: "trusted", IncludeGlobs: json.RawMessage("[]"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.RagUpsertDocument(t.Context(), dbgen.RagUpsertDocumentParams{
		SourceKey: key, RelPath: path, Uri: uri, Title: "URI guide", ContentSha256: strings.Repeat("a", 64),
		SizeBytes: int64(len(body)), TocJson: json.RawMessage("[]"), RawMarkdown: body,
	}); err != nil {
		t.Fatal(err)
	}
}

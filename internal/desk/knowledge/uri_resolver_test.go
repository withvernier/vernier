package knowledge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/vernieruri"
)

const (
	uriTestInstance = "11111111-1111-4111-8111-111111111111"
	uriTestProject  = "22222222-2222-4222-8222-222222222222"
	uriTestRepo     = "33333333-3333-4333-8333-333333333333"
	uriOtherRepo    = "44444444-4444-4444-8444-444444444444"
	uriOtherProject = "55555555-5555-4555-8555-555555555555"
	uriTestBase     = "vernier://s-" + uriTestInstance + "/id/" + uriTestProject + "/-/"
)

func uriTestScope() VernierURIContext {
	return VernierURIContext{
		InstanceID: uriTestInstance, SelectedProjectID: uriTestProject, SelectedRepositoryID: uriTestRepo, Local: true,
		DNSAliases: []vernieruri.Authority{{Kind: vernieruri.AuthorityDNS, Value: "desk.example.org"}},
		Projects: []VernierURIProject{{
			ID: uriTestProject, Aliases: []string{"team/demo", "team/demo~work"}, TaskPrefixes: []string{"VRN", "CTX"},
			DefaultRepositoryID: uriTestRepo,
			Repositories: []VernierURIRepository{
				{ID: uriTestRepo, Aliases: []string{"demo"}, LegacyKeys: []string{"demo"}},
				{ID: uriOtherRepo, Aliases: []string{"other"}, LegacyKeys: []string{"other"}},
			},
			Sources: []VernierURISource{{Slug: "manuals", StorageKey: "Manuals", LegacyKeys: []string{"handbook"}}},
		}, {ID: uriOtherProject, Aliases: []string{"team/other"}}},
	}
}

func TestVernierURIResolver(t *testing.T) {
	file := "repos/" + uriTestRepo + "/files/docs/a.md"
	otherFile := "repos/" + uriOtherRepo + "/files/docs/a.md"
	for _, test := range []struct {
		name, input, canonical string
		want                   error
	}{
		{name: "default repo", input: "vernier://self/this/-/files/docs/a.md", canonical: file},
		{name: "implicit project", input: "vernier://self/-/files/docs/a.md", canonical: file},
		{name: "DNS alias", input: "VERNIER://DESK.EXAMPLE.ORG:443/team/demo/-/files/docs/a.md", canonical: file},
		{name: "local alias", input: "vernier://local/team/demo~work/-/repos/demo/files/docs/a.md", canonical: file},
		{name: "explicit repo", input: "vernier://self/this/-/repos/other/files/docs/a.md", canonical: otherFile},
		{name: "canonical round trip", input: uriTestBase + file, canonical: file},
		{name: "task prefix", input: "vernier://self/this/-/tasks/CTX-21", canonical: "tasks/21"},
		{name: "wrong task prefix", input: "vernier://self/this/-/tasks/ABC-21", want: vernieruri.ResourceNotFound},
		{name: "legacy Vernier", input: "vernier://resources/git/demo/docs/a.md", canonical: file},
		{name: "legacy Viking", input: "viking://resources/local/docs/a.md", canonical: file},
		{name: "legacy RAG alias", input: "rag://handbook/docs/a.md#backoff", canonical: "knowledge/sources/manuals/docs/a.md"},
		{name: "legacy scope only", input: "vernier://resources/git/demo/", want: vernieruri.InvalidURI},
		{name: "malformed v3 marker", input: "vernier://resources/git/demo/-/docs/a.md", want: vernieruri.InvalidURI},
		{name: "escaped marker", input: "vernier://resources/git/demo/%2D/docs/a.md", want: vernieruri.InvalidURI},
		{name: "traversal", input: "vernier://self/this/-/files/docs/%2e%2e/a.md", want: vernieruri.InvalidURI},
		{name: "unknown authority", input: "vernier://unknown.example.org/this/-/files/docs/a.md", want: vernieruri.InstanceUnknown},
		{name: "unregistered port", input: "vernier://desk.example.org:8443/this/-/files/docs/a.md", want: vernieruri.InstanceUnknown},
		{name: "foreign instance", input: "vernier://s-" + uriOtherProject + "/this/-/files/docs/a.md", want: vernieruri.InstanceUnknown},
		{name: "unregistered channel", input: "vernier://c-726bd2aa5ae7017bd0ad69d09e783167/-/results/QA-17", want: vernieruri.InstanceUnknown},
		{name: "cross project repo", input: "vernier://self/team/other/-/repos/" + uriTestRepo + "/files/docs/a.md", want: vernieruri.ResourceNotFound},
		{name: "cross project source", input: "vernier://self/team/other/-/knowledge/sources/manuals/a.md", want: vernieruri.ResourceNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := ResolveVernierURI(test.input, uriTestScope())
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if err == nil && got.Canonical != uriTestBase+test.canonical {
				t.Fatalf("canonical = %q", got.Canonical)
			}
		})
	}

	resolved, err := ResolveVernierURI("vernier://self/this/-/files/docs/%d1%82.md?ref=refs/heads/main&tier=l2#intro", uriTestScope())
	if err != nil || resolved.Tier != "l2" || resolved.Fragment != "intro" ||
		resolved.Canonical != uriTestBase+"repos/"+uriTestRepo+"/files/docs/%D1%82.md?ref=refs/heads/main" {
		t.Fatalf("selector or presentation lost: %+v, %v", resolved, err)
	}
}

func TestVernierURIResolverBindings(t *testing.T) {
	const defaultFile = "vernier://self/this/-/files/docs/a.md"
	scope := uriTestScope()
	check := func(raw string, want error) {
		t.Helper()
		if _, err := ResolveVernierURI(raw, scope); !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
	scope = VernierURIContext{}
	check(defaultFile, vernieruri.ContextRequired)
	check("vernier://local/this/-/files/docs/a.md", vernieruri.InstanceUnknown)
	scope = uriTestScope()
	scope.SelectedProjectID = ""
	check(defaultFile, vernieruri.ContextRequired)
	check(uriTestBase+"repos/"+uriTestRepo+"/files/docs/a.md", nil)
	scope = uriTestScope()
	scope.SelectedRepositoryID = ""
	check("viking://resources/local/docs/a.md", vernieruri.ContextRequired)
	scope.Projects[0].DefaultRepositoryID = ""
	check(defaultFile, vernieruri.DefaultRepositoryRequired)
	scope.Projects[0].DefaultRepositoryID = uriOtherProject
	check(defaultFile, vernieruri.ResourceNotFound)
	scope.Projects[0].DefaultRepositoryID = uriOtherRepo
	resolved, err := ResolveVernierURI(defaultFile, scope)
	if err != nil || resolved.Ref.RepositoryID != uriOtherRepo {
		t.Fatalf("updated default: %+v, %v", resolved, err)
	}
	check(uriTestBase+"repos/"+uriTestRepo+"/files/docs/a.md", nil)
	scope.Projects[1].Aliases = []string{"team/demo"}
	check("vernier://self/team/demo/-/files/docs/a.md", vernieruri.AmbiguousReference)
	scope.Projects[0].Repositories[1].LegacyKeys = []string{"demo"}
	check("viking://resources/git/demo/docs/a.md", vernieruri.AmbiguousReference)
	scope.Projects[0].Repositories[1].Aliases = []string{"demo"}
	check("vernier://self/this/-/repos/demo/files/docs/a.md", vernieruri.AmbiguousReference)
}

func TestVernierURIResolverDocumentRead(t *testing.T) {
	repo, dir := initUniversalCacheTestRepo(t)
	commit := func(title string) string {
		t.Helper()
		commitRepoFiles(t, dir, map[string]string{"docs/a space.md": "# " + title + "\n"}, title)
		sha, err := repo.Head(t.Context(), repo.Branch)
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	first, tip := commit("First"), commit("Tip")
	ctx := WithVernierURIContext(t.Context(), uriTestScope())
	checkSecrets := func(context.Context, ...string) error { return nil }

	for _, test := range []struct {
		link, wantSHA, wantTitle string
	}{
		{"vernier://self/this/-/files/docs/a%20space.md?at=" + first, first, "First"},
		{"vernier://self/this/-/files/docs/a%20space.md?ref=refs/heads/main", tip, "Tip"},
		{"viking://resources/git/demo/docs/a space.md", tip, "Tip"},
	} {
		doc, err := ReadDocument(ctx, repo, "docs/a space.md", test.link, checkSecrets)
		if err != nil || doc.SHA != test.wantSHA || doc.Title != test.wantTitle || !strings.HasPrefix(doc.URI, uriTestBase) {
			t.Fatalf("document for %q: %+v, %v", test.link, doc, err)
		}
	}
	for link, want := range map[string]error{
		"vernier://self/this/-/files/docs/a%20space.md?at=" + strings.Repeat("a", len(first)): vernieruri.RevisionUnavailable,
		"vernier://self/this/-/files/docs/a%20space.md?ref=refs/heads/foreign":                vernieruri.RevisionUnavailable,
		"vernier://self/this/-/repos/other/files/docs/a%20space.md":                           vernieruri.ResourceNotFound,
		"vernier://self/this/-/files/docs/a%20space.md ":                                      vernieruri.InvalidURI,
	} {
		if doc, err := ReadDocument(ctx, repo, "", link, checkSecrets); !errors.Is(err, want) || doc.Body != "" {
			t.Fatalf("document for %q: %+v, %v, want %v", link, doc, err, want)
		}
	}
}

func TestVernierURIResolverRAGRead(t *testing.T) {
	ctx := WithVernierURIContext(t.Context(), uriTestScope())
	request := func(h *RAGHandler, uri string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/rag/read?uri="+url.QueryEscape(uri), nil)
		h.Read(w, r.WithContext(ctx))
		return w
	}
	// A handler with no service proves these requests terminate before lookup.
	for uri, code := range map[string]string{
		"vernier://unregistered.example.org/this/-/knowledge/sources/manuals/a.md": "instance_unknown",
		"vernier://self/team/other/-/knowledge/sources/manuals/a.md":               "resource_not_found",
	} {
		w := request(&RAGHandler{}, uri)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), code) {
			t.Fatalf("request for %q: %d %s", uri, w.Code, w.Body)
		}
	}

	pool := openIngestDatabase(t)
	q := dbgen.New(pool)
	if _, err := q.RagUpsertSource(t.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: "Manuals", Title: "Manuals", RootPath: t.TempDir(), Authority: 2, Trust: "untrusted", IncludeGlobs: []byte("[]"),
	}); err != nil {
		t.Fatal(err)
	}
	addRAGSourceDocument(t, q, "Manuals", "docs/a space.md", "Manual", "# Introduction\n\nRead this.\n\n# Other\n\nHide this.", 0)
	h := &RAGHandler{Service: NewRAGService(pool)}
	for _, link := range []string{
		"vernier://self/this/-/knowledge/sources/manuals/docs/a%20space.md#introduction",
		"rag://handbook/docs/a space.md#introduction",
		"rag://handbook/docs/a%20space.md#introduction",
	} {
		w := request(h, link)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Read this.") || strings.Contains(w.Body.String(), "Hide this.") {
			t.Fatalf("request for %q: %d %s", link, w.Code, w.Body)
		}
	}
}

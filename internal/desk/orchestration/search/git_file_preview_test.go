package search_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
)

func getGitFilePreview(t *testing.T, h http.Handler, query string, operator bool, want int) knowledge.GitFilePreview {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/git/file?"+query, nil)
	req.Header.Set("X-VRN-Desk", "1")
	if operator {
		attachOperatorSession(req, h, testHost)
	} else {
		req.Header.Set("X-VRN-Actor", "agent")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("GET git/file?%s: HTTP %d, want %d", query, rec.Code, want)
	}
	var result knowledge.GitFilePreview
	if want == http.StatusOK {
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("preview must not be cached")
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
	} else if strings.Contains(rec.Body.String(), `"text":`) {
		t.Fatal("error returned file content")
	}
	return result
}

func TestGitFilePreviewCommittedText(t *testing.T) {
	dir := initTestGitRepo(t)
	main := runDeskTestGit(t, dir, "rev-parse", "HEAD")
	runDeskTestGit(t, dir, "switch", "-c", "feature")
	const path = "docs/имя [1].md"
	writeAndCommit(t, dir, map[string]string{
		"README.md":     "Feature\n",
		path:            "Пример\n",
		"docs/имя 1.md": "other",
		"config.txt":    "token=" + testSyntheticGitHubPAT() + "\n",
		"empty.txt":     "",
		"limit.txt":     strings.Repeat("a", 256<<10),
	}, "feature")
	head := runDeskTestGit(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("uncommitted"), 0600); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)
	read := func(query string) knowledge.GitFilePreview {
		return getGitFilePreview(t, h, query, true, http.StatusOK)
	}
	if got := read("path=README.md"); got != (knowledge.GitFilePreview{Path: "README.md", Head: main, Text: "hello\n"}) {
		t.Errorf("target branch: %+v", got)
	}
	branchesFor(app).SetBranchMirror("main", "feature")
	if got := read("path=README.md&repo=" + url.QueryEscape(repo.Key)); got != (knowledge.GitFilePreview{Path: "README.md", Head: head, Text: "Feature\n"}) {
		t.Errorf("active branch: %+v", got)
	}
	if got := read("path=README.md&head=" + main); got.Head != main || got.Text != "hello\n" {
		t.Errorf("pinned commit: %+v", got)
	}
	if got := read("path=" + url.QueryEscape(path) + "&head=" + head); got.Path != path || got.Text != "Пример\n" {
		t.Errorf("literal path: %+v", got)
	}
	if got := read("path=config.txt"); strings.Contains(got.Text, testSyntheticGitHubPAT()) || !strings.Contains(got.Text, "[REDACTED:") {
		t.Fatal("secret not redacted")
	}
	if got := read("path=limit.txt"); len(got.Text) != 256<<10 {
		t.Fatal("file at size limit was truncated")
	}
	if got := read("path=empty.txt"); got.Text != "" || got.Head != head {
		t.Fatal("empty file missing")
	}
}

func TestGitFilePreviewRejectsInvalidRequests(t *testing.T) {
	dir := initTestGitRepo(t)
	if err := os.Symlink("README.md", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	writeAndCommit(t, dir, map[string]string{
		"binary":   "text\x00tail",
		"invalid":  "\xff",
		"large":    strings.Repeat("a", (256<<10)+1),
		"sub/path": "nested",
	}, "unsupported files")
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo, "other": repo}}
	h := app.Handler(testHost)
	getGitFilePreview(t, h, "path=README.md", false, http.StatusForbidden)
	for _, role := range []PrincipalRole{RoleAgent, RoleConnector, RoleUnknown} {
		if allowed, matched := defaultRouteRegistry.Authorize(role, http.MethodGet, "/api/git/file"); !matched || allowed {
			t.Errorf("missing operator ACL for %s", role)
		}
	}
	for _, path := range []string{
		"", ".", "..", "/etc/passwd", "sub/../README.md", "sub//path", "./README.md",
		"sub/", `..\README.md`, ".git/config", "C:/secret", "README.md\x00",
	} {
		getGitFilePreview(t, h, "path="+url.QueryEscape(path), true, http.StatusBadRequest)
	}
	for _, query := range []string{"head=main", "head=123abc", "head=HEAD~1", "path=second", "head=&head=another", "head=%zz"} {
		getGitFilePreview(t, h, "path=README.md&"+query, true, http.StatusBadRequest)
	}
	tree := runDeskTestGit(t, dir, "rev-parse", "HEAD^{tree}")
	for _, query := range []string{
		"path=missing", "path=sub", "path=README.md&repo=other",
		"path=README.md&head=" + tree, "path=README.md&head=" + strings.Repeat("0", 40),
	} {
		getGitFilePreview(t, h, query, true, http.StatusNotFound)
	}
	for _, path := range []string{"binary", "invalid", "large", "link"} {
		getGitFilePreview(t, h, "path="+path, true, http.StatusUnprocessableEntity)
	}
	branchesFor(app).SetBranchMirror("main", "missing")
	getGitFilePreview(t, h, "path=README.md", true, http.StatusServiceUnavailable)
}

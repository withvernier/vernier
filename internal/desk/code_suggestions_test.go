package desk

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func TestUniversalSearchRecentCodeFiles(t *testing.T) {
	dir := initTestGitRepo(t)
	writeAndCommit(t, dir, map[string]string{
		"src/older.go": "package older", "src/removed.go": "package removed", "repeat.go": "package first",
	}, "first")
	runGitAt(t, dir, "rm", "src/removed.go")
	if err := os.Symlink("repeat.go", filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	writeAndCommit(t, dir, map[string]string{
		"repeat.go": "package second", "src/тест 1.ts": "const a = 1",
		"docs/readme.md": "# text", "dist/bundle.js": "minified", "vendor/lib.go": "package vendor",
		"binary.go": "a\x00b", "big.ts": strings.Repeat("x", maxGitFilePreviewBytes+1),
		"bad\u202ego.ts": "const b = 1", "invalid.ts": "\xff", "web/src/api/generated/test.ts": "generated",
	}, "modify and delete")
	runGitAt(t, dir, "checkout", "-b", "feature")
	writeAndCommit(t, dir, map[string]string{"new.swift": "struct New {}"}, "on active branch")
	runGitAt(t, dir, "checkout", "main")
	writeAndCommit(t, dir, map[string]string{"other.go": "package other"}, "only main")
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}, activeBranchName: "feature"}
	h := app.Handler(testHost)
	code, resp := postUniversalSearch(t, h, `{"scope":"code","query":"  "}`)
	var paths []string
	for _, hit := range resp.Hits {
		paths = append(paths, hit.Path)
		if hit.Kind != "code" || hit.TargetKind != "code" || hit.TargetID != hit.Path || hit.Snippet != "" {
			t.Fatalf("unexpected suggestion %+v", hit)
		}
	}
	if code != http.StatusOK || resp.Status != rag.StatusOK || resp.Total != 4 ||
		!slices.Equal(paths, []string{"new.swift", "repeat.go", "src/тест 1.ts", "src/older.go"}) {
		t.Fatalf("unexpected recent files: HTTP %d %+v", code, resp)
	}
	code, resp = postUniversalSearch(t, h, `{"scope":"code","limit":1}`)
	if code != http.StatusOK || resp.Total != 4 || len(resp.Hits) != 1 || resp.Hits[0].Path != "new.swift" {
		t.Fatalf("unexpected limited suggestions: HTTP %d %+v", code, resp)
	}
	code, resp = postUniversalSearch(t, h, `{"scope":"code","preferred_paths":["../outside.go","other.go","not-created.ts","src/older.go","src/older.go","big.ts","vendor/lib.go"]}`)
	if code != http.StatusOK || len(resp.Hits) != 4 || resp.Hits[0].Path != "src/older.go" || resp.Hits[1].Path != "new.swift" {
		t.Fatalf("expected only valid paths on the active branch, preferred first: HTTP %d %+v", code, resp)
	}
}

func TestUniversalSearchCodeScope(t *testing.T) {
	dir := initTestGitRepo(t)
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)
	code, resp := postUniversalSearch(t, h, `{"scope":"code"}`)
	if code != http.StatusOK || resp.Status != rag.StatusNoMatches || resp.Hits == nil || len(resp.Hits) != 0 {
		t.Fatalf("empty code history: HTTP %d %+v", code, resp)
	}
	writeAndCommit(t, dir, map[string]string{
		"docs/needle.md": "# needle", "src/runtime.go": "package demo\nfunc needle() {}",
	}, "code and docs")
	for _, query := range []string{"runtime.go", "needle"} {
		code, resp := postUniversalSearch(t, h, `{"scope":"code","query":"`+query+`","limit":1}`)
		if code != http.StatusOK || len(resp.Hits) != 1 || resp.Hits[0].Path != "src/runtime.go" ||
			(query == "needle" && resp.Hits[0].Line != 2) {
			t.Fatalf("code search %q: HTTP %d %+v", query, code, resp)
		}
	}
	for _, body := range []string{`{"scope":"other","query":"needle"}`, `{"scope":"code","query":"` + testSyntheticGitHubPAT() + `"}`} {
		if code, resp := postUniversalSearch(t, h, body); code != http.StatusBadRequest || resp.Status != rag.StatusBadQuery {
			t.Fatalf("expected bad query, HTTP %d %+v", code, resp)
		}
	}
}

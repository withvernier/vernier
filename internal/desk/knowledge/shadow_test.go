package knowledge

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
)

func TestCacheScopesByProjectBranchCommitAndShadow(t *testing.T) {
	var cache Cache
	repo := gitcheck.Repository{Key: "one", Path: t.TempDir(), Branch: "main"}
	read := func(sha string, want int64) {
		t.Helper()
		snapshot, err := cache.GetOrLoad(t.Context(), repo, sha, func(context.Context) (KnowledgeResponse, error) {
			return KnowledgeResponse{SHA: sha, Branch: repo.Branch}, nil
		})
		if err != nil || snapshot.SHA != sha || snapshot.Branch != repo.Branch || cache.BuildCount() != want {
			t.Fatalf("want %s at %s after %d loads, got %s at %s after %d: %v", repo.Branch, sha, want, snapshot.Branch, snapshot.SHA, cache.BuildCount(), err)
		}
	}
	read("a", 1)
	read("a", 1)
	repo.Branch = "topic"
	read("a", 2)
	repo.Key = "two"
	read("a", 3)
	repo.Path = t.TempDir()
	read("a", 4)
	read("b", 5)
	if err := os.Mkdir(filepath.Join(repo.Path, "openspec"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(repo.Path, "openspec", "architecture.yaml")
	if err := os.WriteFile(manifest, []byte("system: local"), 0600); err != nil {
		t.Fatal(err)
	}
	read("b", 6)
	read("b", 6)
	if err := os.WriteFile(manifest, []byte("system: changed"), 0600); err != nil {
		t.Fatal(err)
	}
	read("b", 7)
}

func TestShadowRejectsLinkedRootsAndOversizedFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "architecture.yaml"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "openspec")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	files, _, err := loadShadowKnowledgeDocuments(root)
	if err != nil || len(files) != 0 || shadowKnowledgeFingerprint(root) != "" {
		t.Fatalf("symlinked ancestor affected the catalog: %d files, %v", len(files), err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "architecture.yaml")
	if err := os.WriteFile(manifest, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(manifest, shadowKnowledgeMaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	files, _, err = loadShadowKnowledgeDocuments(root)
	if !errors.Is(err, errShadowKnowledgeLimit) || len(files) != 0 {
		t.Fatalf("oversized shadow file yielded %d documents, %v", len(files), err)
	}
}

func TestDocumentPathBindsURIToSelectedRepo(t *testing.T) {
	for _, uri := range []string{
		"viking://resources/git/current/docs/guide.md",
		"vernier://resources/git/current/docs/guide.md",
		"viking://resources/local/docs/guide.md",
		"vernier://resources/local/docs/guide.md",
	} {
		path, err := resolveKnowledgeDocRequestPath("docs/guide.md", uri, "current")
		if err != nil || path != "docs/guide.md" {
			t.Fatalf("uri %q resolved %q, %v", uri, path, err)
		}
	}
	if got := knowledgeDocCanonicalURI("current", "docs/guide.md"); got != "vernier://resources/git/current/docs/guide.md" {
		t.Fatalf("canonical git URI = %q", got)
	}
	if got := knowledgeDocCanonicalURI("", "docs/guide.md"); got != "vernier://resources/local/docs/guide.md" {
		t.Fatalf("canonical local URI = %q", got)
	}
	for _, tc := range []struct {
		path, uri string
		status    int
	}{
		{"docs/guide.md", "viking://resources/git/other/docs/guide.md", http.StatusForbidden},
		{"docs/guide.md", "vernier://resources/git/other/docs/guide.md", http.StatusForbidden},
		{"docs/guide.md", "vernier://resources/private/docs/guide.md", http.StatusForbidden},
		{"docs/guide.md", "viking://resources/local/docs/other.md", http.StatusBadRequest},
		{"docs/guide.md", "vernier://resources/local/docs/other.md", http.StatusBadRequest},
		{"docs/../README.md", "", http.StatusBadRequest},
		{"openspec/changes/archive/hidden/tasks.md", "", http.StatusBadRequest},
		{"docs/.private/guide.md", "", http.StatusBadRequest},
	} {
		path, err := resolveKnowledgeDocRequestPath(tc.path, tc.uri, "current")
		var status huma.StatusError
		if path != "" || !errors.As(err, &status) || status.GetStatus() != tc.status {
			t.Fatalf("path %q and URI %q resolved to %q with %v", tc.path, tc.uri, path, err)
		}
	}
}

func TestShadowFilesAndFingerprintIgnoreLinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	write := func(dir, name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const spec = "openspec/specs/core/spec.md"
	const tasks = "openspec/changes/active/tasks.md"
	local := write(root, spec, "v1")
	write(root, tasks, "- [ ] ready")
	initial := shadowKnowledgeFingerprint(root)
	if initial == "" {
		t.Fatal("missing shadow fingerprint")
	}

	// Neither external files nor linked subdirectories can supply documents
	// or invalidate the cache for the actual local documents.
	target := write(outside, "spec.md", "external")
	for name, source := range map[string]string{
		"docs/adr/ADR-9999-link.md":           target,
		"openspec/specs/linked":               outside,
		"openspec/changes/active/proposal.md": target,
	} {
		link := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(source, link); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "openspec/changes/archive/tasks.md", "archived")
	docs, meta, err := loadShadowKnowledgeDocuments(root)
	if err != nil || len(docs) != 1 || docs[spec] != "v1" || meta[spec].ShortSHA != "shadow" {
		t.Fatalf("unexpected local documents: %v, %v, %v", docs, meta, err)
	}
	lists, err := loadShadowChecklistDocuments(root)
	if err != nil || len(lists) != 1 || lists[tasks] != "- [ ] ready" {
		t.Fatalf("unexpected local checklists: %v, %v", lists, err)
	}
	if shadowKnowledgeFingerprint(root) != initial {
		t.Fatal("linked or archived files changed the fingerprint")
	}

	// An edit may preserve file size. Advance mtime explicitly, without sleeps.
	write(root, spec, "v2")
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(local, future, future); err != nil {
		t.Fatal(err)
	}
	edited := shadowKnowledgeFingerprint(root)
	if edited == initial {
		t.Fatal("same-size local edit did not change the fingerprint")
	}
	write(root, tasks, "- [x] ready now")
	if shadowKnowledgeFingerprint(root) == edited {
		t.Fatal("active checklist edit did not change the fingerprint")
	}
}

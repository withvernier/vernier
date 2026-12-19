package knowledge_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
)

const indexScope = "viking://resources/git/demo/"

func indexGit(t *testing.T, repo gitcheck.Repository, args ...string) {
	t.Helper()
	config := []string{"-C", repo.Path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}
	cmd := exec.CommandContext(t.Context(), "git", append(config, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func indexRepo(t *testing.T) gitcheck.Repository {
	t.Helper()
	repo := gitcheck.Repository{Key: "demo", Branch: "main", Path: t.TempDir()}
	indexGit(t, repo, "init", "-b", repo.Branch, "--template=")
	return repo
}

func commitIndexDocs(t *testing.T, repo gitcheck.Repository, files map[string]string) string {
	t.Helper()
	for path, body := range files {
		name := filepath.Join(repo.Path, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	indexGit(t, repo, "add", "-A")
	indexGit(t, repo, "commit", "-m", "documents")
	sha, err := repo.Head(t.Context(), repo.Branch)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestIndexDocumentsShareContentPolicy(t *testing.T) {
	repo := indexRepo(t)
	sha := commitIndexDocs(t, repo, map[string]string{
		"README.md":                             "# Начало\nОписание проекта",
		"docs/example.yaml":                     "name: test",
		"openspec/changes/active/tasks.md":      "# Работа\nТекущая задача",
		"openspec/changes/archive/old/tasks.md": "archived",
		"docs/.hidden/a.md":                     "hidden",
		"docs/other.txt":                        "ignored",
		"docs/invalid.md":                       "\xff",
		"docs/binary.md":                        "foo\x00bar",
		"docs/oversized.md":                     strings.Repeat("x", knowledge.MaxLocalSearchDocBytes+1),
	})
	var c knowledge.Cache
	idx, issues, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok || idx.Len() != 3 || len(issues) != 1 || issues[0].Code != "local_index_skipped_docs" || !strings.Contains(issues[0].Message, "3 ") {
		t.Fatalf("BM25: ok=%v docs=%d issues=%+v", ok, idx.Len(), issues)
	}
	commitIndexDocs(t, repo, map[string]string{"README.md": "updated"})
	chunks, warnings, err := knowledge.BuildHybridChunks(t.Context(), repo, sha, indexScope)
	if err != nil || len(warnings) != 1 || warnings[0] != issues[0] {
		t.Fatalf("hybrid issues=%+v err=%v", warnings, err)
	}
	seen := map[string]bool{}
	for _, chunk := range chunks {
		doc, found := idx.Get(chunk.Path)
		if !found || chunk.URI != indexScope+chunk.Path || doc.URI != chunk.URI ||
			doc.Version != sha || chunk.Version != sha || !strings.Contains(doc.Body, chunk.Body) {
			t.Fatalf("mismatched chunk %q at %s", chunk.Path, chunk.Version)
		}
		seen[chunk.Path] = true
	}
	for _, path := range []string{"README.md", "docs/example.yaml", "openspec/changes/active/tasks.md"} {
		if !seen[path] {
			t.Errorf("missing %s", path)
		}
	}
}

func TestIndexFallbackAndUnreadableCatalog(t *testing.T) {
	repo := indexRepo(t)
	// A tracked link makes the expanded tree unreadable for Git document reads.
	if err := os.Mkdir(filepath.Join(repo.Path, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../README.md", filepath.Join(repo.Path, "docs", "linked.md")); err != nil {
		t.Fatal(err)
	}
	sha := commitIndexDocs(t, repo, map[string]string{
		"README.md":                   "not part of fallback",
		"openspec/specs/desk/spec.md": "# Desk\nСценарии",
	})
	var c knowledge.Cache
	idx, issues, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok || idx.Len() != 1 || len(issues) != 1 || issues[0].Code != "local_index_partial" {
		t.Fatalf("BM25 fallback: ok=%v docs=%d issues=%+v", ok, idx.Len(), issues)
	}
	chunks, warnings, err := knowledge.BuildHybridChunks(t.Context(), repo, sha, indexScope)
	if err != nil || len(chunks) != 1 || chunks[0].Path != "openspec/specs/desk/spec.md" ||
		len(warnings) != 1 || warnings[0].Code != issues[0].Code || warnings[0].Message == issues[0].Message {
		t.Fatalf("hybrid fallback: chunks=%+v issues=%+v err=%v", chunks, warnings, err)
	}
	if err := os.Symlink("../README.md", filepath.Join(repo.Path, "openspec", "architecture.yaml")); err != nil {
		t.Fatal(err)
	}
	bad := commitIndexDocs(t, repo, nil)
	if idx, _, ok := c.BM25(t.Context(), repo, indexScope); ok || idx != nil {
		t.Fatal("BM25 reused stale snapshot")
	}
	if chunks, _, err := knowledge.BuildHybridChunks(t.Context(), repo, bad, indexScope); err == nil || len(chunks) > 0 {
		t.Fatal("unreadable base catalog must fail")
	}
}

package gitcheck_test

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func initDocsTestRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Tester",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main", "--template=")
	return dir, runGit
}

func TestDocumentsExceeds512FilesAndRespectsCustomLimit(t *testing.T) {
	t.Parallel()
	dir, runGit := initDocsTestRepo(t)
	docsDir := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const fileCount = 560
	for i := range fileCount {
		name := filepath.Join(docsDir, fmt.Sprintf("doc-%04d.md", i))
		if err := os.WriteFile(name, []byte(fmt.Sprintf("# Doc %d\nBody %d\n", i, i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "--", "docs")
	runGit("commit", "-m", "add 560 docs")
	head := runGit("rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}

	got, err := repo.Documents(t.Context(), head, func(p string) bool {
		return strings.HasSuffix(p, ".md")
	}, "docs")
	if err != nil {
		t.Fatalf("Documents failed for %d files: %v", fileCount, err)
	}
	if len(got) != fileCount {
		t.Fatalf("got %d documents, want %d", len(got), fileCount)
	}

	// Explicit custom file-count cap rejects cleanly.
	if _, err := repo.DocumentsWithLimit(t.Context(), head, 50, 1<<20, func(string) bool { return true }, "docs"); err == nil {
		t.Fatal("expected DocumentsWithLimit to fail when exceeding maxFiles")
	}
	// Explicit custom byte cap rejects cleanly.
	if _, err := repo.DocumentsWithLimit(t.Context(), head, 1000, 100, func(string) bool { return true }, "docs"); err == nil {
		t.Fatal("expected DocumentsWithLimit to fail when exceeding maxBytes")
	}
}

func TestFileLastModifiedReturnsPerFileCommitMetadata(t *testing.T) {
	t.Parallel()
	dir, runGit := initDocsTestRepo(t)
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("docs/adr/ADR-0001-first.md", "# ADR-0001\n")
	write("openspec/specs/alpha/spec.md", "# alpha\n")
	runGit("add", "--", ".")
	runGit("commit", "-m", "commit 1")
	sha1 := runGit("rev-parse", "HEAD")

	write("openspec/specs/alpha/spec.md", "# alpha updated\n")
	runGit("add", "--", "openspec/specs/alpha/spec.md")
	runGit("commit", "-m", "commit 2")
	sha2 := runGit("rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := repo.FileLastModified(t.Context(), sha2, "docs/adr", "openspec/specs")
	if err != nil {
		t.Fatalf("FileLastModified failed: %v", err)
	}

	adrMeta, ok := meta["docs/adr/ADR-0001-first.md"]
	if !ok {
		t.Fatalf("missing metadata for ADR-0001: %+v", meta)
	}
	specMeta, ok := meta["openspec/specs/alpha/spec.md"]
	if !ok {
		t.Fatalf("missing metadata for alpha spec: %+v", meta)
	}
	if adrMeta.SHA != sha1 || adrMeta.ShortSHA != sha1[:7] {
		t.Fatalf("ADR-0001 meta = %+v, want SHA %s", adrMeta, sha1)
	}
	if specMeta.SHA != sha2 || specMeta.ShortSHA != sha2[:7] {
		t.Fatalf("alpha spec meta = %+v, want SHA %s", specMeta, sha2)
	}
	if _, err := time.Parse(time.RFC3339, adrMeta.UpdatedAt); err != nil {
		t.Fatalf("invalid RFC3339 UpdatedAt %q: %v", adrMeta.UpdatedAt, err)
	}
	if _, err := time.Parse(time.RFC3339, specMeta.UpdatedAt); err != nil {
		t.Fatalf("invalid RFC3339 UpdatedAt %q: %v", specMeta.UpdatedAt, err)
	}
}

func TestSourceTreeFSReadsCommittedSnapshotAndExcludesIgnoredPaths(t *testing.T) {
	t.Parallel()
	dir, runGit := initDocsTestRepo(t)
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const ctxIgnore = "internal/generated/\n"
	write(".ctxignore", ctxIgnore)
	write("go.mod", "module example.com/tree\n\ngo 1.26\n")
	write("internal/a/a.go", "package a\n")
	write("internal/a/a_test.go", "package a\n")
	write("internal/a/tables.sql", "CREATE TABLE t(id int);\n")
	write("web/tsconfig.json", `{"compilerOptions":{"paths":{"@/*":["src/*"]}}}`)
	write("web/src/app.tsx", "export const App = () => null;\n")
	write("web/src/app.test.tsx", "test('x', () => {});\n")
	write("web/node_modules/pkg/index.ts", "export const ignored = 1;\n")
	write("vendor/mod/v.go", "package mod\n")
	write("web/dist/bundle.ts", "export const dist = 1;\n")
	write("internal/desk/ui/app.js", "console.log('ui');\n")
	if err := os.Symlink("a.go", filepath.Join(dir, "internal/a/link.go")); err != nil {
		t.Fatal(err)
	}

	runGit("add", "--", ".")
	runGit("commit", "-m", "commit 1")
	sha := runGit("rev-parse", "HEAD")

	// Dirty working tree MUST NOT leak into SourceTreeFS(ctx, sha).
	write(".ctxignore", "internal/dirty/\n")
	write("internal/a/a.go", "package a\n// dirty working tree\n")
	write("internal/dirty/dirty.go", "package dirty\n")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	treeFS, err := repo.SourceTreeFS(t.Context(), sha)
	if err != nil {
		t.Fatalf("SourceTreeFS failed: %v", err)
	}

	gotCtxIgnore, err := fs.ReadFile(treeFS, ".ctxignore")
	if err != nil || string(gotCtxIgnore) != ctxIgnore {
		t.Fatalf(".ctxignore = %q, err=%v; want %q", string(gotCtxIgnore), err, ctxIgnore)
	}
	gotGo, err := fs.ReadFile(treeFS, "internal/a/a.go")
	if err != nil || string(gotGo) != "package a\n" {
		t.Fatalf("internal/a/a.go = %q, err=%v; want committed snapshot", string(gotGo), err)
	}
	gotMod, err := fs.ReadFile(treeFS, "go.mod")
	if err != nil || !strings.Contains(string(gotMod), "example.com/tree") {
		t.Fatalf("go.mod = %q, err=%v", string(gotMod), err)
	}
	gotTSConfig, err := fs.ReadFile(treeFS, "web/tsconfig.json")
	if err != nil || !strings.Contains(string(gotTSConfig), "@/*") {
		t.Fatalf("web/tsconfig.json = %q, err=%v", string(gotTSConfig), err)
	}
	gotTSX, err := fs.ReadFile(treeFS, "web/src/app.tsx")
	if err != nil || !strings.Contains(string(gotTSX), "App") {
		t.Fatalf("web/src/app.tsx = %q, err=%v", string(gotTSX), err)
	}
	if _, err := fs.Stat(treeFS, "internal/a/tables.sql"); err != nil {
		t.Fatalf("expected tracked embed target internal/a/tables.sql to exist in SourceTreeFS: %v", err)
	}

	for _, excluded := range []string{
		"internal/a/a_test.go",
		"web/src/app.test.tsx",
		"web/node_modules/pkg/index.ts",
		"vendor/mod/v.go",
		"web/dist/bundle.ts",
		"internal/desk/ui/app.js",
		"internal/a/link.go",
		"internal/dirty/dirty.go",
	} {
		if _, err := fs.Stat(treeFS, excluded); err == nil {
			t.Fatalf("expected %q to be excluded from SourceTreeFS", excluded)
		}
	}
}

func TestSourceTreeFSReadsPolyglotSourcesAndExcludesBuildDirs(t *testing.T) {
	t.Parallel()
	dir, runGit := initDocsTestRepo(t)
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("build.gradle", "plugins { id 'java' }\n")
	write("pom.xml", "<project/>\n")
	write("service/src/main/java/ru/App.java", "package ru;\npublic class App {}\n")
	write("service/src/test/java/ru/AppTest.java", "package ru;\nclass AppTest {}\n")
	write("service/build/generated/Gen.java", "package ru;\nclass Gen {}\n")
	write("service/target/classes/Out.java", "package ru;\nclass Out {}\n")
	write(".gradle/cache/Item.java", "package ru;\nclass Item {}\n")
	write("macos/Sources/Shell.swift", "struct Shell {}\n")
	write("macos/Tests/ShellTests.swift", "class ShellTests {}\n")
	write("tools/check.py", "def run(): return 1\n")
	write("tools/test_check.py", "def test_run(): assert True\n")

	runGit("add", "--", ".")
	runGit("commit", "-m", "polyglot tree")
	sha := runGit("rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	treeFS, err := repo.SourceTreeFS(t.Context(), sha)
	if err != nil {
		t.Fatalf("SourceTreeFS failed: %v", err)
	}

	for rel, wantSubstr := range map[string]string{
		"build.gradle":                        "java",
		"pom.xml":                             "<project/>",
		"service/src/main/java/ru/App.java":   "class App",
		"macos/Sources/Shell.swift":           "struct Shell",
		"tools/check.py":                      "def run",
	} {
		data, err := fs.ReadFile(treeFS, rel)
		if err != nil || !strings.Contains(string(data), wantSubstr) {
			t.Fatalf("ReadFile(%q) = %q, err=%v; want substring %q", rel, string(data), err, wantSubstr)
		}
	}

	for _, excluded := range []string{
		"service/src/test/java/ru/AppTest.java",
		"service/build/generated/Gen.java",
		"service/target/classes/Out.java",
		".gradle/cache/Item.java",
		"macos/Tests/ShellTests.swift",
		"tools/test_check.py",
	} {
		if _, err := fs.Stat(treeFS, excluded); err == nil {
			t.Fatalf("expected %q to be excluded from SourceTreeFS", excluded)
		}
	}
}

func TestSourceTreeFSFollowsConfiguredProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configDir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "runtime.yaml")
	dir, git := initDocsTestRepo(t)
	content := "package tree\n" + strings.Repeat("// synthetic source\n", 100)
	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "a.go", "b.go")
	git("commit", "-m", "source fixture")
	sha := git("rev-parse", "HEAD")
	repo := gitcheck.Repository{Path: dir}
	for _, tc := range []struct {
		key, value string
	}{
		{"tree_max_files", "1"},
		{"tree_max_bytes", "1024"},
	} {
		config := fmt.Sprintf("integrations:\n  %s: %s\n", tc.key, tc.value)
		if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.SourceTreeFS(t.Context(), sha); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("expected diagnostic for %s, got %v", tc.key, err)
		}
	}
}

package gitcheck

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopeFingerprintsCreateEditDeleteAndBoundaries(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	write("src/a.go", "package src // v1")
	write("src/sub/b.go", "package sub // v1")
	write("README.md", "top secret body")
	write("outside/other.go", "outside scope")

	scope := []string{"src/", "README.md", "missing.txt", "absent/"}
	snap1, warnings, err := ScopeFingerprints(root, scope)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("snap1 err=%v warnings=%q", err, warnings)
	}
	wantA := fmt.Sprintf("%x", sha256.Sum256([]byte("package src // v1")))
	if len(snap1) != 3 || snap1["src/a.go"] != wantA {
		t.Fatalf("unexpected snap1: %v", snap1)
	}
	if _, leaked := snap1["outside/other.go"]; leaked {
		t.Fatalf("out-of-scope file included: %v", snap1)
	}
	for path, digest := range snap1 {
		if len(digest) != 64 || strings.Contains(digest, "secret") || strings.Contains(digest, "package") {
			t.Fatalf("unexpected digest for %s: %q", path, digest)
		}
	}

	// Same-length repeated edit to the same file, plus out-of-scope edit.
	write("src/a.go", "package src // v2")
	write("outside/other.go", "outside edited")
	snap2, warnings, err := ScopeFingerprints(root, scope)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("snap2 err=%v warnings=%q", err, warnings)
	}
	if got := DiffFingerprints(snap1, snap2); !slices.Equal(got, []string{"src/a.go"}) {
		t.Fatalf("edit1 diff=%q want [src/a.go]", got)
	}

	// Second edit to the same file without commit + newly created file.
	write("src/a.go", "package src // v3")
	write("missing.txt", "")
	snap3, warnings, err := ScopeFingerprints(root, scope)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("snap3 err=%v warnings=%q", err, warnings)
	}
	if got := DiffFingerprints(snap2, snap3); !slices.Equal(got, []string{"missing.txt", "src/a.go"}) {
		t.Fatalf("edit2 diff=%q want [missing.txt src/a.go]", got)
	}

	// Third read without edits produces an empty diff.
	snap4, warnings, err := ScopeFingerprints(root, scope)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("snap4 err=%v warnings=%q", err, warnings)
	}
	if got := DiffFingerprints(snap3, snap4); len(got) != 0 {
		t.Fatalf("unchanged diff=%q want empty", got)
	}

	// Delete file and verify deletion is detected cleanly.
	if err := os.Remove(filepath.Join(root, "missing.txt")); err != nil {
		t.Fatal(err)
	}
	snap5, warnings, err := ScopeFingerprints(root, scope)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("snap5 err=%v warnings=%q", err, warnings)
	}
	if got := DiffFingerprints(snap4, snap5); !slices.Equal(got, []string{"missing.txt"}) {
		t.Fatalf("delete diff=%q want [missing.txt]", got)
	}
}

func TestScopeFingerprintsRejectsSymlinksHardLinksAndNestedGit(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	// Root's own .git must not block fingerprinting valid scoped paths.
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"src", "src/nested/.git", "src/submod", "src/sub"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range map[string]string{
		"src/ok.go":          "ok",
		"src/nested/leak.go": "nested-repo-file",
		"src/submod/.git":    "gitdir: /tmp/elsewhere",
		"src/submod/leak.go": "submodule-file",
		"outside.txt":        "hardlink-source",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "src/escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("ok.go", filepath.Join(root, "src/internal_link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "src/escape_dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "outside.txt"), filepath.Join(root, "src/hardlink")); err != nil {
		t.Fatal(err)
	}

	// Also test exact file scope pointing to a directory ("src/sub") and symlink ancestor ("src/escape_dir/secret.txt").
	files, warnings, err := ScopeFingerprints(root, []string{"src/", "src/sub", "src/escape_dir/secret.txt", "src/nested/leak.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files["src/ok.go"] == "" {
		t.Fatalf("expected only src/ok.go, got %v (warnings: %q)", files, warnings)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"src/escape", "src/internal_link", "src/escape_dir", "src/hardlink", "src/nested", "src/submod", "src/sub"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning for %q in:\n%s", want, joined)
		}
	}
}

func TestScopeFingerprintsErrorsAndEmptyScope(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files, warnings, err := ScopeFingerprints(root, nil)
	if err != nil || len(files) != 0 || len(warnings) != 0 {
		t.Fatalf("empty scope: files=%v warnings=%v err=%v", files, warnings, err)
	}
	if _, _, err := ScopeFingerprints("relative/path", []string{"a.go"}); err == nil {
		t.Fatal("accepted relative root")
	}
	if _, _, err := ScopeFingerprints(root, []string{"../escape"}); err == nil {
		t.Fatal("accepted invalid scope path")
	}
	if _, _, err := ScopeFingerprints(root, []string{".git/config"}); err == nil {
		t.Fatal("accepted .git scope path")
	}
	symlinkRoot := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, symlinkRoot); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ScopeFingerprints(symlinkRoot, []string{"a.go"}); err == nil {
		t.Fatal("accepted symlink root")
	}
}

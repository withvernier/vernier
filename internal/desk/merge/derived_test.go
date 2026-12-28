package merge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDerivedValidationRejectsUnexpectedPathsAndLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "allowed.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDerivedWorkFile(dir, "allowed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "allowed.txt"), filepath.Join(dir, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDerivedWorkFile(dir, "linked.txt"); err == nil {
		t.Fatal("accepted symlink")
	}
	if !AnyPathMatchesScope([]string{"docs/a.md"}, []string{"docs/"}) || PathMatchesScopeList("outside/a", []string{"docs/"}) {
		t.Fatal("scope mismatch")
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureNoNestedGitDir(dir); err == nil {
		t.Fatal("accepted nested git")
	}
}

func TestDerivedTimeoutAndEnvironment(t *testing.T) {
	t.Parallel()
	env := cleanDerivedCommandEnv([]string{"PATH=/bin", "GIT_DIR=malicious", "SAFE=bad"})
	for _, item := range env {
		if strings.HasPrefix(item, "GIT_DIR=") {
			t.Fatalf("unexpected environment %q", item)
		}
	}
	start := time.Now()
	if err := RunDerivedWithTimeout(context.Background(), t.TempDir(), "sleep 5", 30*time.Millisecond); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout was not enforced: %v", err)
	}
}

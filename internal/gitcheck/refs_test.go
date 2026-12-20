package gitcheck_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func TestResolveRefsVerifiedAndUnverified(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main", "--template=")
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("docs/adr/ADR-0004-inbox-recovery.md", "# ADR-0004\n")
	writeFile("docs/adr/ADR-0005-versioned-contracts.md", "# ADR-0005\n")
	writeFile("internal/desk/http.go", "package desk\n")
	if err := os.Symlink("docs/adr/ADR-0004-inbox-recovery.md", filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "--", "docs/adr/ADR-0004-inbox-recovery.md", "docs/adr/ADR-0005-versioned-contracts.md", "internal/desk/http.go", "link.md")
	runGit(t, dir, "commit", "-m", "init: seed repo")
	head := runGit(t, dir, "rev-parse", "HEAD")

	// Add an uncommitted file and a file only on another branch; neither may verify against main.
	writeFile("docs/adr/ADR-0006-uncommitted.md", "# ADR-0006\n")
	runGit(t, dir, "switch", "-c", "feature")
	writeFile("internal/feature.go", "package internal\n")
	runGit(t, dir, "add", "--", "internal/feature.go")
	runGit(t, dir, "commit", "-m", "feat: branch only")
	runGit(t, dir, "switch", "main")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}

	scope := "viking://resources/git/demo-repo/"
	snap := repo.ResolveRefs(t.Context(), scope, []gitcheck.RefCandidate{
		{URI: scope + "docs/adr/ADR-0004-inbox-recovery.md", Title: "ADR-0004"},
		{URI: scope + "internal/desk/http.go", Title: "HTTP"},
		{URI: scope + "docs/adr/ADR-0005", Title: "ADR-0005"},
		{URI: scope + "docs/adr/ADR-9999-missing.md", Title: "Missing ADR"},
		{URI: scope + "internal/missing.go", Title: "Mentions ADR-0004"},
		{URI: scope + "docs/adr/ADR-0006-uncommitted.md", Title: "Uncommitted"},
		{URI: scope + "internal/feature.go", Title: "Feature branch"},
		{URI: scope + "link.md", Title: "Symlink"},
		{URI: scope + "../outside.md", Title: "Traversal"},
		{URI: scope + ".git/config", Title: "Git internals"},
		{URI: "viking://user/private/mail", Title: "Private"},
	})

	if snap.Status != gitcheck.RefStatusVerified || snap.Branch != "main" || snap.SHA != head {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	if len(snap.Refs) != 11 {
		t.Fatalf("unexpected refs count: %d", len(snap.Refs))
	}

	// 0: verified ADR by full path
	if r := snap.Refs[0]; !r.Verified || r.Status != gitcheck.RefStatusVerified || r.Path != "docs/adr/ADR-0004-inbox-recovery.md" || r.ADR != "ADR-0004" || r.Branch != "main" || r.SHA != head {
		t.Fatalf("ref 0: %+v", r)
	}
	// 1: verified ordinary file
	if r := snap.Refs[1]; !r.Verified || r.Status != gitcheck.RefStatusVerified || r.Path != "internal/desk/http.go" || r.ADR != "" || r.SHA != head {
		t.Fatalf("ref 1: %+v", r)
	}
	// 2: verified ADR by short locator
	if r := snap.Refs[2]; !r.Verified || r.Status != gitcheck.RefStatusVerified || r.Path != "docs/adr/ADR-0005-versioned-contracts.md" || r.ADR != "ADR-0005" {
		t.Fatalf("ref 2: %+v", r)
	}
	// 3..10: all MUST be unverified
	for i := 3; i < len(snap.Refs); i++ {
		r := snap.Refs[i]
		if r.Verified || r.Status != gitcheck.RefStatusUnverified || r.ADR != "" || r.Branch != "main" || r.SHA != head || r.Reason == "" {
			t.Fatalf("ref %d should be unverified: %+v", i, r)
		}
	}

	// Confirm read-only: main HEAD is untouched.
	if after := runGit(t, dir, "rev-parse", "refs/heads/main"); after != head {
		t.Fatalf("ResolveRefs modified main: %s != %s", after, head)
	}
}

func TestResolveRefsUnavailableBranch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main", "--template=")
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	snap := repo.ResolveRefs(t.Context(), "viking://resources/git/demo/", []gitcheck.RefCandidate{
		{URI: "viking://resources/git/demo/docs/adr/ADR-0004.md"},
	})
	if snap.Status != gitcheck.RefStatusUnavailable || snap.SHA != "" || snap.Branch != "main" || snap.Reason == "" {
		t.Fatalf("expected unavailable snapshot for unborn branch: %+v", snap)
	}
}

func TestResolveRefsDualAcceptVernierAndVikingSchemes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main", "--template=")
	full := filepath.Join(dir, "docs", "adr", "ADR-0004-inbox-recovery.md")
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("# ADR-0004\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "--", "docs/adr/ADR-0004-inbox-recovery.md")
	runGit(t, dir, "commit", "-m", "init: seed adr")
	head := runGit(t, dir, "rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}

	vernierScope := "vernier://resources/git/demo-repo/"
	snap := repo.ResolveRefs(t.Context(), vernierScope, []gitcheck.RefCandidate{
		{URI: "vernier://resources/git/demo-repo/docs/adr/ADR-0004-inbox-recovery.md", Title: "ADR-0004"},
		{URI: "vernier://resources/local/docs/adr/ADR-0004-inbox-recovery.md", Title: "ADR-0004 local"},
		{URI: "viking://resources/git/demo-repo/docs/adr/ADR-0004-inbox-recovery.md", Title: "ADR-0004 legacy git"},
		{URI: "viking://resources/local/docs/adr/ADR-0004-inbox-recovery.md", Title: "ADR-0004 legacy local"},
		{URI: "vernier://user/private/mail", Title: "Private vernier"},
	})
	if snap.Status != gitcheck.RefStatusVerified || snap.SHA != head || len(snap.Refs) != 5 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	for i := range 4 {
		r := snap.Refs[i]
		if !r.Verified || r.Status != gitcheck.RefStatusVerified || r.Path != "docs/adr/ADR-0004-inbox-recovery.md" || r.ADR != "ADR-0004" {
			t.Fatalf("ref %d should be verified: %+v", i, r)
		}
	}
	if r := snap.Refs[4]; r.Verified || r.Status != gitcheck.RefStatusUnverified || r.Reason == "" {
		t.Fatalf("private vernier ref should be unverified: %+v", r)
	}
}

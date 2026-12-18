package gitcheck_test

import (
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func TestResolveRefsAmbiguousADR(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main", "--template=")
	if err := os.MkdirAll(filepath.Join(dir, "docs", "adr"), 0700); err != nil {
		t.Fatal(err)
	}
	const first = "docs/adr/ADR-0011-alpha.md"
	const second = "docs/adr/ADR-0011-beta.md"
	for _, file := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, dir, "add", "--", first, second)
	runGit(t, dir, "commit", "-m", "test: duplicate ADR numbers")
	head := runGit(t, dir, "rev-parse", "HEAD")
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	candidates := []gitcheck.RefCandidate{{Title: "ADR-0011"}, {URI: second}, {URI: "ADR-0011"}, {URI: first}, {URI: second}}
	snap := repo.ResolveRefs(t.Context(), "", candidates)
	if snap.SHA != head || snap.Status != gitcheck.RefStatusVerified || len(snap.Refs) != len(candidates) {
		t.Fatalf("snapshot: %+v", snap)
	}
	for i, ref := range snap.Refs {
		if ref.SHA != head || ref.URI != candidates[i].URI || ref.Branch != "main" {
			t.Fatalf("ref %d: %+v", i, ref)
		}
		switch i {
		case 0, 2:
			if ref.Verified || ref.Status != gitcheck.RefStatusUnverified || ref.ADR != "" || ref.Reason == "" {
				t.Fatalf("ambiguous %d: %+v", i, ref)
			}
		default:
			if !ref.Verified || ref.Status != gitcheck.RefStatusVerified || ref.Path != ref.URI || ref.ADR != "ADR-0011" {
				t.Fatalf("exact %d: %+v", i, ref)
			}
		}
	}
}

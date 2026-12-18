package gitcheck

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiffStatsCommittedTrees(t *testing.T) {
	r, _, git := mergeFixture(t)
	commit := func(text string) string {
		if err := os.WriteFile(filepath.Join(r.Path, "test file.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "test file.md")
		git("commit", "-m", "test: stats")
		return git("rev-parse", "HEAD")
	}
	base := commit("old\n")
	head := commit("new\nmore\n")
	binary := commit("a\x00b")
	s, err := r.DiffStats(t.Context(), base, head)
	if err != nil || s.Unknown || s.Lines != 3 || len(s.Paths) != 1 || s.Paths[0] != "test file.md" {
		t.Fatal(s, err)
	}
	if s, err = r.DiffStats(t.Context(), base, binary); err != nil || !s.Unknown {
		t.Fatal(s, err)
	}
	if _, err = r.DiffStats(t.Context(), "", head); err == nil {
		t.Fatal("missing base")
	}
}

func TestDiffStatsSeparateBuild(t *testing.T) {
	r, _, git := mergeFixture(t)
	base := git("rev-parse", "HEAD")
	files := map[string]string{
		"internal/desk/ui/app.js":    "js\x00",
		"internal/desk/ui/style.css": "css\n",
		"other/app.js":               "one\ntwo\n",
		"data.bin":                   "blob\x00",
	}
	for path, body := range files {
		name := filepath.Join(r.Path, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", path)
	}
	git("commit", "-m", "test: mixed")
	s, err := r.DiffStats(t.Context(), base, git("rev-parse", "HEAD"))
	if err != nil || !s.Unknown || len(s.Paths) != 4 || s.Added != 2 || s.Removed != 0 || s.Lines != 2 || s.MeasuredFiles != 1 ||
		len(s.BuiltPaths) != 2 || s.BuiltPaths[0] != "internal/desk/ui/app.js" || s.BuiltPaths[1] != "internal/desk/ui/style.css" ||
		len(s.UnmeasuredPaths) != 1 || s.UnmeasuredPaths[0] != "data.bin" {
		t.Fatal(s, err)
	}
	rev, err := r.DiffStats(t.Context(), git("rev-parse", "HEAD"), base)
	if err != nil || rev.Removed != 2 || rev.Added != 0 {
		t.Fatal(rev, err)
	}
}

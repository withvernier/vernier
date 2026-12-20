package freshness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInspectSourcesWithoutGit(t *testing.T) {
	dir := t.TempDir()
	if got := Inspect(t.Context(), dir, false); got != (Snapshot{External: true}) {
		t.Fatalf("external project: %+v", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd/vrn"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := Inspect(t.Context(), dir, false); got != (Snapshot{}) {
		t.Fatalf("empty source tree must remain unknown: %+v", got)
	}
}

func TestInspectSourcesMatchGit(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		s, err := runGit(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return s
	}
	git("init", "--template=", "-b", "main")
	included := []string{"cmd/vrn/main.go", "internal/a.go", "skills/vernier/SKILL.md", "skills/vernier/agents/openai.yaml",
		"internal/desk/sql/migrations/004.sql", "internal/openspec/usage_specs/start.md", "web/public/icons/ICON.SVG", "web/src/a.tsx", "go.sum"}
	excluded := []string{"internal/a_test.go", "cmd/vrn/testdata/b.go", "internal/.cache/gen.go", "web/src/a.spec.ts", "web/src/a.test.TSX", "web/src/app-test-fixtures.ts", "web/public/node_modules/ui.js", "web/src/__tests__/fake.js", "README.md"}
	// Newer test fixtures must not override the newest build input.
	for i, name := range slices.Concat(included, excluded) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
		when := time.Unix(1700000000+int64(i), 0).UTC()
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		got := Inspect(t.Context(), dir, false)
		if !got.Known || got.External || got.NewestFile != included[min(i, len(included)-1)] || i < len(included) && !got.NewestTime.Equal(when) {
			t.Fatalf("after %q: %+v", name, got)
		}
	}
	git("add", "--force", "--", ".")
	args := append([]string{"ls-files", "-z", "--"}, pathspecs()...)
	files := strings.Split(strings.TrimSuffix(git(args...), "\x00"), "\x00")
	slices.Sort(included)
	if !slices.Equal(files, included) {
		t.Fatalf("git selected %q, want %q", files, included)
	}
}

func TestInspectTracksDeskSQLSchema(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		s, err := runGit(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return s
	}
	git("init", "--template=", "-b", "main")
	schemaFiles := []string{
		"cmd/vrn/main.go",
		"internal/desk/sql/schema/schema.sql",
		"internal/desk/sql/schema/tables.sql",
		"internal/desk/sql/schema/extensions.sql",
	}
	for i, name := range schemaFiles {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("-- sql\n"), 0644); err != nil {
			t.Fatal(err)
		}
		when := time.Unix(1700001000+int64(i), 0).UTC()
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		got := Inspect(t.Context(), dir, false)
		if !got.Known || got.External || got.NewestFile != name || !got.NewestTime.Equal(when) {
			t.Fatalf("after %q: %+v", name, got)
		}
	}
	git("add", "--force", "--", ".")
	args := append([]string{"ls-files", "-z", "--"}, pathspecs()...)
	files := strings.Split(strings.TrimSuffix(git(args...), "\x00"), "\x00")
	slices.Sort(schemaFiles)
	if !slices.Equal(files, schemaFiles) {
		t.Fatalf("git selected %q, want %q", files, schemaFiles)
	}
}

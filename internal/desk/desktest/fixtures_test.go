package desktest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestFixtureInputsForNestedPackage(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{
		"go.mod", "internal/desk/sql/schema/schema.sql", "internal/gitcheck/git.go",
		"internal/desk/seed.go", "internal/desk/dbgen/ops.sql.go",
		"internal/desk/sql/migrations/extra/031_test.sql",
		"internal/desk/domain/nested/leaf_test.go",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	leaf := filepath.Join(root, "internal/desk/domain/nested")
	if err := trackFixtureInputs(leaf); err != nil {
		t.Fatal(err)
	}

	// A shallow scan of migrations alone would miss edits inside extra.
	extra := filepath.Join(root, "internal/desk/sql/migrations/extra")
	if err := os.Rename(extra, extra+".old"); err != nil {
		t.Fatal(err)
	}
	if err := trackFixtureInputs(leaf); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing extra migrations: got %v, want fs.ErrNotExist", err)
	}
}

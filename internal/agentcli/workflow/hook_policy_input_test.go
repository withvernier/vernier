package workflow

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestPrepareCheckWritePathsForBoundRootDotSlashAndSubdir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "wt")
	sub := filepath.Join(root, "web")

	got := PrepareCheckWritePathsForBoundRoot(sub, root, []string{
		"src/App.tsx",
		"./src/App.tsx",
		"././src/App.tsx",
		filepath.Join(root, "web", "src", "App.tsx"),
		root + "/./pkg/a.go",
	})
	want := []string{
		filepath.Join(root, "web", "src", "App.tsx"),
		filepath.Join(root, "web", "src", "App.tsx"),
		filepath.Join(root, "web", "src", "App.tsx"),
		filepath.Join(root, "web", "src", "App.tsx"),
		filepath.Join(root, "pkg", "a.go"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("PrepareCheckWritePathsForBoundRoot = %q, want %q", got, want)
	}

	// Preserve traversal and bare ./ so gitcheck.CheckWritePaths rejects them fail-closed.
	unsafe := PrepareCheckWritePathsForBoundRoot(sub, root, []string{
		"../outside.go",
		"./../outside.go",
		"./",
		"./.git/config",
	})
	wantUnsafe := []string{
		sub + string(filepath.Separator) + "../outside.go",
		sub + string(filepath.Separator) + "../outside.go",
		sub + string(filepath.Separator) + "./",
		filepath.Join(sub, ".git", "config"),
	}
	if !slices.Equal(unsafe, wantUnsafe) {
		t.Fatalf("PrepareCheckWritePathsForBoundRoot(unsafe) = %q, want %q", unsafe, wantUnsafe)
	}
}

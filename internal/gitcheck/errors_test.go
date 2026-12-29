package gitcheck

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSentinelWorktreeRootUnverifiedAndCauseWrapping(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing-root")
	regularFile := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(regularFile, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := CheckWritePaths("relative/root", []string{"a.txt"}, []string{"a.txt"}); !errors.Is(err, ErrWorktreeRootUnverified) {
		t.Fatalf("CheckWritePaths(relative) = %v, want ErrWorktreeRootUnverified", err)
	}
	if err := CheckWritePaths(regularFile, []string{"a.txt"}, []string{"a.txt"}); !errors.Is(err, ErrWorktreeRootUnverified) {
		t.Fatalf("CheckWritePaths(file) = %v, want ErrWorktreeRootUnverified", err)
	}
	err := CheckWritePaths(missing, []string{"a.txt"}, []string{"a.txt"})
	if !errors.Is(err, ErrWorktreeRootUnverified) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CheckWritePaths(missing) = %v, want ErrWorktreeRootUnverified wrapping os.ErrNotExist", err)
	}

	if _, _, err := ScopeFingerprints("relative/root", []string{"a.go"}); !errors.Is(err, ErrWorktreeRootUnverified) {
		t.Fatalf("ScopeFingerprints(relative) = %v, want ErrWorktreeRootUnverified", err)
	}
	if _, _, err := ScopeFingerprints(regularFile, []string{"a.go"}); !errors.Is(err, ErrWorktreeRootUnverified) {
		t.Fatalf("ScopeFingerprints(file) = %v, want ErrWorktreeRootUnverified", err)
	}
	_, _, err = ScopeFingerprints(missing, []string{"a.go"})
	if !errors.Is(err, ErrWorktreeRootUnverified) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ScopeFingerprints(missing) = %v, want ErrWorktreeRootUnverified wrapping os.ErrNotExist", err)
	}
}

func TestSentinelWorktreeRootOpenAndCauseWrapping(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	_, err := openWorktreeRegularFile(missing, "a.txt")
	if !errors.Is(err, ErrWorktreeRootOpen) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("openWorktreeRegularFile(missing) = %v, want ErrWorktreeRootOpen wrapping os.ErrNotExist", err)
	}

	if os.Geteuid() != 0 {
		locked := filepath.Join(t.TempDir(), "locked")
		if err := os.Mkdir(locked, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0700) })

		_, _, err := ScopeFingerprints(locked, []string{"a.go"})
		if !errors.Is(err, ErrWorktreeRootOpen) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("ScopeFingerprints(locked) = %v, want ErrWorktreeRootOpen wrapping os.ErrPermission", err)
		}
	}
}

func TestSentinelMissingWorktreePathAndNotGitRepo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	backend := NewGitSnapshotBackend()

	for _, empty := range []string{"", "   "} {
		if _, err := backend.HashFileBlob(ctx, empty, "a.txt"); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("HashFileBlob(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if _, err := backend.CaptureLiveCheckpoint(ctx, empty, 1); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("CaptureLiveCheckpoint(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if _, err := backend.DiffTrees(ctx, empty, "a", "b", 0, 0); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("DiffTrees(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if _, err := backend.DiffTreeFileBlobs(ctx, empty, "a", "b"); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("DiffTreeFileBlobs(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if err := backend.CleanupLiveSnapshotRef(ctx, empty, 1); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("CleanupLiveSnapshotRef(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if _, err := backend.ResolveLiveSnapshotTree(ctx, empty, 1); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("ResolveLiveSnapshotTree(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
		if _, err := backend.PruneLiveSnapshotRefs(ctx, empty, nil); !errors.Is(err, ErrMissingWorktreePath) {
			t.Fatalf("PruneLiveSnapshotRefs(%q) = %v, want ErrMissingWorktreePath", empty, err)
		}
	}

	nonGit := t.TempDir()
	_, err := backend.HashFileBlob(ctx, nonGit, "a.txt")
	var exitErr *exec.ExitError
	if !errors.Is(err, ErrNotGitRepo) || !errors.As(err, &exitErr) {
		t.Fatalf("HashFileBlob(nonGit) = %v, want ErrNotGitRepo wrapping *exec.ExitError", err)
	}

	exitErr = nil
	_, err = backend.DiffTrees(ctx, nonGit, "HEAD", "HEAD", 0, 0)
	if !errors.Is(err, ErrNotGitRepo) || !errors.As(err, &exitErr) {
		t.Fatalf("DiffTrees(nonGit) = %v, want ErrNotGitRepo wrapping *exec.ExitError", err)
	}
}

func TestSentinelDuplicateExtraMigrationVersion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, r := initSnapshotTestRepo(t)
	for _, name := range []string{"005_first.sql", "5_second.sql"} {
		full := filepath.Join(dir, filepath.FromSlash(extraMigrationDir+name))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("SELECT 1;\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.git(ctx, "add", "."); err != nil {
		t.Fatal(err)
	}
	tree, err := r.git(ctx, "write-tree")
	if err != nil {
		t.Fatal(err)
	}

	err = CheckDuplicateExtraMigrations(ctx, dir, tree)
	if !errors.Is(err, ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("CheckDuplicateExtraMigrations() = %v, want ErrDuplicateExtraMigrationVersion", err)
	}
	if !strings.Contains(err.Error(), "duplicate extra migration version") {
		t.Fatalf("CheckDuplicateExtraMigrations() = %q, want substring %q", err.Error(), "duplicate extra migration version")
	}
}

func TestErrorChainsPreservedAcrossGitcheck(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, r := initSnapshotTestRepo(t)
	backend := NewGitSnapshotBackend()

	_, err := openWorktreeRegularFile(dir, "no-such-file.txt")
	var pathErr *os.PathError
	if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) {
		t.Fatalf("openWorktreeRegularFile(missing file) = %v, want wrapped *os.PathError", err)
	}

	pathErr = nil
	_, err = openWorktreeRegularFile(dir, "no-such-dir/file.txt")
	if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) {
		t.Fatalf("openWorktreeRegularFile(missing dir) = %v, want wrapped *os.PathError", err)
	}

	var exitErr *exec.ExitError
	_, err = r.diffPathsAllowed(ctx, "0000000000000000000000000000000000000000", "0000000000000000000000000000000000000000", pathSet{})
	if err == nil || !errors.As(err, &exitErr) {
		t.Fatalf("diffPathsAllowed(bad sha) = %v, want wrapped *exec.ExitError", err)
	}

	exitErr = nil
	_, err = listTreeFileBlobs(ctx, r, "0000000000000000000000000000000000000000")
	if err == nil || !errors.As(err, &exitErr) {
		t.Fatalf("listTreeFileBlobs(bad tree) = %v, want wrapped *exec.ExitError", err)
	}

	exitErr = nil
	_, err = backend.ResolveLiveSnapshotTree(ctx, dir, 999999)
	if err == nil || !errors.As(err, &exitErr) {
		t.Fatalf("ResolveLiveSnapshotTree(missing ref) = %v, want wrapped *exec.ExitError", err)
	}
}

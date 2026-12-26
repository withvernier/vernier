package gitcheck

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func initSnapshotTestRepo(t *testing.T) (string, Repository) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "repo")
	r, err := Demo(ctx, dir)
	if err != nil {
		t.Fatalf("Demo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("line1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "pkg", "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "sub", "code.go"), []byte("package sub\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "--", "tracked.txt", "pkg/sub/code.go"},
		{"commit", "-m", "chore: seed snapshot test files"},
	} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	return dir, r
}

func TestSnapshotBackendHashFileBlobO1AndIndexIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, r := initSnapshotTestRepo(t)
	var backend SnapshotBackend = NewGitSnapshotBackend()

	indexPath := filepath.Join(dir, ".git", "index")
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index: %v", err)
	}

	// Modify tracked file, add untracked, empty, binary, and leading-dash files.
	files := map[string][]byte{
		"tracked.txt":      []byte("line1\nline2\n"),
		"untracked.txt":    []byte("fresh content\n"),
		"empty.txt":        {},
		"binary.bin":       {0x00, 0x01, 0x02, 0xff, 0x00, 'a'},
		"-dash.txt":        []byte("leading dash safe\n"),
		"pkg/sub/added.go": []byte("package sub\nfunc X() {}\n"),
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.WriteFile(full, content, 0600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	oids := make(map[string]string, len(files))
	for rel, wantContent := range files {
		oid, err := backend.HashFileBlob(ctx, dir, rel)
		if err != nil {
			t.Fatalf("HashFileBlob(%q): %v", rel, err)
		}
		if !shaPattern.MatchString(oid) {
			t.Fatalf("HashFileBlob(%q): invalid oid %q", rel, oid)
		}
		oids[rel] = oid

		objType, err := r.git(ctx, "cat-file", "-t", oid)
		if err != nil || objType != "blob" {
			t.Fatalf("cat-file -t %s: type=%q err=%v", oid, objType, err)
		}
		gotContent, err := r.gitRaw(ctx, "cat-file", "blob", oid)
		if err != nil || !bytes.Equal(gotContent, wantContent) {
			t.Fatalf("cat-file blob %s mismatch: err=%v got=%x want=%x", rel, err, gotContent, wantContent)
		}
	}
	if oids["empty.txt"] != "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" {
		t.Fatalf("unexpected empty blob oid: %q", oids["empty.txt"])
	}

	// .git/index must be untouched and staging area must remain clean.
	indexAfter, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index after: %v", err)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("HashFileBlob mutated real .git/index")
	}
	if staged, err := r.git(ctx, "diff", "--cached", "--name-only"); err != nil || staged != "" {
		t.Fatalf("expected clean staging area, got %q (err=%v)", staged, err)
	}

	// Blob OIDs computed by Level 1 must match Level 2 checkpoint FileBlobs.
	cp, err := backend.CaptureLiveCheckpoint(ctx, dir, 10)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint: %v", err)
	}
	for rel, wantOID := range oids {
		if got := cp.FileBlobs[rel]; got != wantOID {
			t.Fatalf("checkpoint blob mismatch for %s: got %q want %q", rel, got, wantOID)
		}
	}
}

func TestSnapshotBackendHashFileBlobSecurityBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, _ := initSnapshotTestRepo(t)
	backend := NewGitSnapshotBackend()

	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Create symlinks (file escaping, file internal, dir escaping, dir internal) and nested .git.
	symlinks := [][2]string{
		{filepath.Join(dir, "escape-file.txt"), outsideFile},
		{filepath.Join(dir, "internal-link.txt"), filepath.Join(dir, "tracked.txt")},
		{filepath.Join(dir, "escape-dir"), outsideDir},
		{filepath.Join(dir, "internal-dir"), filepath.Join(dir, "pkg")},
	}
	for _, pair := range symlinks {
		if err := os.Symlink(pair[1], pair[0]); err != nil {
			t.Fatalf("Symlink(%s -> %s): %v", pair[0], pair[1], err)
		}
	}
	nestedDir := filepath.Join(dir, "nested")
	if err := os.MkdirAll(filepath.Join(nestedDir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "file.txt"), []byte("nested\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{
		"escape-file.txt",
		"internal-link.txt",
		"escape-dir/secret.txt",
		"internal-dir/sub/code.go",
	} {
		_, err := backend.HashFileBlob(ctx, dir, rel)
		if !errors.Is(err, ErrSnapshotSymlink) {
			t.Fatalf("HashFileBlob(%q): want ErrSnapshotSymlink, got %v", rel, err)
		}
	}

	for _, rel := range []string{
		"",
		".",
		"..",
		"../secret.txt",
		"pkg/../../secret.txt",
		"/etc/hosts",
		filepath.Join(dir, "tracked.txt"),
		".git/config",
		".git/HEAD",
		".GIT/config",
		"pkg/.git/config",
		"pkg",
		"nested/file.txt",
		"bad\x00name.txt",
		"bad\\name.txt",
	} {
		_, err := backend.HashFileBlob(ctx, dir, rel)
		if !errors.Is(err, ErrSnapshotInvalidPath) {
			t.Fatalf("HashFileBlob(%q): want ErrSnapshotInvalidPath, got %v", rel, err)
		}
	}

	if _, err := backend.HashFileBlob(ctx, dir, "does-not-exist.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: want os.ErrNotExist, got %v", err)
	}
	if _, err := backend.HashFileBlob(ctx, t.TempDir(), "a.txt"); err == nil {
		t.Fatal("expected error for non-git root")
	}
}

func TestSnapshotBackendLiveCheckpointChainAndTreeDiff(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, r := initSnapshotTestRepo(t)
	backend := NewGitSnapshotBackend()

	headSHA, err := r.Head(ctx, "main")
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	headTree, err := r.CommitTreeSHA(ctx, headSHA)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}
	indexBefore, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}

	// Checkpoint 1: edit tracked.txt and add note.txt.
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("line1\nstep1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cp1, err := backend.CaptureLiveCheckpoint(ctx, dir, 42)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint cp1: %v", err)
	}
	if cp1.RunID != 42 || cp1.Ref != "refs/vernier/live/42" || cp1.BaseSHA != headSHA || cp1.ParentTreeSHA != headTree {
		t.Fatalf("unexpected cp1 metadata: %+v", cp1)
	}
	if cp1.TreeSHA == headTree || !shaPattern.MatchString(cp1.TreeSHA) || !shaPattern.MatchString(cp1.RefOID) {
		t.Fatalf("unexpected cp1 SHAs: %+v", cp1)
	}
	if len(cp1.FileBlobs) != 2 || cp1.FileBlobs["tracked.txt"] == "" || cp1.FileBlobs["note.txt"] == "" {
		t.Fatalf("unexpected cp1 FileBlobs: %+v", cp1.FileBlobs)
	}
	if !slices.Equal(cp1.ChangedFiles, []string{"note.txt", "tracked.txt"}) {
		t.Fatalf("unexpected cp1 ChangedFiles: %v", cp1.ChangedFiles)
	}

	// Checkpoint 2 on unchanged tree is idempotent and keeps the same RefOID.
	cp2, err := backend.CaptureLiveCheckpoint(ctx, dir, 42)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint cp2: %v", err)
	}
	if cp2.RefOID != cp1.RefOID || cp2.TreeSHA != cp1.TreeSHA || cp2.ParentTreeSHA != cp1.TreeSHA {
		t.Fatalf("cp2 should be idempotent: cp1=%+v cp2=%+v", cp1, cp2)
	}
	emptyDiff, err := backend.DiffTrees(ctx, dir, cp1.TreeSHA, cp2.TreeSHA, 0, 0)
	if err != nil || len(emptyDiff.Files) != 0 {
		t.Fatalf("DiffTrees(same): files=%+v err=%v", emptyDiff.Files, err)
	}

	// Checkpoint 3: further edit tracked.txt and delete pkg/sub/code.go.
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("line1\nstep1\nstep3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "pkg", "sub", "code.go")); err != nil {
		t.Fatal(err)
	}
	cp3, err := backend.CaptureLiveCheckpoint(ctx, dir, 42)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint cp3: %v", err)
	}
	if cp3.ParentTreeSHA != cp1.TreeSHA || cp3.TreeSHA == cp1.TreeSHA || cp3.RefOID == cp1.RefOID {
		t.Fatalf("unexpected cp3 chaining: cp1=%+v cp3=%+v", cp1, cp3)
	}
	if cp3.FileBlobs["pkg/sub/code.go"] != "0000000000000000000000000000000000000000" {
		t.Fatalf("expected null OID for deleted file, got %q", cp3.FileBlobs["pkg/sub/code.go"])
	}
	if !slices.Equal(cp3.ChangedFiles, []string{"note.txt", "pkg/sub/code.go", "tracked.txt"}) {
		t.Fatalf("unexpected cp3 ChangedFiles: %v", cp3.ChangedFiles)
	}

	// Incremental tree..tree diff between cp1 and cp3 shows only tracked.txt and pkg/sub/code.go (not note.txt).
	delta, err := backend.DiffTrees(ctx, dir, cp1.TreeSHA, cp3.TreeSHA, 0, 0)
	if err != nil {
		t.Fatalf("DiffTrees(cp1, cp3): %v", err)
	}
	if len(delta.Files) != 2 {
		t.Fatalf("expected 2 changed files between cp1 and cp3, got %+v", delta.Files)
	}
	deltaBlobs, err := backend.DiffTreeFileBlobs(ctx, dir, cp1.TreeSHA, cp3.TreeSHA)
	if err != nil {
		t.Fatalf("DiffTreeFileBlobs(cp1, cp3): %v", err)
	}
	if len(deltaBlobs) != 2 || deltaBlobs["tracked.txt"] != cp3.FileBlobs["tracked.txt"] ||
		deltaBlobs["pkg/sub/code.go"] != "0000000000000000000000000000000000000000" {
		t.Fatalf("unexpected deltaBlobs: %+v", deltaBlobs)
	}

	// Index remained completely untouched across all checkpoints.
	indexAfter, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("CaptureLiveCheckpoint mutated .git/index (err=%v)", err)
	}
}

func TestSnapshotBackendUnbornBranchCheckpoint(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	r := Repository{Path: dir, Branch: "main"}
	if _, err := r.git(ctx, "init", "-b", "main", "--template="); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "init.txt"), []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	backend := NewGitSnapshotBackend()
	cp1, err := backend.CaptureLiveCheckpoint(ctx, dir, 5)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint unborn cp1: %v", err)
	}
	if cp1.BaseSHA != "" || cp1.ParentTreeSHA != "" || cp1.FileBlobs["init.txt"] == "" {
		t.Fatalf("unexpected unborn cp1: %+v", cp1)
	}

	if err := os.WriteFile(filepath.Join(dir, "init.txt"), []byte("v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cp2, err := backend.CaptureLiveCheckpoint(ctx, dir, 5)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint unborn cp2: %v", err)
	}
	if cp2.ParentTreeSHA != cp1.TreeSHA || cp2.FileBlobs["init.txt"] == cp1.FileBlobs["init.txt"] {
		t.Fatalf("unexpected unborn cp2: %+v", cp2)
	}
}

func TestSnapshotBackendCleanupAndRefIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, r := initSnapshotTestRepo(t)
	backend := NewGitSnapshotBackend()

	headSHA, err := r.Head(ctx, "main")
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	// Pin a submit ref under refs/vernier/runs/77 to verify strict namespace separation.
	runSubmitRef := "refs/vernier/runs/77"
	if _, err := r.git(ctx, "update-ref", runSubmitRef, headSHA); err != nil {
		t.Fatalf("update-ref %s: %v", runSubmitRef, err)
	}

	for _, id := range []int64{77, 78, 79} {
		if _, err := backend.CaptureLiveCheckpoint(ctx, dir, id); err != nil {
			t.Fatalf("CaptureLiveCheckpoint(%d): %v", id, err)
		}
	}

	// Cleanup run 77 live ref; submit ref refs/vernier/runs/77 and run 78 must remain intact.
	if err := backend.CleanupLiveSnapshotRef(ctx, dir, 77); err != nil {
		t.Fatalf("CleanupLiveSnapshotRef(77): %v", err)
	}
	if _, err := backend.ResolveLiveSnapshotTree(ctx, dir, 77); err == nil {
		t.Fatal("expected refs/vernier/live/77 to be deleted")
	}
	// Idempotent second cleanup.
	if err := backend.CleanupLiveSnapshotRef(ctx, dir, 77); err != nil {
		t.Fatalf("idempotent CleanupLiveSnapshotRef(77): %v", err)
	}
	gotSubmitRef, err := r.git(ctx, "rev-parse", "--verify", runSubmitRef)
	if err != nil || gotSubmitRef != headSHA {
		t.Fatalf("refs/vernier/runs/77 was modified: got %q err=%v", gotSubmitRef, err)
	}

	// Prune orphaned live refs keeping run 78 active.
	removed, err := backend.PruneLiveSnapshotRefs(ctx, dir, map[int64]bool{78: true})
	if err != nil {
		t.Fatalf("PruneLiveSnapshotRefs: %v", err)
	}
	if !slices.Equal(removed, []int64{79}) {
		t.Fatalf("expected pruned=[79], got %v", removed)
	}
	if _, err := backend.ResolveLiveSnapshotTree(ctx, dir, 78); err != nil {
		t.Fatalf("active live ref 78 should survive prune: %v", err)
	}
	if gotSubmitRef, err := r.git(ctx, "rev-parse", "--verify", runSubmitRef); err != nil || gotSubmitRef != headSHA {
		t.Fatalf("refs/vernier/runs/77 damaged by prune: got %q err=%v", gotSubmitRef, err)
	}

	// Reject non-positive run IDs across all live ref operations.
	for _, badID := range []int64{0, -1} {
		if _, err := LiveSnapshotRef(badID); !errors.Is(err, ErrSnapshotInvalidRunID) {
			t.Fatalf("LiveSnapshotRef(%d): want ErrSnapshotInvalidRunID, got %v", badID, err)
		}
		if _, err := backend.CaptureLiveCheckpoint(ctx, dir, badID); !errors.Is(err, ErrSnapshotInvalidRunID) {
			t.Fatalf("CaptureLiveCheckpoint(%d): want ErrSnapshotInvalidRunID, got %v", badID, err)
		}
		if err := backend.CleanupLiveSnapshotRef(ctx, dir, badID); !errors.Is(err, ErrSnapshotInvalidRunID) {
			t.Fatalf("CleanupLiveSnapshotRef(%d): want ErrSnapshotInvalidRunID, got %v", badID, err)
		}
	}
}

func TestSnapshotBackendLinkedWorktreeAndBareRemoteC1(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	mainDir, mainRepo := initSnapshotTestRepo(t)
	backend := NewGitSnapshotBackend()

	// Create a linked worktree and a bare server mirror (Topology C1).
	wtDir := filepath.Join(t.TempDir(), "wt-run-99")
	if _, err := mainRepo.git(ctx, "worktree", "add", "-b", "coord/run-99", wtDir, "main"); err != nil {
		t.Fatalf("worktree add: %v", err)
	}
	bareDir := filepath.Join(t.TempDir(), "server.git")
	if _, err := runTreeGit(ctx, filepath.Dir(bareDir), nil, "init", "--bare", bareDir); err != nil {
		t.Fatalf("git init --bare: %v", err)
	}

	// Capture two checkpoints inside the linked worktree.
	if err := os.WriteFile(filepath.Join(wtDir, "tracked.txt"), []byte("line1\nwt-v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	blobV1, err := backend.HashFileBlob(ctx, wtDir, "tracked.txt")
	if err != nil {
		t.Fatalf("HashFileBlob in worktree: %v", err)
	}
	cp1, err := backend.CaptureLiveCheckpoint(ctx, wtDir, 99)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint wt cp1: %v", err)
	}
	if cp1.FileBlobs["tracked.txt"] != blobV1 {
		t.Fatalf("worktree blob mismatch: %q != %q", cp1.FileBlobs["tracked.txt"], blobV1)
	}

	if err := os.WriteFile(filepath.Join(wtDir, "tracked.txt"), []byte("line1\nwt-v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cp2, err := backend.CaptureLiveCheckpoint(ctx, wtDir, 99)
	if err != nil {
		t.Fatalf("CaptureLiveCheckpoint wt cp2: %v", err)
	}

	// Main repo sees refs/vernier/live/99 and both checkpoint trees via shared common-dir.
	resolvedMain, err := backend.ResolveLiveSnapshotTree(ctx, mainDir, 99)
	if err != nil || resolvedMain != cp2.TreeSHA {
		t.Fatalf("main repo ResolveLiveSnapshotTree: got %q want %q (err=%v)", resolvedMain, cp2.TreeSHA, err)
	}

	// Push only refs/vernier/live/99 (plus a separate submit ref) to bare server mirror.
	if _, err := mainRepo.git(ctx, "push", bareDir, "HEAD:refs/vernier/runs/99"); err != nil {
		t.Fatalf("push runs ref to bare: %v", err)
	}
	if _, err := (Repository{Path: wtDir}).git(ctx, "push", bareDir, "+"+cp2.Ref+":"+cp2.Ref); err != nil {
		t.Fatalf("push live ref to bare: %v", err)
	}

	// Bare server mirror resolves live tree, computes cp1..cp2 tree..tree diff, and cleans up live ref.
	resolvedBare, err := backend.ResolveLiveSnapshotTree(ctx, bareDir, 99)
	if err != nil || resolvedBare != cp2.TreeSHA {
		t.Fatalf("bare ResolveLiveSnapshotTree: got %q want %q (err=%v)", resolvedBare, cp2.TreeSHA, err)
	}
	bareDiff, err := backend.DiffTrees(ctx, bareDir, cp1.TreeSHA, cp2.TreeSHA, 0, 0)
	if err != nil || len(bareDiff.Files) != 1 || bareDiff.Files[0].Path != "tracked.txt" {
		t.Fatalf("bare DiffTrees(cp1, cp2): files=%+v err=%v", bareDiff.Files, err)
	}
	bareBlobs, err := backend.DiffTreeFileBlobs(ctx, bareDir, cp1.TreeSHA, cp2.TreeSHA)
	if err != nil || bareBlobs["tracked.txt"] != cp2.FileBlobs["tracked.txt"] {
		t.Fatalf("bare DiffTreeFileBlobs(cp1, cp2): blobs=%+v err=%v", bareBlobs, err)
	}
	if err := backend.CleanupLiveSnapshotRef(ctx, bareDir, 99); err != nil {
		t.Fatalf("bare CleanupLiveSnapshotRef(99): %v", err)
	}
	if _, err := backend.ResolveLiveSnapshotTree(ctx, bareDir, 99); err == nil {
		t.Fatal("expected bare refs/vernier/live/99 to be deleted")
	}
	if _, err := runTreeGit(ctx, bareDir, nil, "rev-parse", "--verify", "refs/vernier/runs/99"); err != nil {
		t.Fatalf("bare refs/vernier/runs/99 should remain untouched: %v", err)
	}

	// Cleanup live ref from main repo also works cleanly after worktree is removed.
	if _, err := mainRepo.git(ctx, "worktree", "remove", "--force", wtDir); err != nil {
		t.Fatalf("worktree remove: %v", err)
	}
	if err := backend.CleanupLiveSnapshotRef(ctx, mainDir, 99); err != nil {
		t.Fatalf("main CleanupLiveSnapshotRef after worktree removal: %v", err)
	}
}

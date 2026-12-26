package gitcheck

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func liveRefGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func liveRefInitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	liveRefGit(t, dir, "init", "-b", "main")
	return dir
}

func liveRefWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveRefNamingAndValidation(t *testing.T) {
	ref, err := LiveRunRef(2262)
	if err != nil {
		t.Fatalf("LiveRunRef(2262): %v", err)
	}
	if ref != "refs/vernier/live/2262" {
		t.Fatalf("LiveRunRef(2262) = %q, want refs/vernier/live/2262", ref)
	}
	if err := ValidateLiveRunRef(2262, ref); err != nil {
		t.Fatalf("ValidateLiveRunRef valid: %v", err)
	}
	if err := ValidateLiveRunRef(2262, "refs/vernier/runs/2262"); err == nil {
		t.Fatal("ValidateLiveRunRef must reject refs/vernier/runs/<id>")
	}
	if _, err := LiveRunRef(0); err == nil {
		t.Fatal("LiveRunRef(0) must fail")
	}
}

func TestCaptureWorktreeCheckpointPinDiffAndGC(t *testing.T) {
	ctx := context.Background()
	dir := liveRefInitRepo(t)
	liveRefWrite(t, filepath.Join(dir, "a.go"), "package demo\nfunc A() int { return 1 }\n")
	liveRefWrite(t, filepath.Join(dir, "b.go"), "package demo\nfunc B() int { return 2 }\n")
	liveRefGit(t, dir, "add", "a.go", "b.go")
	liveRefGit(t, dir, "commit", "-m", "init")
	baseSHA := liveRefGit(t, dir, "rev-parse", "HEAD")

	// Stage an unrelated change in real .git/index to verify checkpoints never mutate .git/index.
	liveRefWrite(t, filepath.Join(dir, "staged.txt"), "staged\n")
	liveRefGit(t, dir, "add", "staged.txt")
	indexBefore := liveRefGit(t, dir, "diff", "--cached", "--name-only")

	cpEnter, err := CaptureWorktreeCheckpoint(ctx, dir, 42, baseSHA)
	if err != nil {
		t.Fatalf("CaptureWorktreeCheckpoint(enter): %v", err)
	}
	if cpEnter.Ref != "refs/vernier/live/42" {
		t.Fatalf("unexpected ref: %q", cpEnter.Ref)
	}
	if !slices.Equal(cpEnter.ChangedFiles, []string{"staged.txt"}) {
		t.Fatalf("enter ChangedFiles = %v, want [staged.txt]", cpEnter.ChangedFiles)
	}
	pinned, err := ReadLiveTreeRef(ctx, dir, 42)
	if err != nil || pinned != cpEnter.TreeSHA {
		t.Fatalf("ReadLiveTreeRef = (%q, %v), want %q", pinned, err, cpEnter.TreeSHA)
	}

	// No-op diff returns empty changed files and empty file_blobs.
	cpNoop, err := InspectWorktreeCheckpoint(ctx, dir, 42, cpEnter.TreeSHA)
	if err != nil {
		t.Fatalf("InspectWorktreeCheckpoint(noop): %v", err)
	}
	if cpNoop.TreeSHA != cpEnter.TreeSHA || len(cpNoop.ChangedFiles) != 0 || len(cpNoop.FileBlobs) != 0 {
		t.Fatalf("expected noop checkpoint, got %+v", cpNoop)
	}

	// Simulate operator edits during hold: modify a.go, create c.go, delete b.go.
	liveRefWrite(t, filepath.Join(dir, "a.go"), "package demo\nfunc A() int { return 99 }\n")
	liveRefWrite(t, filepath.Join(dir, "c.go"), "package demo\nfunc C() int { return 3 }\n")
	if err := os.Remove(filepath.Join(dir, "b.go")); err != nil {
		t.Fatalf("remove b.go: %v", err)
	}

	cpRelease, err := CaptureWorktreeCheckpoint(ctx, dir, 42, cpEnter.TreeSHA)
	if err != nil {
		t.Fatalf("CaptureWorktreeCheckpoint(release): %v", err)
	}
	if cpRelease.TreeSHA == cpEnter.TreeSHA {
		t.Fatal("expected release TreeSHA to differ after edits")
	}
	if cpRelease.ParentTreeSHA != cpEnter.TreeSHA {
		t.Fatalf("ParentTreeSHA = %q, want %q", cpRelease.ParentTreeSHA, cpEnter.TreeSHA)
	}
	wantFiles := []string{"a.go", "b.go", "c.go"}
	if !slices.Equal(cpRelease.ChangedFiles, wantFiles) {
		t.Fatalf("release ChangedFiles = %v, want %v", cpRelease.ChangedFiles, wantFiles)
	}
	if cpRelease.FileBlobs["b.go"] != "0000000000000000000000000000000000000000" {
		t.Fatalf("deleted file b.go blob = %q, want all-zero OID", cpRelease.FileBlobs["b.go"])
	}
	if cpRelease.FileBlobs["a.go"] == "" || cpRelease.FileBlobs["c.go"] == "" {
		t.Fatalf("expected non-empty blobs for modified/added files: %+v", cpRelease.FileBlobs)
	}

	// Real .git/index must remain untouched.
	indexAfter := liveRefGit(t, dir, "diff", "--cached", "--name-only")
	if indexAfter != indexBefore {
		t.Fatalf(".git/index mutated: before=%q after=%q", indexBefore, indexAfter)
	}

	// GC removes refs/vernier/live/42 cleanly and idempotently.
	if err := DeleteLiveTreeRef(ctx, dir, 42); err != nil {
		t.Fatalf("DeleteLiveTreeRef: %v", err)
	}
	if err := DeleteLiveTreeRef(ctx, dir, 42); err != nil {
		t.Fatalf("DeleteLiveTreeRef second call must be idempotent: %v", err)
	}
	if got, err := ReadLiveTreeRef(ctx, dir, 42); err != nil || got != "" {
		t.Fatalf("ReadLiveTreeRef after delete = (%q, %v), want empty", got, err)
	}
}

package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffPatchRangeAndSingleCommit(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.go")
	runGit("commit", "-m", "init")
	base := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n\nfunc main() { println(\"hi\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "added.txt"), []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.go", "added.txt")
	runGit("commit", "-m", "update")
	head := runGit("rev-parse", "HEAD")

	repo := Repository{Key: "demo", Path: dir, Branch: "main"}

	// 1. Explicit range base..head
	res, err := repo.DiffPatch(t.Context(), base, head, 0, 0)
	if err != nil {
		t.Fatalf("DiffPatch range: %v", err)
	}
	if res.Base != base || res.Head != head || len(res.Files) != 2 {
		t.Fatalf("unexpected range result: %+v", res)
	}
	if res.Files[0].Path != "added.txt" || res.Files[0].Status != "added" || res.Files[0].Additions != 2 {
		t.Fatalf("unexpected added file: %+v", res.Files[0])
	}
	if res.Files[1].Path != "hello.go" || res.Files[1].Status != "modified" || res.Files[1].Additions != 1 || res.Files[1].Deletions != 1 {
		t.Fatalf("unexpected modified file: %+v", res.Files[1])
	}
	if !strings.Contains(res.Files[1].Patch, `println("hi")`) {
		t.Fatalf("patch missing changed line:\n%s", res.Files[1].Patch)
	}

	// 2. Single commit (empty base) with short SHA
	single, err := repo.DiffPatch(t.Context(), "", head[:7], 0, 0)
	if err != nil {
		t.Fatalf("DiffPatch single commit: %v", err)
	}
	if single.Head != head || len(single.Files) != 2 {
		t.Fatalf("unexpected single commit diff: %+v", single)
	}

	// 3. Rejects flag injection / invalid SHA
	if _, err := repo.DiffPatch(t.Context(), "--help", head, 0, 0); err == nil {
		t.Fatal("expected error for invalid base SHA")
	}
	if _, err := repo.DiffPatch(t.Context(), "", "not-a-sha", 0, 0); err == nil {
		t.Fatal("expected error for invalid head SHA")
	}
}

func TestParseUnifiedDiffRenamedBinaryAndDeleted(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/old_name.go b/new_name.go",
		"similarity index 85%",
		"rename from old_name.go",
		"rename to new_name.go",
		"index 1111111..2222222 100644",
		"--- a/old_name.go",
		"+++ b/new_name.go",
		"@@ -1,2 +1,2 @@",
		" package demo",
		"-const v = 1",
		"+const v = 2",
		"diff --git a/assets/logo.png b/assets/logo.png",
		"new file mode 100644",
		"index 0000000..3333333",
		"Binary files /dev/null and b/assets/logo.png differ",
		"diff --git a/obsolete.txt b/obsolete.txt",
		"deleted file mode 100644",
		"index 4444444..0000000",
		"--- a/obsolete.txt",
		"+++ /dev/null",
		"@@ -1,2 +0,0 @@",
		"-bye1",
		"-bye2",
		`diff --git "a/dir/my file.txt" "b/dir/my file.txt"`,
		"index 5555555..6666666 100644",
		`--- "a/dir/my file.txt"`,
		`+++ "b/dir/my file.txt"`,
		"@@ -1 +1 @@",
		"-a",
		"+b",
		"",
	}, "\n")

	files, totalTruncated, err := parseUnifiedDiff(raw, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil {
		t.Fatalf("parseUnifiedDiff: %v", err)
	}
	if totalTruncated {
		t.Fatal("unexpected totalTruncated=true")
	}
	if len(files) != 4 {
		t.Fatalf("expected 4 files, got %d: %+v", len(files), files)
	}

	renamed := files[0]
	if renamed.Path != "new_name.go" || renamed.Status != "renamed" || renamed.Additions != 1 || renamed.Deletions != 1 {
		t.Fatalf("unexpected renamed file: %+v", renamed)
	}
	if !strings.Contains(renamed.Patch, "@@ -1,2 +1,2 @@") || !strings.Contains(renamed.Patch, "+const v = 2") {
		t.Fatalf("renamed patch missing hunk header or line:\n%s", renamed.Patch)
	}

	bin := files[1]
	if bin.Path != "assets/logo.png" || !bin.Binary || bin.Status != "added" || bin.Patch != "" {
		t.Fatalf("unexpected binary file: %+v", bin)
	}

	del := files[2]
	if del.Path != "obsolete.txt" || del.Status != "deleted" || del.Additions != 0 || del.Deletions != 2 {
		t.Fatalf("unexpected deleted file: %+v", del)
	}

	quoted := files[3]
	if quoted.Path != "dir/my file.txt" || quoted.Status != "modified" || quoted.Additions != 1 || quoted.Deletions != 1 {
		t.Fatalf("unexpected quoted path file: %+v", quoted)
	}

	emptyFiles, emptyTrunc, err := parseUnifiedDiff("   \n", defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || emptyTrunc || len(emptyFiles) != 0 {
		t.Fatalf("unexpected empty diff result: files=%v trunc=%v err=%v", emptyFiles, emptyTrunc, err)
	}

	if _, _, err := parseUnifiedDiff("@@ -1,1 +1,1 @@\n-bad\n+bad\n", defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes); err == nil {
		t.Fatal("expected error for corrupt diff without file header")
	}
}

func TestParseUnifiedDiffTruncationLimits(t *testing.T) {
	bigLine := strings.Repeat("x", 120)
	raw := strings.Join([]string{
		"diff --git a/first.txt b/first.txt",
		"new file mode 100644",
		"index 0000000..1111111",
		"--- /dev/null",
		"+++ b/first.txt",
		"@@ -0,0 +1,2 @@",
		"+" + bigLine,
		"+" + bigLine,
		"diff --git a/second.txt b/second.txt",
		"new file mode 100644",
		"index 0000000..2222222",
		"--- /dev/null",
		"+++ b/second.txt",
		"@@ -0,0 +1 @@",
		"+ok",
		"",
	}, "\n")

	// Per-file limit truncates first.txt without exhausting total budget for second.txt.
	files, totalTrunc, err := parseUnifiedDiff(raw, 1024, 160)
	if err != nil {
		t.Fatalf("parseUnifiedDiff per-file limit: %v", err)
	}
	if totalTrunc {
		t.Fatal("expected totalTruncated=false when only per-file limit is hit")
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}
	if !files[0].Truncated || files[0].Additions != 2 {
		t.Fatalf("expected first file truncated with full addition count, got %+v", files[0])
	}
	if files[1].Truncated || !strings.Contains(files[1].Patch, "+ok") {
		t.Fatalf("expected second file intact, got %+v", files[1])
	}

	// Total limit truncates across files.
	filesTotal, totalTrunc, err := parseUnifiedDiff(raw, 160, 1024)
	if err != nil {
		t.Fatalf("parseUnifiedDiff total limit: %v", err)
	}
	if !totalTrunc {
		t.Fatal("expected totalTruncated=true when total limit is hit")
	}
	if !filesTotal[0].Truncated || !filesTotal[1].Truncated {
		t.Fatalf("expected both files marked truncated on total limit, got %+v", filesTotal)
	}

	// Built bundle path enforces defaultMaxBuiltFileBytes cap even with larger maxFileBytes.
	bundlePayload := strings.Repeat("a", defaultMaxBuiltFileBytes+256)
	bundleRaw := strings.Join([]string{
		"diff --git a/internal/desk/ui/app.js b/internal/desk/ui/app.js",
		"new file mode 100644",
		"index 0000000..3333333",
		"--- /dev/null",
		"+++ b/internal/desk/ui/app.js",
		"@@ -0,0 +1 @@",
		"+" + bundlePayload,
		"",
	}, "\n")
	bundleFiles, bundleTotalTrunc, err := parseUnifiedDiff(bundleRaw, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil {
		t.Fatalf("parseUnifiedDiff bundle: %v", err)
	}
	if bundleTotalTrunc || len(bundleFiles) != 1 || !bundleFiles[0].Truncated || bundleFiles[0].Additions != 1 {
		t.Fatalf("expected built bundle to hit per-file built cap, got files=%+v totalTrunc=%v", bundleFiles, bundleTotalTrunc)
	}
}

func newDiffPatchTestRepo(t *testing.T) (Repository, string, func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	return Repository{Key: "demo", Path: dir, Branch: "main"}, dir, runGit
}

func writeDiffPatchTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiffPatchTreesAndSameRef(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, dir, runGit := newDiffPatchTestRepo(t)

	writeDiffPatchTestFile(t, dir, "keep.go", "package demo\n\nconst v = 1\n")
	writeDiffPatchTestFile(t, dir, "old.txt", "remove me\n")
	runGit("add", "-A")
	runGit("commit", "-m", "c1")
	c1 := runGit("rev-parse", "HEAD")
	t1 := runGit("rev-parse", "HEAD^{tree}")

	writeDiffPatchTestFile(t, dir, "keep.go", "package demo\n\nconst v = 2\n")
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatal(err)
	}
	writeDiffPatchTestFile(t, dir, "new.txt", "hello tree\n")
	runGit("add", "-A")
	runGit("commit", "-m", "c2")
	c2 := runGit("rev-parse", "HEAD")
	t2 := runGit("rev-parse", "HEAD^{tree}")

	// 1. base == head (commit == commit, short == full, tree == tree) returns empty diff, never git show.
	for _, pair := range [][2]string{
		{c2, c2},
		{c2[:7], c2},
		{strings.ToUpper(c2[:8]), c2},
		{t2, t2},
		{t2[:7], t2},
	} {
		same, err := repo.DiffPatch(ctx, pair[0], pair[1], 0, 0)
		if err != nil {
			t.Fatalf("DiffPatch(%q, %q): %v", pair[0], pair[1], err)
		}
		if same.Base == "" || same.Base != same.Head {
			t.Fatalf("DiffPatch(%q, %q): expected Base==Head non-empty, got %+v", pair[0], pair[1], same)
		}
		if same.Files == nil || len(same.Files) != 0 || same.Truncated {
			t.Fatalf("DiffPatch(%q, %q): expected empty non-nil Files, got %+v", pair[0], pair[1], same)
		}
	}

	// 2. tree..tree, commit..tree, tree..commit all produce the expected diff.
	for _, pair := range [][2]string{
		{t1, t2},
		{t1[:7], t2[:7]},
		{c1, t2},
		{t1, c2},
	} {
		got, err := repo.DiffPatch(ctx, pair[0], pair[1], 0, 0)
		if err != nil {
			t.Fatalf("DiffPatch(%q, %q): %v", pair[0], pair[1], err)
		}
		if len(got.Files) != 3 {
			t.Fatalf("DiffPatch(%q, %q): expected 3 files, got %+v", pair[0], pair[1], got.Files)
		}
	}

	// 3. WorktreeTreeSHA (uncommitted tree object) diffs cleanly against committed tree.
	writeDiffPatchTestFile(t, dir, "draft.txt", "uncommitted\n")
	wtTree, err := WorktreeTreeSHA(ctx, dir)
	if err != nil {
		t.Fatalf("WorktreeTreeSHA: %v", err)
	}
	wtDiff, err := repo.DiffPatch(ctx, t2, wtTree, 0, 0)
	if err != nil {
		t.Fatalf("DiffPatch(t2, wtTree): %v", err)
	}
	if wtDiff.Base != t2 || wtDiff.Head != wtTree || len(wtDiff.Files) != 1 || wtDiff.Files[0].Path != "draft.txt" || wtDiff.Files[0].Status != "added" {
		t.Fatalf("unexpected worktree tree diff: %+v", wtDiff)
	}

	// 4. Rejects single tree without base and rejects blob OIDs.
	if _, err := repo.DiffPatch(ctx, "", t2, 0, 0); err == nil {
		t.Fatal("expected error for tree head with empty base")
	}
	blobOID := runGit("rev-parse", c2+":keep.go")
	if _, err := repo.DiffPatch(ctx, t1, blobOID, 0, 0); err == nil {
		t.Fatal("expected error for blob head")
	}
	if _, err := repo.DiffPatch(ctx, blobOID, t2, 0, 0); err == nil {
		t.Fatal("expected error for blob base")
	}
}

func TestDiffPatchFileBlobs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, dir, runGit := newDiffPatchTestRepo(t)

	writeDiffPatchTestFile(t, dir, "keep.go", "package demo\n\nconst v = 1\n")
	writeDiffPatchTestFile(t, dir, "remove.txt", "bye\n")
	writeDiffPatchTestFile(t, dir, "unchanged.txt", "same\n")
	runGit("add", "-A")
	runGit("commit", "-m", "root")
	c1 := runGit("rev-parse", "HEAD")
	t1 := runGit("rev-parse", "HEAD^{tree}")

	writeDiffPatchTestFile(t, dir, "keep.go", "package demo\n\nconst v = 2\n")
	if err := os.Remove(filepath.Join(dir, "remove.txt")); err != nil {
		t.Fatal(err)
	}
	writeDiffPatchTestFile(t, dir, "dir/my file 🚀.txt", "utf8 content\n")
	runGit("add", "-A")
	runGit("commit", "-m", "second")
	c2 := runGit("rev-parse", "HEAD")
	t2 := runGit("rev-parse", "HEAD^{tree}")

	wantKeep := runGit("rev-parse", c2+":keep.go")
	wantAdded := runGit("rev-parse", c2+":dir/my file 🚀.txt")
	zeroOID := strings.Repeat("0", len(wantKeep))

	// 1. commit..commit and tree..tree return identical full-length OIDs.
	for _, pair := range [][2]string{{c1, c2}, {t1, t2}, {c1[:7], t2[:7]}} {
		blobs, err := repo.DiffFileBlobs(ctx, pair[0], pair[1])
		if err != nil {
			t.Fatalf("DiffFileBlobs(%q, %q): %v", pair[0], pair[1], err)
		}
		if len(blobs) != 3 {
			t.Fatalf("DiffFileBlobs(%q, %q): expected 3 entries, got %+v", pair[0], pair[1], blobs)
		}
		if blobs["keep.go"] != wantKeep || len(blobs["keep.go"]) != 40 {
			t.Fatalf("keep.go blob = %q, want full %q", blobs["keep.go"], wantKeep)
		}
		if blobs["dir/my file 🚀.txt"] != wantAdded || len(blobs["dir/my file 🚀.txt"]) != 40 {
			t.Fatalf("utf8 space path blob = %q, want full %q", blobs["dir/my file 🚀.txt"], wantAdded)
		}
		if blobs["remove.txt"] != zeroOID {
			t.Fatalf("deleted file blob = %q, want %q", blobs["remove.txt"], zeroOID)
		}
		if _, ok := blobs["unchanged.txt"]; ok {
			t.Fatalf("unchanged.txt should not be in diff blobs: %+v", blobs)
		}
	}

	// 2. Single commit (empty base), including root commit, works with full OIDs.
	rootBlobs, err := repo.DiffFileBlobs(ctx, "", c1)
	if err != nil {
		t.Fatalf("DiffFileBlobs root commit: %v", err)
	}
	if len(rootBlobs) != 3 || rootBlobs["unchanged.txt"] != runGit("rev-parse", c1+":unchanged.txt") {
		t.Fatalf("unexpected root commit blobs: %+v", rootBlobs)
	}
	c2Blobs, err := repo.DiffFileBlobs(ctx, "", c2[:7])
	if err != nil {
		t.Fatalf("DiffFileBlobs single commit c2: %v", err)
	}
	if len(c2Blobs) != 3 || c2Blobs["keep.go"] != wantKeep || c2Blobs["remove.txt"] != zeroOID {
		t.Fatalf("unexpected single commit blobs: %+v", c2Blobs)
	}

	// 3. base == head returns empty non-nil map (commit and tree).
	for _, pair := range [][2]string{{c2, c2}, {c2[:7], c2}, {t2, t2}} {
		empty, err := repo.DiffFileBlobs(ctx, pair[0], pair[1])
		if err != nil || empty == nil || len(empty) != 0 {
			t.Fatalf("DiffFileBlobs(%q, %q): want empty non-nil map, got %+v err=%v", pair[0], pair[1], empty, err)
		}
	}

	// 4. Rejects single tree without base, blob OIDs, and invalid SHAs.
	if _, err := repo.DiffFileBlobs(ctx, "", t2); err == nil {
		t.Fatal("expected error for tree head with empty base")
	}
	if _, err := repo.DiffFileBlobs(ctx, t1, wantKeep); err == nil {
		t.Fatal("expected error for blob head")
	}
	if _, err := repo.DiffFileBlobs(ctx, "--help", c2); err == nil {
		t.Fatal("expected error for flag injection base")
	}
	if _, err := repo.DiffFileBlobs(ctx, c1, "not-a-sha"); err == nil {
		t.Fatal("expected error for invalid head")
	}
}

func TestDiffPatchFileBlobsParserErrors(t *testing.T) {
	t.Parallel()
	fullA := strings.Repeat("a", 40)
	fullB := strings.Repeat("b", 40)

	valid, err := parseRawDiffFileBlobs([]byte(":100644 100644 " + fullA + " " + fullB + " M\x00a/b.go\x00"))
	if err != nil || valid["a/b.go"] != fullB {
		t.Fatalf("valid raw diff failed: %+v err=%v", valid, err)
	}

	badInputs := [][]byte{
		[]byte(":100644 100644 1234567 89abcde M\x00short.go\x00"),               // abbreviated OIDs rejected
		[]byte("100644 100644 " + fullA + " " + fullB + " M\x00no-colon.go\x00"), // missing leading colon
		[]byte(":100644 100644 " + fullA + " " + fullB + " M\x00truncated.go"),   // missing trailing NUL
		[]byte(":100644 100644 " + fullA + " " + fullB + " M\x00\x00"),           // empty path
		[]byte(":100644 100644 " + fullA + " " + fullB + " M\x00\xffbad\x00"),    // invalid UTF-8
	}
	for i, raw := range badInputs {
		if _, err := parseRawDiffFileBlobs(raw); err == nil {
			t.Fatalf("badInputs[%d]: expected parse error", i)
		}
	}
}

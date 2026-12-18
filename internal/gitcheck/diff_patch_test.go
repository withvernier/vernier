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
	if bin.Path != "assets/logo.png" || !bin.Binary || bin.Status != "binary" || bin.Patch != "" {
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

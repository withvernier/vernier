package gitcheck

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUnifiedDiffTrailingNewlineDirection(t *testing.T) {
	addLF := strings.Join([]string{
		"diff --git a/before/test.txt b/after/test.txt",
		"index a713074..4beb1ed 100644",
		"--- a/before/test.txt",
		"+++ b/after/test.txt",
		"@@ -1 +1 @@",
		"-item",
		`\ No newline at end of file`,
		"+item",
		"",
	}, "\n")

	delLF := strings.Join([]string{
		"diff --git a/before/test.txt b/after/test.txt",
		"index 4beb1ed..a713074 100644",
		"--- a/before/test.txt",
		"+++ b/after/test.txt",
		"@@ -1 +1 @@",
		"-item",
		"+item",
		`\ No newline at end of file`,
		"",
	}, "\n")

	addFiles, addTrunc, err := parseUnifiedDiff(addLF, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || addTrunc || len(addFiles) != 1 {
		t.Fatalf("parse addLF: files=%+v trunc=%v err=%v", addFiles, addTrunc, err)
	}
	delFiles, delTrunc, err := parseUnifiedDiff(delLF, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || delTrunc || len(delFiles) != 1 {
		t.Fatalf("parse delLF: files=%+v trunc=%v err=%v", delFiles, delTrunc, err)
	}

	gotAdd := addFiles[0]
	gotDel := delFiles[0]

	wantAddPatch := "@@ -1,1 +1,1 @@\n-item\n\\ No newline at end of file\n+item"
	wantDelPatch := "@@ -1,1 +1,1 @@\n-item\n+item\n\\ No newline at end of file"

	if gotAdd.Patch != wantAddPatch {
		t.Fatalf("addLF patch mismatch:\ngot:\n%s\nwant:\n%s", gotAdd.Patch, wantAddPatch)
	}
	if gotDel.Patch != wantDelPatch {
		t.Fatalf("delLF patch mismatch:\ngot:\n%s\nwant:\n%s", gotDel.Patch, wantDelPatch)
	}
	if gotAdd.Additions != 1 || gotAdd.Deletions != 1 {
		t.Fatalf("addLF counts mismatch: +%d/-%d", gotAdd.Additions, gotAdd.Deletions)
	}
	if gotDel.Additions != 1 || gotDel.Deletions != 1 {
		t.Fatalf("delLF counts mismatch: +%d/-%d", gotDel.Additions, gotDel.Deletions)
	}

	addJSON, err := json.Marshal(gotAdd)
	if err != nil {
		t.Fatal(err)
	}
	delJSON, err := json.Marshal(gotDel)
	if err != nil {
		t.Fatal(err)
	}
	if string(addJSON) == string(delJSON) {
		t.Fatalf("addLF and delLF serialized identically: %s", addJSON)
	}
}

func TestParseUnifiedDiffModeChangeDirection(t *testing.T) {
	modeAdd := strings.Join([]string{
		"diff --git a/mode.txt b/mode.txt",
		"old mode 100644",
		"new mode 100755",
		"",
	}, "\n")

	modeDel := strings.Join([]string{
		"diff --git a/mode.txt b/mode.txt",
		"old mode 100755",
		"new mode 100644",
		"",
	}, "\n")

	addFiles, addTrunc, err := parseUnifiedDiff(modeAdd, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || addTrunc || len(addFiles) != 1 {
		t.Fatalf("parse modeAdd: files=%+v trunc=%v err=%v", addFiles, addTrunc, err)
	}
	delFiles, delTrunc, err := parseUnifiedDiff(modeDel, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || delTrunc || len(delFiles) != 1 {
		t.Fatalf("parse modeDel: files=%+v trunc=%v err=%v", delFiles, delTrunc, err)
	}

	gotAdd := addFiles[0]
	gotDel := delFiles[0]

	wantAddPatch := "old mode 100644\nnew mode 100755"
	wantDelPatch := "old mode 100755\nnew mode 100644"

	if gotAdd.Patch != wantAddPatch {
		t.Fatalf("modeAdd patch mismatch:\ngot:\n%q\nwant:\n%q", gotAdd.Patch, wantAddPatch)
	}
	if gotDel.Patch != wantDelPatch {
		t.Fatalf("modeDel patch mismatch:\ngot:\n%q\nwant:\n%q", gotDel.Patch, wantDelPatch)
	}
	if gotAdd.Additions != 0 || gotAdd.Deletions != 0 || gotDel.Additions != 0 || gotDel.Deletions != 0 {
		t.Fatalf("expected zero line counts for mode-only diffs: add=%+v del=%+v", gotAdd, gotDel)
	}

	addJSON, err := json.Marshal(gotAdd)
	if err != nil {
		t.Fatal(err)
	}
	delJSON, err := json.Marshal(gotDel)
	if err != nil {
		t.Fatal(err)
	}
	if string(addJSON) == string(delJSON) {
		t.Fatalf("modeAdd and modeDel serialized identically: %s", addJSON)
	}
}

func TestParseUnifiedDiffModeChangeWithTextHunks(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/run.sh b/run.sh",
		"old mode 100644",
		"new mode 100755",
		"index 1111111..2222222",
		"--- a/run.sh",
		"+++ b/run.sh",
		"@@ -1 +1 @@",
		"-echo old",
		"+echo new",
		"",
	}, "\n")

	files, trunc, err := parseUnifiedDiff(raw, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
	if err != nil || trunc || len(files) != 1 {
		t.Fatalf("parse mode+text: files=%+v trunc=%v err=%v", files, trunc, err)
	}

	want := "old mode 100644\nnew mode 100755\n@@ -1,1 +1,1 @@\n-echo old\n+echo new"
	if files[0].Patch != want {
		t.Fatalf("mode+text patch mismatch:\ngot:\n%q\nwant:\n%q", files[0].Patch, want)
	}
	if files[0].Additions != 1 || files[0].Deletions != 1 {
		t.Fatalf("unexpected counts: %+v", files[0])
	}
}

func TestDiffPatchRealGitTrailingNewlineAndModeDirection(t *testing.T) {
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
	lfPath := filepath.Join(dir, "lf.txt")
	modePath := filepath.Join(dir, "mode.sh")
	if err := os.WriteFile(lfPath, []byte("item"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modePath, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "lf.txt", "mode.sh")
	runGit("commit", "-m", "c1")
	c1 := runGit("rev-parse", "HEAD")

	// c2: add trailing LF to lf.txt, make mode.sh executable (100644 -> 100755)
	if err := os.WriteFile(lfPath, []byte("item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("update-index", "--chmod=+x", "mode.sh")
	runGit("add", "lf.txt")
	runGit("commit", "-m", "c2")
	c2 := runGit("rev-parse", "HEAD")

	// c3: remove trailing LF from lf.txt, revert mode.sh to 100644 (100755 -> 100644)
	if err := os.WriteFile(lfPath, []byte("item"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("update-index", "--chmod=-x", "mode.sh")
	runGit("add", "lf.txt")
	runGit("commit", "-m", "c3")
	c3 := runGit("rev-parse", "HEAD")

	repo := Repository{Key: "demo", Path: dir, Branch: "main"}
	d12, err := repo.DiffPatch(t.Context(), c1, c2, 0, 0)
	if err != nil {
		t.Fatalf("DiffPatch c1..c2: %v", err)
	}
	d23, err := repo.DiffPatch(t.Context(), c2, c3, 0, 0)
	if err != nil {
		t.Fatalf("DiffPatch c2..c3: %v", err)
	}

	findFile := func(d DiffPatch, name string) PatchFile {
		t.Helper()
		for _, f := range d.Files {
			if f.Path == name {
				return f
			}
		}
		t.Fatalf("file %q not found in %+v", name, d.Files)
		return PatchFile{}
	}

	lfAdd := findFile(d12, "lf.txt")
	lfDel := findFile(d23, "lf.txt")
	if lfAdd.Patch == lfDel.Patch {
		t.Fatalf("real git add-lf and del-lf produced identical patches:\n%s", lfAdd.Patch)
	}
	if !strings.Contains(lfAdd.Patch, "-item\n\\ No newline at end of file\n+item") {
		t.Fatalf("unexpected real git add-lf patch:\n%s", lfAdd.Patch)
	}
	if !strings.Contains(lfDel.Patch, "-item\n+item\n\\ No newline at end of file") {
		t.Fatalf("unexpected real git del-lf patch:\n%s", lfDel.Patch)
	}

	modeAdd := findFile(d12, "mode.sh")
	modeDel := findFile(d23, "mode.sh")
	if modeAdd.Patch != "old mode 100644\nnew mode 100755" {
		t.Fatalf("unexpected real git mode-add patch: %q", modeAdd.Patch)
	}
	if modeDel.Patch != "old mode 100755\nnew mode 100644" {
		t.Fatalf("unexpected real git mode-del patch: %q", modeDel.Patch)
	}
}

func TestParseUnifiedDiffBinaryOperationStatus(t *testing.T) {
	binAdd := strings.Join([]string{
		"diff --git a/after/data.bin b/after/data.bin",
		"new file mode 100644",
		"index 0000000..d33e394",
		"Binary files /dev/null and b/after/data.bin differ",
		"",
	}, "\n")

	binDel := strings.Join([]string{
		"diff --git a/after/data.bin b/after/data.bin",
		"deleted file mode 100644",
		"index d33e394..0000000",
		"Binary files a/after/data.bin and /dev/null differ",
		"",
	}, "\n")

	binMod := strings.Join([]string{
		"diff --git a/after/data.bin b/after/data.bin",
		"index d33e394..a1b2c3d 100644",
		"Binary files a/after/data.bin and b/after/data.bin differ",
		"",
	}, "\n")

	binRen := strings.Join([]string{
		"diff --git a/before/data.bin b/after/data.bin",
		"similarity index 50%",
		"rename from before/data.bin",
		"rename to after/data.bin",
		"index d33e394..a1b2c3d 100644",
		"Binary files a/before/data.bin and b/after/data.bin differ",
		"",
	}, "\n")

	cases := []struct {
		name       string
		raw        string
		wantStatus string
	}{
		{name: "added", raw: binAdd, wantStatus: "added"},
		{name: "deleted", raw: binDel, wantStatus: "deleted"},
		{name: "modified", raw: binMod, wantStatus: "modified"},
		{name: "renamed", raw: binRen, wantStatus: "renamed"},
	}

	serialized := make(map[string]string, len(cases))
	for _, tc := range cases {
		files, trunc, err := parseUnifiedDiff(tc.raw, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
		if err != nil || trunc || len(files) != 1 {
			t.Fatalf("parse %s: files=%+v trunc=%v err=%v", tc.name, files, trunc, err)
		}
		got := files[0]
		if got.Path != "after/data.bin" {
			t.Fatalf("%s path mismatch: got %q", tc.name, got.Path)
		}
		if !got.Binary {
			t.Fatalf("%s expected Binary=true, got %+v", tc.name, got)
		}
		if got.Status != tc.wantStatus {
			t.Fatalf("%s status mismatch: got %q, want %q", tc.name, got.Status, tc.wantStatus)
		}
		if got.Patch != "" || got.Additions != 0 || got.Deletions != 0 {
			t.Fatalf("%s unexpected patch/counts: %+v", tc.name, got)
		}
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		serialized[tc.name] = string(b)
	}

	if serialized["added"] == serialized["deleted"] {
		t.Fatalf("bin-add and bin-del serialized identically: %s", serialized["added"])
	}
	if serialized["added"] == serialized["modified"] || serialized["deleted"] == serialized["modified"] {
		t.Fatalf("bin-mod collided with add/del: add=%s del=%s mod=%s", serialized["added"], serialized["deleted"], serialized["modified"])
	}
}

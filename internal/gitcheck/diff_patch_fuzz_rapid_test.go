package gitcheck

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

type testFailer interface {
	Helper()
	Fatalf(format string, args ...any)
}

func assertPatchFilesInvariants(t testFailer, files []PatchFile, totalTruncated bool, maxTotal, maxFile int) {
	t.Helper()
	anyTruncated := false
	totalPatchBytes := 0
	for i, pf := range files {
		switch pf.Status {
		case "added", "deleted", "modified", "renamed":
		default:
			t.Fatalf("files[%d] invalid status %q", i, pf.Status)
		}
		if pf.Additions < 0 || pf.Deletions < 0 {
			t.Fatalf("files[%d] negative line counts: +%d/-%d", i, pf.Additions, pf.Deletions)
		}
		if pf.Binary && (pf.Additions != 0 || pf.Deletions != 0) {
			t.Fatalf("files[%d] binary file has text counts: +%d/-%d", i, pf.Additions, pf.Deletions)
		}
		if pf.Truncated {
			anyTruncated = true
		}
		if maxFile > 0 {
			capBytes := maxFile
			if isBuiltBundlePath(pf.Path) && capBytes > defaultMaxBuiltFileBytes {
				capBytes = defaultMaxBuiltFileBytes
			}
			if len(pf.Patch) > capBytes {
				t.Fatalf("files[%d] patch len %d exceeds cap %d (path=%q)", i, len(pf.Patch), capBytes, pf.Path)
			}
		}
		totalPatchBytes += len(pf.Patch)
	}
	if maxTotal > 0 && totalPatchBytes > maxTotal {
		t.Fatalf("total patch bytes %d exceeds maxTotal %d", totalPatchBytes, maxTotal)
	}
	if totalTruncated && len(files) > 0 && !anyTruncated {
		t.Fatalf("totalTruncated=true but no file marked Truncated")
	}
}

func FuzzParseUnifiedDiff(f *testing.F) {
	seeds := []struct {
		raw      string
		maxTotal int
		maxFile  int
	}{
		{"", 4096, 1024},
		{"   \n\t\r\n", 4096, 1024},
		{strings.Join([]string{
			"diff --git a/a.go b/a.go",
			"index 1111111..2222222 100644",
			"--- a/a.go",
			"+++ b/a.go",
			"@@ -1,2 +1,2 @@",
			" package p",
			"-var a = 1",
			"+var a = 2",
			"",
		}, "\n"), 4096, 1024},
		{strings.Join([]string{
			"diff --git a/new.bin b/new.bin",
			"new file mode 100644",
			"index 0000000..1234567",
			"Binary files /dev/null and b/new.bin differ",
			"",
		}, "\n"), 4096, 1024},
		{strings.Join([]string{
			"diff --git a/old.bin b/old.bin",
			"deleted file mode 100644",
			"index 1234567..0000000",
			"Binary files a/old.bin and /dev/null differ",
			"",
		}, "\n"), 4096, 1024},
		{strings.Join([]string{
			"diff --git a/exec.bin b/exec.bin",
			"old mode 100644",
			"new mode 100755",
			"Binary files a/exec.bin and b/exec.bin differ",
			"",
		}, "\n"), 4096, 1024},
		{strings.Join([]string{
			"diff --git a/internal/desk/ui/app.js b/internal/desk/ui/app.js",
			"--- a/internal/desk/ui/app.js",
			"+++ b/internal/desk/ui/app.js",
			"@@ -1 +1 @@",
			"-a",
			`\ No newline at end of file`,
			"+" + strings.Repeat("x", 5000),
			"",
		}, "\n"), 65536, 32768},
		{"\ufeffdiff --git a/x.txt b/x.txt\r\n--- a/x.txt\r\n+++ b/x.txt\r\n@@ -1 +1 @@\r\n-a\r\n+b\r\n", 1024, 512},
		{"diff --git a/trunc.go b/trunc.go\n--- a/trunc.go\n+++ b/trunc.go\n@@ -1,5 +1,5 @@\n-only one line", 64, 32},
		{"diff --git a/a b.txt b/a b.txt\nrename from a b.txt\nrename to c d.txt\n", 128, 64},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.maxTotal, s.maxFile)
	}

	f.Fuzz(func(t *testing.T, raw string, maxTotal, maxFile int) {
		if len(raw) > 32<<10 {
			return
		}
		if maxTotal > 128<<10 {
			maxTotal = maxTotal % (128 << 10)
		}
		if maxTotal < -16 {
			maxTotal = -1
		}
		if maxFile > 64<<10 {
			maxFile = maxFile % (64 << 10)
		}
		if maxFile < -16 {
			maxFile = -1
		}

		files1, trunc1, err1 := parseUnifiedDiff(raw, maxTotal, maxFile)
		files2, trunc2, err2 := parseUnifiedDiff(raw, maxTotal, maxFile)
		if (err1 == nil) != (err2 == nil) || trunc1 != trunc2 || !slices.Equal(files1, files2) {
			t.Fatalf("parseUnifiedDiff non-deterministic")
		}
		if err1 != nil {
			return
		}
		assertPatchFilesInvariants(t, files1, trunc1, maxTotal, maxFile)
	})
}

type diffFileSpec struct {
	path      string
	status    string
	binary    bool
	additions int
	deletions int
	hunks     int
}

func appendSyntheticDiffFile(b *strings.Builder, spec diffFileSpec) {
	fmt.Fprintf(b, "diff --git a/%s b/%s\n", spec.path, spec.path)
	if spec.binary {
		switch spec.status {
		case "added":
			b.WriteString("new file mode 100644\nindex 0000000..1111111\n")
			fmt.Fprintf(b, "Binary files /dev/null and b/%s differ\n", spec.path)
		case "deleted":
			b.WriteString("deleted file mode 100644\nindex 1111111..0000000\n")
			fmt.Fprintf(b, "Binary files a/%s and /dev/null differ\n", spec.path)
		default:
			b.WriteString("index 1111111..2222222 100644\n")
			fmt.Fprintf(b, "Binary files a/%s and b/%s differ\n", spec.path, spec.path)
		}
		return
	}

	switch spec.status {
	case "added":
		b.WriteString("new file mode 100644\nindex 0000000..1111111\n")
		fmt.Fprintf(b, "--- /dev/null\n+++ b/%s\n", spec.path)
		fmt.Fprintf(b, "@@ -0,0 +1,%d @@\n", spec.additions)
		for i := range spec.additions {
			fmt.Fprintf(b, "+added_line_%d\n", i)
		}
	case "deleted":
		b.WriteString("deleted file mode 100644\nindex 1111111..0000000\n")
		fmt.Fprintf(b, "--- a/%s\n+++ /dev/null\n", spec.path)
		fmt.Fprintf(b, "@@ -1,%d +0,0 @@\n", spec.deletions)
		for i := range spec.deletions {
			fmt.Fprintf(b, "-deleted_line_%d\n", i)
		}
	default:
		b.WriteString("index 1111111..2222222 100644\n")
		fmt.Fprintf(b, "--- a/%s\n+++ b/%s\n", spec.path, spec.path)
		fmt.Fprintf(b, "@@ -1,%d +1,%d @@\n", spec.deletions+1, spec.additions+1)
		b.WriteString(" context_line\n")
		for i := range spec.deletions {
			fmt.Fprintf(b, "-old_line_%d\n", i)
		}
		for i := range spec.additions {
			fmt.Fprintf(b, "+new_line_%d\n", i)
		}
	}
}

func buildSyntheticMultiFileDiff(t *rapid.T) (string, []diffFileSpec) {
	nFiles := rapid.IntRange(1, 8).Draw(t, "nFiles")
	specs := make([]diffFileSpec, 0, nFiles)
	var b strings.Builder
	for i := range nFiles {
		dir := rapid.StringMatching(`[a-z]{1,6}`).Draw(t, fmt.Sprintf("dir%d", i))
		name := rapid.StringMatching(`[a-z0-9_-]{1,8}`).Draw(t, fmt.Sprintf("name%d", i))
		binary := rapid.Bool().Draw(t, fmt.Sprintf("bin%d", i))
		status := rapid.SampledFrom([]string{"added", "deleted", "modified"}).Draw(t, fmt.Sprintf("st%d", i))
		ext := ".go"
		if binary {
			ext = ".bin"
		}
		spec := diffFileSpec{
			path:   fmt.Sprintf("%s/%s_%d%s", dir, name, i, ext),
			status: status,
			binary: binary,
		}
		if !binary {
			spec.hunks = 1
			switch status {
			case "added":
				spec.additions = rapid.IntRange(1, 6).Draw(t, fmt.Sprintf("add%d", i))
			case "deleted":
				spec.deletions = rapid.IntRange(1, 6).Draw(t, fmt.Sprintf("del%d", i))
			default:
				spec.additions = rapid.IntRange(1, 5).Draw(t, fmt.Sprintf("add%d", i))
				spec.deletions = rapid.IntRange(1, 5).Draw(t, fmt.Sprintf("del%d", i))
			}
		}
		appendSyntheticDiffFile(&b, spec)
		specs = append(specs, spec)
	}
	return b.String(), specs
}

func TestParseUnifiedDiffRapidStatusesPreserved(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		raw, specs := buildSyntheticMultiFileDiff(rt)
		files, truncated, err := parseUnifiedDiff(raw, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
		if err != nil {
			rt.Fatalf("parseUnifiedDiff error on valid synthetic diff: %v\n%s", err, raw)
		}
		if truncated {
			rt.Fatalf("unexpected truncation for small synthetic diff")
		}
		if len(files) != len(specs) {
			rt.Fatalf("file count=%d want=%d", len(files), len(specs))
		}
		assertPatchFilesInvariants(rt, files, truncated, defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)

		for i, want := range specs {
			got := files[i]
			if got.Path != want.path || got.Status != want.status || got.Binary != want.binary {
				rt.Fatalf("files[%d] mismatch:\ngot:  %+v\nwant: %+v", i, got, want)
			}
			if got.Additions != want.additions || got.Deletions != want.deletions {
				rt.Fatalf("files[%d] counts mismatch: got=+%d/-%d want=+%d/-%d",
					i, got.Additions, got.Deletions, want.additions, want.deletions)
			}
			gotHunks := strings.Count(got.Patch, "@@ ")
			if gotHunks != want.hunks {
				rt.Fatalf("files[%d] hunks=%d want=%d (binary=%v)", i, gotHunks, want.hunks, want.binary)
			}
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestParseUnifiedDiffRapidTruncatedAndArbitraryNoPanic(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		var raw string
		if rapid.Bool().Draw(rt, "useTruncatedValid") {
			full, _ := buildSyntheticMultiFileDiff(rt)
			cut := rapid.IntRange(0, len(full)).Draw(rt, "cut")
			raw = full[:cut]
		} else {
			tokens := []string{
				"diff --git a/x b/x\n",
				"--- a/x\n+++ b/x\n",
				"@@ -1,2 +1,2 @@\n",
				"+line\n",
				"-line\n",
				" context\n",
				"Binary files a/x and b/x differ\n",
				"old mode 100644\nnew mode 100755\n",
				`\ No newline at end of file` + "\n",
				rapid.StringN(0, 40, -1).Draw(rt, "noise"),
			}
			nTok := rapid.IntRange(0, 10).Draw(rt, "nTok")
			var b strings.Builder
			for i := range nTok {
				b.WriteString(rapid.SampledFrom(tokens).Draw(rt, fmt.Sprintf("tok%d", i)))
			}
			raw = b.String()
		}

		maxTotal := rapid.IntRange(1, 2048).Draw(rt, "maxTotal")
		maxFile := rapid.IntRange(1, 1024).Draw(rt, "maxFile")
		files, truncated, err := parseUnifiedDiff(raw, maxTotal, maxFile)
		if err != nil {
			return
		}
		assertPatchFilesInvariants(rt, files, truncated, maxTotal, maxFile)
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestParseUnifiedDiffRapidBuiltBundleAndByteCaps(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		lineLen := rapid.IntRange(110, 180).Draw(rt, "lineLen")
		nLines := rapid.IntRange(45, 80).Draw(rt, "nLines")
		var b strings.Builder
		b.WriteString("diff --git a/internal/desk/ui/app.js b/internal/desk/ui/app.js\n")
		b.WriteString("new file mode 100644\nindex 0000000..1111111\n")
		b.WriteString("--- /dev/null\n+++ b/internal/desk/ui/app.js\n")
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", nLines)
		payload := strings.Repeat("a", lineLen)
		for range nLines {
			b.WriteString("+" + payload + "\n")
		}

		files, totalTruncated, err := parseUnifiedDiff(b.String(), defaultMaxDiffTotalBytes, defaultMaxDiffFileBytes)
		if err != nil {
			rt.Fatalf("parseUnifiedDiff failed: %v", err)
		}
		if len(files) != 1 {
			rt.Fatalf("expected 1 file, got %d", len(files))
		}
		pf := files[0]
		if !pf.Truncated || len(pf.Patch) > defaultMaxBuiltFileBytes {
			rt.Fatalf("built bundle cap violated: truncated=%v len=%d cap=%d",
				pf.Truncated, len(pf.Patch), defaultMaxBuiltFileBytes)
		}
		if totalTruncated {
			rt.Fatalf("totalTruncated should be false when only per-file built bundle cap tripped")
		}
		if pf.Additions != nLines || pf.Status != "added" {
			rt.Fatalf("metadata lost on truncated bundle: status=%q additions=%d want=%d",
				pf.Status, pf.Additions, nLines)
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

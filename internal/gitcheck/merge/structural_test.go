package merge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

func writeMockMergiraf(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mergiraf")
	script := "#!/bin/sh\nset -eu\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatalf("write mock mergiraf: %v", err)
	}
	return path
}

func TestSupportsStructuralMerge(t *testing.T) {
	t.Parallel()

	supported := []string{
		"main.go",
		"src/app.ts",
		"src/view.tsx",
		"web/index.js",
		"web/widget.jsx",
		"config/settings.json",
		"deploy/service.yaml",
		"deploy/pipeline.yml",
		"ios/App.swift",
		"crate/lib.rs",
		"src/Main.java",
		"scripts/tool.py",
		"UPPER/FILE.GO",
		"UPPER/DATA.YAML",
	}
	for _, p := range supported {
		if !SupportsStructuralMerge(p) {
			t.Errorf("SupportsStructuralMerge(%q) = false, want true", p)
		}
	}

	unsupported := []string{
		"README.txt",
		"archive.bin",
		"notes.md",
		"Makefile",
		".gitignore",
		"image.png",
		"archive.tar.gz",
		"",
	}
	for _, p := range unsupported {
		if SupportsStructuralMerge(p) {
			t.Errorf("SupportsStructuralMerge(%q) = true, want false", p)
		}
	}
}

func TestStructuralMergerDisabledAndNil(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var nilMerger *StructuralMerger
	res, err := nilMerger.TryResolveFile(ctx, "main.go", []byte("a"), []byte("b"), []byte("c"))
	if err != nil || res.Resolved || res.FallbackReason != FallbackDisabled || res.Tool != StructuralToolMergiraf {
		t.Fatalf("nil merger: got (%+v, %v), want disabled fallback", res, err)
	}

	disabled := NewStructuralMerger(StructuralMergeConfig{Enabled: false, Binary: "/bin/true"})
	res, err = disabled.TryResolveFile(ctx, "main.go", []byte("a"), []byte("b"), []byte("c"))
	if err != nil || res.Resolved || res.FallbackReason != FallbackDisabled || res.Tool != StructuralToolMergiraf {
		t.Fatalf("disabled merger: got (%+v, %v), want disabled fallback", res, err)
	}
}

func TestStructuralMergerUnavailableBinary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	missingPath := filepath.Join(t.TempDir(), "no-such-mergiraf")
	merger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  missingPath,
		Timeout: time.Second,
		Enabled: true,
	})
	if merger.Available() {
		t.Fatal("expected Available()=false for missing binary")
	}

	res, err := merger.TryResolveFile(ctx, "pkg/service.go", []byte("base\n"), []byte("ours\n"), []byte("theirs\n"))
	if err != nil {
		t.Fatalf("expected nil error on missing binary, got %v", err)
	}
	if res.Resolved || res.FallbackReason != FallbackUnavailable || res.Tool != StructuralToolMergiraf {
		t.Fatalf("got %+v, want Resolved=false FallbackReason=%q Tool=%q", res, FallbackUnavailable, StructuralToolMergiraf)
	}
}

func TestStructuralMergerUnsupportedExtension(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	mockBin := writeMockMergiraf(t, `exit 99`)
	merger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  mockBin,
		Timeout: time.Second,
		Enabled: true,
	})

	for _, relPath := range []string{"docs/notes.txt", "assets/data.bin", "Makefile"} {
		res, err := merger.TryResolveFile(ctx, relPath, []byte("base"), []byte("ours"), []byte("theirs"))
		if err != nil {
			t.Fatalf("%s: unexpected error %v", relPath, err)
		}
		if res.Resolved || res.FallbackReason != FallbackUnsupportedExt || res.Tool != StructuralToolMergiraf {
			t.Fatalf("%s: got %+v, want unsupported_ext fallback", relPath, res)
		}
	}

	custom := NewStructuralMerger(StructuralMergeConfig{
		Binary:     mockBin,
		Timeout:    time.Second,
		Enabled:    true,
		Extensions: map[string]bool{".go": true},
	})
	res, err := custom.TryResolveFile(ctx, "app.ts", []byte("a"), []byte("b"), []byte("c"))
	if err != nil || res.Resolved || res.FallbackReason != FallbackUnsupportedExt {
		t.Fatalf("custom extension filter: got (%+v, %v), want unsupported_ext", res, err)
	}
}

func TestStructuralMergerMockSuccessPreservesExtensionAndArgs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	argsLog := filepath.Join(t.TempDir(), "args.txt")
	mockBin := writeMockMergiraf(t, `
printf '%s\n' "$*" > `+argsLog+`
if [ "$1" != "merge" ] || [ "$5" != "-o" ]; then
  exit 2
fi
out="$6"
cat "$3" "$4" > "$out"
exit 0
`)

	merger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  mockBin,
		Timeout: DefaultStructuralMergeTimeout,
		Enabled: true,
	})
	if !merger.Available() {
		t.Fatal("expected Available()=true for executable mock")
	}

	base := []byte("package p\n")
	ours := []byte("package p\n// ours\n")
	theirs := []byte("// theirs\n")
	res, err := merger.TryResolveFile(ctx, "internal/app.go", base, ours, theirs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "package p\n// ours\n// theirs\n"
	if !res.Resolved || res.FallbackReason != "" || res.Tool != StructuralToolMergiraf || string(res.Content) != want {
		t.Fatalf("got %+v (content=%q), want resolved content=%q", res, string(res.Content), want)
	}

	recorded, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	fields := strings.Fields(string(recorded))
	if len(fields) != 6 || fields[0] != "merge" || fields[4] != "-o" {
		t.Fatalf("unexpected invocation args: %q", string(recorded))
	}
	for _, idx := range []int{1, 2, 3, 5} {
		if filepath.Ext(fields[idx]) != ".go" {
			t.Fatalf("arg %d (%q) lost .go extension", idx, fields[idx])
		}
	}
}

func TestStructuralMergerMockConflictExit1(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	mockBin := writeMockMergiraf(t, `
out="$6"
printf '<<<<<<< ours\nfoo\n=======\nbar\n>>>>>>> theirs\n' > "$out"
exit 1
`)
	merger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  mockBin,
		Timeout: DefaultStructuralMergeTimeout,
		Enabled: true,
	})

	res, err := merger.TryResolveFile(ctx, "a.go", []byte("base\n"), []byte("foo\n"), []byte("bar\n"))
	if err != nil {
		t.Fatalf("expected nil error on conflict fallback, got %v", err)
	}
	if res.Resolved || res.FallbackReason != FallbackConflict || len(res.Content) != 0 {
		t.Fatalf("got %+v, want conflict fallback", res)
	}
}

func TestStructuralMergerRejectsInvalidOutputFailClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	cases := []struct {
		name   string
		script string
	}{
		{
			name:   "left conflict marker",
			script: `printf 'package p\n<<<<<<< ours\nvar a = 1\n' > "$6"; exit 0`,
		},
		{
			name:   "middle conflict marker",
			script: `printf 'package p\n=======\nvar a = 1\n' > "$6"; exit 0`,
		},
		{
			name:   "right conflict marker",
			script: `printf 'package p\n>>>>>>> theirs\n' > "$6"; exit 0`,
		},
		{
			name:   "empty output for non-empty inputs",
			script: `: > "$6"; exit 0`,
		},
		{
			name:   "missing output file",
			script: `exit 0`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mockBin := writeMockMergiraf(t, tc.script)
			merger := NewStructuralMerger(StructuralMergeConfig{
				Binary:  mockBin,
				Timeout: 2 * time.Second,
				Enabled: true,
			})
			res, err := merger.TryResolveFile(ctx, "pkg/code.go", []byte("base\n"), []byte("ours\n"), []byte("theirs\n"))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Resolved || res.FallbackReason != FallbackInvalidOutput || len(res.Content) != 0 {
				t.Fatalf("got %+v, want invalid_output fallback", res)
			}
		})
	}
}

func TestStructuralMergerMockTimeoutAndExitError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	slowBin := writeMockMergiraf(t, `sleep 5; printf 'ok\n' > "$6"; exit 0`)
	slowMerger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  slowBin,
		Timeout: 120 * time.Millisecond,
		Enabled: true,
	})
	start := time.Now()
	res, err := slowMerger.TryResolveFile(ctx, "slow.ts", []byte("a"), []byte("b"), []byte("c"))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Resolved || res.FallbackReason != FallbackTimeout {
		t.Fatalf("got %+v, want timeout fallback", res)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}

	crashBin := writeMockMergiraf(t, `exit 2`)
	crashMerger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  crashBin,
		Timeout: DefaultStructuralMergeTimeout,
		Enabled: true,
	})
	res, err = crashMerger.TryResolveFile(ctx, "crash.py", []byte("a"), []byte("b"), []byte("c"))
	if err != nil || res.Resolved || res.FallbackReason != FallbackError {
		t.Fatalf("crash exit 2: got (%+v, %v), want error fallback", res, err)
	}
}

func TestDetectMergiraf(t *testing.T) {
	emptyBinDir := t.TempDir()
	t.Setenv("PATH", emptyBinDir)

	if path, ok := DetectMergiraf(t.Context()); ok || path != "" {
		t.Fatalf("expected DetectMergiraf=false on empty PATH, got (%q, %v)", path, ok)
	}

	fakeBin := filepath.Join(emptyBinDir, "mergiraf")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path, ok := DetectMergiraf(t.Context())
	if !ok || path != fakeBin {
		t.Fatalf("expected DetectMergiraf=(%q, true), got (%q, %v)", fakeBin, path, ok)
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if gotPath, gotOK := DetectMergiraf(canceled); gotOK || gotPath != "" {
		t.Fatalf("expected canceled DetectMergiraf=false, got (%q, %v)", gotPath, gotOK)
	}
}

func initConflictRepo(t *testing.T, baseFiles, mainFiles, featFiles map[string]string) (Engine, string, string) {
	t.Helper()
	ctx := t.Context()
	eng := Engine{Repo: gitcmd.Repo{Key: "repo", Path: t.TempDir(), Branch: "main"}}
	git := func(args ...string) string {
		t.Helper()
		out, err := eng.Run(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	applyFiles := func(files map[string]string) {
		t.Helper()
		for rel, content := range files {
			full := filepath.Join(eng.Path, rel)
			if content == "__DELETE__" {
				if err := os.Remove(full); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "-A")
	}

	git("init", "--template=", "-b", "main")
	applyFiles(baseFiles)
	git("commit", "-m", "base")

	git("switch", "-c", "feat/structural")
	applyFiles(featFiles)
	git("commit", "-m", "feat")
	featSHA := git("rev-parse", "HEAD")

	git("switch", "main")
	applyFiles(mainFiles)
	git("commit", "-m", "main")
	mainSHA := git("rev-parse", "HEAD")

	git("switch", "feat/structural")
	return eng, mainSHA, featSHA
}

func TestWriteMergeTreeWithStructuralResolvesConflictContactlessly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	eng, mainSHA, featSHA := initConflictRepo(t,
		map[string]string{
			"pkg/a.go": "package pkg\n\nimport \"fmt\"\n",
			"keep.txt": "base\n",
		},
		map[string]string{
			"pkg/a.go": "package pkg\n\nimport \"os\"\n",
			"main.txt": "from-main\n",
		},
		map[string]string{
			"pkg/a.go": "package pkg\n\nimport \"strings\"\n",
			"feat.txt": "from-feat\n",
		},
	)

	// Without structural merger, standard 3-way merge reports the exact conflict error.
	if _, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, nil); err == nil {
		t.Fatal("expected conflict error when structural merger is nil")
	}

	resolvedBody := "package pkg\n\nimport (\n\t\"os\"\n\t\"strings\"\n)\n"
	mockBin := writeMockMergiraf(t, `cat <<'EOF' > "$6"
`+resolvedBody+`EOF
exit 0
`)
	merger := NewStructuralMerger(StructuralMergeConfig{
		Binary:  mockBin,
		Timeout: DefaultStructuralMergeTimeout,
		Enabled: true,
	})

	treeOID, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, merger)
	if err != nil {
		t.Fatalf("WriteMergeTreeWithStructural failed: %v", err)
	}
	if err := eng.VerifyTreeOID(ctx, treeOID); err != nil {
		t.Fatalf("VerifyTreeOID(%s): %v", treeOID, err)
	}

	gotA, err := eng.Blob(ctx, treeOID, "pkg/a.go")
	if err != nil || string(gotA) != resolvedBody {
		t.Fatalf("merged pkg/a.go = %q (err=%v), want %q", string(gotA), err, resolvedBody)
	}
	gotMain, err := eng.Blob(ctx, treeOID, "main.txt")
	if err != nil || string(gotMain) != "from-main\n" {
		t.Fatalf("merged main.txt = %q (err=%v)", string(gotMain), err)
	}
	gotFeat, err := eng.Blob(ctx, treeOID, "feat.txt")
	if err != nil || string(gotFeat) != "from-feat\n" {
		t.Fatalf("merged feat.txt = %q (err=%v)", string(gotFeat), err)
	}

	// Verify refs and checkout were untouched.
	if head, err := eng.Head(ctx, "main"); err != nil || head != mainSHA {
		t.Fatalf("main ref changed: got %s want %s", head, mainSHA)
	}
	if branch, err := eng.Run(ctx, "branch", "--show-current"); err != nil || branch != "feat/structural" {
		t.Fatalf("checkout branch changed: got %q err=%v", branch, err)
	}
}

func TestWriteMergeTreeWithStructuralFallsBackFailClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("partial multi-file resolution rolls back to conflict", func(t *testing.T) {
		t.Parallel()
		eng, mainSHA, featSHA := initConflictRepo(t,
			map[string]string{"a.go": "base-a\n", "b.go": "base-b\n"},
			map[string]string{"a.go": "main-a\n", "b.go": "main-b\n"},
			map[string]string{"a.go": "feat-a\n", "b.go": "feat-b\n"},
		)
		// Resolve a.go cleanly, fail on b.go (detected by content).
		mockBin := writeMockMergiraf(t, `
if grep -q "base-b" "$2"; then
  exit 1
fi
printf 'merged-a\n' > "$6"
exit 0
`)
		merger := NewStructuralMerger(StructuralMergeConfig{Binary: mockBin, Timeout: DefaultStructuralMergeTimeout, Enabled: true})
		if _, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, merger); err == nil {
			t.Fatal("expected conflict fallback when one file remains unresolved")
		}
	})

	t.Run("conflict markers on exit 0 roll back to conflict", func(t *testing.T) {
		t.Parallel()
		eng, mainSHA, featSHA := initConflictRepo(t,
			map[string]string{"a.go": "base\n"},
			map[string]string{"a.go": "main\n"},
			map[string]string{"a.go": "feat\n"},
		)
		mockBin := writeMockMergiraf(t, `printf '<<<<<<< ours\nmain\n=======\nfeat\n>>>>>>> theirs\n' > "$6"; exit 0`)
		merger := NewStructuralMerger(StructuralMergeConfig{Binary: mockBin, Timeout: DefaultStructuralMergeTimeout, Enabled: true})
		if _, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, merger); err == nil {
			t.Fatal("expected conflict fallback when mock emits conflict markers")
		}
	})

	t.Run("delete modify conflict never uses structural merge", func(t *testing.T) {
		t.Parallel()
		eng, mainSHA, featSHA := initConflictRepo(t,
			map[string]string{"a.go": "base\n"},
			map[string]string{"a.go": "__DELETE__"},
			map[string]string{"a.go": "feat\n"},
		)
		marker := filepath.Join(t.TempDir(), "invoked")
		mockBin := writeMockMergiraf(t, `touch `+marker+`; printf 'ok\n' > "$6"; exit 0`)
		merger := NewStructuralMerger(StructuralMergeConfig{Binary: mockBin, Timeout: DefaultStructuralMergeTimeout, Enabled: true})
		if _, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, merger); err == nil {
			t.Fatal("expected conflict fallback for delete/modify conflict")
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("structural merger must not run for delete/modify conflicts")
		}
	})

	t.Run("clean three-way merge never invokes structural merger", func(t *testing.T) {
		t.Parallel()
		eng, mainSHA, featSHA := initConflictRepo(t,
			map[string]string{"base.go": "package p\n"},
			map[string]string{"main.go": "package p\n"},
			map[string]string{"feat.go": "package p\n"},
		)
		marker := filepath.Join(t.TempDir(), "invoked")
		mockBin := writeMockMergiraf(t, `touch `+marker+`; exit 99`)
		merger := NewStructuralMerger(StructuralMergeConfig{Binary: mockBin, Timeout: DefaultStructuralMergeTimeout, Enabled: true})
		treeOID, err := eng.WriteMergeTreeWithStructural(ctx, mainSHA, featSHA, merger)
		if err != nil || eng.VerifyTreeOID(ctx, treeOID) != nil {
			t.Fatalf("clean merge failed: treeOID=%q err=%v", treeOID, err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("structural merger must not run when git merge-tree succeeds cleanly")
		}
	})
}

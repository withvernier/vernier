package merge

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func sampleRenameGoFile(includeLegacy bool, handleComment string) string {
	var b strings.Builder
	b.WriteString("package sample\n\n")
	for i, ch := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L"} {
		fmt.Fprintf(&b, "func Helper%s() int {\n\treturn %d\n}\n\n", ch, i+1)
	}
	if includeLegacy {
		b.WriteString("func LegacyBypass() bool {\n\treturn true\n}\n\n")
	}
	fmt.Fprintf(&b, "// %s\nfunc Handle() string {\n\treturn \"ok\"\n}\n", handleComment)
	return b.String()
}

func TestWriteMergeTreeWithStructuralRenameResolvesTrueAncestor(t *testing.T) {
	t.Parallel()

	baseBody := sampleRenameGoFile(true, "base comment")
	mainBody := sampleRenameGoFile(false, "main comment")
	featBody := sampleRenameGoFile(true, "feat comment")
	mergedWithoutLegacy := sampleRenameGoFile(false, "main + feat comment")

	cases := []struct {
		name      string
		mainFiles map[string]string
		featFiles map[string]string
	}{
		{
			name: "both sides rename old.go to new.go",
			mainFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": mainBody,
			},
			featFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": featBody,
			},
		},
		{
			name: "ours renames old.go to new.go while theirs edits old.go",
			mainFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": mainBody,
			},
			featFiles: map[string]string{
				"old.go": featBody,
			},
		},
		{
			name: "theirs renames old.go to new.go while ours edits old.go",
			mainFiles: map[string]string{
				"old.go": mainBody,
			},
			featFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": featBody,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			eng, mainSHA, featSHA := initConflictRepo(t,
				map[string]string{"old.go": baseBody},
				tc.mainFiles,
				tc.featFiles,
			)

			var gotPath string
			var gotBase, gotOurs, gotTheirs string
			fake := &fakeStructuralResolver{
				available: true,
				resolveFn: func(_ context.Context, relPath string, base, ours, theirs []byte) (StructuralMergeResult, error) {
					gotPath = relPath
					gotBase = string(base)
					gotOurs = string(ours)
					gotTheirs = string(theirs)
					// Preserve deletion only when LegacyBypass is present in base.
					if !strings.Contains(gotBase, "func LegacyBypass()") {
						return StructuralMergeResult{
							Resolved: true,
							Content:  []byte(sampleRenameGoFile(true, "main + feat comment")),
							Tool:     StructuralToolMergiraf,
						}, nil
					}
					return StructuralMergeResult{
						Resolved: true,
						Content:  []byte(mergedWithoutLegacy),
						Tool:     StructuralToolMergiraf,
					}, nil
				},
			}
			metrics := NewStructuralMergeMetrics()
			ctx := WithStructuralMergeMetrics(WithStructuralMerger(t.Context(), fake), metrics)

			treeOID, err := eng.writeMergeTree(ctx, mainSHA, featSHA)
			if err != nil {
				t.Fatalf("writeMergeTree failed: %v", err)
			}
			if gotPath != "new.go" {
				t.Fatalf("resolver path = %q, want %q", gotPath, "new.go")
			}
			if gotBase != baseBody {
				t.Fatalf("resolver received wrong base (len=%d, want len=%d)", len(gotBase), len(baseBody))
			}
			if gotOurs != mainBody || gotTheirs != featBody {
				t.Fatalf("resolver inputs mismatch: oursMatch=%v theirsMatch=%v", gotOurs == mainBody, gotTheirs == featBody)
			}

			mergedBlob, err := eng.Blob(ctx, treeOID, "new.go")
			if err != nil {
				t.Fatalf("read merged new.go: %v", err)
			}
			if strings.Contains(string(mergedBlob), "func LegacyBypass()") {
				t.Fatalf("deleted LegacyBypass() was resurrected in merged new.go")
			}
			if _, err := eng.Blob(ctx, treeOID, "old.go"); err == nil {
				t.Fatalf("stale old.go still exists in merged tree %s", treeOID)
			}

			wantMetrics := StructuralMergeSnapshot{Attempts: 1, Resolved: 1, Fallbacks: 0, Errors: 0}
			if snap := metrics.Snapshot(); snap != wantMetrics {
				t.Fatalf("metrics = %+v, want %+v", snap, wantMetrics)
			}
		})
	}
}

func TestWriteMergeTreeWithStructuralMissingStage1FailsClosed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		baseFiles map[string]string
		mainFiles map[string]string
		featFiles map[string]string
	}{
		{
			name:      "add/add without common ancestor",
			baseFiles: map[string]string{"keep.go": "package p\n"},
			mainFiles: map[string]string{"new.go": "package p\nfunc F() int { return 1 }\n"},
			featFiles: map[string]string{"new.go": "package p\nfunc F() int { return 2 }\n"},
		},
		{
			name: "rename/rename 2to1 from two distinct ancestors",
			baseFiles: map[string]string{
				"a.go": sampleRenameGoFile(true, "base a"),
				"b.go": strings.ReplaceAll(sampleRenameGoFile(true, "base b"), "Helper", "Other"),
			},
			mainFiles: map[string]string{
				"a.go":   "__DELETE__",
				"new.go": sampleRenameGoFile(false, "main a"),
			},
			featFiles: map[string]string{
				"b.go":   "__DELETE__",
				"new.go": strings.ReplaceAll(sampleRenameGoFile(true, "feat b"), "Helper", "Other"),
			},
		},
		{
			name: "low similarity rename falls back fail-closed instead of empty base",
			baseFiles: map[string]string{
				"old.go": "package p\nfunc LegacyBypass() bool { return true }\nfunc Orig() int { return 1 }\n",
			},
			mainFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": "package p\n// totally rewritten main implementation\nfunc Alpha() string { return \"a\" }\nfunc Beta() string { return \"b\" }\nfunc Gamma() string { return \"c\" }\n",
			},
			featFiles: map[string]string{
				"old.go": "__DELETE__",
				"new.go": "package p\n// totally rewritten feat implementation\nfunc LegacyBypass() bool { return true }\nfunc Delta() string { return \"d\" }\nfunc Epsilon() string { return \"e\" }\n",
			},
		},
		{
			name: "rename/rename 1to2 ambiguous target paths",
			baseFiles: map[string]string{
				"old.go": sampleRenameGoFile(true, "base"),
			},
			mainFiles: map[string]string{
				"old.go": "__DELETE__",
				"a.go":   sampleRenameGoFile(false, "main"),
			},
			featFiles: map[string]string{
				"old.go": "__DELETE__",
				"b.go":   sampleRenameGoFile(true, "feat"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			eng, mainSHA, featSHA := initConflictRepo(t, tc.baseFiles, tc.mainFiles, tc.featFiles)
			fake := &fakeStructuralResolver{
				available: true,
				resolveFn: func(_ context.Context, _ string, _, _, _ []byte) (StructuralMergeResult, error) {
					return StructuralMergeResult{
						Resolved: true,
						Content:  []byte("package p\n"),
						Tool:     StructuralToolMergiraf,
					}, nil
				},
			}
			metrics := NewStructuralMergeMetrics()
			ctx := WithStructuralMergeMetrics(WithStructuralMerger(t.Context(), fake), metrics)

			_, err := eng.writeMergeTree(ctx, mainSHA, featSHA)
			if err == nil || !strings.Contains(err.Error(), "обнаружен конфликт") {
				t.Fatalf("expected 3-way conflict fallback, got err=%v", err)
			}
			if fake.calls.Load() != 0 {
				t.Fatalf("resolver must not be invoked without stage 1 ancestor, calls=%d", fake.calls.Load())
			}
			wantMetrics := StructuralMergeSnapshot{Attempts: 1, Resolved: 0, Fallbacks: 1, Errors: 0}
			if snap := metrics.Snapshot(); snap != wantMetrics {
				t.Fatalf("metrics = %+v, want %+v", snap, wantMetrics)
			}
		})
	}
}

func TestParseMergeTreeConflictStagesValidation(t *testing.T) {
	t.Parallel()

	const (
		treeOID   = "1111111111111111111111111111111111111111"
		baseOID   = "2222222222222222222222222222222222222222"
		oursOID   = "3333333333333333333333333333333333333333"
		theirsOID = "4444444444444444444444444444444444444444"
	)

	validOut := []byte(strings.Join([]string{
		treeOID,
		"100644 " + baseOID + " 1\tdir/new file.go",
		"100644 " + oursOID + " 2\tdir/new file.go",
		"100644 " + theirsOID + " 3\tdir/new file.go",
		"",
	}, "\x00"))
	got, ok := parseMergeTreeConflictStages(validOut, treeOID, []string{"dir/new file.go"})
	if !ok {
		t.Fatal("expected valid 3-stage output to parse")
	}
	entry := got["dir/new file.go"]
	if !entry.isThreeWayRegularBlob() || entry.base.oid != baseOID || entry.ours.oid != oursOID || entry.theirs.oid != theirsOID {
		t.Fatalf("unexpected parsed stages: %+v", entry)
	}

	invalidCases := []struct {
		name  string
		out   []byte
		paths []string
	}{
		{
			name:  "tree OID mismatch",
			out:   []byte(baseOID + "\x00100644 " + baseOID + " 1\ta.go\x00"),
			paths: []string{"a.go"},
		},
		{
			name:  "duplicate stage",
			out:   []byte(treeOID + "\x00100644 " + baseOID + " 1\ta.go\x00100644 " + oursOID + " 1\ta.go\x00"),
			paths: []string{"a.go"},
		},
		{
			name:  "invalid stage number",
			out:   []byte(treeOID + "\x00100644 " + baseOID + " 4\ta.go\x00"),
			paths: []string{"a.go"},
		},
		{
			name:  "invalid oid",
			out:   []byte(treeOID + "\x00100644 not-a-sha 1\ta.go\x00"),
			paths: []string{"a.go"},
		},
		{
			name:  "missing expected path",
			out:   []byte(treeOID + "\x00100644 " + baseOID + " 1\ta.go\x00"),
			paths: []string{"a.go", "b.go"},
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, ok := parseMergeTreeConflictStages(tc.out, treeOID, tc.paths); ok {
				t.Fatalf("expected parse failure for %s", tc.name)
			}
		})
	}
}

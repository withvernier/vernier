package merge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type fakeStructuralResolver struct {
	available bool
	calls     atomic.Int64
	resolveFn func(ctx context.Context, relPath string, base, ours, theirs []byte) (StructuralMergeResult, error)
}

func (f *fakeStructuralResolver) Available() bool {
	return f.available
}

func (f *fakeStructuralResolver) SupportsPath(relPath string) bool {
	return SupportsStructuralMerge(relPath)
}

func (f *fakeStructuralResolver) TryResolveFile(
	ctx context.Context,
	relPath string,
	base, ours, theirs []byte,
) (StructuralMergeResult, error) {
	f.calls.Add(1)
	if f.resolveFn == nil {
		return StructuralMergeResult{Resolved: false, Tool: StructuralToolMergiraf, FallbackReason: FallbackConflict}, nil
	}
	return f.resolveFn(ctx, relPath, base, ours, theirs)
}

func TestResolveOptInStructuralMerger(t *testing.T) {
	t.Parallel()

	t.Run("disabled by default or falsey values without probing PATH", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{"", "0", "false", "FALSE", "no", "off", "disabled", "  "} {
			probed := false
			env := func(key string) string {
				if key == EnvStructuralMerge {
					return raw
				}
				return ""
			}
			lookPath := func(string) (string, error) {
				probed = true
				return "/usr/local/bin/mergiraf", nil
			}
			if got := ResolveOptInStructuralMerger(env, lookPath); got != nil {
				t.Fatalf("value %q: expected nil merger, got %+v", raw, got)
			}
			if probed {
				t.Fatalf("value %q: lookPath must not be called when opt-in is disabled", raw)
			}
		}
	})

	t.Run("enabled truthy values resolve mergiraf binary", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{"1", "true", "TRUE", "yes", "Yes", "on", " ON "} {
			var lookedUp string
			env := func(key string) string {
				if key == EnvStructuralMerge {
					return raw
				}
				return ""
			}
			lookPath := func(name string) (string, error) {
				lookedUp = name
				return "/opt/bin/mergiraf", nil
			}
			merger := ResolveOptInStructuralMerger(env, lookPath)
			if merger == nil {
				t.Fatalf("value %q: expected non-nil merger", raw)
			}
			if lookedUp != StructuralToolMergiraf {
				t.Fatalf("value %q: looked up %q, want %q", raw, lookedUp, StructuralToolMergiraf)
			}
			if !merger.Enabled() || !merger.Available() {
				t.Fatalf("value %q: expected enabled and available merger", raw)
			}
		}
	})

	t.Run("enabled with missing binary returns safe nil fallback", func(t *testing.T) {
		t.Parallel()
		env := func(key string) string {
			if key == EnvStructuralMerge {
				return "1"
			}
			return ""
		}
		lookPath := func(string) (string, error) {
			return "", exec.ErrNotFound
		}
		if got := ResolveOptInStructuralMerger(env, lookPath); got != nil {
			t.Fatalf("expected nil fallback when binary is missing, got %+v", got)
		}
	})

	t.Run("honors VRN_MERGIRAF_BIN override", func(t *testing.T) {
		t.Parallel()
		const customBin = "/custom/tools/mergiraf"
		var lookedUp string
		env := func(key string) string {
			switch key {
			case EnvStructuralMerge:
				return "true"
			case EnvMergirafBin:
				return customBin
			default:
				return ""
			}
		}
		lookPath := func(name string) (string, error) {
			lookedUp = name
			return name, nil
		}
		merger := ResolveOptInStructuralMerger(env, lookPath)
		if merger == nil || !merger.Available() || lookedUp != customBin {
			t.Fatalf("custom bin override failed: merger=%v lookedUp=%q", merger, lookedUp)
		}
	})
}

func TestStructuralMergeMetricsConcurrentAndReset(t *testing.T) {
	t.Parallel()

	m := NewStructuralMergeMetrics()
	if snap := m.Snapshot(); snap != (StructuralMergeSnapshot{}) {
		t.Fatalf("fresh metrics snapshot = %+v, want zero", snap)
	}

	var wg sync.WaitGroup
	const workers = 8
	const perWorker = 50
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				m.RecordAttempt()
				m.RecordResolved()
				m.RecordFallback()
				m.RecordError()
			}
		}()
	}
	wg.Wait()

	want := StructuralMergeSnapshot{
		Attempts:  workers * perWorker,
		Resolved:  workers * perWorker,
		Fallbacks: workers * perWorker,
		Errors:    workers * perWorker,
	}
	got := m.Snapshot()
	if got != want {
		t.Fatalf("concurrent snapshot = %+v, want %+v", got, want)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	wantJSON := `{"attempts":400,"resolved":400,"fallbacks":400,"errors":400}`
	if string(encoded) != wantJSON {
		t.Fatalf("snapshot json = %s, want %s", string(encoded), wantJSON)
	}

	m.ResetForTest()
	if snap := m.Snapshot(); snap != (StructuralMergeSnapshot{}) {
		t.Fatalf("after ResetForTest = %+v, want zero", snap)
	}

	var nilMetrics *StructuralMergeMetrics
	nilMetrics.RecordAttempt()
	nilMetrics.RecordResolved()
	nilMetrics.RecordFallback()
	nilMetrics.RecordError()
	nilMetrics.ResetForTest()
	if snap := nilMetrics.Snapshot(); snap != (StructuralMergeSnapshot{}) {
		t.Fatalf("nil metrics snapshot = %+v, want zero", snap)
	}
}

func TestWriteMergeTreeDefaultOptOutDoesNotInvokeMergiraf(t *testing.T) {
	eng, mainSHA, featSHA := initConflictRepo(t,
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"fmt\"\n"},
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"os\"\n"},
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"strings\"\n"},
	)

	marker := filepath.Join(t.TempDir(), "invoked")
	mockBin := writeMockMergiraf(t, `touch `+marker+`; printf 'package pkg\n' > "$6"; exit 0`)
	t.Setenv(EnvMergirafBin, mockBin)

	for _, envVal := range []string{"", "0"} {
		t.Setenv(EnvStructuralMerge, envVal)
		metrics := NewStructuralMergeMetrics()
		ctx := WithStructuralMergeMetrics(t.Context(), metrics)

		_, err := eng.writeMergeTree(ctx, mainSHA, featSHA)
		if err == nil || !strings.Contains(err.Error(), "обнаружен конфликт") {
			t.Fatalf("VRN_STRUCTURAL_MERGE=%q: got err=%v, want 3-way conflict error", envVal, err)
		}
		if snap := metrics.Snapshot(); snap != (StructuralMergeSnapshot{}) {
			t.Fatalf("VRN_STRUCTURAL_MERGE=%q: got metrics %+v, want all zero", envVal, snap)
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Fatalf("VRN_STRUCTURAL_MERGE=%q: mergiraf must not be invoked when disabled", envVal)
		}
	}
}

func TestWriteMergeTreeOptInCleanMergeSkipsResolver(t *testing.T) {
	t.Parallel()

	eng, mainSHA, featSHA := initConflictRepo(t,
		map[string]string{"base.go": "package p\n"},
		map[string]string{"main.go": "package p\n"},
		map[string]string{"feat.go": "package p\n"},
	)

	fake := &fakeStructuralResolver{
		available: true,
		resolveFn: func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error) {
			return StructuralMergeResult{}, errors.New("resolver must not be called on clean merge")
		},
	}
	metrics := NewStructuralMergeMetrics()
	ctx := WithStructuralMergeMetrics(WithStructuralMerger(t.Context(), fake), metrics)

	treeOID, err := eng.writeMergeTree(ctx, mainSHA, featSHA)
	if err != nil {
		t.Fatalf("clean writeMergeTree failed: %v", err)
	}
	if err := eng.VerifyTreeOID(ctx, treeOID); err != nil {
		t.Fatalf("VerifyTreeOID(%s): %v", treeOID, err)
	}
	if fake.calls.Load() != 0 {
		t.Fatalf("fake resolver calls = %d, want 0", fake.calls.Load())
	}
	if snap := metrics.Snapshot(); snap != (StructuralMergeSnapshot{}) {
		t.Fatalf("clean merge metrics = %+v, want zero", snap)
	}
}

func TestMergeThreeWayOptInResolvesConflictAndTracksMetrics(t *testing.T) {
	t.Parallel()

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

	const resolvedBody = "package pkg\n\nimport (\n\t\"os\"\n\t\"strings\"\n)\n"
	fake := &fakeStructuralResolver{
		available: true,
		resolveFn: func(_ context.Context, relPath string, _, _, _ []byte) (StructuralMergeResult, error) {
			if relPath != "pkg/a.go" {
				return StructuralMergeResult{}, errors.New("unexpected path " + relPath)
			}
			return StructuralMergeResult{
				Resolved: true,
				Content:  []byte(resolvedBody),
				Tool:     StructuralToolMergiraf,
			}, nil
		},
	}
	metrics := NewStructuralMergeMetrics()
	ctx := WithStructuralMergeMetrics(WithStructuralMerger(t.Context(), fake), metrics)

	plan := Integration{
		Repo:       eng.Key,
		Target:     "main",
		TargetHead: mainSHA,
		Source:     "feat/structural",
		SHA:        featSHA,
		Commits:    []string{featSHA},
		MergeMode:  MergeModeThreeWay,
	}
	if err := eng.MergeThreeWay(ctx, plan); err != nil {
		t.Fatalf("MergeThreeWay with opt-in structural resolver failed: %v", err)
	}

	newMain, err := eng.Head(ctx, "main")
	if err != nil || newMain == mainSHA || newMain == featSHA {
		t.Fatalf("main did not advance to merge commit: got %q err=%v", newMain, err)
	}
	gotA, err := eng.Blob(ctx, newMain, "pkg/a.go")
	if err != nil || string(gotA) != resolvedBody {
		t.Fatalf("merged pkg/a.go = %q (err=%v), want %q", string(gotA), err, resolvedBody)
	}
	if fake.calls.Load() != 1 {
		t.Fatalf("fake resolver calls = %d, want 1", fake.calls.Load())
	}
	wantMetrics := StructuralMergeSnapshot{Attempts: 1, Resolved: 1, Fallbacks: 0, Errors: 0}
	if snap := metrics.Snapshot(); snap != wantMetrics {
		t.Fatalf("metrics = %+v, want %+v", snap, wantMetrics)
	}
}

func TestMergeThreeWayOptInFailClosedFallbackAndErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		resolveFn   func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error)
		wantMetrics StructuralMergeSnapshot
	}{
		{
			name: "unresolved conflict falls back cleanly",
			resolveFn: func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error) {
				return StructuralMergeResult{
					Resolved:       false,
					Tool:           StructuralToolMergiraf,
					FallbackReason: FallbackConflict,
				}, nil
			},
			wantMetrics: StructuralMergeSnapshot{Attempts: 1, Resolved: 0, Fallbacks: 1, Errors: 0},
		},
		{
			name: "timeout records fallback and error",
			resolveFn: func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error) {
				return StructuralMergeResult{
					Resolved:       false,
					Tool:           StructuralToolMergiraf,
					FallbackReason: FallbackTimeout,
				}, nil
			},
			wantMetrics: StructuralMergeSnapshot{Attempts: 1, Resolved: 0, Fallbacks: 1, Errors: 1},
		},
		{
			name: "infrastructure error records fallback and error",
			resolveFn: func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error) {
				return StructuralMergeResult{}, errors.New("mergiraf exec failure")
			},
			wantMetrics: StructuralMergeSnapshot{Attempts: 1, Resolved: 0, Fallbacks: 1, Errors: 1},
		},
		{
			name: "conflict markers in resolved output rejected fail-closed",
			resolveFn: func(context.Context, string, []byte, []byte, []byte) (StructuralMergeResult, error) {
				return StructuralMergeResult{
					Resolved: true,
					Content:  []byte("package pkg\n<<<<<<< ours\n"),
					Tool:     StructuralToolMergiraf,
				}, nil
			},
			wantMetrics: StructuralMergeSnapshot{Attempts: 1, Resolved: 0, Fallbacks: 1, Errors: 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			eng, mainSHA, featSHA := initConflictRepo(t,
				map[string]string{"pkg/a.go": "package pkg\nvar x = 0\n"},
				map[string]string{"pkg/a.go": "package pkg\nvar x = 1\n"},
				map[string]string{"pkg/a.go": "package pkg\nvar x = 2\n"},
			)
			fake := &fakeStructuralResolver{available: true, resolveFn: tc.resolveFn}
			metrics := NewStructuralMergeMetrics()
			ctx := WithStructuralMergeMetrics(WithStructuralMerger(t.Context(), fake), metrics)

			plan := Integration{
				Repo:       eng.Key,
				Target:     "main",
				TargetHead: mainSHA,
				Source:     "feat/structural",
				SHA:        featSHA,
				Commits:    []string{featSHA},
				MergeMode:  MergeModeThreeWay,
			}
			err := eng.MergeThreeWay(ctx, plan)
			if err == nil || !strings.Contains(err.Error(), "обнаружен конфликт") {
				t.Fatalf("expected 3-way conflict error, got %v", err)
			}
			if head, headErr := eng.Head(ctx, "main"); headErr != nil || head != mainSHA {
				t.Fatalf("main moved on fail-closed fallback: got %q want %q (err=%v)", head, mainSHA, headErr)
			}
			if snap := metrics.Snapshot(); snap != tc.wantMetrics {
				t.Fatalf("metrics = %+v, want %+v", snap, tc.wantMetrics)
			}
		})
	}
}

func TestWriteMergeTreeOptInEnvEndToEnd(t *testing.T) {
	eng, mainSHA, featSHA := initConflictRepo(t,
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"fmt\"\n"},
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"os\"\n"},
		map[string]string{"pkg/a.go": "package pkg\n\nimport \"strings\"\n"},
	)

	DefaultStructuralMergeMetrics().ResetForTest()
	t.Cleanup(func() { DefaultStructuralMergeMetrics().ResetForTest() })

	t.Run("missing binary with opt-in enabled falls back without recording attempt", func(t *testing.T) {
		DefaultStructuralMergeMetrics().ResetForTest()
		t.Setenv(EnvStructuralMerge, "1")
		t.Setenv(EnvMergirafBin, filepath.Join(t.TempDir(), "missing-mergiraf"))

		_, err := eng.writeMergeTree(t.Context(), mainSHA, featSHA)
		if err == nil || !strings.Contains(err.Error(), "обнаружен конфликт") {
			t.Fatalf("expected 3-way conflict error, got %v", err)
		}
		if snap := DefaultStructuralMergeMetrics().Snapshot(); snap != (StructuralMergeSnapshot{}) {
			t.Fatalf("default metrics = %+v, want zero", snap)
		}
	})

	t.Run("opt-in enabled with valid mergiraf binary resolves and updates default metrics", func(t *testing.T) {
		DefaultStructuralMergeMetrics().ResetForTest()
		const resolvedBody = "package pkg\n\nimport (\n\t\"os\"\n\t\"strings\"\n)\n"
		mockBin := writeMockMergiraf(t, `cat <<'EOF' > "$6"
`+resolvedBody+`EOF
exit 0
`)
		t.Setenv(EnvStructuralMerge, "1")
		t.Setenv(EnvMergirafBin, mockBin)

		treeOID, err := eng.writeMergeTree(t.Context(), mainSHA, featSHA)
		if err != nil {
			t.Fatalf("opt-in writeMergeTree failed: %v", err)
		}
		if err := eng.VerifyTreeOID(t.Context(), treeOID); err != nil {
			t.Fatalf("VerifyTreeOID(%s): %v", treeOID, err)
		}
		want := StructuralMergeSnapshot{Attempts: 1, Resolved: 1, Fallbacks: 0, Errors: 0}
		if snap := DefaultStructuralMergeMetrics().Snapshot(); snap != want {
			t.Fatalf("default metrics = %+v, want %+v", snap, want)
		}
	})
}

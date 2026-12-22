package preflight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildGoLinesWithExactSize(t *testing.T, totalLines int, targetBytes int) []byte {
	t.Helper()
	header := "package report\n"
	remainingLines := totalLines - 1
	minRemaining := remainingLines * 3 // "//\n" per line
	if targetBytes < len(header)+minRemaining {
		t.Fatalf("targetBytes %d too small for %d lines", targetBytes, totalLines)
	}
	bodyBudget := targetBytes - len(header)
	baseLineLen := bodyBudget / remainingLines
	extraBytes := bodyBudget % remainingLines

	var b strings.Builder
	b.Grow(targetBytes)
	b.WriteString(header)
	for i := 0; i < remainingLines; i++ {
		lineLen := baseLineLen
		if i < extraBytes {
			lineLen++
		}
		b.WriteString("//")
		b.WriteString(strings.Repeat("x", lineLen-3))
		b.WriteByte('\n')
	}
	out := []byte(b.String())
	if len(out) != targetBytes {
		t.Fatalf("built %d bytes, want %d", len(out), targetBytes)
	}
	if gotLines := strings.Count(string(out), "\n"); gotLines != totalLines {
		t.Fatalf("built %d lines, want %d", gotLines, totalLines)
	}
	return out
}

func TestCountFileLinesFastAndPreflightLargeFiles(t *testing.T) {
	dir := t.TempDir()
	parts := []PlanPreflightPart{{Part: "R1", Paths: []string{"report.go"}}}
	opts := PlanPreflightOptions{ErosionWarnLines: 1050, ErosionLimitLines: 1200}

	const twoMiB = 2 << 20
	cases := []struct {
		name        string
		targetBytes int
	}{
		{name: "43KB", targetBytes: 43975},
		{name: "exact_2MiB", targetBytes: twoMiB},
		{name: "2MiB_plus_1B", targetBytes: twoMiB + 1},
		{name: "3.37MB", targetBytes: 3376143},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(dir, "report.go")
			content := buildGoLinesWithExactSize(t, 1100, tc.targetBytes)
			if err := os.WriteFile(file, content, 0o600); err != nil {
				t.Fatal(err)
			}

			lines, ok := countFileLinesFast(file)
			if !ok || lines != 1100 {
				t.Fatalf("countFileLinesFast(%s, %d bytes) = (%d, %v), want (1100, true)", tc.name, len(content), lines, ok)
			}

			warnings := RunPlanPreflight(dir, parts, opts)
			var foundErosion *PlanPreflightWarning
			for i := range warnings {
				w := &warnings[i]
				if w.Code == PreflightIncompleteCode {
					t.Fatalf("unexpected %s warning for %s: %+v", PreflightIncompleteCode, tc.name, w)
				}
				if w.Code == "erosion_headroom_low" {
					foundErosion = w
				}
			}
			if foundErosion == nil {
				t.Fatalf("expected erosion_headroom_low for %s (%d bytes), got warnings %+v", tc.name, len(content), warnings)
			}
			if foundErosion.LineCount != 1100 {
				t.Fatalf("expected LineCount=1100 for %s, got %d", tc.name, foundErosion.LineCount)
			}
		})
	}
}

func TestCountFileLinesTruncationAndPreflightIncomplete(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "report.go")
	parts := []PlanPreflightPart{{Part: "R1", Paths: []string{"report.go"}}}
	opts := PlanPreflightOptions{ErosionWarnLines: 1050, ErosionLimitLines: 1200}

	const limit int64 = 4096
	origLimit := maxPreflightLineCountBytes
	maxPreflightLineCountBytes = limit
	t.Cleanup(func() {
		maxPreflightLineCountBytes = origLimit
	})

	// 1. Exact limit (4096 bytes), below warn threshold -> complete count, no warnings.
	exactContent := buildGoLinesWithExactSize(t, 50, int(limit))
	if err := os.WriteFile(file, exactContent, 0o600); err != nil {
		t.Fatal(err)
	}
	lines, ok, truncated, err := countFileLinesWithLimit(file, limit)
	if err != nil || !ok || truncated || lines != 50 {
		t.Fatalf("exact limit: got (lines=%d, ok=%v, truncated=%v, err=%v), want (50, true, false, nil)", lines, ok, truncated, err)
	}
	if fastLines, fastOK := countFileLinesFast(file); !fastOK || fastLines != 50 {
		t.Fatalf("countFileLinesFast exact limit: got (%d, %v), want (50, true)", fastLines, fastOK)
	}
	if warnings := RunPlanPreflight(dir, parts, opts); len(warnings) != 0 {
		t.Fatalf("exact limit below threshold: expected 0 warnings, got %+v", warnings)
	}

	// 2. Limit + 1 byte (4097 bytes), lines within limit below warn threshold ->
	// must NOT return ok=true with an undercounted number, and must emit preflight_incomplete.
	overContent := buildGoLinesWithExactSize(t, 50, int(limit)+1)
	if err := os.WriteFile(file, overContent, 0o600); err != nil {
		t.Fatal(err)
	}
	lines, ok, truncated, err = countFileLinesWithLimit(file, limit)
	if err != nil || ok || !truncated {
		t.Fatalf("limit+1: got (lines=%d, ok=%v, truncated=%v, err=%v), want (ok=false, truncated=true, err=nil)", lines, ok, truncated, err)
	}
	if _, fastOK := countFileLinesFast(file); fastOK {
		t.Fatalf("countFileLinesFast must not return ok=true when truncated")
	}
	warnings := RunPlanPreflight(dir, parts, opts)
	if len(warnings) != 1 || warnings[0].Code != PreflightIncompleteCode || warnings[0].Path != "report.go" {
		t.Fatalf("limit+1 below threshold: expected 1 %s warning for report.go, got %+v", PreflightIncompleteCode, warnings)
	}

	// 3. Limit exceeded, but threshold is already crossed within the prefix -> emit erosion_headroom_low.
	denseOpts := PlanPreflightOptions{ErosionWarnLines: 100, ErosionLimitLines: 200}
	denseContent := []byte("package report\n" + strings.Repeat("// line\n", 600)) // 4815 bytes > 4096, >500 lines in first 4096 bytes
	if err := os.WriteFile(file, denseContent, 0o600); err != nil {
		t.Fatal(err)
	}
	denseWarnings := RunPlanPreflight(dir, parts, denseOpts)
	if len(denseWarnings) != 1 || denseWarnings[0].Code != "erosion_headroom_low" {
		t.Fatalf("truncated above threshold: expected erosion_headroom_low, got %+v", denseWarnings)
	}

	// 4. Empty and binary files do not emit false preflight_incomplete warnings.
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if warnings := RunPlanPreflight(dir, parts, opts); len(warnings) != 0 {
		t.Fatalf("empty file: expected 0 warnings, got %+v", warnings)
	}
	if err := os.WriteFile(file, []byte("pkg\x00binary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if warnings := RunPlanPreflight(dir, parts, opts); len(warnings) != 0 {
		t.Fatalf("binary file: expected 0 warnings, got %+v", warnings)
	}
}

func TestRunPlanPreflightUnavailableRepoDir(t *testing.T) {
	dir := t.TempDir()
	regularFile := filepath.Join(dir, "report.go")
	if err := os.WriteFile(regularFile, []byte("package report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()
	missingPath := filepath.Join(dir, "does-not-exist")

	parts := []PlanPreflightPart{{Part: "R1", Paths: []string{"report.go"}}}
	opts := PlanPreflightOptions{ErosionWarnLines: 1050, ErosionLimitLines: 1200}

	// Empty existing directory -> 0 warnings.
	if got := RunPlanPreflight(emptyDir, parts, opts); len(got) != 0 {
		t.Fatalf("empty existing dir: expected 0 warnings, got %+v", got)
	}

	// Non-existent path -> preflight_unavailable with reason.
	missingWarnings := RunPlanPreflight(missingPath, parts, opts)
	if len(missingWarnings) != 1 || missingWarnings[0].Code != PreflightUnavailableCode {
		t.Fatalf("missing path: expected 1 %s warning, got %+v", PreflightUnavailableCode, missingWarnings)
	}
	if missingWarnings[0].Path != missingPath || strings.TrimSpace(missingWarnings[0].Message) == "" {
		t.Fatalf("missing path: expected path and reason in warning, got %+v", missingWarnings[0])
	}

	// Regular file instead of directory -> preflight_unavailable with reason.
	fileWarnings := RunPlanPreflight(regularFile, parts, opts)
	if len(fileWarnings) != 1 || fileWarnings[0].Code != PreflightUnavailableCode {
		t.Fatalf("regular file path: expected 1 %s warning, got %+v", PreflightUnavailableCode, fileWarnings)
	}
	if fileWarnings[0].Path != regularFile || strings.TrimSpace(fileWarnings[0].Message) == "" {
		t.Fatalf("regular file path: expected path and reason in warning, got %+v", fileWarnings[0])
	}

	// Blank repoDir remains a no-op.
	if got := RunPlanPreflight("   ", parts, opts); len(got) != 0 {
		t.Fatalf("blank repoDir: expected 0 warnings, got %+v", got)
	}
}

func TestRunPlanPreflightWalkErrorsAndSkippedDirs(t *testing.T) {
	// 1. Unreadable regular subdirectory emits preflight_incomplete while preserving other checks.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "ok.go"), []byte("package ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restricted := filepath.Join(repo, "restricted")
	if err := os.Mkdir(restricted, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(restricted, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(restricted, 0o700) })

	parts := []PlanPreflightPart{{Part: "R1", Paths: []string{"ok.go"}}}
	warnings := RunPlanPreflight(repo, parts, PlanPreflightOptions{})
	if len(warnings) != 1 || warnings[0].Code != PreflightIncompleteCode || warnings[0].Path != "restricted" {
		t.Fatalf("unreadable subdir: expected 1 %s warning for restricted, got %+v", PreflightIncompleteCode, warnings)
	}

	// 2. Unreadable .git and .worktrees are skipped without emitting preflight_incomplete.
	skipRepo := t.TempDir()
	for _, skipped := range []string{".git", ".worktrees"} {
		p := filepath.Join(skipRepo, skipped)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o700) })
	}
	if got := RunPlanPreflight(skipRepo, parts, PlanPreflightOptions{}); len(got) != 0 {
		t.Fatalf("unreadable skipped dirs (.git/.worktrees): expected 0 warnings, got %+v", got)
	}

	// 3. Unreadable repo root emits preflight_incomplete instead of silently returning 0 warnings.
	lockedRoot := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(lockedRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedRoot, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedRoot, 0o700) })

	rootWarnings := RunPlanPreflight(lockedRoot, parts, PlanPreflightOptions{})
	if len(rootWarnings) != 1 || rootWarnings[0].Code != PreflightIncompleteCode {
		t.Fatalf("unreadable repo root: expected 1 %s warning, got %+v", PreflightIncompleteCode, rootWarnings)
	}
}

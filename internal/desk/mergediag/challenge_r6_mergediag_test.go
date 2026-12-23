package mergediag

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/eval"
)

func TestChallengeR6A1DirtyFilesEscapingAndCompatibility(t *testing.T) {
	t.Run("comma path round-trips as single path", func(t *testing.T) {
		d := Diagnostic{Code: DirtyEval, DirtyFiles: []string{"report,a.csv"}}
		raw := d.ArtifactLog()
		parsed, ok := ParseLog(raw)
		if !ok {
			t.Fatalf("ParseLog failed for comma path:\n%s", raw)
		}
		if !slices.Equal(parsed.DirtyFiles, []string{"report,a.csv"}) {
			t.Fatalf("parsed.DirtyFiles = %q, want [report,a.csv]", parsed.DirtyFiles)
		}
	})

	t.Run("single comma path is distinct from two paths in log, parse, and caption", func(t *testing.T) {
		single := Diagnostic{Code: DirtyEval, TreeSHA: "t1", DirtyFiles: []string{"b.go, src/a"}}
		pair := Diagnostic{Code: DirtyEval, TreeSHA: "t1", DirtyFiles: []string{"b.go", "src/a"}}

		rawSingle, rawPair := single.ArtifactLog(), pair.ArtifactLog()
		if rawSingle == rawPair {
			t.Fatalf("logs collided for comma path vs two paths:\n%s", rawSingle)
		}
		if single.ArtifactCaption(200) == pair.ArtifactCaption(200) {
			t.Fatalf("captions collided: %q", single.ArtifactCaption(200))
		}

		pSingle, ok1 := ParseLog(rawSingle)
		pPair, ok2 := ParseLog(rawPair)
		if !ok1 || !ok2 {
			t.Fatalf("ParseLog failed: ok1=%t ok2=%t", ok1, ok2)
		}
		if !slices.Equal(pSingle.DirtyFiles, []string{"b.go, src/a"}) {
			t.Fatalf("single parsed = %q", pSingle.DirtyFiles)
		}
		if !slices.Equal(pPair.DirtyFiles, []string{"b.go", "src/a"}) {
			t.Fatalf("pair parsed = %q", pPair.DirtyFiles)
		}
	})

	t.Run("newline and bracket paths survive round-trip and deduplication", func(t *testing.T) {
		d := Diagnostic{Code: DirtyEval, DirtyFiles: []string{"z\nline.go", "y", "y", "[br].go"}}
		raw := d.ArtifactLog()
		parsed, ok := ParseLog(raw)
		if !ok {
			t.Fatalf("ParseLog failed:\n%s", raw)
		}
		want := []string{"[br].go", "y", "z\nline.go"}
		if !slices.Equal(parsed.DirtyFiles, want) {
			t.Fatalf("parsed.DirtyFiles = %q, want %q", parsed.DirtyFiles, want)
		}
	})

	t.Run("legacy comma-separated dirty_files header remains readable", func(t *testing.T) {
		legacy := "code: l4_dirty_eval\ntree_sha: t1\ndirty_files: z.go, a.go, a.go\n--- output ---\n(empty command output)\n"
		parsed, ok := ParseLog(legacy)
		if !ok {
			t.Fatal("legacy ParseLog failed")
		}
		if !slices.Equal(parsed.DirtyFiles, []string{"a.go", "z.go"}) {
			t.Fatalf("legacy parsed = %q", parsed.DirtyFiles)
		}
	})
}

func TestChallengeR6A3DirtyFilesHeaderTruncation(t *testing.T) {
	makeFiles := func(n int) []string {
		files := make([]string, n)
		for i := range n {
			files[i] = fmt.Sprintf("src/%04d-%s.go", i, strings.Repeat("x", 115))
		}
		return files
	}

	t.Run("small list stays complete without truncation marker", func(t *testing.T) {
		files := makeFiles(20)
		d := Diagnostic{Code: DirtyEval, DirtyFiles: files, Output: "trace-xyz"}
		raw := d.ArtifactLog()
		if len(raw) > MaxLogBytes {
			t.Fatalf("log exceeds MaxLogBytes: %d", len(raw))
		}
		if strings.Contains(raw, "dirty_files_truncated:") {
			t.Fatalf("unexpected truncation marker for 20 files:\n%s", raw)
		}
		if !strings.Contains(raw, "--- output ---\ntrace-xyz\n") {
			t.Fatalf("missing output section")
		}
		parsed, ok := ParseLog(raw)
		if !ok || !slices.Equal(parsed.DirtyFiles, files) || parsed.DirtyFilesTruncated != 0 {
			t.Fatalf("parsed ok=%t len=%d truncated=%d", ok, len(parsed.DirtyFiles), parsed.DirtyFilesTruncated)
		}
	})

	t.Run("1200 long paths bound header, mark truncation, preserve output and real paths only", func(t *testing.T) {
		files := makeFiles(1200)
		d := Diagnostic{Code: DirtyEval, DirtyFiles: files, Output: "trace-xyz"}
		raw := d.ArtifactLog()
		if len(raw) > MaxLogBytes {
			t.Fatalf("log exceeds MaxLogBytes: %d > %d", len(raw), MaxLogBytes)
		}
		if !strings.Contains(raw, "--- output ---\n") {
			t.Fatal("section separator lost")
		}
		if !strings.Contains(raw, "trace-xyz") {
			t.Fatal("command output lost")
		}
		if !strings.Contains(raw, "dirty_files_truncated:") {
			t.Fatal("missing explicit dirty_files_truncated marker")
		}
		parsed, ok := ParseLog(raw)
		if !ok {
			t.Fatal("ParseLog rejected valid bounded log")
		}
		if len(parsed.DirtyFiles) == 0 || len(parsed.DirtyFiles) >= len(files) {
			t.Fatalf("unexpected parsed DirtyFiles count: %d", len(parsed.DirtyFiles))
		}
		if parsed.DirtyFilesTruncated != len(files)-len(parsed.DirtyFiles) {
			t.Fatalf("DirtyFilesTruncated = %d, want %d", parsed.DirtyFilesTruncated, len(files)-len(parsed.DirtyFiles))
		}
		last := parsed.DirtyFiles[len(parsed.DirtyFiles)-1]
		if last != files[len(parsed.DirtyFiles)-1] {
			t.Fatalf("last parsed file %q is not an intact original path (want %q)", last, files[len(parsed.DirtyFiles)-1])
		}
	})

	t.Run("externally truncated header without output separator is rejected by ParseLog", func(t *testing.T) {
		files := makeFiles(1200)
		truncatedLegacy := LimitLog("code: l4_dirty_eval\ndirty_files: " + strings.Join(files, ", ") + "\n--- output ---\ntrace-xyz\n")
		if parsed, ok := ParseLog(truncatedLegacy); ok {
			t.Fatalf("expected truncated header to fail ParseLog, got ok=true with %d files (last=%q)", len(parsed.DirtyFiles), parsed.DirtyFiles[len(parsed.DirtyFiles)-1])
		}
	})
}

func TestChallengeR6A24CommandPreservesInternalSpaces(t *testing.T) {
	cmds := []string{"step 'A B'", "step 'A  B'", "go test -run 'Test A   B'"}
	logs := make([]string, len(cmds))
	for i, cmd := range cmds {
		s := Suite{Commands: []string{cmd}, Scenarios: []string{"test"}}
		d := s.Diagnose("c", "t", eval.Report{
			CommitSHA: "c",
			TreeSHA:   "t",
			Checks:    []eval.CheckResult{{Command: cmd, ExitCode: 1, Output: "error: x"}},
		}, nil, nil)
		if d == nil || d.Command != cmd {
			t.Fatalf("Diagnose command = %+v, want %q", d, cmd)
		}
		logs[i] = d.ArtifactLog()
		parsed, ok := ParseLog(logs[i])
		if !ok {
			t.Fatalf("ParseLog failed for %q", cmd)
		}
		if parsed.Command != cmd {
			t.Fatalf("parsed.Command = %q, want %q", parsed.Command, cmd)
		}
	}
	if logs[0] == logs[1] {
		t.Fatalf("logs for %q and %q must differ:\n%s", cmds[0], cmds[1], logs[0])
	}
}

func TestChallengeR6A7FailureMarkerBeyond240Runes(t *testing.T) {
	for _, prefixLen := range []int{210, 230, 241, 320} {
		out := "building\n" + strings.Repeat("x", prefixLen) + " error: bad"
		got := FirstFailureLine(out)
		if got == "building" {
			t.Fatalf("prefixLen=%d: marker lost before truncation, got %q", prefixLen, got)
		}
		if !strings.Contains(got, "error: bad") {
			t.Fatalf("prefixLen=%d: expected fragment with %q, got %q", prefixLen, "error: bad", got)
		}
		if utf8.RuneCountInString(got) > maxFirstFailureRunes {
			t.Fatalf("prefixLen=%d: rune count %d > %d", prefixLen, utf8.RuneCountInString(got), maxFirstFailureRunes)
		}
	}

	// Marker in the middle of a very long line also stays visible inside 240 runes.
	longMid := "building\n" + strings.Repeat("x", 300) + " error: bad " + strings.Repeat("y", 300)
	got := FirstFailureLine(longMid)
	if !strings.Contains(got, "error: bad") || utf8.RuneCountInString(got) != maxFirstFailureRunes {
		t.Fatalf("longMid got len=%d %q", utf8.RuneCountInString(got), got)
	}
}

func TestChallengeR6A8NegatedErrorDoesNotBeatRealFailure(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"no error before panic", "no error: all good\npanic: boom", "panic: boom"},
		{"control before panic", "all good\npanic: boom", "panic: boom"},
		{"last_error none before real error", "last_error: none\nerror: real", "error: real"},
		{"expected error none before real error", "expected error: none\nerror: real", "error: real"},
		{"without error before fatal", "without error: ok\nfatal: crash", "fatal: crash"},
		{"real nil pointer error still matches", "building\nerror: nil pointer dereference", "error: nil pointer dereference"},
		{"real no such file error still matches", "building\nerror: no such file or directory", "error: no such file or directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FirstFailureLine(tc.out); got != tc.want {
				t.Fatalf("FirstFailureLine(%q) = %q, want %q", tc.out, got, tc.want)
			}
		})
	}
}

func TestChallengeR6A9StripANSIBeforeFiltering(t *testing.T) {
	colored := "\x1b[32m=== RUN TestA\x1b[0m\nfoo.go:4: want 2 got 3"
	plain := "=== RUN TestA\nfoo.go:4: want 2 got 3"
	gotColored := FirstFailureLine(colored)
	gotPlain := FirstFailureLine(plain)
	if gotColored != "foo.go:4: want 2 got 3" || gotColored != gotPlain {
		t.Fatalf("colored=%q plain=%q, want both %q", gotColored, gotPlain, "foo.go:4: want 2 got 3")
	}

	coloredErr := "\x1b[1;31merror: boom\x1b[0m\n"
	if got := FirstFailureLine(coloredErr); got != "error: boom" {
		t.Fatalf("colored error = %q, want %q", got, "error: boom")
	}
	if got := SingleLine("\x1b[32mhello\x1b[0m", 50); got != "hello" {
		t.Fatalf("SingleLine ANSI = %q, want %q", got, "hello")
	}
}

func TestChallengeR6A10AndA20IgnorableGoTestLines(t *testing.T) {
	t.Run("A10 ignorable-only output produces empty failure reason", func(t *testing.T) {
		for _, out := range []string{
			"PASS\n",
			"=== RUN TestA\n--- PASS: TestA\nPASS\n",
			"ok\tlib\t0.013s\n",
			"?\tlib\t[no test files]\n",
			"=== RUN TestA\n=== NAME TestA\n--- SKIP: TestA\nSKIP\n",
			"",
		} {
			if got := FirstFailureLine(out); got != "" {
				t.Fatalf("FirstFailureLine(%q) = %q, want empty", out, got)
			}
		}

		s := Suite{Commands: []string{"go test ./..."}}
		d := s.Diagnose("c", "t", eval.Report{
			CommitSHA:      "c",
			TreeSHA:        "t",
			DirtyAfterEval: true,
			DirtyFiles:     []string{"f.txt"},
			Checks:         []eval.CheckResult{{Command: "go test ./...", Passed: true, Output: "PASS\n"}},
		}, nil, nil)
		if d == nil || d.Code != DirtyEval || d.FirstFailure != "" {
			t.Fatalf("DirtyEval with PASS = %+v, want empty FirstFailure", d)
		}
		summary := d.Format()
		if strings.Contains(summary, "Причина:") || !strings.Contains(summary, "dirty_files=f.txt") {
			t.Fatalf("unexpected DirtyEval summary: %q", summary)
		}
	})

	t.Run("A20 NAME and SKIP lines are skipped before real failure", func(t *testing.T) {
		for _, out := range []string{
			"=== RUN   TestA\n=== NAME  TestA\nfoo.go:4: want 2 got 3",
			"=== RUN   TestA\n--- SKIP: TestA\nfoo.go:4: want 2 got 3",
			"=== RUN   TestA\n--- PASS: TestA\nfoo.go:4: want 2 got 3",
		} {
			if got := FirstFailureLine(out); got != "foo.go:4: want 2 got 3" {
				t.Fatalf("FirstFailureLine(%q) = %q, want %q", out, got, "foo.go:4: want 2 got 3")
			}
		}
	})
}

func TestChallengeR6A13FormatPreservesEllipsis(t *testing.T) {
	exact := FirstFailureLine("error: " + strings.Repeat("a", 230))
	truncated := FirstFailureLine("error: " + strings.Repeat("a", 234))

	if strings.HasSuffix(exact, "...") {
		t.Fatalf("exact should not be truncated: %q", exact)
	}
	if !strings.HasSuffix(truncated, "...") {
		t.Fatalf("truncated should end with ellipsis: %q", truncated)
	}

	fmtExact := (Diagnostic{Code: CheckFailed, FirstFailure: exact}).Format()
	fmtTruncated := (Diagnostic{Code: CheckFailed, FirstFailure: truncated}).Format()
	if fmtExact == fmtTruncated {
		t.Fatalf("Format collapsed truncated and exact reasons into %q", fmtTruncated)
	}
	if !strings.HasSuffix(fmtTruncated, "...") {
		t.Fatalf("Format dropped ellipsis: %q", fmtTruncated[len(fmtTruncated)-20:])
	}

	// Ordinary trailing dot is not doubled.
	fmtDot := (Diagnostic{Code: CheckFailed, FirstFailure: "a.txt:1: trailing whitespace."}).Format()
	if strings.HasSuffix(fmtDot, "..") {
		t.Fatalf("Format doubled period: %q", fmtDot)
	}
	if !strings.HasSuffix(fmtDot, "Причина: a.txt:1: trailing whitespace.") {
		t.Fatalf("unexpected formatted reason: %q", fmtDot)
	}
}

func TestChallengeR6A14DirtyEvalIgnoresSyntheticStepHeaders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cmdFmt string
		output string
		want   string
	}{
		{"plain output repeated", "step%d", "disk full", "disk full"},
		{"command contains error none while output has real error", "step%d error: none", "error: disk full", "error: disk full"},
		{"all PASS across multiple steps", "step%d", "PASS\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reasons []string
			for _, count := range []int{1, 2} {
				var s Suite
				var checks []eval.CheckResult
				for i := range count {
					cmd := fmt.Sprintf(tc.cmdFmt, i)
					s.Commands = append(s.Commands, cmd)
					checks = append(checks, eval.CheckResult{Command: cmd, Passed: true, Output: tc.output})
				}
				d := s.Diagnose("c", "t", eval.Report{
					CommitSHA:      "c",
					TreeSHA:        "t",
					DirtyAfterEval: true,
					DirtyFiles:     []string{"f"},
					Checks:         checks,
				}, nil, nil)
				if d == nil || d.FirstFailure != tc.want {
					t.Fatalf("count=%d: FirstFailure = %q, want %q", count, d.FirstFailure, tc.want)
				}
				reasons = append(reasons, d.FirstFailure)
			}
			if reasons[0] != reasons[1] {
				t.Fatalf("reason changed with repetition count: %q vs %q", reasons[0], reasons[1])
			}
		})
	}
}

func TestChallengeR6A15CommandMismatchNamesBothSidesWithoutForeignOutput(t *testing.T) {
	s := Suite{Commands: []string{"expected"}}

	// Matching command returns nil.
	if d := s.Diagnose("c", "t", eval.Report{
		CommitSHA: "c",
		TreeSHA:   "t",
		Passed:    true,
		Checks:    []eval.CheckResult{{Command: "expected", Passed: true, ExitCode: 0, Output: "step ok"}},
	}, nil, nil); d != nil {
		t.Fatalf("matching report rejected: %+v", d)
	}

	// Mismatched command rejects report, names mismatch + both commands, does not attribute foreign output.
	d := s.Diagnose("c", "t", eval.Report{
		CommitSHA: "c",
		TreeSHA:   "t",
		Passed:    true,
		Checks:    []eval.CheckResult{{Command: "other", Passed: true, ExitCode: 0, Output: "step ok"}},
	}, nil, nil)
	if d == nil || d.Code != CheckFailed {
		t.Fatalf("expected CheckFailed on mismatch, got %+v", d)
	}

	summary := d.Format()
	log := d.ArtifactLog()
	caption := d.ArtifactCaption(300)
	for _, view := range []struct {
		name string
		text string
	}{
		{"Format", summary},
		{"ArtifactLog", log},
		{"ArtifactCaption", caption},
	} {
		if !strings.Contains(view.text, "expected") || !strings.Contains(view.text, "other") {
			t.Fatalf("%s must mention both expected and other: %q", view.name, view.text)
		}
		if strings.Contains(view.text, "step ok") {
			t.Fatalf("%s attributed foreign command output to expected: %q", view.name, view.text)
		}
	}
	if strings.Contains(summary, "(код 0)") {
		t.Fatalf("mismatch summary must not claim expected failed with exit code 0: %q", summary)
	}

	parsed, ok := ParseLog(log)
	if !ok || parsed.Command != "expected" || parsed.ActualCommand != "other" {
		t.Fatalf("ParseLog mismatch round-trip failed: ok=%t parsed=%+v", ok, parsed)
	}
}

func TestChallengeR6A22GoBuildKeepsCompilerFileAndLineOverFailSummary(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{
			name: "unused variable beats FAIL build failed",
			out:  "# example.invalid/r6\n./report.go:2:17: declared and not used: count\nFAIL\texample.invalid/r6 [build failed]\nFAIL\n",
			want: "./report.go:2:17: declared and not used: count",
		},
		{
			name: "short path unused beats FAIL lib",
			out:  "foo.go:1:2: declared and not used: x\nFAIL\tlib [build failed]",
			want: "foo.go:1:2: declared and not used: x",
		},
		{
			name: "undefined still keeps coordinates",
			out:  "# example.invalid/r6\n./report.go:2:25: undefined: count\nFAIL\texample.invalid/r6 [build failed]\nFAIL\n",
			want: "./report.go:2:25: undefined: count",
		},
		{
			name: "summary FAIL used when no compiler coordinates present",
			out:  "building\nFAIL\tlib [build failed]\n",
			want: "FAIL lib [build failed]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FirstFailureLine(tc.out); got != tc.want {
				t.Fatalf("FirstFailureLine() = %q, want %q", got, tc.want)
			}
		})
	}
}

package mergediag

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"pgregory.net/rapid"

	"vernier/internal/eval"
)

type testFailer interface {
	Helper()
	Fatalf(format string, args ...any)
}

func assertCleanDiagnosticLine(t testFailer, label, got string, maxRunes int) {
	t.Helper()
	if !utf8.ValidString(got) {
		t.Fatalf("%s is not valid UTF-8: %q", label, got)
	}
	if strings.ContainsRune(got, '\x1b') {
		t.Fatalf("%s still contains ESC byte: %q", label, got)
	}
	if ansiEscapeRe.MatchString(got) {
		t.Fatalf("%s still contains ANSI sequence: %q", label, got)
	}
	for _, r := range got {
		if unicode.IsControl(r) {
			t.Fatalf("%s contains control rune %U in %q", label, r, got)
		}
	}
	if maxRunes > 0 && utf8.RuneCountInString(got) > maxRunes {
		t.Fatalf("%s rune length %d exceeds cap %d: %q", label, utf8.RuneCountInString(got), maxRunes, got)
	}
}

func FuzzMergeDiagParsingAndSanitization(f *testing.F) {
	seeds := []struct {
		raw      string
		dirtyA   string
		dirtyB   string
		maxRunes int
	}{
		{"\x1b[31m--- FAIL: TestBoom (0.01s)\x1b[0m\n\x1b[1;33merror: broken\x1b[0m\n", "a,b.go", "c.go", 120},
		{"\x1b]8;;https://example.test\x07click\x1b]8;;\x07\r\npanic: boom\r\n", "dir/a, b.txt", "[x].go", 80},
		{"\x1bM\x1b[?25lno error: nil\nerror: none\npkg/x.go:12:3: undefined: Foo\n", "plain.go", "", 240},
		{"code: l4_dirty_eval\ntree_sha: abc1234\ndirty_files: [\"a,b.go\",\"c\\\"d.go\"]\n--- output ---\ncode: spoof\n", "a,b.go", "c\"d.go", 60},
		{"\x1b[31incomplete\x00\xff\xfe\r\nFAIL\tvernier/internal/eval\n", "x\ny.go", "z.go", 16},
		{"\ufeff=== RUN TestA\n--- PASS: TestA (0.00s)\nPASS\n", "dir/file,1.csv", "dir/file,2.csv", 0},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.dirtyA, s.dirtyB, s.maxRunes)
	}

	f.Fuzz(func(t *testing.T, raw, dirtyA, dirtyB string, maxRunes int) {
		if len(raw) > 32<<10 || len(dirtyA) > 4<<10 || len(dirtyB) > 4<<10 {
			return
		}
		if maxRunes < -8 {
			maxRunes = 0
		}
		if maxRunes > 512 {
			maxRunes = maxRunes % 512
		}

		ff1 := FirstFailureLine(raw)
		ff2 := FirstFailureLine(raw)
		if ff1 != ff2 {
			t.Fatalf("FirstFailureLine non-deterministic: %q vs %q", ff1, ff2)
		}
		assertCleanDiagnosticLine(t, "FirstFailureLine", ff1, maxFirstFailureRunes)

		sl := SingleLine(raw, maxRunes)
		assertCleanDiagnosticLine(t, "SingleLine", sl, maxRunes)

		limited := LimitLog(raw)
		if len(limited) > MaxLogBytes {
			t.Fatalf("LimitLog exceeded MaxLogBytes: %d > %d", len(limited), MaxLogBytes)
		}
		if !utf8.ValidString(limited) || strings.ContainsRune(limited, 0) {
			t.Fatalf("LimitLog invalid UTF-8 or contains NUL")
		}

		p1, ok1 := ParseLog(raw)
		p2, ok2 := ParseLog(raw)
		if ok1 != ok2 || p1.Code != p2.Code || !slices.Equal(p1.DirtyFiles, p2.DirtyFiles) {
			t.Fatalf("ParseLog non-deterministic")
		}

		suite := Suite{Commands: []string{"go test ./..."}, Scenarios: []string{"unit"}}
		report := eval.Report{
			CommitSHA: "1111111",
			TreeSHA:   "2222222",
			Passed:    false,
			Checks: []eval.CheckResult{{
				Command:  "go test ./...",
				ExitCode: 1,
				Passed:   false,
				Output:   raw,
			}},
			DirtyFiles: []string{dirtyA, dirtyB},
		}
		diag := suite.Diagnose("1111111", "2222222", report, nil, nil)
		if diag == nil {
			t.Fatalf("expected non-nil Diagnostic for failed check")
		}
		assertCleanDiagnosticLine(t, "Diagnose.FirstFailure", diag.FirstFailure, maxFirstFailureRunes)
		assertCleanDiagnosticLine(t, "ArtifactCaption", diag.ArtifactCaption(maxRunes), maxRunes)
		_ = diag.Format()
		if len(diag.ArtifactLog()) > MaxLogBytes {
			t.Fatalf("ArtifactLog exceeded MaxLogBytes")
		}
	})
}

func genANSISeq(t *rapid.T, label string) string {
	return rapid.SampledFrom([]string{
		"\x1b[0m",
		"\x1b[31m",
		"\x1b[1;33;40m",
		"\x1b[?25h",
		"\x1b]0;title\x07",
		"\x1b]8;;https://example.test\x1b\\",
		"\x1bM",
		"\x1b[2K",
	}).Draw(t, label)
}

func TestMergeDiagRapidNoANSIInDiagnostic(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nLines := rapid.IntRange(1, 8).Draw(rt, "nLines")
		markers := []string{"--- FAIL: TestX", "error: failed", "panic: crash", "pkg/a.go:10:2: bad", "plain output"}
		var out strings.Builder
		for i := range nLines {
			a1 := genANSISeq(rt, fmt.Sprintf("a1_%d", i))
			a2 := genANSISeq(rt, fmt.Sprintf("a2_%d", i))
			msg := rapid.SampledFrom(markers).Draw(rt, fmt.Sprintf("m_%d", i))
			extra := rapid.StringMatching(`[A-Za-z0-9 _.:/-]{0,30}`).Draw(rt, fmt.Sprintf("e_%d", i))
			out.WriteString(a1 + msg + " " + extra + a2 + "\n")
		}
		rawOut := out.String()

		ff := FirstFailureLine(rawOut)
		assertCleanDiagnosticLine(rt, "FirstFailureLine", ff, maxFirstFailureRunes)

		capLimit := rapid.IntRange(20, 260).Draw(rt, "capLimit")
		assertCleanDiagnosticLine(rt, "SingleLine", SingleLine(rawOut, capLimit), capLimit)

		suite := Suite{Commands: []string{"go test ./..."}, Scenarios: []string{"tests"}}
		report := eval.Report{
			CommitSHA: "abcdef1",
			TreeSHA:   "1234567",
			Passed:    false,
			Checks: []eval.CheckResult{{
				Command:  "go test ./...",
				ExitCode: 1,
				Passed:   false,
				Output:   rawOut,
			}},
		}
		diag := suite.Diagnose("abcdef1", "1234567", report, nil, nil)
		if diag == nil {
			rt.Fatal("expected non-nil Diagnostic")
			return
		}
		assertCleanDiagnosticLine(rt, "diag.FirstFailure", diag.FirstFailure, maxFirstFailureRunes)
		assertCleanDiagnosticLine(rt, "diag.Format", diag.Format(), 0)
		assertCleanDiagnosticLine(rt, "diag.ArtifactCaption", diag.ArtifactCaption(capLimit), capLimit)
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func genDirtyPathWithSpecials(t *rapid.T, label string) string {
	segA := rapid.StringMatching(`[A-Za-z0-9_.-]{1,10}`).Draw(t, label+"_a")
	sep := rapid.SampledFrom([]string{",", ", ", "\",\"", "[", "]", "\\", " ", "_"}).Draw(t, label+"_sep")
	segB := rapid.StringMatching(`[A-Za-z0-9_.-]{1,10}`).Draw(t, label+"_b")
	return segA + sep + segB + ".txt"
}

func TestMergeDiagRapidCommaPathsPreserved(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nFiles := rapid.IntRange(1, 12).Draw(rt, "nFiles")
		files := make([]string, nFiles)
		for i := range nFiles {
			files[i] = genDirtyPathWithSpecials(rt, fmt.Sprintf("f%d", i))
		}
		want := normalizeDirtyFiles(files)

		d := Diagnostic{
			Code:       DirtyEval,
			Scenario:   "unit",
			TreeSHA:    "deadbee",
			CommitSHA:  "cafebab",
			DirtyFiles: files,
			Output:     "dirty output\n",
		}
		rawLog := d.ArtifactLog()
		parsed, ok := ParseLog(rawLog)
		if !ok {
			rt.Fatalf("ParseLog failed for dirty files %q:\n%s", files, rawLog)
		}
		if !slices.Equal(parsed.DirtyFiles, want) {
			rt.Fatalf("comma paths corrupted in round-trip:\ngot:  %q\nwant: %q", parsed.DirtyFiles, want)
		}

		// A single path with a comma must never collide with two separate paths.
		left := rapid.StringMatching(`[a-z]{1,6}`).Draw(rt, "left")
		right := rapid.StringMatching(`[a-z]{1,6}`).Draw(rt, "right")
		single := Diagnostic{Code: DirtyEval, TreeSHA: "t1", DirtyFiles: []string{left + ", " + right}}
		pair := Diagnostic{Code: DirtyEval, TreeSHA: "t1", DirtyFiles: []string{left, right}}
		if single.ArtifactLog() == pair.ArtifactLog() {
			rt.Fatalf("single comma path collided with pair in ArtifactLog")
		}
		if single.Format() == pair.Format() {
			rt.Fatalf("single comma path collided with pair in Format")
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestMergeDiagRapidDeterminism(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		mode := rapid.IntRange(0, 5).Draw(rt, "mode")
		outText := genANSISeq(rt, "a") + rapid.StringN(0, 120, -1).Draw(rt, "out")
		dirty := rapid.SliceOfN(rapid.StringMatching(`[a-zA-Z0-9_,./-]{1,16}`), 0, 5).Draw(rt, "dirty")

		suite := Suite{Commands: []string{"go test ./..."}, Scenarios: []string{"check"}}
		report := eval.Report{
			CommitSHA:      "1111111",
			TreeSHA:        "2222222",
			Passed:         mode == 0,
			DirtyAfterEval: mode == 1,
			DirtyFiles:     dirty,
			Checks: []eval.CheckResult{{
				Command:  "go test ./...",
				ExitCode: mode,
				Passed:   mode == 0 || mode == 1,
				Output:   outText,
			}},
		}
		var evalErr, ctxErr error
		switch mode {
		case 2:
			evalErr = errors.New("eval failed: " + outText)
		case 3:
			ctxErr = errors.New("canceled")
		case 4:
			report.Checks[0].Command = "different cmd"
		case 5:
			report.Checks[0].ExitCode = -1
		}

		d1 := suite.Diagnose("1111111", "2222222", report, evalErr, ctxErr)
		d2 := suite.Diagnose("1111111", "2222222", report, evalErr, ctxErr)
		if (d1 == nil) != (d2 == nil) {
			rt.Fatalf("Diagnose nil mismatch: %v vs %v", d1, d2)
		}
		if d1 == nil {
			return
		}
		if d1.Code != d2.Code || d1.FirstFailure != d2.FirstFailure ||
			d1.Format() != d2.Format() ||
			d1.ArtifactLog() != d2.ArtifactLog() ||
			d1.ArtifactCaption(180) != d2.ArtifactCaption(180) ||
			!slices.Equal(d1.DirtyFiles, d2.DirtyFiles) {
			rt.Fatalf("non-deterministic diagnostic output:\nd1=%+v\nd2=%+v", d1, d2)
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

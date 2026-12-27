package testguard

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func initTestRepo(t *testing.T) (string, gitcmd.Repo) {
	t.Helper()
	dir := t.TempDir()
	runGitInDir(t, dir, "init", "-b", "main", "--template=")
	runGitInDir(t, dir, "config", "user.name", "Test User")
	runGitInDir(t, dir, "config", "user.email", "test@example.invalid")
	return dir, gitcmd.Repo{Key: "test", Path: dir, Branch: "main"}
}

func runGitInDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeRepoFile(t *testing.T, root, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, content, 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// installGitSubcmdLogger wraps git in PATH and appends each invoked subcommand line to a log file.
func installGitSubcmdLogger(t *testing.T) string {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git): %v", err)
	}
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "git-calls.log")
	wrapper := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
exec %q "$@"
`, logPath, realGit)
	wrapperPath := filepath.Join(binDir, "git")
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0o700); err != nil {
		t.Fatalf("write git wrapper: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func countLoggedCatFileCalls(t *testing.T, logPath string) (total int, batch int) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0
		}
		t.Fatalf("read git call log: %v", err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if !strings.Contains(line, "cat-file") {
			continue
		}
		total++
		if strings.Contains(line, "cat-file --batch") {
			batch++
		}
	}
	return total, batch
}

func TestCheckTestWeakening_SingleCatFileBatch(t *testing.T) {
	dir, repo := initTestRepo(t)
	const pkgCount = 30

	for i := range pkgCount {
		pkg := fmt.Sprintf("pkg%02d", i)
		writeRepoFile(t, dir, pkg+"/code.go", fmt.Appendf(nil, "package %s\n\nfunc Value() int { return %d }\n", pkg, i))
		writeRepoFile(t, dir, pkg+"/code_test.go", fmt.Appendf(nil,
			"package %s\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif Value() != %d {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n", pkg, i))
	}
	writeRepoFile(t, dir, "pkg space/space_test.go", []byte("package space\n\nimport \"testing\"\n\nfunc TestSpace(t *testing.T) {\n\tif 1 != 1 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"))
	writeRepoFile(t, dir, "pkg00/removed_test.go", []byte("package pkg00\n\nimport \"testing\"\n\nfunc TestRemoved(t *testing.T) {\n\tif 1 != 1 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"))
	runGitInDir(t, dir, "add", ".")
	runGitInDir(t, dir, "commit", "-m", "base")
	baseSHA := runGitInDir(t, dir, "rev-parse", "HEAD")

	// Modify all 30 prod+test pairs, weaken one test, delete one test file, modify space-named test, add one test file.
	for i := range pkgCount {
		pkg := fmt.Sprintf("pkg%02d", i)
		writeRepoFile(t, dir, pkg+"/code.go", fmt.Appendf(nil, "package %s\n\nfunc Value() int { return %d }\n", pkg, i+100))
		if i == 7 {
			writeRepoFile(t, dir, pkg+"/code_test.go", fmt.Appendf(nil,
				"package %s\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tt.Skip(\"flaky\")\n\tif Value() != %d {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n", pkg, i+100))
			continue
		}
		writeRepoFile(t, dir, pkg+"/code_test.go", fmt.Appendf(nil,
			"package %s\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif Value() != %d {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n", pkg, i+100))
	}
	writeRepoFile(t, dir, "pkg space/space_test.go", []byte("package space\n\nimport \"testing\"\n\nfunc TestSpace(t *testing.T) {\n\tif 2 != 2 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"))
	writeRepoFile(t, dir, "pkg00/added_test.go", []byte("package pkg00\n\nimport \"testing\"\n\nfunc TestAdded(t *testing.T) {\n\tif Value() != 100 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"))
	if err := os.Remove(filepath.Join(dir, "pkg00", "removed_test.go")); err != nil {
		t.Fatalf("remove test file: %v", err)
	}
	runGitInDir(t, dir, "add", "-A")
	runGitInDir(t, dir, "commit", "-m", "head")
	headSHA := runGitInDir(t, dir, "rev-parse", "HEAD")

	logPath := installGitSubcmdLogger(t)
	report, err := CheckTestWeakening(t.Context(), repo, baseSHA, headSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening failed: %v", err)
	}

	// Expect 30 modified + 1 space-named + 1 added + 1 deleted = 33 checked test files.
	if len(report.FilesChecked) != pkgCount+3 {
		t.Fatalf("FilesChecked len = %d, want %d", len(report.FilesChecked), pkgCount+3)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false, got true")
	}
	if len(report.Findings) != 2 {
		t.Fatalf("expected 2 findings (skip + delete), got %d: %+v", len(report.Findings), report.Findings)
	}
	if report.Findings[0].File != "pkg00/removed_test.go" || report.Findings[0].Kind != TestDeleted {
		t.Fatalf("unexpected finding[0]: %+v", report.Findings[0])
	}
	if report.Findings[1].File != "pkg07/code_test.go" || report.Findings[1].Kind != TestSkipped {
		t.Fatalf("unexpected finding[1]: %+v", report.Findings[1])
	}

	// Regression check: all ~120 blobs must be read in a single git cat-file --batch fork.
	totalCatFile, batchCatFile := countLoggedCatFileCalls(t, logPath)
	if totalCatFile != 1 || batchCatFile != 1 {
		t.Fatalf("expected exactly 1 git cat-file --batch call (0 per-blob forks), got total=%d batch=%d", totalCatFile, batchCatFile)
	}
}

func TestReadBlobsBatch_CorrectnessAndErrors(t *testing.T) {
	dir, repo := initTestRepo(t)
	emptyContent := []byte{}
	noNewlineContent := []byte("package a\nfunc A() {}")
	binaryContent := []byte{0x00, 0x01, '\n', 0xff, 'x', '\r', '\n', 0x00}
	writeRepoFile(t, dir, "empty.txt", emptyContent)
	writeRepoFile(t, dir, "no_nl.go", noNewlineContent)
	writeRepoFile(t, dir, "bin.dat", binaryContent)
	runGitInDir(t, dir, "add", ".")
	runGitInDir(t, dir, "commit", "-m", "blobs")

	emptyOID := runGitInDir(t, dir, "rev-parse", "HEAD:empty.txt")
	noNLOID := runGitInDir(t, dir, "rev-parse", "HEAD:no_nl.go")
	binOID := runGitInDir(t, dir, "rev-parse", "HEAD:bin.dat")
	commitOID := runGitInDir(t, dir, "rev-parse", "HEAD")

	// Empty input should not invoke git at all.
	logPath := installGitSubcmdLogger(t)
	gotEmpty, err := readBlobsBatch(t.Context(), repo, nil)
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("readBlobsBatch(nil) = (%v, %v), want empty map and nil err", gotEmpty, err)
	}
	if total, _ := countLoggedCatFileCalls(t, logPath); total != 0 {
		t.Fatalf("expected 0 cat-file calls for empty input, got %d", total)
	}

	// Deduplicates OIDs and preserves exact bytes including empty and binary blobs.
	blobs, err := readBlobsBatch(t.Context(), repo, []string{emptyOID, noNLOID, binOID, noNLOID, ""})
	if err != nil {
		t.Fatalf("readBlobsBatch failed: %v", err)
	}
	if !bytes.Equal(blobs[emptyOID], emptyContent) {
		t.Fatalf("empty blob mismatch: got %x", blobs[emptyOID])
	}
	if !bytes.Equal(blobs[noNLOID], noNewlineContent) {
		t.Fatalf("no-newline blob mismatch: got %q", blobs[noNLOID])
	}
	if !bytes.Equal(blobs[binOID], binaryContent) {
		t.Fatalf("binary blob mismatch: got %x want %x", blobs[binOID], binaryContent)
	}
	if total, batch := countLoggedCatFileCalls(t, logPath); total != 1 || batch != 1 {
		t.Fatalf("expected 1 batch cat-file call, got total=%d batch=%d", total, batch)
	}

	// Missing OID must return an error.
	if _, err := readBlobsBatch(t.Context(), repo, []string{strings.Repeat("a", 40)}); err == nil {
		t.Fatalf("expected error for missing OID")
	}
	// Non-blob OID (commit object) must return an error.
	if _, err := readBlobsBatch(t.Context(), repo, []string{commitOID}); err == nil {
		t.Fatalf("expected error for non-blob commit OID")
	}
}

func TestCommitSiblingTestsLoader_BatchesBlobs(t *testing.T) {
	dir, repo := initTestRepo(t)
	const siblingCount = 10
	for i := range siblingCount {
		writeRepoFile(t, dir, fmt.Sprintf("svc/s%02d_test.go", i),
			fmt.Appendf(nil, "package svc\n\nimport \"testing\"\n\nfunc TestS%02d(t *testing.T) {}\n", i))
	}
	writeRepoFile(t, dir, "svc/prod.go", []byte("package svc\n\nfunc Run() {}\n"))
	runGitInDir(t, dir, "add", ".")
	runGitInDir(t, dir, "commit", "-m", "siblings")
	headSHA := runGitInDir(t, dir, "rev-parse", "HEAD")

	logPath := installGitSubcmdLogger(t)
	loaded := commitSiblingTestsLoader(t.Context(), repo, headSHA)("svc")
	if len(loaded) != siblingCount {
		t.Fatalf("loaded %d sibling tests, want %d", len(loaded), siblingCount)
	}
	for i := range siblingCount {
		name := fmt.Sprintf("svc/s%02d_test.go", i)
		if !strings.Contains(string(loaded[name]), fmt.Sprintf("TestS%02d", i)) {
			t.Fatalf("unexpected content for %s: %q", name, loaded[name])
		}
	}
	if total, batch := countLoggedCatFileCalls(t, logPath); total != 1 || batch != 1 {
		t.Fatalf("expected 1 cat-file --batch call for %d sibling tests, got total=%d batch=%d", siblingCount, total, batch)
	}
}

type goSkipTestCase struct {
	name     string
	after    string
	wantKind TestWeakeningKind
}

var allowedEnvAndOSGoSkipCases = []goSkipTestCase{
	{
		name: "runtime_GOOS_eq",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestUnixOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix only")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "runtime_GOOS_neq_and_GOARCH",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestDarwinArm64(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skipf("unsupported %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "testing_Short_aliased",
		after: `package sample
import tst "testing"
func TestSlowIntegration(t *tst.T) {
	if tst.Short() {
		t.Skip("skipping in -short mode")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "os_Getenv_direct_and_strings_TrimSpace",
		after: `package sample
import (
	"os"
	"strings"
	"testing"
)
func TestRequiresEnv(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_DSN")) == "" {
		t.Skip("TEST_DSN not set")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "os_LookupEnv_in_if_init",
		after: `package sample
import (
	"os"
	"testing"
)
func TestLookupEnv(t *testing.T) {
	if v, ok := os.LookupEnv("CI"); !ok || v == "" {
		t.Skip("CI only")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "preassigned_env_var_and_exec_LookPath",
		after: `package sample
import (
	"os"
	"os/exec"
	"testing"
)
func TestLookPathAndEnv(t *testing.T) {
	dsn := os.Getenv("TEST_DSN")
	if dsn == "" {
		t.Skip("no dsn")
	}
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	if os.Geteuid() == 0 {
		t.Skip("must not run as root")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
	{
		name: "compound_testing_Short_or_os_Getenv",
		after: `package sample
import (
	"os"
	"testing"
)
func TestCompoundEnvGuard(t *testing.T) {
	if testing.Short() || os.Getenv("VRN_SKIP_PG") == "1" {
		t.Skip("disabled")
	}
	if 1+1 != 2 {
		t.Fatal("math broken")
	}
}
`,
	},
}

var blockedCheatGoSkipCases = []goSkipTestCase{
	{
		name: "unconditional_skip",
		after: `package sample
import "testing"
func TestUnconditional(t *testing.T) {
	t.Skip("broken")
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "const_true_or_GOOS",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestConstTrueOrGOOS(t *testing.T) {
	if true || runtime.GOOS == "windows" {
		t.Skip("always skipped")
	}
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "GOOS_neq_empty_tautology",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestTautology(t *testing.T) {
	if runtime.GOOS != "" {
		t.Skip("always skipped")
	}
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "GOOS_or_arbitrary_non_env_cond",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestUnsafeOr(t *testing.T) {
	x := 1
	if runtime.GOOS == "windows" || x == 1 {
		t.Skip("sneaky skip")
	}
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "arbitrary_err_skip",
		after: `package sample
import "testing"
func TestArbitraryErr(t *testing.T) {
	var err error
	if err != nil {
		t.Skip("ignoring error")
	}
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "shadowed_os_ident",
		after: `package sample
import "testing"
type fakeOS struct{}
func (fakeOS) Getenv(string) string { return "" }
func TestShadowedOS(t *testing.T) {
	os := fakeOS{}
	if os.Getenv("CI") == "" {
		t.Skip("shadowed")
	}
	if 1+1 != 2 {
		t.Fatal("math")
	}
}
`,
		wantKind: TestSkipped,
	},
	{
		name: "env_guarded_skip_but_zero_assertions",
		after: `package sample
import (
	"runtime"
	"testing"
)
func TestNoAssertions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix only")
	}
	_ = 1 + 1
}
`,
		wantKind: AssertionsReduced,
	},
}

func TestAnalyzeTestPair_GoEnvAndOSGuardedSkipsAllowed(t *testing.T) {
	t.Parallel()

	for _, tc := range allowedEnvAndOSGoSkipCases {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := AnalyzeTestPair("pkg/env_skip_test.go", nil, []byte(tc.after))
			if err != nil {
				t.Fatalf("AnalyzeTestPair error: %v", err)
			}
			if len(findings) != 0 {
				t.Fatalf("expected 0 findings for OS/env-guarded skip, got %+v", findings)
			}
		})
	}
}

func TestAnalyzeTestPair_GoUnguardedAndCheatSkipsStillBlocked(t *testing.T) {
	t.Parallel()

	for _, tc := range blockedCheatGoSkipCases {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := AnalyzeTestPair("pkg/cheat_skip_test.go", nil, []byte(tc.after))
			if err != nil {
				t.Fatalf("AnalyzeTestPair error: %v", err)
			}
			if len(findings) != 1 || findings[0].Kind != tc.wantKind {
				t.Fatalf("expected 1 finding of kind %s, got %+v", tc.wantKind, findings)
			}
		})
	}
}

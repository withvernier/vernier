package merge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func TestDerivedValidationRejectsUnexpectedPathsAndLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "allowed.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDerivedWorkFile(dir, "allowed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "allowed.txt"), filepath.Join(dir, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDerivedWorkFile(dir, "linked.txt"); err == nil {
		t.Fatal("accepted symlink")
	}
	if !AnyPathMatchesScope([]string{"docs/a.md"}, []string{"docs/"}) || PathMatchesScopeList("outside/a", []string{"docs/"}) {
		t.Fatal("scope mismatch")
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureNoNestedGitDir(dir); err == nil {
		t.Fatal("accepted nested git")
	}
}

func TestDerivedTimeoutAndEnvironment(t *testing.T) {
	t.Parallel()
	env := cleanDerivedCommandEnv([]string{"PATH=/bin", "GIT_DIR=malicious", "SAFE=bad"})
	for _, item := range env {
		if strings.HasPrefix(item, "GIT_DIR=") {
			t.Fatalf("unexpected environment %q", item)
		}
	}
	start := time.Now()
	if err := RunDerivedWithTimeout(context.Background(), t.TempDir(), "sleep 5", 30*time.Millisecond); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout was not enforced: %v", err)
	}
}

func TestDerivedSentinelErrorsAndCauseWrapping(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "allowed.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "allowed.txt"), filepath.Join(dir, "linked.txt")); err != nil {
		t.Fatal(err)
	}

	if err := VerifyDerivedWorkFile(dir, "linked.txt"); !errors.Is(err, ErrDerivedSymlinkForbidden) {
		t.Fatalf("VerifyDerivedWorkFile(symlink) = %v, want ErrDerivedSymlinkForbidden", err)
	}
	if err := VerifyDerivedWorkFile(dir, ".git/config"); !errors.Is(err, ErrDerivedGitForbidden) {
		t.Fatalf("VerifyDerivedWorkFile(.git) = %v, want ErrDerivedGitForbidden", err)
	}
	if err := VerifyDerivedWorkFile(dir, "subdir"); !errors.Is(err, ErrDerivedUnsupportedObject) {
		t.Fatalf("VerifyDerivedWorkFile(dir) = %v, want ErrDerivedUnsupportedObject", err)
	}
	if err := VerifyDerivedWorkFile(dir, "allowed.txt/child"); !errors.Is(err, ErrDerivedInvalidPath) {
		t.Fatalf("VerifyDerivedWorkFile(non-dir parent) = %v, want ErrDerivedInvalidPath", err)
	}

	var pathErr *os.PathError
	err := VerifyDerivedWorkFile(dir, "missing.txt")
	if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) {
		t.Fatalf("VerifyDerivedWorkFile(missing) = %v, want wrapped os.ErrNotExist/*os.PathError", err)
	}

	err = ensureNoNestedGitDir(filepath.Join(dir, "no-such-dir"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ensureNoNestedGitDir(missing) = %v, want wrapped os.ErrNotExist", err)
	}

	if os.Geteuid() != 0 {
		locked := filepath.Join(t.TempDir(), "locked")
		if err := os.Mkdir(locked, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0700) })

		if err := ensureNoNestedGitDir(locked); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("ensureNoNestedGitDir(locked) = %v, want wrapped os.ErrPermission", err)
		}
	}

	gitRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(gitRoot, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureNoNestedGitDir(gitRoot); !errors.Is(err, ErrDerivedGitForbidden) {
		t.Fatalf("ensureNoNestedGitDir(.git) = %v, want ErrDerivedGitForbidden", err)
	}
}

func TestDerivedRunTimeoutAndFailureChains(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	timeoutErr := RunDerivedWithTimeout(t.Context(), dir, "sleep 5", 30*time.Millisecond)
	if !errors.Is(timeoutErr, ErrDerivedMaterializationTimeout) || !errors.Is(timeoutErr, context.DeadlineExceeded) {
		t.Fatalf("RunDerivedWithTimeout(timeout) = %v, want ErrDerivedMaterializationTimeout wrapping context.DeadlineExceeded", timeoutErr)
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelErr := RunDerivedWithTimeout(cancelCtx, dir, "sleep 5", time.Second)
	if !errors.Is(cancelErr, ErrDerivedMaterializationFailed) || !errors.Is(cancelErr, context.Canceled) {
		t.Fatalf("RunDerivedWithTimeout(cancel) = %v, want ErrDerivedMaterializationFailed wrapping context.Canceled", cancelErr)
	}

	failErr := RunDerivedWithTimeout(t.Context(), dir, "exit 7", time.Second)
	var exitErr *exec.ExitError
	if !errors.Is(failErr, ErrDerivedMaterializationFailed) || !errors.As(failErr, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("RunDerivedWithTimeout(exit 7) = %v, want ErrDerivedMaterializationFailed wrapping ExitError(7)", failErr)
	}
}

func TestVerifyDerivedDiffSentinelsAndChains(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	if _, err := verifyDerivedDiff(dir, []byte("malformed"), []string{"dist/"}); !errors.Is(err, ErrDerivedDiffParse) {
		t.Fatalf("verifyDerivedDiff(malformed) = %v, want ErrDerivedDiffParse", err)
	}

	symlinkRaw := []byte(":000000 120000 0000000 1111111 A\x00dist/link\x00")
	if _, err := verifyDerivedDiff(dir, symlinkRaw, []string{"dist/"}); !errors.Is(err, ErrDerivedSymlinkForbidden) {
		t.Fatalf("verifyDerivedDiff(symlink) = %v, want ErrDerivedSymlinkForbidden", err)
	}

	gitlinkRaw := []byte(":000000 160000 0000000 1111111 A\x00dist/sub\x00")
	if _, err := verifyDerivedDiff(dir, gitlinkRaw, []string{"dist/"}); !errors.Is(err, ErrDerivedUnsupportedObject) {
		t.Fatalf("verifyDerivedDiff(gitlink) = %v, want ErrDerivedUnsupportedObject", err)
	}

	invalidPathRaw := []byte(":000000 100644 0000000 1111111 A\x00../escape.txt\x00")
	_, invalidErr := verifyDerivedDiff(dir, invalidPathRaw, []string{"dist/"})
	if !errors.Is(invalidErr, ErrDerivedInvalidPath) {
		t.Fatalf("verifyDerivedDiff(invalid path) = %v, want ErrDerivedInvalidPath", invalidErr)
	}
	if _, normErr := gitcheck.NormalizeScope([]string{"../escape.txt"}); normErr == nil || !strings.Contains(invalidErr.Error(), normErr.Error()) {
		t.Fatalf("verifyDerivedDiff(invalid path) = %v, want wrapped NormalizeScope cause %v", invalidErr, normErr)
	}

	outsideRaw := []byte(":000000 100644 0000000 1111111 A\x00src/other.txt\x00")
	if _, err := verifyDerivedDiff(dir, outsideRaw, []string{"dist/"}); !errors.Is(err, ErrDerivedOutsideOutputs) {
		t.Fatalf("verifyDerivedDiff(outside) = %v, want ErrDerivedOutsideOutputs", err)
	}
}

func TestDerivedScratchGitErrorChains(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scratchGitDir := filepath.Join(dir, "scratch.git")
	if err := initScratchGitRepo(t.Context(), scratchGitDir, filepath.Join(dir, "objects")); err != nil {
		t.Fatalf("initScratchGitRepo() unexpected error: %v", err)
	}

	workDir := filepath.Join(dir, "work")
	if err := os.Mkdir(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	_, _, err := StageAndVerifyDerivedTree(t.Context(), scratchGitDir, workDir, "0000000000000000000000000000000000000000", filepath.Join(dir, "after.index"), []string{"dist/"})
	var exitErr *exec.ExitError
	if err == nil || !errors.As(err, &exitErr) {
		t.Fatalf("StageAndVerifyDerivedTree(bad tree) = %v, want wrapped *exec.ExitError", err)
	}
}

func TestMigrationVersionDuplicateSentinelClassification(t *testing.T) {
	t.Parallel()

	sentinelErr := fmt.Errorf("%w: 27", gitcheck.ErrDuplicateExtraMigrationVersion)
	classified := classifyMigrationVersionError(sentinelErr)
	if !errors.Is(classified, gitcheck.ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("classifyMigrationVersionError(sentinel) = %v, want ErrDuplicateExtraMigrationVersion preserved", classified)
	}
	requireHTTPStatus(t, classified, http.StatusConflict)

	plainDuplicateText := errors.New("duplicate extra migration version 27 without sentinel")
	plainClassified := classifyMigrationVersionError(plainDuplicateText)
	if errors.Is(plainClassified, gitcheck.ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("classifyMigrationVersionError(plain text) unexpectedly matched sentinel: %v", plainClassified)
	}
	requireHTTPStatus(t, plainClassified, http.StatusBadRequest)

	dupErr := checkExtraMigrationVersions("db/migrations", []string{"027_left.sql", "27_right.sql"})
	if !errors.Is(dupErr, gitcheck.ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("checkExtraMigrationVersions(duplicate) = %v, want ErrDuplicateExtraMigrationVersion", dupErr)
	}
	dupClassified := classifyMigrationVersionError(dupErr)
	if !errors.Is(dupClassified, gitcheck.ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("classifyMigrationVersionError(checkExtraMigrationVersions) = %v, want ErrDuplicateExtraMigrationVersion", dupClassified)
	}
	requireHTTPStatus(t, dupClassified, http.StatusConflict)

	invalidFirstErr := checkExtraMigrationVersions("db/migrations", []string{"invalid.sql", "027_left.sql", "27_right.sql"})
	if errors.Is(invalidFirstErr, gitcheck.ErrDuplicateExtraMigrationVersion) {
		t.Fatalf("checkExtraMigrationVersions(invalid first) unexpectedly matched sentinel: %v", invalidFirstErr)
	}
	requireHTTPStatus(t, classifyMigrationVersionError(invalidFirstErr), http.StatusBadRequest)
}

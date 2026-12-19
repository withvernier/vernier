package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyzeTestPair_SmartRenameDetection(t *testing.T) {
	t.Run("same-file Go rename with identical body passes", func(t *testing.T) {
		before := []byte(`package sample

import "testing"

func TestOldName(t *testing.T) {
	// explanatory comment
	got := 2 + 2
	if got != 4 {
		t.Fatalf("got %d, want 4", got)
	}
}

func TestPreSkippedOld(t *testing.T) {
	if false {
		t.Skip("ci only")
	}
	t.Error("check")
}
`)
		after := []byte(`package sample

import "testing"

func TestNewName(t *testing.T) {
	got := 2 + 2
	if got != 4 { t.Fatalf("got %d, want 4", got) }
}

func TestPreSkippedNew(t *testing.T) {
	if false {
		t.Skip("ci only")
	}
	t.Error("check")
}
`)
		findings, err := AnalyzeTestPair("pkg/rename_test.go", before, after)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(go rename): %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for clean Go rename, got %+v", findings)
		}
	})

	t.Run("same-file TS rename with identical body passes", func(t *testing.T) {
		before := []byte(`import { describe, expect, it } from "bun:test";

describe("OldSuite", () => {
  it("old title", () => {
    // comment before assertion
    const total = 1 + 2;
    expect(total).toBe(3);
  });
});
`)
		after := []byte(`import { describe, expect, test } from "bun:test";

describe("NewSuite", () => {
  test("new title", () => {
    const total = 1 + 2
    expect(total).toBe(3)
  });
});
`)
		findings, err := AnalyzeTestPair("web/test/rename.test.ts", before, after)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(ts rename): %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for clean TS rename, got %+v", findings)
		}
	})

	t.Run("same-file Python rename with identical body passes", func(t *testing.T) {
		before := []byte(`def test_old_behavior():
    # old comment
    value = 3 * 3
    assert value == 9
`)
		after := []byte(`def test_new_behavior():
    value = 3 * 3
    assert value == 9
`)
		findings, err := AnalyzeTestPair("tests/test_rename.py", before, after)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(py rename): %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for clean Python rename, got %+v", findings)
		}
	})
}

func TestAnalyzeTestPair_SmartRenameStillCatchesWeakening(t *testing.T) {
	t.Run("rename that reduces assertions or adds skip is still caught", func(t *testing.T) {
		goBefore := []byte(`package sample

import "testing"

func TestOldReduced(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
	t.Error("4")
}

func TestOldSkipped(t *testing.T) {
	t.Fatal("must run")
}
`)
		goAfter := []byte(`package sample

import "testing"

func TestNewReduced(t *testing.T) {
	t.Error("1")
	t.Error("2")
}

func TestNewSkipped(t *testing.T) {
	t.Skip("disabled")
	t.Fatal("must run")
}
`)
		goFindings, err := AnalyzeTestPair("pkg/weak_rename_test.go", goBefore, goAfter)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(go weak rename): %v", err)
		}
		gotGo := map[string]bool{}
		for _, f := range goFindings {
			gotGo[f.Function+":"+string(f.Kind)] = true
		}
		for _, want := range []string{
			"TestOldReduced:test_deleted",
			"TestOldSkipped:test_deleted",
			"TestNewSkipped:test_skipped",
		} {
			if !gotGo[want] {
				t.Errorf("missing expected Go finding %q in %+v", want, goFindings)
			}
		}

		// TS rename with outer it.skip (same callback bodyHash, but new skip added!).
		tsBefore := []byte(`it("old title", () => {
  expect(1).toBe(1);
});
`)
		tsAfter := []byte(`it.skip("new title", () => {
  expect(1).toBe(1);
});
`)
		tsFindings, err := AnalyzeTestPair("web/test/skip_rename.test.ts", tsBefore, tsAfter)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(ts skip rename): %v", err)
		}
		if len(tsFindings) != 2 {
			t.Fatalf("expected deleted+skipped findings for TS rename+skip, got %+v", tsFindings)
		}

		// Deleting 2 identical tests and adding only 1 must still report 1 deletion.
		dupBefore := []byte(`package sample
import "testing"
func TestDupA(t *testing.T) { t.Fatal("same") }
func TestDupB(t *testing.T) { t.Fatal("same") }
`)
		dupAfter := []byte(`package sample
import "testing"
func TestDupRenamed(t *testing.T) { t.Fatal("same") }
`)
		dupFindings, err := AnalyzeTestPair("pkg/dup_test.go", dupBefore, dupAfter)
		if err != nil {
			t.Fatalf("AnalyzeTestPair(dup rename): %v", err)
		}
		if len(dupFindings) != 1 || dupFindings[0].Kind != TestDeleted {
			t.Fatalf("expected 1 TestDeleted finding when 2 identical tests collapse to 1, got %+v", dupFindings)
		}
	})
}

func TestRepositoryCheckTestWeakening_CrossFileGitMvRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main", "--template=")
	write("pkg/old_test.go", `package pkg

import "testing"

func TestMoveAlpha(t *testing.T) {
	if 2+2 != 4 {
		t.Fatal("math broken")
	}
}

func TestMoveBeta(t *testing.T) {
	t.Error("check 1")
	t.Error("check 2")
}
`)
	write("web/test/old.test.ts", `import { expect, it } from "bun:test";

it("renders widget", () => {
  expect("ok").toBe("ok");
});
`)
	git("add", "--", "pkg/old_test.go", "web/test/old.test.ts")
	git("commit", "-m", "initial tests")
	baseSHA := git("rev-parse", "HEAD")

	repo, err := Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}

	// Stage git mv for both Go and TS test files; check worktree mode first.
	git("mv", "pkg/old_test.go", "pkg/new_test.go")
	git("mv", "web/test/old.test.ts", "web/test/new.test.ts")

	wtClean, err := repo.CheckWorktreeTestWeakening(t.Context(), baseSHA, repo.Path)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening(git mv): %v", err)
	}
	if !wtClean.Passed || len(wtClean.Findings) != 0 {
		t.Fatalf("expected clean worktree report after git mv, got %+v", wtClean)
	}

	// Commit the git mv and verify commit-to-commit CheckTestWeakening passes with 0 findings.
	git("commit", "-m", "git mv test files")
	mvSHA := git("rev-parse", "HEAD")

	commitClean, err := repo.CheckTestWeakening(t.Context(), baseSHA, mvSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening(git mv): %v", err)
	}
	if !commitClean.Passed || len(commitClean.Findings) != 0 {
		t.Fatalf("expected clean commit report after git mv, got %+v", commitClean)
	}

	// Move file AND weaken TestMoveBeta + add t.Skip to TestMoveAlpha -> must STILL fail!
	git("mv", "pkg/new_test.go", "pkg/weak_moved_test.go")
	write("pkg/weak_moved_test.go", `package pkg

import "testing"

func TestMoveAlpha(t *testing.T) {
	t.Skip("skipping after move")
	if 2+2 != 4 {
		t.Fatal("math broken")
	}
}

func TestMoveBeta(t *testing.T) {
	t.Error("check 1")
}
`)
	git("add", "--", "pkg/weak_moved_test.go")
	git("commit", "-m", "move and weaken")
	weakMvSHA := git("rev-parse", "HEAD")

	weakRep, err := repo.CheckTestWeakening(t.Context(), mvSHA, weakMvSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening(move+weaken): %v", err)
	}
	if weakRep.Passed || len(weakRep.Findings) < 3 {
		t.Fatalf("expected weakened cross-file move to fail with >=3 findings, got %+v", weakRep)
	}
}

func analyzeCrossFileGoMove(t *testing.T, beforePath string, beforeSrc []byte, afterPath string, afterSrc []byte) []TestWeakeningFinding {
	t.Helper()
	beforeTests, err := analyzeGoTestSource(beforePath, beforeSrc)
	if err != nil {
		t.Fatalf("analyzeGoTestSource(%s): %v", beforePath, err)
	}
	afterTests, err := analyzeGoTestSource(afterPath, afterSrc)
	if err != nil {
		t.Fatalf("analyzeGoTestSource(%s): %v", afterPath, err)
	}
	return compareAnalyzedTestFiles([]analyzedTestFile{
		{path: beforePath, lang: langGo, beforeTests: beforeTests, afterTests: map[string]testFuncSummary{}},
		{path: afterPath, lang: langGo, beforeTests: map[string]testFuncSummary{}, afterTests: afterTests},
	})
}

func TestCompareAnalyzedTestFiles_CrossPackageGoMovePasses(t *testing.T) {
	before := []byte(`package viking_test

import "testing"

func TestEmbedderAndRRF(t *testing.T) {
	emb := viking.NewEmbedder("http://127.0.0.1:11434")
	chunk := viking.Chunk{ID: "1"}
	got := viking.FuseRRF(emb, chunk)
	if len(got) == 0 {
		t.Fatal("expected hits")
	}
	if got[0].ID != "1" {
		t.Errorf("got %q, want 1", got[0].ID)
	}
}

func TestConcurrentReadsAndUpdates(t *testing.T) {
	idx := viking.NewIndex()
	idx.Touch()
}

func TestPreSkippedAcrossPackages(t *testing.T) {
	if false {
		t.Skip("ci only")
	}
	if viking.Version() == "" {
		t.Fatal("empty version")
	}
}
`)
	after := []byte(`package rag_test

import "testing"

func TestEmbedderAndRRF(t *testing.T) {
	emb := rag.NewHTTPEmbedder("http://127.0.0.1:11434")
	chunk := rag.DocChunk{ID: "1"}
	got := rag.FuseHybridRRF(emb, chunk)
	if len(got) == 0 {
		t.Fatal("expected hits")
	}
	if got[0].ID != "1" {
		t.Errorf("got %q, want 1", got[0].ID)
	}
}

func TestConcurrentReadsAndUpdates(t *testing.T) {
	idx := rag.NewIndex()
	idx.Touch()
	if idx.Len() == 0 {
		t.Fatal("expected non-empty index")
	}
}

func TestPreSkippedAcrossPackages(t *testing.T) {
	if false {
		t.Skip("ci only")
	}
	if rag.Version() == "" {
		t.Fatal("empty version")
	}
}
`)
	findings := analyzeCrossFileGoMove(t, "internal/viking/embedder_test.go", before, "internal/rag/http_embedder_test.go", after)
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings for clean cross-package Go test move, got %+v", findings)
	}
}

func TestCompareAnalyzedTestFiles_CrossPackageGoMoveCatchesWeakening(t *testing.T) {
	t.Run("reduced assertions fails", func(t *testing.T) {
		before := []byte("package viking_test\nimport \"testing\"\nfunc TestEmbedder(t *testing.T) {\n\te := viking.NewEmbedder()\n\tif e == nil { t.Fatal(\"nil\") }\n\tif e.Dim() != 384 { t.Errorf(\"dim\") }\n}\n")
		after := []byte("package rag_test\nimport \"testing\"\nfunc TestEmbedder(t *testing.T) {\n\te := rag.NewHTTPEmbedder()\n\tif e == nil { t.Fatal(\"nil\") }\n}\n")
		findings := analyzeCrossFileGoMove(t, "internal/viking/embedder_test.go", before, "internal/rag/http_embedder_test.go", after)
		if len(findings) != 1 || findings[0].Kind != TestDeleted || findings[0].Function != "TestEmbedder" {
			t.Fatalf("expected TestDeleted for assertion reduction across packages, got %+v", findings)
		}
	})

	t.Run("added t.Skip fails", func(t *testing.T) {
		before := []byte("package viking_test\nimport \"testing\"\nfunc TestEmbedder(t *testing.T) { if viking.NewEmbedder() == nil { t.Fatal(\"nil\") } }\n")
		after := []byte("package rag_test\nimport \"testing\"\nfunc TestEmbedder(t *testing.T) { t.Skip(\"flaky\"); if rag.NewHTTPEmbedder() == nil { t.Fatal(\"nil\") } }\n")
		findings := analyzeCrossFileGoMove(t, "internal/viking/embedder_test.go", before, "internal/rag/http_embedder_test.go", after)
		got := map[string]bool{}
		for _, f := range findings {
			got[f.Function+":"+string(f.Kind)] = true
		}
		for _, want := range []string{"TestEmbedder:test_deleted", "TestEmbedder:test_skipped"} {
			if !got[want] {
				t.Errorf("missing expected finding %q in %+v", want, findings)
			}
		}
	})

	t.Run("empty body stub fails for both asserted and zero-assertion tests", func(t *testing.T) {
		before := []byte("package viking_test\nimport \"testing\"\nfunc TestAsserted(t *testing.T) { if viking.NewEmbedder() == nil { t.Fatal(\"nil\") } }\nfunc TestRaceNoAssert(t *testing.T) { idx := viking.NewIndex(); idx.Touch() }\n")
		after := []byte("package rag_test\nimport \"testing\"\nfunc TestAsserted(t *testing.T) {}\nfunc TestRaceNoAssert(t *testing.T) {}\n")
		findings := analyzeCrossFileGoMove(t, "internal/viking/embedder_test.go", before, "internal/rag/http_embedder_test.go", after)
		got := map[string]bool{}
		for _, f := range findings {
			got[f.Function+":"+string(f.Kind)] = true
		}
		for _, want := range []string{
			"TestAsserted:test_deleted",
			"TestAsserted:assertions_reduced",
			"TestRaceNoAssert:test_deleted",
			"TestRaceNoAssert:assertions_reduced",
		} {
			if !got[want] {
				t.Errorf("missing expected finding %q in %+v", want, findings)
			}
		}
	})

	t.Run("deleted test without move fails", func(t *testing.T) {
		before := []byte("package viking_test\nimport \"testing\"\nfunc TestKept(t *testing.T) { if viking.OK() { t.Fatal(\"bad\") } }\nfunc TestDropped(t *testing.T) { t.Fatal(\"must keep\") }\n")
		after := []byte("package rag_test\nimport \"testing\"\nfunc TestKept(t *testing.T) { if rag.OK() { t.Fatal(\"bad\") } }\n")
		findings := analyzeCrossFileGoMove(t, "internal/viking/a_test.go", before, "internal/rag/a_test.go", after)
		if len(findings) != 1 || findings[0].Kind != TestDeleted || findings[0].Function != "TestDropped" {
			t.Fatalf("expected TestDeleted for TestDropped, got %+v", findings)
		}
	})

	t.Run("same-package move with edited body still fails", func(t *testing.T) {
		before := []byte("package pkg_test\nimport \"testing\"\nfunc TestSamePkg(t *testing.T) { if pkg.Old() == 0 { t.Fatal(\"zero\") } }\n")
		after := []byte("package pkg_test\nimport \"testing\"\nfunc TestSamePkg(t *testing.T) { if pkg.New() == 0 { t.Fatal(\"zero\") } }\n")
		findings := analyzeCrossFileGoMove(t, "internal/pkg/old_test.go", before, "internal/pkg/new_test.go", after)
		if len(findings) != 1 || findings[0].Kind != TestDeleted || findings[0].Function != "TestSamePkg" {
			t.Fatalf("expected same-package body edit move to fail with TestDeleted, got %+v", findings)
		}
	})
}

func TestRepositoryCheckTestWeakening_CrossPackageGoMove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main", "--template=")
	write("internal/viking/embedder_test.go", `package viking_test

import "testing"

func TestEmbedderProtocol(t *testing.T) {
	e := viking.NewEmbedder()
	if e == nil {
		t.Fatal("nil")
	}
	if e.Name() != "ollama" {
		t.Errorf("unexpected name")
	}
}
`)
	git("add", "--", "internal/viking/embedder_test.go")
	git("commit", "-m", "initial viking test")
	baseSHA := git("rev-parse", "HEAD")

	repo, err := Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}

	git("rm", "internal/viking/embedder_test.go")
	write("internal/rag/http_embedder_test.go", `package rag_test

import "testing"

func TestEmbedderProtocol(t *testing.T) {
	e := rag.NewHTTPEmbedder()
	if e == nil {
		t.Fatal("nil")
	}
	if e.Name() != "ollama" {
		t.Errorf("unexpected name")
	}
}
`)
	wtRep, err := repo.CheckWorktreeTestWeakening(t.Context(), baseSHA, repo.Path)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening(cross-pkg move): %v", err)
	}
	if !wtRep.Passed || len(wtRep.Findings) != 0 {
		t.Fatalf("expected clean worktree cross-package move, got %+v", wtRep)
	}

	git("add", "--", "internal/rag/http_embedder_test.go")
	git("commit", "-m", "move viking test to rag")
	headSHA := git("rev-parse", "HEAD")

	commitRep, err := repo.CheckTestWeakening(t.Context(), baseSHA, headSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening(cross-pkg move): %v", err)
	}
	if !commitRep.Passed || len(commitRep.Findings) != 0 {
		t.Fatalf("expected clean commit cross-package move, got %+v", commitRep)
	}
}

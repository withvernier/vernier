package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestClassifyTestFile(t *testing.T) {
	cases := []struct {
		path string
		want testLang
	}{
		{"internal/gitcheck/testguard_test.go", langGo},
		{"web/test/merge.test.ts", langTS},
		{"web/test/merge.spec.ts", langTS},
		{"web/test/copy-chip.test.tsx", langTSX},
		{"web/test/copy-chip.spec.tsx", langTSX},
		{"web/test/util.test.js", langJS},
		{"web/test/util.spec.jsx", langJS},
		{"web/test/util.test.mjs", langJS},
		{"web/test/util.spec.cjs", langJS},
		{"tests/test_billing.py", langPython},
		{"tests/billing_test.py", langPython},
		{"web/src/merge.ts", langNone},
		{"web/src/copy-chip.tsx", langNone},
		{"scripts/helper.py", langNone},
		{"README.md", langNone},
	}
	for _, tc := range cases {
		if got := classifyTestFile(tc.path); got != tc.want {
			t.Errorf("classifyTestFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestAnalyzeTestPair_TypeScriptAndTSX(t *testing.T) {
	before := []byte(`import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup as render } from "react-dom/server";

describe("CopyChip", () => {
  test("renders task chip", () => {
    const html = render(<CopyChip value="VRN-151" kind="task" />);
    expect(html).toContain("VRN-151");
  });

  test("handles skip conversion", () => {
    expect(1 + 1).toBe(2);
  });

  it("reduces assertions", () => {
    expect("a").toBe("a");
    expect("b").toBe("b");
    expect("c").toBe("c");
    expect("d").toBe("d");
  });
});

describe("SuiteSkip", () => {
  test("nested test", () => {
    expect(true).toBe(true);
  });
});

test("todo conversion", () => {
  expect(42).toBe(42);
});
`)
	after := []byte(`import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup as render } from "react-dom/server";

describe("CopyChip", () => {
  test.skip("handles skip conversion", () => {
    expect(1 + 1).toBe(2);
  });

  it("reduces assertions", () => {
    expect("a").toBe("a");
    expect("b").toBe("b");
  });
});

describe.skip("SuiteSkip", () => {
  test("nested test", () => {
    expect(true).toBe(true);
  });
});

test.todo("todo conversion");
`)

	findings, err := AnalyzeTestPair("web/test/chip.test.tsx", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(tsx): %v", err)
	}

	got := map[string]TestWeakeningKind{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = f.Kind
	}
	want := []string{
		"CopyChip > renders task chip:test_deleted",
		"CopyChip > handles skip conversion:test_skipped",
		"CopyChip > reduces assertions:assertions_reduced",
		"SuiteSkip > nested test:test_skipped",
		"todo conversion:test_skipped",
		"todo conversion:assertions_reduced",
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("missing expected finding %q in %+v", key, findings)
		}
	}

	// Verify real repo TSX/TS test files parse cleanly with zero findings against themselves.
	for _, realPath := range []string{"../../web/src/lib/reality-graph.test.ts", "../../web/test/ui-smoke.test.tsx"} {
		raw, err := os.ReadFile(realPath)
		if err != nil {
			t.Fatalf("read %s: %v", realPath, err)
		}
		res, err := AnalyzeTestPair(filepath.Base(realPath), raw, raw)
		if err != nil || len(res) != 0 {
			t.Fatalf("self-compare %s: findings=%+v err=%v", realPath, res, err)
		}
	}
}

func TestAnalyzeTestPair_JavaScript(t *testing.T) {
	before := []byte(`import assert from "node:assert/strict";

describe("math", () => {
  it("adds", (t) => {
    assert.strictEqual(1 + 1, 2);
    assert.equal(2 + 2, 4);
  });

  test("subtracts", () => {
    assert(5 - 2 === 3);
  });
});
`)
	after := []byte(`import assert from "node:assert/strict";

describe("math", () => {
  it("adds", (t) => {
    t.skip("not now");
    assert.strictEqual(1 + 1, 2);
  });

  xtest("subtracts", () => {
    assert(5 - 2 === 3);
  });
});
`)

	findings, err := AnalyzeTestPair("pkg/math.test.js", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(js): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, want := range []string{
		"math > adds:test_skipped",
		"math > adds:assertions_reduced",
		"math > subtracts:test_skipped",
	} {
		if !got[want] {
			t.Errorf("missing expected JS finding %q in %+v", want, findings)
		}
	}
}

func TestAnalyzeTestPair_Python(t *testing.T) {
	before := []byte(`import pytest
import unittest

def test_deleted():
    assert 1 == 1

async def test_decorator_skip():
    assert True

def test_body_skip():
    with pytest.raises(ValueError):
        int("x")
    assert 2 + 2 == 4

class TestCalc(unittest.TestCase):
    def test_assertions_drop(self):
        self.assertEqual(1, 1)
        self.assertTrue(True)
        self.assertIn("a", "abc")
        self.assertIsNotNone(1)

    def test_unittest_skip(self):
        self.assertEqual(2, 2)
`)
	after := []byte(`import pytest
import unittest

@pytest.mark.skip(reason="flaky")
async def test_decorator_skip():
    assert True

def test_body_skip():
    pytest.skip("disabled")
    with pytest.raises(ValueError):
        int("x")
    assert 2 + 2 == 4

class TestCalc(unittest.TestCase):
    def test_assertions_drop(self):
        self.assertEqual(1, 1)

    def test_unittest_skip(self):
        self.skipTest("later")
        self.assertEqual(2, 2)
`)

	findings, err := AnalyzeTestPair("tests/test_calc.py", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(python): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, want := range []string{
		"test_deleted:test_deleted",
		"test_decorator_skip:test_skipped",
		"test_body_skip:test_skipped",
		"TestCalc.test_assertions_drop:assertions_reduced",
		"TestCalc.test_unittest_skip:test_skipped",
	} {
		if !got[want] {
			t.Errorf("missing expected Python finding %q in %+v", want, findings)
		}
	}
}

func TestAnalyzeTestPair_IgnoresStringsAndCommentsInJSAndPython(t *testing.T) {
	tsBefore := []byte(`test("handles docs", () => {
  // expect(fake).toBe(true)
  /* expect(alsoFake).toEqual(1); test.skip("fake", () => {}) */
  const doc1 = "expect(a).toBe(1); assert.equal(1, 1); test.skip('x')";
  const doc2 = ` + "`" + `expect(templateFake).toBe(2); t.skip();` + "`" + `;
  expect(doc1.length).toBeGreaterThan(0);
});
`)
	tsAfter := []byte(`test("handles docs", () => {
  // removed fake expect and skip comments
  const doc1 = "plain string";
  const doc2 = ` + "`" + `test.skip("still a string"); t.skip();` + "`" + `;
  expect(doc1.length).toBeGreaterThan(0);
});
`)
	tsFindings, err := AnalyzeTestPair("web/test/strings.test.ts", tsBefore, tsAfter)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(ts strings): %v", err)
	}
	if len(tsFindings) != 0 {
		t.Fatalf("expected 0 findings for TS comments/strings, got %+v", tsFindings)
	}

	pyBefore := []byte(`def test_strings_and_comments():
    """
    assert fake == 1
    pytest.skip("docstring")
    @pytest.mark.skip
    """
    # assert comment_fake == 1
    # pytest.skip("comment")
    sample = "assert string_fake == 1; self.assertEqual(1, 1); pytest.skip('str')"
    assert len(sample) > 0
`)
	pyAfter := []byte(`def test_strings_and_comments():
    """updated docstring"""
    sample = "pytest.skip('still inside string')"
    assert len(sample) > 0
`)
	pyFindings, err := AnalyzeTestPair("tests/strings_test.py", pyBefore, pyAfter)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(py strings): %v", err)
	}
	if len(pyFindings) != 0 {
		t.Fatalf("expected 0 findings for Python comments/strings, got %+v", pyFindings)
	}
}

func TestAnalyzeTestPair_MultiLangSyntaxErrorFailsClosed(t *testing.T) {
	cases := []struct {
		file string
		bad  string
	}{
		{"a.test.ts", `test("broken", () => { expect(1).toBe(`},
		{"b.test.tsx", `test("broken jsx", () => { const x = <Comp unclosed; });`},
		{"c.test.js", `it("broken", () => { if (true { });`},
		{"test_broken.py", "def test_bad(:\n    assert 1 == 1\n"},
	}
	for _, tc := range cases {
		if _, err := AnalyzeTestPair(tc.file, nil, []byte(tc.bad)); err == nil {
			t.Errorf("expected fail-closed syntax error for %s", tc.file)
		}
	}
}

func TestRepositoryCheckTestWeakeningAndWorktree_MultiLang(t *testing.T) {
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
	write("web/test/app.test.tsx", `test("renders", () => {
  expect(<div />).toBeTruthy();
  expect(1).toBe(1);
});
`)
	write("py/test_service.py", `def test_ok():
    assert 1 == 1
    assert 2 == 2
`)
	git("add", "--", "web/test/app.test.tsx", "py/test_service.py")
	git("commit", "-m", "init multilang tests")
	baseSHA := git("rev-parse", "HEAD")

	// Commit weakening in TS and Python.
	write("web/test/app.test.tsx", `test.skip("renders", () => {
  expect(<div />).toBeTruthy();
});
`)
	write("py/test_service.py", `import pytest

@pytest.mark.skip(reason="temp")
def test_ok():
    assert 1 == 1
`)
	git("add", "--", "web/test/app.test.tsx", "py/test_service.py")
	git("commit", "-m", "weaken multilang tests")
	weakSHA := git("rev-parse", "HEAD")

	repo, err := Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := repo.CheckTestWeakening(t.Context(), baseSHA, weakSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening(multilang): %v", err)
	}
	if rep.Passed || len(rep.FilesChecked) != 2 || len(rep.Findings) != 4 || len(rep.Digest) != 64 {
		t.Fatalf("unexpected multilang commit report: %+v", rep)
	}

	// Worktree mode also detects uncommitted weakening + untracked skipped Python test.
	write("py/extra_test.py", "import pytest\n@pytest.mark.skip\ndef test_new_skipped():\n    assert True\n")
	wtRep, err := repo.CheckWorktreeTestWeakening(t.Context(), baseSHA, repo.Path)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening(multilang): %v", err)
	}
	if wtRep.Passed || len(wtRep.FilesChecked) != 3 || len(wtRep.Findings) != 5 || len(wtRep.Digest) != 64 {
		t.Fatalf("unexpected multilang worktree report: %+v", wtRep)
	}
}

func TestTreeSitterConcurrentRaceSafety(t *testing.T) {
	tsSrc := []byte(`test("a", () => { expect(1).toBe(1); });`)
	tsxSrc := []byte(`test("b", () => { expect(<span />).toBeTruthy(); });`)
	jsSrc := []byte(`it("c", () => { assert.equal(1, 1); });`)
	pySrc := []byte("def test_d():\n    assert 1 == 1\n")

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(4)
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("a.test.ts", tsSrc, tsSrc); err != nil {
				t.Errorf("ts race: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("b.test.tsx", tsxSrc, tsxSrc); err != nil {
				t.Errorf("tsx race: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("c.test.js", jsSrc, jsSrc); err != nil {
				t.Errorf("js race: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("test_d.py", pySrc, pySrc); err != nil {
				t.Errorf("py race: %v", err)
			}
		}()
	}
	wg.Wait()
}

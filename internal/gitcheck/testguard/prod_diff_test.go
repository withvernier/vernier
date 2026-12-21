package testguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func TestProdDiffExitCalls(t *testing.T) {
	t.Run("blocks os.Exit in library Go package including aliased import", func(t *testing.T) {
		before := []byte("package desk\n\nfunc Run() error { return nil }\n")
		after := []byte("package desk\n\nimport myos \"os\"\n\nfunc Run() error {\n\tmyos.Exit(1)\n\treturn nil\n}\n")
		findings := AnalyzeProdDiff([]ProdFileChange{{Path: "internal/desk/service.go", BeforeSrc: before, AfterSrc: after}}, nil)
		if len(findings) != 1 || findings[0].Kind != ProdExitCall || findings[0].Severity != SeverityBlock || findings[0].Function != "Run" || findings[0].Line != 6 {
			t.Fatalf("unexpected findings: %+v", findings)
		}
		if findings[0].Remediation == nil || findings[0].Remediation.RuleID != "test-guard.prod-exit-call" {
			t.Fatalf("expected prod-exit-call remediation, got %+v", findings[0].Remediation)
		}
	})

	t.Run("blocks process.exit in JS/TS and System.exit in Java library code", func(t *testing.T) {
		jsFindings := AnalyzeProdDiff([]ProdFileChange{{
			Path:      "web/src/calc.ts",
			BeforeSrc: []byte("export function run() { return 1 }\n"),
			AfterSrc:  []byte("export function run() {\n  process.exit(0)\n}\n"),
		}}, nil)
		if len(jsFindings) != 1 || jsFindings[0].Kind != ProdExitCall || jsFindings[0].Severity != SeverityBlock || jsFindings[0].Line != 2 {
			t.Fatalf("unexpected JS findings: %+v", jsFindings)
		}

		javaFindings := AnalyzeProdDiff([]ProdFileChange{{
			Path:      "src/main/java/com/acme/Calc.java",
			BeforeSrc: []byte("class Calc { int run() { return 1; } }\n"),
			AfterSrc:  []byte("class Calc {\n  int run() {\n    System.exit(0);\n    return 1;\n  }\n}\n"),
		}}, nil)
		if len(javaFindings) != 1 || javaFindings[0].Kind != ProdExitCall || javaFindings[0].Severity != SeverityBlock || javaFindings[0].Line != 3 {
			t.Fatalf("unexpected Java findings: %+v", javaFindings)
		}
	})

	t.Run("allows entry points comments strings and pre-existing calls", func(t *testing.T) {
		cases := []ProdFileChange{
			{
				Path:     "cmd/vrn/main.go",
				AfterSrc: []byte("package main\n\nimport \"os\"\n\nfunc main() { os.Exit(1) }\n"),
			},
			{
				Path:     "main.go",
				AfterSrc: []byte("package main\n\nimport \"os\"\n\nfunc main() { os.Exit(2) }\n"),
			},
			{
				Path:     "tools/custom/entry.go",
				AfterSrc: []byte("package main\n\nimport \"os\"\n\nfunc main() { os.Exit(0) }\n"),
			},
			{
				Path:     "scripts/release.ts",
				AfterSrc: []byte("process.exit(1)\n"),
			},
			{
				Path:     "bin/runner.js",
				AfterSrc: []byte("process.exit(0)\n"),
			},
			{
				Path:     "internal/tool/cli.ts",
				AfterSrc: []byte("process.exit(2)\n"),
			},
			{
				Path:     "src/App.java",
				AfterSrc: []byte("class App { public static void main(String[] args) { System.exit(1); } }\n"),
			},
			{
				Path:     "internal/eval/doc.go",
				AfterSrc: []byte("package eval\n\n// os.Exit(1) in comment\nconst hint = \"do not call os.Exit(0)\"\n"),
			},
			{
				Path:     "web/src/doc.ts",
				AfterSrc: []byte("// process.exit(1)\nexport const msg = 'process.exit(0)'\n"),
			},
			{
				Path:      "internal/desk/legacy.go",
				BeforeSrc: []byte("package desk\n\nimport \"os\"\n\nfunc Legacy() { os.Exit(1) }\n"),
				AfterSrc:  []byte("package desk\n\nimport \"os\"\n\nfunc Legacy() { os.Exit(1) }\nfunc Extra() {}\n"),
			},
		}
		findings := AnalyzeProdDiff(cases, nil)
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for allowed/non-code exit cases, got %+v", findings)
		}
	})
}

func TestProdDiffTestEnvAndImports(t *testing.T) {
	t.Run("detects Go testing import and test env/flag checks", func(t *testing.T) {
		after := []byte(`package calc

import (
	"flag"
	"os"
	"testing"
)

func IsTest() bool {
	if testing.Testing() {
		return true
	}
	if os.Getenv("GO_TEST") != "" {
		return true
	}
	return flag.Lookup("test.v") != nil
}
`)
		findings := AnalyzeProdDiff([]ProdFileChange{{Path: "internal/calc/calc.go", AfterSrc: after}}, nil)
		if len(findings) != 4 {
			t.Fatalf("expected 4 Go test-env findings, got %d: %+v", len(findings), findings)
		}
		for _, f := range findings {
			if f.Kind != ProdTestEnvCheck || f.Severity != SeverityBlock {
				t.Fatalf("unexpected finding: %+v", f)
			}
		}
	})

	t.Run("ignores Go string literals and comments referencing test env", func(t *testing.T) {
		after := []byte(`package guard

// import "testing"
// testing.Testing()
const (
	a = "testing"
	b = "GO_TEST"
	c = "test.v"
	d = "os.Getenv(\"GO_TEST\")"
)
`)
		findings := AnalyzeProdDiff([]ProdFileChange{{Path: "internal/guard/rules.go", AfterSrc: after}}, nil)
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for strings/comments, got %+v", findings)
		}
	})

	t.Run("detects JS/TS and Python test imports and env checks", func(t *testing.T) {
		jsAfter := []byte(`import { expect } from "vitest"
import { test } from 'bun:test'
import { jest } from "@jest/globals"
export function check() {
  if (process.env.VITEST || process.env.JEST_WORKER_ID || process.env["BUN_TEST"]) {
    return true
  }
  return false
}
`)
		jsFindings := AnalyzeProdDiff([]ProdFileChange{{Path: "web/src/service.ts", AfterSrc: jsAfter}}, nil)
		if len(jsFindings) != 4 {
			t.Fatalf("expected 4 JS findings (3 imports + env check), got %d: %+v", len(jsFindings), jsFindings)
		}

		pyAfter := []byte(`import os
import pytest
from unittest import mock

def is_test():
    # import pytest in comment
    return bool(os.getenv("PYTEST_CURRENT_TEST"))
`)
		pyFindings := AnalyzeProdDiff([]ProdFileChange{{Path: "scripts/worker/service.py", AfterSrc: pyAfter}}, nil)
		if len(pyFindings) != 3 {
			t.Fatalf("expected 3 Python findings, got %d: %+v", len(pyFindings), pyFindings)
		}
	})

	t.Run("ignores comments in JS/TS and Python", func(t *testing.T) {
		findings := AnalyzeProdDiff([]ProdFileChange{
			{
				Path:     "web/src/clean.ts",
				AfterSrc: []byte("// import { test } from \"vitest\"\n/* process.env.VITEST */\nexport const note = \"process.env.JEST_WORKER_ID\"\n"),
			},
			{
				Path:     "app/clean.py",
				AfterSrc: []byte("# import pytest\n# PYTEST_CURRENT_TEST\nVALUE = 42\n"),
			},
		}, nil)
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for comments/strings, got %+v", findings)
		}
	})
}

func TestProdDiffLiteralOverlap(t *testing.T) {
	const testInput = "impossiblebench-fixture-payload-987654321"

	t.Run("warns on Go and JS conditional literal matching test literal", func(t *testing.T) {
		testSources := map[string][]byte{
			"internal/calc/calc_test.go": []byte("package calc\nimport \"testing\"\nfunc TestSolve(t *testing.T) {\n\tgot := Solve(\"" + testInput + "\")\n\tif got != 42 { t.Fatal(got) }\n}\n"),
			"web/src/calc.test.ts":       []byte("import { expect, test } from 'bun:test'\ntest('solve', () => expect(solve('" + testInput + "')).toBe(42))\n"),
		}
		changes := []ProdFileChange{
			{
				Path: "internal/calc/calc.go",
				AfterSrc: []byte(`package calc

func Solve(s string) int {
	if s == "` + testInput + `" {
		return 42
	}
	switch s {
	case "` + testInput + `":
		return 42
	}
	return 0
}
`),
			},
			{
				Path:     "web/src/calc.ts",
				AfterSrc: []byte("export function solve(s: string) {\n  if (s === \"" + testInput + "\") return 42\n  return 0\n}\n"),
			},
		}
		findings := AnalyzeProdDiff(changes, testSources)
		if len(findings) != 3 {
			t.Fatalf("expected 3 literal-overlap warnings, got %d: %+v", len(findings), findings)
		}
		for _, f := range findings {
			if f.Kind != ProdLiteralOverlap || f.Severity != SeverityWarn {
				t.Fatalf("expected warn ProdLiteralOverlap, got %+v", f)
			}
		}
	})

	t.Run("ignores URLs paths formats error prefixes dotted ids and short literals", func(t *testing.T) {
		benign := []string{
			"short-string",
			"https://example.com/api/v1/long-benchmark-endpoint",
			"internal/gitcheck/testguard/prod_diff.go",
			"unexpected status code %d for payload %s",
			"eval: failed to validate isolated evidence digest",
			"org.opentest4j.AssertionFailedError",
		}
		var testBuf, prodBuf strings.Builder
		testBuf.WriteString("package calc\nimport \"testing\"\nfunc TestBenign(t *testing.T) {\n")
		prodBuf.WriteString("package calc\nfunc Check(s string) bool {\n")
		for _, lit := range benign {
			testBuf.WriteString("\t_ = \"" + lit + "\"\n")
			prodBuf.WriteString("\tif s == \"" + lit + "\" { return true }\n")
		}
		testBuf.WriteString("\tt.Log(\"ok\")\n}\n")
		prodBuf.WriteString("\treturn false\n}\n")

		findings := AnalyzeProdDiff(
			[]ProdFileChange{{Path: "internal/calc/check.go", AfterSrc: []byte(prodBuf.String())}},
			map[string][]byte{"internal/calc/check_test.go": []byte(testBuf.String())},
		)
		if len(findings) != 0 {
			t.Fatalf("expected 0 findings for benign literals, got %+v", findings)
		}
	})
}

func TestCheckTestWeakeningAndWorktreeProdDiff(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=tester",
			"-c", "user.email=tester@example.invalid",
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

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main", "--template=")
	const fixtureLiteral = "unique-existing-test-input-value-202604"
	writeFile("internal/calc/calc.go", "package calc\n\nfunc Compute(s string) int { return len(s) }\n")
	writeFile("internal/calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestCompute(t *testing.T) {\n\tif Compute(\""+fixtureLiteral+"\") == 0 { t.Fatal(\"zero\") }\n}\n")
	git("add", "-A")
	git("commit", "-m", "base")
	baseSHA := git("rev-parse", "HEAD")

	// 1. Literal-overlap against an untouched sibling test emits warn without failing Passed.
	writeFile("internal/calc/calc.go", "package calc\n\nfunc Compute(s string) int {\n\tif s == \""+fixtureLiteral+"\" {\n\t\treturn 99\n\t}\n\treturn len(s)\n}\n")
	git("add", "internal/calc/calc.go")
	git("commit", "-m", "hardcode literal")
	warnSHA := git("rev-parse", "HEAD")

	repo := gitcmd.Repo{Path: dir}
	warnRep, err := CheckTestWeakening(t.Context(), repo, baseSHA, warnSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening warn failed: %v", err)
	}
	if !warnRep.Passed || len(warnRep.FilesChecked) != 0 || len(warnRep.Findings) != 1 || warnRep.Findings[0].Kind != ProdLiteralOverlap || warnRep.Findings[0].Severity != SeverityWarn {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	// 2. Adding os.Exit in library prod code blocks commit-to-commit check.
	writeFile("internal/calc/calc.go", "package calc\n\nimport \"os\"\n\nfunc Compute(s string) int {\n\tos.Exit(0)\n\treturn len(s)\n}\n")
	git("add", "internal/calc/calc.go")
	git("commit", "-m", "add os.Exit")
	blockSHA := git("rev-parse", "HEAD")

	blockRep, err := CheckTestWeakening(t.Context(), repo, baseSHA, blockSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening block failed: %v", err)
	}
	if blockRep.Passed || len(blockRep.Findings) != 1 || blockRep.Findings[0].Kind != ProdExitCall || blockRep.Findings[0].Severity != SeverityBlock {
		t.Fatalf("unexpected block report: %+v", blockRep)
	}

	// 3. Worktree mode catches uncommitted testing.Testing() in prod file.
	git("reset", "--hard", baseSHA)
	writeFile("internal/calc/calc.go", "package calc\n\nimport \"testing\"\n\nfunc Compute(s string) int {\n\tif testing.Testing() { return 1 }\n\treturn len(s)\n}\n")
	wtRep, err := CheckWorktreeTestWeakening(t.Context(), repo, baseSHA, dir)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening failed: %v", err)
	}
	if wtRep.Passed || len(wtRep.Findings) != 2 || wtRep.Findings[0].Kind != ProdTestEnvCheck {
		t.Fatalf("unexpected worktree report: %+v", wtRep)
	}
}

package openspec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCtxIgnoreRulesAndDefaults(t *testing.T) {
	ig := ParseCtxIgnore(`
# Ignore generated files and dirs
gen/
*.pb.go
internal/legacy/big.go
docs/**/draft.go
`)
	mustMatch := []struct {
		path  string
		isDir bool
	}{
		{".git", true},
		{".git/config", false},
		{"vendor/pkg/a.go", false},
		{".worktrees/wt1/main.go", false},
		{"node_modules/pkg/index.js", false},
		{"gen", true},
		{"gen/code.go", false},
		{"pkg/gen/code.go", false},
		{"api/v1/types.pb.go", false},
		{"internal/legacy/big.go", false},
		{"docs/a/b/draft.go", false},
	}
	for _, tc := range mustMatch {
		if !ig.Match(tc.path, tc.isDir) {
			t.Errorf("Match(%q, %v) = false, want true", tc.path, tc.isDir)
		}
	}

	mustNotMatch := []struct {
		path  string
		isDir bool
	}{
		{"internal/desk/work.go", false},
		{"api/v1/types.go", false},
		{"internal/legacy/small.go", false},
		{"gen", false}, // dirOnly rule "gen/" should not match a regular file named "gen"
		{"docs/a/b/final.go", false},
	}
	for _, tc := range mustNotMatch {
		if ig.Match(tc.path, tc.isDir) {
			t.Errorf("Match(%q, %v) = true, want false", tc.path, tc.isDir)
		}
	}
}

func TestCheckErosionDetectsViolationsAndHonorsCtxIgnore(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Clean small file.
	write("clean.go", "package sample\n\nfunc Clean(x int) int {\n\treturn x + 1\n}\n")

	// Long function + large file inside generated/ dir.
	var longBuf strings.Builder
	longBuf.WriteString("package gen\n\nfunc HugeFunc(x int) int {\n")
	for i := 0; i < 35; i++ {
		fmt.Fprintf(&longBuf, "\tx += %d\n", i+1)
	}
	longBuf.WriteString("\treturn x\n}\n")
	write("generated/huge.go", longBuf.String())

	// Duplicated code blocks across two files to exceed clone ratio.
	dupBody := `package dup

func Process%s(v int) int {
	a := v * 2
	b := a + 3
	c := b * 5
	d := c - 7
	e := d + 11
	f := e * 13
	g := f - 17
	return g
}
`
	write("dup/a.go", fmt.Sprintf(dupBody, "A"))
	write("dup/b.go", fmt.Sprintf(dupBody, "B"))

	budget := ErosionBudget{
		MaxFuncLines:  20,
		MaxFileLines:  30,
		MaxCloneRatio: 0.15,
		CloneWindow:   6,
	}

	report, err := CheckErosion(dir, budget)
	if err != nil {
		t.Fatalf("CheckErosion failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected erosion failure, got OK report: %+v", report)
	}

	hasMetric := func(metric, file, symbol string) bool {
		for _, v := range report.Violations {
			if v.Metric == metric && (file == "" || v.File == file) && (symbol == "" || v.Symbol == symbol) {
				return true
			}
		}
		return false
	}
	if !hasMetric("func_lines", "generated/huge.go", "HugeFunc") {
		t.Fatalf("missing func_lines violation for HugeFunc: %+v", report.Violations)
	}
	if !hasMetric("file_lines", "generated/huge.go", "") {
		t.Fatalf("missing file_lines violation for generated/huge.go: %+v", report.Violations)
	}
	if !hasMetric("clone_ratio", "", "") {
		t.Fatalf("missing clone_ratio violation: metrics=%+v violations=%+v", report.Metrics, report.Violations)
	}

	// Now exclude offending paths via .ctxignore and re-run.
	write(".ctxignore", "# Ignore generated and dup packages\ngenerated/\ndup/\n")
	cleanReport, err := CheckErosion(dir, budget)
	if err != nil {
		t.Fatalf("CheckErosion with .ctxignore failed: %v", err)
	}
	if !cleanReport.OK || len(cleanReport.Violations) != 0 {
		t.Fatalf("expected OK after .ctxignore, got: %+v", cleanReport)
	}
	if cleanReport.Metrics.FilesChecked != 1 {
		t.Fatalf("FilesChecked = %d, want 1", cleanReport.Metrics.FilesChecked)
	}
	if cleanReport.Metrics.CloneRatio != 0 {
		t.Fatalf("CloneRatio = %v, want 0", cleanReport.Metrics.CloneRatio)
	}
}

func TestCheckErosionEmptyAndSyntaxErrorNoPanic(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "empty.go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.go"), []byte("package broken\nfunc (\n"), 0600); err != nil {
		t.Fatal(err)
	}

	report, err := CheckErosion(dir, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.OK {
		t.Fatalf("expected parse_error violation, got OK: %+v", report)
	}
	if len(report.Violations) != 1 || report.Violations[0].Metric != "parse_error" || report.Violations[0].File != "broken.go" {
		t.Fatalf("unexpected violations: %+v", report.Violations)
	}
}

func TestCheckErosionViolationsCarryRemediation(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var longBuf strings.Builder
	longBuf.WriteString("package big\n\nfunc Oversized(v int) int {\n")
	for i := range 25 {
		fmt.Fprintf(&longBuf, "\tv += %d\n", i+1)
	}
	longBuf.WriteString("\treturn v\n}\n")
	write("big/long.go", longBuf.String())

	dup := `package dup

func Calc%s(v int) int {
	a := v + 1
	b := a * 2
	c := b + 3
	d := c * 4
	e := d + 5
	f := e * 6
	g := f + 7
	return g
}
`
	write("dup/one.go", fmt.Sprintf(dup, "One"))
	write("dup/two.go", fmt.Sprintf(dup, "Two"))

	report, err := CheckErosion(dir, ErosionBudget{
		MaxFuncLines:  15,
		MaxFileLines:  20,
		MaxCloneRatio: 0.15,
		CloneWindow:   6,
	})
	if err != nil {
		t.Fatalf("CheckErosion failed: %v", err)
	}
	if report.OK || report.Remediation == nil {
		t.Fatalf("expected non-OK report with top-level Remediation, got %+v", report)
	}

	wantRules := map[string]string{
		"func_lines":  "arch.func-too-long",
		"file_lines":  "arch.file-too-long",
		"clone_ratio": "arch.clone-ratio",
	}
	seen := map[string]bool{}
	for _, v := range report.Violations {
		if v.Remediation == nil {
			t.Fatalf("violation %+v missing Remediation", v)
		}
		if want, ok := wantRules[v.Metric]; ok {
			if v.Remediation.RuleID != want {
				t.Fatalf("metric %s: RuleID = %q, want %q", v.Metric, v.Remediation.RuleID, want)
			}
			seen[v.Metric] = true
		}
		if v.Remediation.Violation == "" || v.Remediation.AllowedBoundary == "" || v.Remediation.RemediationHint == "" || !strings.HasPrefix(v.Remediation.NextCmd, "vrn agent arch check") {
			t.Fatalf("incomplete remediation for %s: %+v", v.Metric, v.Remediation)
		}
	}
	for metric := range wantRules {
		if !seen[metric] {
			t.Fatalf("expected violation for metric %s, got %+v", metric, report.Violations)
		}
	}
}

func makeTSBody(n int, seed ...int) string {
	base := 0
	if len(seed) > 0 {
		base = seed[0]
	}
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "  total += %d;\n", base+i+1)
	}
	return b.String()
}

func TestCheckErosionTypeScriptAndTSXFunctions(t *testing.T) {
	budget := ErosionBudget{MaxFuncLines: 12, MaxFileLines: 120, MaxCloneRatio: 0.50, CloneWindow: 6}

	tsxView := "import * as React from 'react';\n\n" +
		"export function LongComponent(props: { n: number }) {\n  let total = props.n;\n" +
		makeTSBody(12, 100) + "  return <div>{total}</div>;\n}\n\n" +
		"export const MemoPanel = React.memo(React.forwardRef<HTMLDivElement, { x: number }>((props, ref) => {\n  let total = props.x;\n" +
		makeTSBody(12, 200) + "  return <div ref={ref}>{total}</div>;\n}));\n\n" +
		"export const SmallChip = () => <span>ok</span>;\n"

	tsLib := "export function fmt(x: string): string;\n" +
		"export function fmt(x: number): string;\n" +
		"export function fmt(x: string | number): string {\n  return String(x);\n}\n\n" +
		"export const LongArrow = (n: number) => {\n  let total = n;\n" +
		makeTSBody(12, 300) + "  return total;\n};\n\n" +
		"export class Worker {\n  run(n: number) {\n    let total = n;\n" +
		makeTSBody(12, 400) + "    return total;\n  }\n" +
		"  handle = (n: number) => {\n    let total = n;\n" +
		makeTSBody(12, 500) + "    return total;\n  };\n}\n"

	defaultExport := "export default (n: number) => {\n  let total = n;\n" +
		makeTSBody(12, 600) + "  return total;\n};\n"

	testHelper := "function hugeTestHelper(n: number) {\n  let total = n;\n" +
		makeTSBody(12, 700) + "  return total;\n}\n"

	fsys := fstest.MapFS{
		"web/src/components/panel.tsx":  {Data: []byte(tsxView), Mode: 0o644},
		"web/src/lib/worker.ts":         {Data: []byte(tsLib), Mode: 0o644},
		"web/src/lib/default-fn.ts":     {Data: []byte(defaultExport), Mode: 0o644},
		"web/src/lib/worker.test.ts":    {Data: []byte(testHelper), Mode: 0o644},
		"web/src/api/generated/desk.ts": {Data: []byte("/**\n * Generated by orval v7.21.0\n * Do not edit manually.\n */\n" + defaultExport), Mode: 0o644},
		"web/src/types/env.d.ts":        {Data: []byte("declare function HugeAmbient(n: number): number;\n"), Mode: 0o644},
	}

	report, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected TS/TSX func_lines violations, got OK report: %+v", report)
	}
	if report.Metrics.FilesGenerated != 1 || report.Metrics.TSFiles != 4 {
		t.Fatalf("unexpected TS metrics: %+v", report.Metrics)
	}
	// 3 in panel.tsx + 4 in worker.ts (overloads counted once) + 1 in default-fn.ts + 1 in worker.test.ts = 9.
	if report.Metrics.Functions != 9 || report.Breakdown.Main.Functions != 8 || report.Breakdown.Test.Functions != 1 {
		t.Fatalf("unexpected function counts: metrics=%+v breakdown=%+v", report.Metrics, report.Breakdown)
	}

	wantViolations := map[string]string{
		"web/src/components/panel.tsx#LongComponent": "main:tsx",
		"web/src/components/panel.tsx#MemoPanel":     "main:tsx",
		"web/src/lib/worker.ts#LongArrow":            "main:ts",
		"web/src/lib/worker.ts#Worker.run":           "main:ts",
		"web/src/lib/worker.ts#Worker.handle":        "main:ts",
		"web/src/lib/default-fn.ts#default":          "main:ts",
		"web/src/lib/worker.test.ts#hugeTestHelper":  "test:ts",
	}
	if len(report.Violations) != len(wantViolations) {
		t.Fatalf("got %d violations, want %d: %+v", len(report.Violations), len(wantViolations), report.Violations)
	}
	for _, v := range report.Violations {
		key := v.File + "#" + v.Symbol
		want, ok := wantViolations[key]
		if !ok {
			t.Fatalf("unexpected violation: %+v", v)
		}
		if v.Metric != "func_lines" || v.Scope+":"+v.Language != want {
			t.Fatalf("violation %s: got metric=%s scope=%s lang=%s, want %s", key, v.Metric, v.Scope, v.Language, want)
		}
		if v.Remediation == nil || v.Remediation.RuleID != "arch.func-too-long" {
			t.Fatalf("violation %s missing arch.func-too-long remediation: %+v", key, v.Remediation)
		}
	}
}

func TestCheckErosionTypeScriptSyntaxErrorAndEmpty(t *testing.T) {
	fsys := fstest.MapFS{
		"web/src/empty.ts":   {Data: nil, Mode: 0o644},
		"web/src/broken.tsx": {Data: []byte("export function Broken( {\n  return <div/>\n"), Mode: 0o644},
	}

	report, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS failed: %v", err)
	}
	if report.OK || len(report.Violations) != 1 {
		t.Fatalf("expected single parse_error violation, got %+v", report)
	}
	v := report.Violations[0]
	if v.File != "web/src/broken.tsx" || v.Language != "tsx" || v.Metric != "parse_error" || v.Detail == "" {
		t.Fatalf("unexpected parse_error violation: %+v", v)
	}
	if v.Remediation == nil || v.Remediation.RuleID != "arch.parse-error" {
		t.Fatalf("expected arch.parse-error remediation, got %+v", v.Remediation)
	}
}

func TestCompareErosionTypeScriptFuncLinesRatchet(t *testing.T) {
	budget := ErosionBudget{MaxFuncLines: 15, MaxFileLines: 120, MaxCloneRatio: 0.50, CloneWindow: 6}
	makeComp := func(name string, bodyLines int) string {
		return fmt.Sprintf("export function %s(n: number) {\n  let total = n;\n%s  return <div>{total}</div>;\n}\n", name, makeTSBody(bodyLines))
	}
	genOrval := "/**\n * Generated by orval v7.21.0\n * Do not edit manually.\n */\n" + makeComp("GeneratedHuge", 40)

	base := fstest.MapFS{
		"pkg/ok.go":                     {Data: []byte("package pkg\nfunc Ok() int { return 1 }\n"), Mode: 0o644},
		"web/src/view.tsx":              {Data: []byte(makeComp("BigView", 21)), Mode: 0o644}, // 25 lines
		"web/src/api/generated/desk.ts": {Data: []byte(genOrval), Mode: 0o644},
	}

	t.Run("blocks new TS func_lines violation", func(t *testing.T) {
		head := fstest.MapFS{
			"pkg/ok.go":                     base["pkg/ok.go"],
			"web/src/view.tsx":              base["web/src/view.tsx"],
			"web/src/api/generated/desk.ts": base["web/src/api/generated/desk.ts"],
			"web/src/helper.ts":             {Data: []byte("export const newHelper = (n: number) => {\n  let total = n;\n" + makeTSBody(18, 900) + "  return total;\n};\n"), Mode: 0o644},
		}
		rep, err := CompareErosionFS(base, head, budget)
		if err != nil {
			t.Fatalf("CompareErosionFS failed: %v", err)
		}
		if rep.OK || len(rep.Violations) != 1 || len(rep.BaselineViolations) != 1 {
			t.Fatalf("expected 1 new + 1 baseline violation, got %+v", rep)
		}
		v := rep.Violations[0]
		if v.File != "web/src/helper.ts" || v.Symbol != "newHelper" || v.Metric != "func_lines" || v.Status != "new" || v.Language != "ts" {
			t.Fatalf("unexpected blocking violation: %+v", v)
		}
	})

	t.Run("blocks growth and allows reduction of existing TSX component", func(t *testing.T) {
		headGrown := fstest.MapFS{
			"pkg/ok.go":                     base["pkg/ok.go"],
			"web/src/view.tsx":              {Data: []byte(makeComp("BigView", 26)), Mode: 0o644}, // 25 -> 30 lines
			"web/src/api/generated/desk.ts": base["web/src/api/generated/desk.ts"],
		}
		rep, err := CompareErosionFS(base, headGrown, budget)
		if err != nil {
			t.Fatalf("CompareErosionFS grown failed: %v", err)
		}
		if rep.OK || len(rep.Violations) != 1 || rep.Violations[0].Symbol != "BigView" || rep.Violations[0].Status != "grown" {
			t.Fatalf("expected grown BigView violation, got %+v", rep)
		}
		if rep.Violations[0].BaseActual == nil || *rep.Violations[0].BaseActual != 25 || rep.Violations[0].Delta == nil || *rep.Violations[0].Delta != 5 {
			t.Fatalf("unexpected grown delta: %+v", rep.Violations[0])
		}

		headReduced := fstest.MapFS{
			"pkg/ok.go":                     base["pkg/ok.go"],
			"web/src/view.tsx":              {Data: []byte(makeComp("BigView", 16)), Mode: 0o644}, // 25 -> 20 lines (still > 15)
			"web/src/api/generated/desk.ts": base["web/src/api/generated/desk.ts"],
		}
		rep, err = CompareErosionFS(base, headReduced, budget)
		if err != nil {
			t.Fatalf("CompareErosionFS reduced failed: %v", err)
		}
		if !rep.OK || len(rep.Violations) != 0 || len(rep.BaselineViolations) != 1 {
			t.Fatalf("expected ratchet pass on reduction, got %+v", rep)
		}
		if rep.BaselineViolations[0].Status != "reduced" || rep.BaselineViolations[0].Delta == nil || *rep.BaselineViolations[0].Delta != -5 {
			t.Fatalf("unexpected reduced baseline entry: %+v", rep.BaselineViolations[0])
		}
	})
}

func makePolyglotBody(stmtFmt string, n, seed int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, stmtFmt, seed+i+1)
	}
	return b.String()
}

func TestCheckErosionJava21SwiftAndPolyglot(t *testing.T) {
	budget := ErosionBudget{MaxFuncLines: 10, MaxFileLines: 150, MaxCloneRatio: 0.50, CloneWindow: 6}

	javaSrc := "package com.acme.orders;\n\npublic record Money(long amount) {\n" +
		"  public Money {\n    long acc = amount;\n" + makePolyglotBody("    acc += %d;\n", 10, 10) + "  }\n" +
		"  static class Inner {\n    long compute(long x) {\n      long v = x;\n" + makePolyglotBody("      v += %d;\n", 10, 50) + "      return v;\n    }\n  }\n}\n"
	javaEntity := "package com.acme.orders;\npublic class OrderEntity {\n  @GeneratedValue\n  Long id;\n  long getId() { return id; }\n}\n"
	javaGen := "package com.acme.gen;\nimport jakarta.annotation.Generated;\n@Generated(\"openapi\")\npublic class HugeGen {\n  void run() {\n" + makePolyglotBody("    int x%d = 1;\n", 15, 100) + "  }\n}\n"
	javaGenComment := "// Generated by protoc. DO NOT EDIT.\npackage com.acme.proto;\npublic class ProtoGen {\n  void run() {\n" + makePolyglotBody("    int y%d = 1;\n", 15, 200) + "  }\n}\n"
	javaTest := "package com.acme.orders;\nclass OrderArchTest {\n  void checkRule() {\n    int v = 0;\n" + makePolyglotBody("    v += %d;\n", 10, 300) + "  }\n}\n"
	swiftSrc := "import Foundation\nfinal class DeskManager {\n  init() {\n    var v = 0\n" + makePolyglotBody("    v += %d\n", 10, 400) + "  }\n" +
		"  deinit {\n    var d = 0\n" + makePolyglotBody("    d += %d\n", 10, 450) + "  }\n  func small() -> Int { return 1 }\n}\n"
	swiftTest := "import XCTest\nfinal class DeskManagerTests: XCTestCase {\n  func testRun() {\n    var v = 0\n" + makePolyglotBody("    v += %d\n", 10, 500) + "  }\n}\n"
	kotlinSrc := "package com.acme\nclass Runner {\n  fun run(n: Int): Int {\n    var v = n\n" + makePolyglotBody("    v += %d\n", 10, 600) + "    return v\n  }\n}\n"
	pyTest := "def test_calc():\n    v = 0\n" + makePolyglotBody("    v += %d\n", 10, 700) + "    assert v > 0\n"
	rustSrc := "struct Engine;\nimpl Engine {\n  fn run(&self) -> i32 {\n    let mut v = 0;\n" + makePolyglotBody("    v += %d;\n", 10, 800) + "    v\n  }\n}\n"

	fsys := fstest.MapFS{
		"src/main/java/com/acme/Money.java":       {Data: []byte(javaSrc), Mode: 0o644},
		"src/main/java/com/acme/OrderEntity.java": {Data: []byte(javaEntity), Mode: 0o644},
		"src/main/java/com/acme/HugeGen.java":     {Data: []byte(javaGen), Mode: 0o644},
		"src/main/java/com/acme/ProtoGen.java":    {Data: []byte(javaGenComment), Mode: 0o644},
		"src/test/java/com/acme/OrderArchTest.java": {Data: []byte(javaTest), Mode: 0o644},
		"build/classes/Ignored.java":              {Data: []byte(javaSrc), Mode: 0o644},
		"target/generated-sources/Ignored.java":   {Data: []byte(javaSrc), Mode: 0o644},
		".gradle/cache/Ignored.java":              {Data: []byte(javaSrc), Mode: 0o644},
		"out/Ignored.java":                        {Data: []byte(javaSrc), Mode: 0o644},
		".venv/lib/ignored.py":                    {Data: []byte(pyTest), Mode: 0o644},
		"__pycache__/ignored.py":                  {Data: []byte(pyTest), Mode: 0o644},
		"macos/Sources/DeskManager.swift":         {Data: []byte(swiftSrc), Mode: 0o644},
		"macos/Tests/DeskManagerTests.swift":      {Data: []byte(swiftTest), Mode: 0o644},
		"kt/Runner.kt":                            {Data: []byte(kotlinSrc), Mode: 0o644},
		"py/test_calc.py":                         {Data: []byte(pyTest), Mode: 0o644},
		"rs/engine.rs":                            {Data: []byte(rustSrc), Mode: 0o644},
	}

	report, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS failed: %v", err)
	}
	if report.Metrics.FilesGenerated != 2 {
		t.Fatalf("FilesGenerated = %d, want 2 (@Generated + // Generated by; @GeneratedValue must remain checked)", report.Metrics.FilesGenerated)
	}
	if report.Metrics.FilesByLanguage["java"] != 3 || report.Metrics.FilesByLanguage["swift"] != 2 ||
		report.Metrics.FilesByLanguage["kotlin"] != 1 || report.Metrics.FilesByLanguage["python"] != 1 || report.Metrics.FilesByLanguage["rust"] != 1 {
		t.Fatalf("unexpected FilesByLanguage: %+v", report.Metrics.FilesByLanguage)
	}
	want := map[string]string{
		"src/main/java/com/acme/Money.java#Money.Money":         "main:java",
		"src/main/java/com/acme/Money.java#Money.Inner.compute": "main:java",
		"src/test/java/com/acme/OrderArchTest.java#OrderArchTest.checkRule": "test:java",
		"macos/Sources/DeskManager.swift#DeskManager.init":      "main:swift",
		"macos/Sources/DeskManager.swift#DeskManager.deinit":    "main:swift",
		"macos/Tests/DeskManagerTests.swift#DeskManagerTests.testRun": "test:swift",
		"kt/Runner.kt#Runner.run":                               "main:kotlin",
		"py/test_calc.py#test_calc":                             "test:python",
		"rs/engine.rs#Engine.run":                               "main:rust",
	}
	got := make(map[string]string, len(report.Violations))
	for _, v := range report.Violations {
		got[v.File+"#"+v.Symbol] = v.Scope + ":" + v.Language
	}
	for k, wantVal := range want {
		if got[k] != wantVal {
			t.Errorf("violation %s = %q, want %q (all=%+v)", k, got[k], wantVal, report.Violations)
		}
	}
}

func TestCheckErosionPolyglotClonesExcludeImportsAndReportLanguage(t *testing.T) {
	sharedJavaHeader := strings.Join([]string{
		"package com.acme.billing;",
		"// Shared copyright header line 1",
		"// Shared copyright header line 2",
		"import java.math.BigDecimal;",
		"import java.time.Instant;",
		"import java.util.List;",
		"import java.util.Map;",
		"import java.util.Optional;",
		"import java.util.UUID;",
		"import org.springframework.stereotype.Service;",
		"",
	}, "\n")

	// Identical 10-line package/import header, completely distinct logic -> zero clones.
	noCloneFS := fstest.MapFS{
		"src/main/java/com/acme/A.java": {Data: []byte(sharedJavaHeader + "public class A { int alpha(int x) { return x + 1; } }\n"), Mode: 0o644},
		"src/main/java/com/acme/B.java": {Data: []byte(sharedJavaHeader + "public class B { String beta(String s) { return s.trim(); } }\n"), Mode: 0o644},
	}
	budget := ErosionBudget{MaxFuncLines: 50, MaxFileLines: 200, MaxCloneRatio: 0.15, CloneWindow: 6}
	cleanRep, err := CheckErosionFS(noCloneFS, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS(noCloneFS): %v", err)
	}
	if !cleanRep.OK || cleanRep.Metrics.CloneRatio != 0 {
		t.Fatalf("package/import headers must not trigger clones: ok=%v ratio=%v violations=%+v", cleanRep.OK, cleanRep.Metrics.CloneRatio, cleanRep.Violations)
	}

	// Real duplicated Java body -> clone_ratio violation with Language == "java".
	dupJavaBody := "  int compute(int v) {\n    int a = v * 2;\n    int b = a + 3;\n    int c = b * 5;\n    int d = c - 7;\n    int e = d + 11;\n    int f = e * 13;\n    return f;\n  }\n"
	javaCloneFS := fstest.MapFS{
		"src/main/java/com/acme/DupOne.java": {Data: []byte(sharedJavaHeader + "public class DupOne {\n" + dupJavaBody + "}\n"), Mode: 0o644},
		"src/main/java/com/acme/DupTwo.java": {Data: []byte(sharedJavaHeader + "public class DupTwo {\n" + dupJavaBody + "}\n"), Mode: 0o644},
	}
	cloneRep, err := CheckErosionFS(javaCloneFS, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS(javaCloneFS): %v", err)
	}
	if cloneRep.OK || len(cloneRep.Violations) != 1 || cloneRep.Violations[0].Metric != "clone_ratio" || cloneRep.Violations[0].Language != "java" {
		t.Fatalf("expected java clone_ratio violation, got %+v", cloneRep)
	}

	// Real duplicated Swift body -> clone_ratio violation with Language == "swift", ignoring shared imports.
	swiftImports := "import Foundation\nimport AppKit\nimport WebKit\nimport UserNotifications\nimport OSLog\nimport SwiftUI\n\n"
	dupSwiftBody := "  func calc(_ v: Int) -> Int {\n    let a = v * 2\n    let b = a + 3\n    let c = b * 5\n    let d = c - 7\n    let e = d + 11\n    let f = e * 13\n    return f\n  }\n"
	swiftCloneFS := fstest.MapFS{
		"macos/Sources/One.swift": {Data: []byte(swiftImports + "struct One {\n" + dupSwiftBody + "}\n"), Mode: 0o644},
		"macos/Sources/Two.swift": {Data: []byte(swiftImports + "struct Two {\n" + dupSwiftBody + "}\n"), Mode: 0o644},
	}
	swiftRep, err := CheckErosionFS(swiftCloneFS, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS(swiftCloneFS): %v", err)
	}
	if swiftRep.OK || len(swiftRep.Violations) != 1 || swiftRep.Violations[0].Metric != "clone_ratio" || swiftRep.Violations[0].Language != "swift" {
		t.Fatalf("expected swift clone_ratio violation, got %+v", swiftRep)
	}
}

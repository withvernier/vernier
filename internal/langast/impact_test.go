package langast

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestImpactGoPackageBindings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{
		"go.mod":               "module example.test/root\n",
		"first/target.go":      "package shared\nfunc Run() {}",
		"first/other_test.go":  "package shared\nfunc otherHelper() { Different() }",
		"first/target_test.go": "package shared\nfunc helper() { Run() }",
		"first/other.go":       "package shared\nfunc Different() {}",
		"second/match.go":      "package shared\nfunc Run() {}",
		"client/linked.go":     "package client\nimport ren \"example.test/root/first\"\nfunc direct(){ ren.Run() }",
		"client/default.go":    "package client\nimport \"example.test/root/first\"\nfunc usesDefault(){ shared.Run() }",
		"client/unrelated.go":  "package client\nimport ren \"example.test/root/second\"\nfunc unrelated(){ ren.Run() }",
		"client/other.go":      "package client\nimport ren \"example.test/root/first\"\nfunc unrelatedExport(){ ren.Different() }",
		"client/shadow.go":     "package client\nimport ren \"example.test/root/first\"\nfunc shadow(ren struct{ Run func() }){ ren.Run() }",
	})
	impact, err := AnalyzeImpact(root, []string{"first/target.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"client/linked.go", "client/default.go"} {
		evidence := findImpactEvidence(t, impact.ReadContext, p, "go_import_reference")
		if evidence.Specifier != "example.test/root/first" || evidence.Symbol != "Run" || evidence.RelatedPath != "first/target.go" {
			t.Fatalf("unexpected Go import evidence: %+v", evidence)
		}
		if !slices.Contains(impact.RecommendedPaths, p) {
			t.Fatalf("legacy recommendations lost direct consumer %s", p)
		}
	}
	for _, p := range []string{"client/unrelated.go", "client/shadow.go", "second/match.go"} {
		findImpactEvidence(t, impact.ReadContext, p, "name_match")
		if slices.Contains(impact.RecommendedPaths, p) {
			t.Fatalf("name coincidence recommended %s", p)
		}
	}
	findImpactEvidence(t, impact.ReadContext, "client/other.go", "imports_module")
	findImpactEvidence(t, impact.VerificationTargets, "first/target_test.go", "go_package_reference")
	findImpactEvidence(t, impact.ReadContext, "first/other_test.go", "same_package_test")
	if !slices.Contains(impact.ImpactedTests, "first/other_test.go") ||
		slices.ContainsFunc(impact.VerificationTargets, func(e ImpactEvidence) bool { return e.Path == "first/other_test.go" }) {
		t.Fatalf("same package test should stay in legacy context only: %+v", impact.VerificationTargets)
	}
	if len(impact.WriteCandidates) != 1 || impact.WriteCandidates[0].Path != "first/target.go" {
		t.Fatalf("unexpected write scope: %+v", impact.WriteCandidates)
	}
	ambiguous, err := AnalyzeImpact(root, []string{"Run"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ambiguous.WriteCandidates) != 0 {
		t.Fatalf("ambiguous name expanded write scope: %+v", ambiguous.WriteCandidates)
	}
	findImpactEvidence(t, ambiguous.ReadContext, "second/match.go", "ambiguous_target")
}

func TestImpactTypeScriptBindings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{
		"web/tsconfig.json": `{"compilerOptions": {
			// Project alias
			"baseUrl": ".",
			"paths": {"@/*": ["src/*"],},
		},}`,
		"web/src/first/index.ts":  `export function Run() {} export function Other() {} import { util } from "../util";`,
		"web/src/second/index.ts": `export function Run() {}`,
		"web/src/util.ts":         `export function util() {}`,
		"web/src/api.ts":          `export { Run as start } from "./first/index.js";`,
		"web/src/barrel.ts":       `export * from "./api";`,
		"web/src/client.ts":       `import { start as execute } from "@/barrel"; execute();`,
		"web/src/client.test.ts":  `import { start as execute } from "@/barrel"; execute();`,
		"web/src/unrelated.ts":    `import { Run as execute } from "./second"; execute();`,
		"web/src/names.ts":        `Run(); function start() {} start();`,
	})
	impact, err := AnalyzeImpact(root, []string{"web/src/first/index.ts"})
	if err != nil {
		t.Fatal(err)
	}
	findImpactEvidence(t, impact.ReadContext, "web/src/api.ts", "ts_reexport")
	findImpactEvidence(t, impact.ReadContext, "web/src/barrel.ts", "ts_reexport")
	findImpactEvidence(t, impact.ReadContext, "web/src/util.ts", "target_import")
	consumer := findImpactEvidence(t, impact.ReadContext, "web/src/client.ts", "ts_import_binding")
	if consumer.OriginPath != "web/src/first/index.ts" || consumer.RelatedPath != "web/src/barrel.ts" || consumer.Specifier != "@/barrel" {
		t.Fatalf("unexpected TypeScript provenance: %+v", consumer)
	}
	findImpactEvidence(t, impact.VerificationTargets, "web/src/client.test.ts", "ts_import_binding")
	for _, p := range []string{"web/src/names.ts", "web/src/unrelated.ts", "web/src/second/index.ts"} {
		findImpactEvidence(t, impact.ReadContext, p, "name_match")
		if slices.Contains(impact.RecommendedPaths, p) {
			t.Fatalf("name coincidence recommended %s", p)
		}
	}
	if len(impact.WriteCandidates) != 1 || impact.WriteCandidates[0].Path != "web/src/first/index.ts" {
		t.Fatalf("unexpected write scope: %+v", impact.WriteCandidates)
	}
}

func findImpactEvidence(t *testing.T, items []ImpactEvidence, path, kind string) ImpactEvidence {
	t.Helper()
	for _, item := range items {
		if item.Path == path && item.Kind == kind {
			return item
		}
	}
	t.Fatalf("missing %s evidence for %s in %+v", kind, path, items)
	return ImpactEvidence{}
}

func TestImpactGoMethodReceiverBindings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{
		"pkg/receiver.go": `package pkg
type engine struct{}
type other struct{}
func (*other) start() {}
`,
		"pkg/method.go": `package pkg
func (*engine) start() {}
`,
		"pkg/engine_claim_test.go": `package pkg
func check() {
	e := &engine{}
	e.start()
}
func checkParameter(e *engine) { e.start() }
`,
		"pkg/other_claim_test.go": `package pkg
func checkOther(e *other) { e.start() }
func checkLocal() {
	type engine struct{ start func() }
	e := &engine{}
	e.start()
}
`,
	})
	impact, err := AnalyzeImpact(root, []string{"pkg/method.go"})
	if err != nil {
		t.Fatal(err)
	}
	method := findImpactEvidence(t, impact.VerificationTargets, "pkg/engine_claim_test.go", "go_method_reference")
	if method.Symbol != "engine.start" || method.RelatedPath != "pkg/method.go" {
		t.Fatalf("unexpected method evidence: %+v", method)
	}
	if slices.ContainsFunc(impact.VerificationTargets, func(e ImpactEvidence) bool { return e.Path == "pkg/other_claim_test.go" }) {
		t.Fatalf("unrelated method reached verification: %+v", impact.VerificationTargets)
	}
}

func TestModulePathsNestedGoMod(t *testing.T) {
	files := fstest.MapFS{
		"go.mod":        {Data: []byte("\uFEFFmodule\t\"example.test/root\" // module comment\n")},
		"nested/go.mod": {Data: []byte("// generated\nmodule example.test/nested//comment\n")},
		"broken/go.mod": {Data: []byte("module \"unterminated\n")},
	}
	modules := modulePaths{fsys: files, dirs: map[string]string{}}
	for dir, want := range map[string]string{
		"internal/api": "example.test/root/internal/api",
		"nested/pkg":   "example.test/nested/pkg",
		"broken/pkg":   "",
	} {
		if got := modules.importPath(dir); got != want {
			t.Errorf("importPath(%q) = %q, want %q", dir, got, want)
		}
	}
}

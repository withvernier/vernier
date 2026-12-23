package langast

import (
	"slices"
	"testing"
)

func assertDirectImpact(t *testing.T, impact CodeImpact, path, kind, symbol, related, origin string, want bool) {
	t.Helper()
	match := func(items []ImpactEvidence) bool {
		return slices.ContainsFunc(items, func(e ImpactEvidence) bool {
			return e.Path == path && e.Kind == kind &&
				(symbol == "" || e.Symbol == symbol) &&
				(related == "" || e.RelatedPath == related) &&
				(origin == "" || e.OriginPath == origin)
		})
	}
	inRead := match(impact.ReadContext)
	inVerify := match(impact.VerificationTargets)
	inRec := slices.Contains(impact.RecommendedPaths, path)
	if IsTestPath(path) {
		if inVerify != want {
			t.Errorf("test %s (%s): verification=%v, want %v (targets=%+v)", path, kind, inVerify, want, impact.VerificationTargets)
		}
		return
	}
	if inRead != want || inRec != want {
		t.Errorf("file %s (%s): read=%v recommended=%v, want %v (read=%+v rec=%v)", path, kind, inRead, inRec, want, impact.ReadContext, impact.RecommendedPaths)
	}
}

func TestChallengeL1GoFunctionVsMethodWithSplitReceiver(t *testing.T) {
	t.Parallel()
	for _, layout := range []struct {
		name     string
		typeFile string
	}{
		{name: "split_third_file", typeFile: "lib/type.go"},
		{name: "split_api_file", typeFile: "lib/api.go"},
		{name: "colocated_method_file", typeFile: "lib/method.go"},
	} {
		t.Run(layout.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			files := map[string]string{
				"go.mod": "module example.test/app\n",
				"lib/api.go": `package lib
func Run() {}
`,
				"lib/method.go": `package lib
func (s *Svc) Run() {}
func (engine) Run() {}
func (b *Box[T]) Run() {}
`,
				"lib/local.go": `package lib
func callPkg() { Run() }
`,
				"lib/bound.go": `package lib
func callMethod(s *Svc) { s.Run() }
`,
				"lib/bound_test.go": `package lib
import "testing"
func TestMethod(t *testing.T) { s := &Svc{}; s.Run() }
`,
				"client/main.go": `package client
import "example.test/app/lib"
func call() { lib.Run() }
`,
				"client/main_test.go": `package client
import (
	"testing"
	"example.test/app/lib"
)
func TestCall(t *testing.T) { lib.Run() }
`,
				"client/blank.go": `package client
import _ "example.test/app/lib"
func noop() {}
`,
			}
			typeDecls := "type Svc struct{}\ntype engine struct{}\ntype Box[T any] struct{}\n"
			if layout.typeFile == "lib/type.go" {
				files["lib/type.go"] = "package lib\n" + typeDecls
			} else {
				files[layout.typeFile] += typeDecls
			}
			writeFixtureFiles(t, dir, files)

			methodImpact, err := AnalyzeImpact(dir, []string{"lib/method.go"})
			if err != nil {
				t.Fatal(err)
			}
			assertDirectImpact(t, methodImpact, "client/main.go", "go_import_reference", "Run", "lib/method.go", "", false)
			assertDirectImpact(t, methodImpact, "client/main_test.go", "go_import_reference", "Run", "lib/method.go", "", false)
			assertDirectImpact(t, methodImpact, "client/blank.go", "go_import_reference", "", "", "", false)
			assertDirectImpact(t, methodImpact, "lib/local.go", "go_package_reference", "Run", "lib/method.go", "", false)
			assertDirectImpact(t, methodImpact, "lib/bound.go", "go_method_reference", "Svc.Run", "lib/method.go", "", true)
			assertDirectImpact(t, methodImpact, "lib/bound_test.go", "go_method_reference", "Svc.Run", "lib/method.go", "", true)
			if len(methodImpact.WriteCandidates) != 1 || methodImpact.WriteCandidates[0].Path != "lib/method.go" {
				t.Fatalf("unexpected write candidates for method.go: %+v", methodImpact.WriteCandidates)
			}

			apiImpact, err := AnalyzeImpact(dir, []string{"lib/api.go"})
			if err != nil {
				t.Fatal(err)
			}
			assertDirectImpact(t, apiImpact, "client/main.go", "go_import_reference", "Run", "lib/api.go", "", true)
			assertDirectImpact(t, apiImpact, "client/main_test.go", "go_import_reference", "Run", "lib/api.go", "", true)
			assertDirectImpact(t, apiImpact, "lib/local.go", "go_package_reference", "Run", "lib/api.go", "", true)
		})
	}
}

func TestChallengeL1OutlineMarksParenReceiverAsMethod(t *testing.T) {
	t.Parallel()
	out, err := OutlineFile("lib/method.go", []byte("package lib\nfunc (s (*Svc)) Run() {}\nfunc Top() {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	kinds := make(map[string]string, len(out.Symbols))
	for _, sym := range out.Symbols {
		kinds[sym.Name] = sym.Kind
	}
	if kinds["Run"] != "method" || kinds["Top"] != "func" {
		t.Fatalf("unexpected outline kinds: %+v", out.Symbols)
	}
}

func TestChallengeL2TSExplicitReexportPrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		barrel string
		aLink  bool
		bLink  bool
	}{
		{
			name:   "star_then_explicit",
			barrel: "export * from './a';\nexport { Run } from './b';\n",
			aLink:  false,
			bLink:  true,
		},
		{
			name:   "explicit_then_star",
			barrel: "export { Run } from './b';\nexport * from './a';\n",
			aLink:  false,
			bLink:  true,
		},
		{
			name:   "star_only",
			barrel: "export * from './a';\n",
			aLink:  true,
			bLink:  false,
		},
		{
			name:   "explicit_alias_other_does_not_shadow",
			barrel: "export * from './a';\nexport { Run as Other } from './b';\n",
			aLink:  true,
			bLink:  false,
		},
		{
			name:   "explicit_alias_to_run_shadows_star",
			barrel: "export * from './a';\nexport { Alt as Run } from './b';\n",
			aLink:  false,
			bLink:  true,
		},
		{
			name:   "default_reexported_as_run_shadows_star",
			barrel: "export * from './a';\nexport { default as Run } from './b';\n",
			aLink:  false,
			bLink:  true,
		},
		{
			name:   "namespace_reexport_shadows_star",
			barrel: "export * from './a';\nexport * as Run from './b';\n",
			aLink:  false,
			bLink:  true,
		},
		{
			name:   "external_explicit_reexport_shadows_star",
			barrel: "export * from './a';\nexport { Run } from 'external-pkg';\n",
			aLink:  false,
			bLink:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFixtureFiles(t, dir, map[string]string{
				"a.ts":           "export function Run() { return 1; }\nexport function Keep() { return 2; }\n",
				"b.ts":           "export function Run() { return 3; }\nexport function Alt() { return 4; }\nexport default function Def() { return 5; }\n",
				"barrel.ts":      tc.barrel,
				"client.ts":      "import { Run } from './barrel';\nexport const x = Run;\n",
				"client.test.ts": "import { Run } from './barrel';\nvoid Run;\n",
				"keep.ts":        "import { Keep } from './barrel';\nKeep();\n",
			})

			impactA, err := AnalyzeImpact(dir, []string{"a.ts"})
			if err != nil {
				t.Fatal(err)
			}
			assertDirectImpact(t, impactA, "client.ts", "ts_import_binding", "Run", "barrel.ts", "a.ts", tc.aLink)
			assertDirectImpact(t, impactA, "client.test.ts", "ts_import_binding", "Run", "barrel.ts", "a.ts", tc.aLink)
			assertDirectImpact(t, impactA, "keep.ts", "ts_import_binding", "Keep", "barrel.ts", "a.ts", true)

			impactB, err := AnalyzeImpact(dir, []string{"b.ts"})
			if err != nil {
				t.Fatal(err)
			}
			assertDirectImpact(t, impactB, "client.ts", "ts_import_binding", "Run", "barrel.ts", "b.ts", tc.bLink)
			assertDirectImpact(t, impactB, "client.test.ts", "ts_import_binding", "Run", "barrel.ts", "b.ts", tc.bLink)
		})
	}
}

func TestChallengeL2TSMultiHopExplicitShadowsStar(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"a.ts":           "export function Run() { return 1; }\n",
		"b.ts":           "export function Run() { return 2; }\n",
		"mid.ts":         "export * from './a';\nexport { Run } from './b';\n",
		"top.ts":         "export * from './mid';\n",
		"client.ts":      "import { Run } from './top';\nRun();\n",
		"client.test.ts": "import { Run } from './top';\nRun();\n",
	})

	impactA, err := AnalyzeImpact(dir, []string{"a.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impactA, "client.ts", "ts_import_binding", "Run", "top.ts", "a.ts", false)
	assertDirectImpact(t, impactA, "client.test.ts", "ts_import_binding", "Run", "top.ts", "a.ts", false)

	impactB, err := AnalyzeImpact(dir, []string{"b.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impactB, "client.ts", "ts_import_binding", "Run", "top.ts", "b.ts", true)
	assertDirectImpact(t, impactB, "client.test.ts", "ts_import_binding", "Run", "top.ts", "b.ts", true)
}

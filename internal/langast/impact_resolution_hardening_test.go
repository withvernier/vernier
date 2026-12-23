package langast

import (
	"testing"
	"testing/fstest"
)

func TestImpactTSNamespaceAndStringImports(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"api.ts":              `export function Run() {} export { Run as "run-now" };`,
		"namespace.test.ts":   `import * as api from "./api"; api.Run();`,
		"string.test.ts":      `import { "run-now" as run } from "./api"; run();`,
		"identifier.test.ts":  `import { "Run" as run } from "./api"; run();`,
		"side-effect.test.ts": `import "./api";`,
	})
	impact, err := AnalyzeImpact(dir, []string{"api.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "namespace.test.ts", "ts_import_binding", "Run", "api.ts", "api.ts", true)
	assertDirectImpact(t, impact, "string.test.ts", "ts_import_binding", "run-now", "api.ts", "api.ts", true)
	assertDirectImpact(t, impact, "identifier.test.ts", "ts_import_binding", "Run", "api.ts", "api.ts", true)
	assertDirectImpact(t, impact, "side-effect.test.ts", "ts_import_binding", "", "api.ts", "api.ts", false)
}

func TestImpactTSSplitImportAndExport(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"api.ts":      `export function Run() {} export default function Stop() {}`,
		"bridge.ts":   `export { execute as run, api, stop }; import stop, { Run as execute } from "./api"; import * as api from "./api";`,
		"run.ts":      `import { run } from "./bridge"; run();`,
		"api.test.ts": `import { api, stop } from "./bridge"; api.Run(); stop();`,
	})
	impact, err := AnalyzeImpact(dir, []string{"api.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "bridge.ts", "ts_reexport", "Run", "api.ts", "api.ts", true)
	assertDirectImpact(t, impact, "run.ts", "ts_import_binding", "run", "bridge.ts", "api.ts", true)
	assertDirectImpact(t, impact, "api.test.ts", "ts_import_binding", "api", "bridge.ts", "api.ts", true)
	assertDirectImpact(t, impact, "api.test.ts", "ts_import_binding", "stop", "bridge.ts", "api.ts", true)
}

func TestImpactTSStarTargetExportsThroughCycle(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"api.ts":         `export function Run() {} export default function Stop() {}`,
		"bridge.ts":      `export * from "./middle";`,
		"middle.ts":      `export * from "./bridge"; export * from "./api";`,
		"outer.ts":       `export * from "./bridge";`,
		"client.ts":      `import { Run } from "./bridge"; Run();`,
		"client.test.ts": `import { Run } from "./outer"; Run();`,
		"default.ts":     `import Stop from "./bridge"; Stop();`,
	})
	impact, err := AnalyzeImpact(dir, []string{"bridge.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "client.ts", "ts_import_binding", "Run", "bridge.ts", "bridge.ts", true)
	assertDirectImpact(t, impact, "client.test.ts", "ts_import_binding", "Run", "outer.ts", "bridge.ts", true)
	assertDirectImpact(t, impact, "default.ts", "ts_import_binding", "default", "bridge.ts", "bridge.ts", false)
}

func TestImpactTSDefaultDeclarationAndIndependentNamedExport(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"api.ts":     `export function Run() {}`,
		"bridge.ts":  `export default function Run() {} export * from "./api";`,
		"own.ts":     `export default function Run() {} const other = 1; export { other as Run }; export * from "./api";`,
		"client.ts":  `import { Run } from "./bridge"; Run();`,
		"default.ts": `import Run from "./bridge"; Run();`,
		"shadow.ts":  `import { Run } from "./own"; void Run;`,
	})
	impact, err := AnalyzeImpact(dir, []string{"api.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "client.ts", "ts_import_binding", "Run", "bridge.ts", "api.ts", true)
	assertDirectImpact(t, impact, "default.ts", "ts_import_binding", "default", "bridge.ts", "api.ts", false)
	assertDirectImpact(t, impact, "shadow.ts", "ts_import_binding", "Run", "own.ts", "api.ts", false)

	impact, err = AnalyzeImpact(dir, []string{"own.ts"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "shadow.ts", "ts_import_binding", "Run", "own.ts", "own.ts", true)
}

func TestImpactGoMethodExpressionsAndAliases(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"lake.go":       "package water\ntype Lake struct{}\n",
		"run.go":        "package water\nfunc (Lake) Run() {}\n",
		"stop.go":       "package water\nfunc (*Lake) Stop() {}\n",
		"expression.go": "package water\nfunc useExpression() { f := Lake.Run; f(Lake{}) }\n",
		"pointer.go":    "package water\nfunc usePointer() { f := (*Lake).Stop; f(&Lake{}) }\n",
		"alias_test.go": "package water\nimport \"testing\"\ntype Alias = Lake\nfunc TestAlias(t *testing.T) { type Local = Alias; var lake Local; lake.Run() }\n",
		"other.go":      "package water\ntype Pond Lake\nfunc (Pond) Run() {}\nfunc useOther(pond Pond) { pond.Run() }\nfunc shadow() { type Lake struct{ Run func() }; var v Lake; v.Run() }\n",
	})
	impact, err := AnalyzeImpact(dir, []string{"run.go", "stop.go"})
	if err != nil {
		t.Fatal(err)
	}
	assertDirectImpact(t, impact, "expression.go", "go_method_reference", "Lake.Run", "run.go", "", true)
	assertDirectImpact(t, impact, "pointer.go", "go_method_reference", "Lake.Stop", "stop.go", "", true)
	assertDirectImpact(t, impact, "alias_test.go", "go_method_reference", "Lake.Run", "run.go", "", true)
	assertDirectImpact(t, impact, "other.go", "go_method_reference", "Lake.Run", "run.go", "", false)
}

func TestTSResolverDottedModuleAndRootIndex(t *testing.T) {
	r := NewTSResolver(fstest.MapFS{"src/api.v2.ts": {}, "src/lib.v2/index.ts": {}, "index.ts": {}})
	for spec, want := range map[string]string{
		"./api.v2": "src/api.v2.ts", "./api.v2.ts": "src/api.v2.ts", "./lib.v2": "src/lib.v2/index.ts", "..": "index.ts",
	} {
		if got := r.Resolve("src/client.ts", spec); got.File != want {
			t.Errorf("%s resolved to %+v, want %s", spec, got, want)
		}
	}
}

func TestTSResolverJSONCTrailingCommentAndInheritedPaths(t *testing.T) {
	r := NewTSResolver(fstest.MapFS{
		"configs/tsconfig.json":   {Data: []byte(`{"extends":"./base"}`)},
		"configs/base.json":       {Data: []byte(`{"compilerOptions":{"baseUrl":"one","paths":{"@lib/*":["src/*"],},},} // final comment`)},
		"app/tsconfig.json":       {Data: []byte(`{"extends":"../configs/base","compilerOptions":{"baseUrl":"two"}}`)},
		"configs/one/src/core.ts": {},
		"app/two/src/core.ts":     {},
	})
	for from, want := range map[string]string{
		"configs/client.ts": "configs/one/src/core.ts",
		"app/client.ts":     "app/two/src/core.ts",
	} {
		if got := r.Resolve(from, "@lib/core"); got.File != want {
			t.Errorf("%s resolved to %+v, want %s", from, got, want)
		}
	}
}

func TestTSResolverOrderedNestedPackageConditions(t *testing.T) {
	r := NewTSResolver(fstest.MapFS{
		"package.json":              {Data: []byte(`{"workspaces":["packages/*"]}`)},
		"packages/app/package.json": {Data: []byte(`{"name":"app","dependencies":{"lib":"workspace:*"},"imports":{"#pick":{"default":"./first.ts","import":"./second.ts"}}}`)},
		"packages/app/first.ts":     {},
		"packages/app/second.ts":    {},
		"packages/lib/package.json": {Data: []byte(`{
			"name":"lib",
			"exports":{
				".":{"default":"./first.ts","import":"./second.ts"},
				"./reverse":{"import":"./second.ts","default":"./first.ts"},
				"./nested":{"import":{"require":"./first.ts","default":{"default":"./second.ts"}},"default":"./first.ts"},
				"./fallback":{"import":{"require":"./second.ts"},"default":"./first.ts"},
				"./blocked":{"import":{"default":null},"default":"./first.ts"},
				"./item/*":{"import":"./src/*/*.ts"}
			}
		}`)},
		"packages/lib/first.ts":         {},
		"packages/lib/second.ts":        {},
		"packages/lib/src/kite/kite.ts": {},
	})
	for spec, want := range map[string]string{
		"lib": "packages/lib/first.ts", "lib/reverse": "packages/lib/second.ts",
		"lib/nested": "packages/lib/second.ts", "lib/fallback": "packages/lib/first.ts",
		"lib/item/kite": "packages/lib/src/kite/kite.ts", "#pick": "packages/app/first.ts",
	} {
		if got := r.Resolve("packages/app/client.ts", spec); got.File != want {
			t.Errorf("%s resolved to %+v, want %s", spec, got, want)
		}
	}
	if got := r.Resolve("packages/app/client.ts", "lib/blocked"); got != (TSResolution{}) {
		t.Errorf("blocked package target resolved to %+v", got)
	}
}

package langast

import (
	"os"
	"testing"
	"testing/fstest"
)

func TestTSWorkspaceResolution(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"pnpm-workspace.yaml":   "packages: ['apps/*', 'packages/*', '!packages/excluded']",
		"package.json":          `{"imports":{"#only":"./wrong.ts"}}`,
		"wrong.ts":              "",
		"apps/web/package.json": `{"name":"web","dependencies":{"@demo/lib":"workspace:*","duplicate":"workspace:*","remote":"^1"},"imports":{"#ctx/*":"./src/*","#pick":"./fallback.ts","#outside":"./../other"}}`,
		"apps/web/src/page.ts":  `import {work} from "@demo/lib"; work()`,
		"apps/web/src/ctx.tsx":  "", "apps/web/src/pick.ts": "", "apps/web/fallback.ts": "",
		"apps/base.json": `{ // JSONC
 "compilerOptions":{"paths":{"#pick":["./web/src/pick.js"],},},}`,
		"apps/web/tsconfig.json":     `{"extends":"../base"}`,
		"packages/lib/package.json":  `{"name":"@demo/lib","exports":{".":"./index.js","./utils/*":"./src/*.js","./ui":{"types":"./dist/ui.d.ts","default":"./dist/ui.js"},"./secret":null}}`,
		"packages/lib/index.ts":      "export function work(){}",
		"packages/lib/src/format.ts": "", "packages/lib/src/real.ts": "", "packages/lib/src/real.js": "", "packages/lib/secret.ts": "",
		"packages/a/package.json": `{"name":"duplicate"}`, "packages/b/package.json": `{"name":"duplicate"}`,
		"packages/remote/package.json":   `{"name":"remote"}`,
		"packages/excluded/package.json": `{"name":"@demo/lib"}`,
	})
	r := NewTSResolver(os.DirFS(dir))
	const from = "apps/web/src/page.ts"
	for spec, want := range map[string]string{
		"@demo/lib": "packages/lib/index.ts", "@demo/lib/utils/format": "packages/lib/src/format.ts",
		"@demo/lib/utils/real": "packages/lib/src/real.js", "#ctx/ctx.js": "apps/web/src/ctx.tsx", "#pick": "apps/web/src/pick.ts",
	} {
		if res := r.Resolve(from, spec); res.File != want {
			t.Errorf("%s: %+v, want %s", spec, res, want)
		}
	}
	if res := r.Resolve(from, "@demo/lib/ui"); res.File != "" || res.Package != "packages/lib" {
		t.Fatal(res)
	}
	for _, spec := range []string{"remote", "duplicate", "@demo/lib-extra", "@demo/lib/secret", "@demo/lib/private", "@demo/lib/../x", "#outside", "#only"} {
		if res := r.Resolve(from, spec); res != (TSResolution{}) {
			t.Errorf("%s: %+v", spec, res)
		}
	}
	impact, err := AnalyzeImpact(dir, []string{"packages/lib/index.ts"})
	if err != nil {
		t.Fatal(err)
	}
	findImpactEvidence(t, impact.ReadContext, from, "ts_import_binding")
}

func TestTSLocalPathsWithArrayExtends(t *testing.T) {
	files := fstest.MapFS{
		"tsconfig.json": {Data: []byte("\uFEFF" + `{
			"extends": ["./base", "./shared"],
			// Local paths remain usable even when the parents cannot be resolved.
			"compilerOptions": {
				"baseUrl": "src",
				"paths": {"@/*": ["unused/*", "lib/*",],},
			},
		}`)},
		"src/lib/client.ts": {},
	}
	if got := NewTSResolver(files).Resolve("src/main.ts", "@/client"); got.File != "src/lib/client.ts" {
		t.Fatalf("local alias lost: %+v", got)
	}
}

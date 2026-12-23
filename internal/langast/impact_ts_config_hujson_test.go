package langast

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestTSResolverHuJSONCommentsAndTrailingCommas(t *testing.T) {
	files := fstest.MapFS{
		"app/tsconfig.json": {Data: []byte("\uFEFF" + `/* project config */
			{
				// Resolve imports under the source tree.
				"compilerOptions": {
					"baseUrl": "src",
					"paths": {
						"@//api/*": ["missing/*", /* fallback */ "lib//v1/*",],
						"@marker/*": ["lib/*/*literal*/entry"],
					},
				},
			} // end of config`)},
		"app/src/lib/v1/client.ts":              {},
		"app/src/lib/client/*literal*/entry.ts": {},
	}
	r := NewTSResolver(files)
	cfg := r.config("app")
	if cfg == nil {
		t.Fatal("could not load JSONC configuration")
	}
	if got := cfg.paths["@//api/*"]; !slices.Equal(got, []string{"missing/*", "lib//v1/*"}) {
		t.Errorf("path targets = %q", got)
	}
	for spec, want := range map[string]string{
		"@//api/client":  "app/src/lib/v1/client.ts",
		"@marker/client": "app/src/lib/client/*literal*/entry.ts",
	} {
		if got := r.Resolve("app/main.ts", spec); got.File != want {
			t.Errorf("Resolve(%q) = %+v, want %q", spec, got, want)
		}
	}
}

func TestTSResolverHuJSONRelativeExtends(t *testing.T) {
	r := NewTSResolver(fstest.MapFS{
		"app/tsconfig.json": {Data: []byte(`{
			"extends": "./local.json", // explicit extension
		}`)},
		"app/local.json": {Data: []byte(`{
			/* Resolve the parent relative to this file. */
			"extends": "../configs/base",
		}`)},
		"configs/base.json": {Data: []byte(`{
			"compilerOptions": {
				"baseUrl": "src",
				"paths": {"@/*": ["lib/*",],},
			},
		}`)},
		"configs/src/lib/client.ts": {},
		"configs/src/util.ts":       {},
	})
	for spec, want := range map[string]string{
		"@/client": "configs/src/lib/client.ts",
		"util":     "configs/src/util.ts",
	} {
		if got := r.Resolve("app/main.ts", spec); got.File != want {
			t.Errorf("Resolve(%q) = %+v, want %q", spec, got, want)
		}
	}
}

func TestTSResolverHuJSONInvalidConfig(t *testing.T) {
	for name, data := range map[string]string{
		"unclosed_comment": `{"compilerOptions": {}} /* unclosed`,
		"missing_value":    `{"compilerOptions": {"baseUrl": }}`,
		"unquoted_key":     `{compilerOptions: {"baseUrl": "src"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := NewTSResolver(fstest.MapFS{"tsconfig.json": {Data: []byte(data)}})
			if cfg := r.loadConfig("tsconfig.json", 0); cfg != nil {
				t.Fatalf("loadConfig returned %+v, want nil", cfg)
			}
		})
	}
}

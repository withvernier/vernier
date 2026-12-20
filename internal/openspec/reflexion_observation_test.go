package openspec

import (
	"testing"
	"testing/fstest"
)

func TestReflexionObservation(t *testing.T) {
	arch := Architecture{Components: []Component{{ID: "a", Code: []string{"a"}}, {ID: "b", Code: []string{"b"}}, {ID: "c", Code: []string{"c"}}}, Relations: []Relation{{From: "a", To: "b"}, {From: "a", To: "c"}}}
	for _, tc := range []struct{ name, file, text, reason string }{
		{"clean", "a/ok.ts", "export const x=1", ""},
		{"ts", "a/bad.ts", "export const = ;", "parse_error"},
		{"go", "a/bad.go", "package a\nfunc broken(", "parse_error"},
		{"local", "a/local.ts", `import "./missing"`, "unresolved_local_import"},
		{"alias", "a/alias.ts", `import "#unknown"`, "unresolved_local_import"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{"a/app.ts": {Data: []byte(`import "../b/lib"`)}, "b/lib.ts": {Data: []byte("export const b=2")}, "c/lib.ts": {Data: []byte("export const c=3")}, tc.file: {Data: []byte(tc.text)}}
			r, err := CheckReflexionFS(files, arch)
			if err != nil || len(r.Convergences) != 1 || r.Convergences[0].State != "observed" {
				t.Fatal(err, r)
			}
			if tc.reason == "" {
				if len(r.Diagnostics) != 0 || len(r.Absences) != 1 || r.Absences[0].State != "not_observed" {
					t.Fatal(r)
				}
				return
			}
			if len(r.Absences) != 0 || len(r.Uninstrumented) != 1 || r.Uninstrumented[0].State != "unknown" || len(r.Diagnostics) != 1 || r.Diagnostics[0] != (ReflexionDiagnostic{Component: "a", Reason: tc.reason, Path: tc.file}) {
				t.Fatal(r)
			}
		})
	}
	c := newReflexionCollector(fstest.MapFS{}, "", nil)
	c.analyzeGoFile("missing.go", "a")
	if c.gaps["a"]["read_error"] != "missing.go" || c.instrumentedComps["a"] {
		t.Fatal(c.gaps)
	}
}

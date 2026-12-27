package mergepolicy

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseChecks(t *testing.T) {
	got, err := Parse([]byte(`{
		"*": {"command":"  make check\n", "accept_verified_scenarios":true},
		"API contract": "  go test ./api  ",
		"derived_artifacts": []
	}`))
	want := map[string]Check{
		"*":            {Command: "make check", AcceptVerified: true},
		"API contract": {Command: "go test ./api"},
	}
	if err != nil || got.DerivedArtifacts == nil || len(got.DerivedArtifacts) != 0 {
		t.Fatalf("mixed checks = %+v, %v", got, err)
	}
	if diff := cmp.Diff(want, got.Checks); diff != "" {
		t.Fatalf("mixed checks (-want +got):\n%s", diff)
	}
	got, err = Parse([]byte(`{"*":"make check"}`))
	if err != nil || got.DerivedArtifacts != nil || cmp.Diff(Check{Command: "make check"}, got.Checks["*"]) != "" {
		t.Fatalf("plain wildcard must not opt in to verified scenarios: %+v, %v", got, err)
	}
}

func TestParseDerivedOnlyPreservesBuildOrder(t *testing.T) {
	got, err := Parse([]byte(`{"derived_artifacts":[
		{"triggers":["src/","config","src/"],"outputs":["tmp/","gen/","tmp/"],"command":"  generate  "},
		{"triggers":["gen/"],"outputs":["dist/"],"command":"bundle"}
	]}`))
	want := []DerivedArtifactRule{
		{Triggers: []string{"config", "src/"}, Outputs: []string{"gen/", "tmp/"}, Command: "generate"},
		{Triggers: []string{"gen/"}, Outputs: []string{"dist/"}, Command: "bundle"},
	}
	if err != nil || len(got.Checks) != 0 {
		t.Fatalf("derived-only policy = %+v, %v", got, err)
	}
	if diff := cmp.Diff(want, got.DerivedArtifacts); diff != "" {
		t.Fatalf("derived-only policy (-want +got):\n%s", diff)
	}
}

func TestParseRejectsInvalidPolicyAsAWhole(t *testing.T) {
	for _, raw := range []string{
		"", `null`, `[]`, `{}`, `{"*":"ok"} {}`, `{"derived_artifacts":[]}`, `{"*":"ok","derived_artifacts":null}`,
		`{"  ":"ok"}`, `{"*":"\t "}`, `{"*":"ok","unit":"bad\u0000command"}`,
		`{"unit":{"command":"test"}}`, `{"*":{"accept_verified_scenarios":true}}`,
		`{"*":{"command":"ok","accept_verified_scenarios":"true"}}`,
		`{"*":{"command":"ok","private_value":true}}`,
		`{"*":"ok","derived_artifacts":[{"triggers":["src/"],"outputs":["gen/"],"command":"build","private_value":1}]}`,
		`{"*":"ok","derived_artifacts":[{"triggers":["../src"],"outputs":["gen/"],"command":"build"}]}`,
		`{"derived_artifacts":[{"triggers":["src/"],"outputs":[".git/hooks"],"command":"build"}]}`,
	} {
		got, err := Parse([]byte(raw))
		if err == nil || got.Checks != nil || got.DerivedArtifacts != nil || strings.Contains(err.Error(), "private_value") {
			t.Errorf("Parse(%q) = %+v, %v, want zero policy and sanitized error", raw, got, err)
		}
	}
}

func TestParseVerifyOnly(t *testing.T) {
	for _, value := range []string{"true", "false", "null", `"true"`, "1"} {
		p, err := Parse([]byte(`{"derived_artifacts":[{"triggers":["src/"],"outputs":["dist/"],"command":"private_value","verify_only":` + value + `}]}`))
		if value == "true" || value == "false" {
			if err != nil || len(p.DerivedArtifacts) != 1 || bool(p.DerivedArtifacts[0].VerifyOnly) != (value == "true") {
				t.Fatalf("verify_only=%s: %v", value, err)
			}
		} else if err == nil || p.DerivedArtifacts != nil || strings.Contains(err.Error(), "private_value") {
			t.Fatalf("expected invalid verify_only=%s: %v", value, err)
		}
	}
}

func TestParsePathsScopedChecks(t *testing.T) {
	got, err := Parse([]byte(`{
		"*": {"command": "go test ./...", "accept_verified_scenarios": true, "paths": ["./internal/desk/", "cmd/", "internal/desk/", "go.mod"]},
		"web": {"command": "bun --cwd web test", "paths": ["web\\src\\", "web/**/*.ts", "Makefile"]},
		"sql": {"command": "make sqlc-check", "paths": ["**/*.sql"]}
	}`))
	if err != nil {
		t.Fatalf("Parse paths-scoped policy failed: %v", err)
	}
	want := map[string]Check{
		"*": {
			Command:        "go test ./...",
			AcceptVerified: true,
			Paths:          []string{"cmd/", "go.mod", "internal/desk/"},
		},
		"web": {
			Command: "bun --cwd web test",
			Paths:   []string{"Makefile", "web/**/*.ts", "web/src/"},
		},
		"sql": {
			Command: "make sqlc-check",
			Paths:   []string{"**/*.sql"},
		},
	}
	if diff := cmp.Diff(want, got.Checks); diff != "" {
		t.Fatalf("paths-scoped checks (-want +got):\n%s", diff)
	}
}

func TestParseRejectsInvalidPaths(t *testing.T) {
	for _, raw := range []string{
		`{"web":{"command":"bun test","paths":[]}}`,
		`{"web":{"command":"bun test","paths":null}}`,
		`{"*":{"command":"make check","paths":[]}}`,
		`{"*":{"command":"make check","paths":null}}`,
		`{"web":{"command":"bun test","paths":["   "]}}`,
		`{"web":{"command":"bun test","paths":[""]}}`,
		`{"web":{"command":"bun test","paths":["/etc/passwd"]}}`,
		`{"web":{"command":"bun test","paths":["\\abs\\private_value"]}}`,
		`{"web":{"command":"bun test","paths":["../private_value"]}}`,
		`{"web":{"command":"bun test","paths":["web/../private_value"]}}`,
		`{"web":{"command":"bun test","paths":[".."]}}`,
		`{"web":{"command":"bun test","paths":["."]}}`,
		`{"web":{"command":"bun test","paths":["./"]}}`,
		`{"web":{"command":"bun test","paths":["web/\u0000private_value"]}}`,
		`{"web":{"command":"bun test","paths":["web/[unclosed"]}}`,
		`{"web":{"command":"bun test","paths":["web/{a,b"]}}`,
		`{"web":{"command":"bun test","accept_verified_scenarios":true,"paths":["web/"]}}`,
		`{"web":{"command":"bun test","paths":["web/"],"private_value":1}}`,
	} {
		got, err := Parse([]byte(raw))
		if err == nil || got.Checks != nil || strings.Contains(err.Error(), "private_value") {
			t.Errorf("Parse(%q) = %+v, %v; want error without leaking private_value", raw, got, err)
		}
	}
}

func TestCheckMatchesPaths(t *testing.T) {
	// Empty Paths always matches, including when changedFiles is empty or unrelated.
	unconditional := Check{Command: "make check"}
	for _, files := range [][]string{nil, {}, {"docs/guide.md"}, {"web/app.ts"}} {
		if !unconditional.MatchesPaths(files) {
			t.Errorf("unconditional check must match %v", files)
		}
	}

	// Non-empty Paths fails closed when changedFiles is unknown, nil, empty, or blank.
	webCheck := Check{Command: "bun test", Paths: []string{"web/"}}
	for _, empty := range [][]string{nil, {}, {"", "   "}} {
		if !webCheck.MatchesPaths(empty) {
			t.Errorf("scoped check must fail closed for empty changedFiles %v", empty)
		}
	}
	if webCheck.MatchesPaths([]string{"docs/readme.md", "website/index.html"}) {
		t.Fatal("web/ must not match docs/readme.md or website/index.html")
	}
	if !webCheck.MatchesPaths([]string{"docs/readme.md", "./web\\src\\app.tsx"}) {
		t.Fatal("web/ must match normalized web/src/app.tsx")
	}

	cases := []struct {
		pattern string
		file    string
		want    bool
	}{
		{"web/", "web/app.ts", true},
		{"web/", "web/src/deep/file.tsx", true},
		{"web/", "website/app.ts", false},
		{"internal/desk/", "internal/desk/merge/suite.go", true},
		{"internal/desk/", "internal/deskkit/errors.go", false},
		{"Makefile", "Makefile", true},
		{"Makefile", "sub/Makefile", false},
		{"go.mod", "go.mod", true},
		{"go.mod", "go.mod.bak", false},
		{"*.go", "main.go", true},
		{"*.go", "cmd/main.go", false},
		{"web/**/*.ts", "web/index.ts", true},
		{"web/**/*.ts", "web/src/components/App.ts", true},
		{"web/**/*.ts", "web/src/components/App.tsx", false},
		{"web/**/*.ts", "other/index.ts", false},
		{"**/*.sql", "001.sql", true},
		{"**/*.sql", "internal/desk/sql/migrations/001.sql", true},
		{"**/*.sql", "internal/desk/sql/migrations/001.txt", false},
		{"internal/*/migrations/", "internal/desk/migrations/001.sql", true},
		{"internal/*/migrations/", "internal/desk/migrations", true},
		{"internal/*/migrations/", "internal/desk/other/001.sql", false},
		{"docs/**/*.md", "docs/readme.md", true},
		{"docs/**/*.{md,txt}", "docs/adr/0059.txt", true},
		{"docs/**/*.{md,txt}", "docs/adr/0059.go", false},
		{"**", "any/nested/file.go", true},
		{"web/[unclosed", "web/a.ts", false},
	}
	for _, tc := range cases {
		if got := MatchPath(tc.pattern, tc.file); got != tc.want {
			t.Errorf("MatchPath(%q, %q) = %v, want %v", tc.pattern, tc.file, got, tc.want)
		}
	}

	if MatchAnyPath([]string{"web/"}, nil) {
		t.Fatal("MatchAnyPath with empty files must return false")
	}
	if MatchAnyPath(nil, []string{"web/app.ts"}) {
		t.Fatal("MatchAnyPath with empty patterns must return false")
	}
	if !MatchAnyPath([]string{"Makefile", "**/*.sql"}, []string{"docs/a.md", "db/schema.sql"}) {
		t.Fatal("MatchAnyPath must match db/schema.sql against **/*.sql")
	}
}

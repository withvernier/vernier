package desk

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestPolicyDerivedPathsParsingAndMatching(t *testing.T) {
	t.Parallel()

	raw := []byte(`
version: 1
profile: standard
derived_paths:
  - paths:
      - "internal/desk/dbgen/"
    regen: "make sqlc"
  - paths:
      - "web/openapi.json"
      - "web/src/api/generated/"
    regen: "bun --cwd web run generate:api"
`)
	pol, err := ParsePolicyYAML(raw)
	if err != nil {
		t.Fatalf("ParsePolicyYAML: %v", err)
	}
	if err := pol.ValidateDerivedPaths(); err != nil {
		t.Fatalf("ValidateDerivedPaths: %v", err)
	}

	wantFlat := []string{"internal/desk/dbgen/", "web/openapi.json", "web/src/api/generated/"}
	if got := pol.DerivedPaths(); !slices.Equal(got, wantFlat) {
		t.Fatalf("DerivedPaths() = %v, want %v", got, wantFlat)
	}

	// Directory prefix matching
	for _, match := range []string{
		"internal/desk/dbgen/",
		"internal/desk/dbgen",
		"internal/desk/dbgen/queries.sql.go",
		"internal/desk/dbgen/sub/models.go",
	} {
		rule, ok := pol.MatchDerivedRule(match)
		if !ok || rule.Regen != "make sqlc" {
			t.Fatalf("MatchDerivedRule(%q) = (%+v, %v), want make sqlc", match, rule, ok)
		}
		if !pol.IsDerivedPath(match) {
			t.Fatalf("IsDerivedPath(%q) = false, want true", match)
		}
	}

	// Exact file and second directory matching
	for _, match := range []string{
		"web/openapi.json",
		"./web/openapi.json",
		"web/src/api/generated/",
		"web/src/api/generated/client.ts",
	} {
		rule, ok := pol.MatchDerivedRule(match)
		if !ok || rule.Regen != "bun --cwd web run generate:api" {
			t.Fatalf("MatchDerivedRule(%q) = (%+v, %v), want generate:api", match, rule, ok)
		}
	}

	// Non-matching source files and near-miss prefixes
	for _, nonMatch := range []string{
		"internal/desk/migrations.go",
		"internal/desk/dbgen_extra/foo.go",
		"internal/desk/dbgen.go",
		"web/openapi.json.bak",
		"web/openapi.json/nested.json",
		"web/src/api/client.ts",
		"web/src/api/generated_custom/foo.ts",
		"../internal/desk/dbgen/queries.sql.go",
		"",
	} {
		if pol.IsDerivedPath(nonMatch) {
			t.Fatalf("IsDerivedPath(%q) = true, want false", nonMatch)
		}
		if _, ok := pol.MatchDerivedRule(nonMatch); ok {
			t.Fatalf("MatchDerivedRule(%q) unexpectedly matched", nonMatch)
		}
	}
}

func TestPolicyDerivedPathsValidationErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "empty paths list",
			yaml: "version: 1\nderived_paths:\n  - paths: []\n    regen: make sqlc\n",
		},
		{
			name: "empty path string",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \"   \"\n    regen: make sqlc\n",
		},
		{
			name: "parent traversal prefix",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \"../escape/\"\n    regen: make sqlc\n",
		},
		{
			name: "nested traversal segment",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \"internal/desk/../secret.go\"\n    regen: make sqlc\n",
		},
		{
			name: "absolute path",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \"/etc/passwd\"\n    regen: make sqlc\n",
		},
		{
			name: "dot path",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \".\"\n    regen: make sqlc\n",
		},
		{
			name: "git metadata path",
			yaml: "version: 1\nderived_paths:\n  - paths:\n      - \".git/config\"\n    regen: make sqlc\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePolicyYAML([]byte(tc.yaml)); err == nil {
				t.Fatalf("ParsePolicyYAML(%s) expected error, got nil", tc.name)
			}
		})
	}

	// Direct struct validation via ValidateDerivedPaths
	invalidPol := RiskPolicy{
		DerivedPathRules: []DerivedPathRule{
			{Paths: []string{"internal/desk/../dbgen/"}, Regen: "make sqlc"},
		},
	}
	if err := invalidPol.ValidateDerivedPaths(); err == nil {
		t.Fatal("ValidateDerivedPaths() expected traversal error, got nil")
	}

	emptyRulePol := RiskPolicy{
		DerivedPathRules: []DerivedPathRule{
			{Paths: nil, Regen: "make sqlc"},
		},
	}
	if err := emptyRulePol.ValidateDerivedPaths(); err == nil {
		t.Fatal("ValidateDerivedPaths() expected empty paths error, got nil")
	}
}

func TestPolicyRepoDerivedPathsLoaded(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	pol := LoadRepoPolicy(repoRoot)
	if pol.Invalid {
		t.Fatalf("LoadRepoPolicy failed: %s", pol.ParseError)
	}
	if err := pol.ValidateDerivedPaths(); err != nil {
		t.Fatalf("ValidateDerivedPaths: %v", err)
	}
	if !pol.IsDerivedPath("internal/desk/dbgen/queries.sql.go") {
		t.Fatal("expected internal/desk/dbgen/queries.sql.go to be derived in repo policy")
	}
	if !pol.IsDerivedPath("web/openapi.json") {
		t.Fatal("expected web/openapi.json to be derived in repo policy")
	}
	if !pol.IsDerivedPath("web/src/api/generated/sdk.gen.ts") {
		t.Fatal("expected web/src/api/generated/sdk.gen.ts to be derived in repo policy")
	}
	if pol.IsDerivedPath("internal/desk/policy.go") {
		t.Fatal("expected internal/desk/policy.go not to be derived")
	}
}

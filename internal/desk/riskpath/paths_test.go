package riskpath

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	input := []string{" ./b ", "a/../b", "/a", "B", ".", "", "/", `web\test\file.ts`}
	if got := Normalize(input); !slices.Equal(got, []string{"B", "a", "b", "web/test/file.ts"}) {
		t.Fatalf("unexpected normalized paths: %q", got)
	}
	if Normalize(nil) != nil {
		t.Fatal("absent paths should remain nil")
	}
}

func TestLowRisk(t *testing.T) {
	for path, want := range map[string]bool{
		// Docs and OpenSpec changes
		"DOCS/a.txt": true, "docs-prod/main.go": false, "README.MD": true,
		"openspec/changes/a": true, "openspec/specs/a": false,

		// Go
		"api_test.go": true, "pkg/foo_test.go": true, "api_test.go.bak": false, "_test.go": false,

		// TypeScript / JavaScript
		"web/src/App.test.ts": true, "web/src/App.test.tsx": true,
		"src/util.test.js": true, "src/Btn.test.jsx": true,
		"web/src/App.spec.ts": true, "web/src/App.spec.tsx": true,
		"src/util.spec.js": true, "src/Btn.spec.jsx": true,
		"web/src/App.ts": false, "src/util.js": false,

		// Java / Kotlin
		"src/main/java/OrderTest.java": true, "src/main/java/OrderTests.java": true,
		"src/main/kotlin/OrderTest.kt": true,
		"src/main/java/Contest.java":   false, "src/main/java/Latest.java": false,
		"src/main/kotlin/Latest.kt": false, "src/main/java/Order.java": false,

		// Python
		"app/test_billing.py": true, "app/billing_test.py": true,
		"app/billing.py": false, "app/testing.py": false, "app/test_.py": false,

		// Rust / Swift / Ruby
		"crates/core/src/parser_test.rs": true, "crates/core/src/parser.rs": false,
		"Sources/AppTests.swift": true, "Sources/App.swift": false,
		"spec/models/user_spec.rb": true, "app/models/user.rb": false,

		// Standard test directories
		"web/test/a.ts": true, "web/testing/app.ts": false,
		"test/helper.go": true, "tests/conftest.py": true,
		"__tests__/App.js": true, "src/test/resources/fixture.json": true,
		"pkg/tests/util.rs": true, "web/src/__tests__/setup.ts": true,
		"test/": true, "tests/": true, "__tests__/": true, "src/test/": true,
		"src/test.go": false, "src/tests.py": false,

		// Protected perimeter always overrides LowRisk
		"internal/security/auth_test.go":       false,
		"internal/hook/guard_test.go":          false,
		"docs/adr/ADR-0001.md":                 false,
		"skills/foo/test_bar.py":               false,
		".agents/tests/a.ts":                   false,
		".codex/test/a.js":                     false,
		".git/hooks/pre-commit":                false,
		"openspec/architecture.yaml":           false,
		"./web/../internal/security/a_test.go": false,
	} {
		if got := LowRisk(path); got != want {
			t.Errorf("LowRisk(%q) = %t, want %t", path, got, want)
		}
	}
}

func TestPathRulesUseOnlyPureDependencies(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil || !slices.Contains([]string{"path", "slices", "strings"}, pkg) {
				t.Errorf("%s imports %s outside path rules", name, imp.Path.Value)
			}
		}
	}
}

func TestProtected(t *testing.T) {
	for path, want := range map[string]bool{
		"":                                   false,
		" /INTERNAL/security ":               true,
		`internal\hook\file.go`:              true,
		"internal/hooks":                     false,
		".git/hooks/pre-commit":              true,
		".git/hooks/pre-push":                true,
		"docs/adr-note":                      false,
		"docs/adr/ADR-0001.md":               true,
		"openspec/architecture.yaml":         true,
		"openspec/architecture.yaml.bak":     false,
		"openspec/changes/foo/proposal.md":   false,
		"./web/../skills/catalog":            true,
		"skills/vernier/SKILL.md":            true,
		".agents/rules.md":                   true,
		".codex/config.toml":                 true,
		".vernier/policy.yaml":               true,
		"sub/.vernier/policy.yaml":           true,
		".vernier/policy.yaml.bak":           false,
		"internal/gitcheck/repo.go":          true,
		"internal/gitcheck/testguard/a.go":   true,
		"pkg/auth/security/policy.go":        true,
		"pkg/insecurity/policy.go":           false,
		"db/migrations/001.sql":              true,
		"db/migrations/2026_add_idx.go":      true,
		"internal/desk/migrations.go":        true,
		"internal/desk/migrations_helper.go": false,
		"schema.sql":                         true,
		"internal/desk/dbgen/queries.sql.go": false,
	} {
		if got := Protected(path); got != want {
			t.Errorf("Protected(%q) = %t, want %t", path, got, want)
		}
	}
}

func TestProtectedPerimeterParityKeyPaths(t *testing.T) {
	keyPaths := []string{
		".vernier/policy.yaml",
		"internal/hook/policy.go",
		"internal/security/lease.go",
		"internal/gitcheck/repo.go",
		"skills/vernier/SKILL.md",
		".agents/rules.md",
		".codex/config.toml",
		".git/hooks/pre-push",
		"openspec/architecture.yaml",
		"db/migrations/001.sql",
	}
	for _, p := range keyPaths {
		if !Protected(p) {
			t.Errorf("Protected(%q) = false, want true", p)
		}
		if LowRisk(p) {
			t.Errorf("LowRisk(%q) = true, want false for protected perimeter path", p)
		}
	}

	rules := ProtectedPerimeterRules()
	if len(rules) == 0 {
		t.Fatal("ProtectedPerimeterRules returned empty slice")
	}
	rules[0].Patterns[0] = "mutated/**"
	if got := ProtectedPerimeterRules()[0].Patterns[0]; got == "mutated/**" {
		t.Fatal("ProtectedPerimeterRules must return defensive copy of patterns")
	}
}

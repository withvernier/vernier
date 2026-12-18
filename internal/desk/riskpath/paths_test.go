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
		"DOCS/a.txt": true, "docs-prod/main.go": false, "README.MD": true,
		"api_test.go": true, "api_test.go.bak": false, "web/test/a.ts": true,
		"web/testing/app.ts": false, "openspec/changes/a": true, "openspec/specs/a": false,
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
		"": false, " /INTERNAL/security ": true, `internal\hook\file.go`: true,
		"internal/hooks": false, ".git/hooks/pre-commit": true, "docs/adr-note": false,
		"openspec/architecture.yaml": true, "openspec/architecture.yaml.bak": false,
		"./web/../skills/catalog": true,
	} {
		if got := Protected(path); got != want {
			t.Errorf("Protected(%q) = %t, want %t", path, got, want)
		}
	}
}

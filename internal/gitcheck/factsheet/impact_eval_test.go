package factsheet

import (
	"slices"
	"testing"
)

func TestIsPackageEvaluated_RequiresFileExtensionForParentDirMatch(t *testing.T) {
	t.Parallel()

	if isPackageEvaluated("internal/openspec", []string{"internal/openspec/preflight"}) {
		t.Fatal("child Go package internal/openspec/preflight must not mark parent internal/openspec as evaluated")
	}
	if isPackageEvaluated(".", []string{"preflight"}) {
		t.Fatal("single-segment non-file token must not mark root package '.' as evaluated")
	}
	if isPackageEvaluated("internal/openspec", []string{"internal/openspec/v1.0"}) {
		t.Fatal("directory with non-source extension must not mark parent package as evaluated")
	}
	if !isPackageEvaluated("web/src", []string{"web/src/api.test.ts"}) {
		t.Fatal("test file path must mark its containing directory as evaluated")
	}
	if !isPackageEvaluated(".", []string{"main_test.go"}) {
		t.Fatal("root Go test file must mark root package '.' as evaluated")
	}
	if !isPackageEvaluated("internal/openspec", []string{"internal/openspec/..."}) {
		t.Fatal("recursive wildcard must cover its base package")
	}
}

func TestCollectEvaluatedPackages_PrefersAuthoritativeGoPackages(t *testing.T) {
	t.Parallel()

	got := collectEvaluatedPackages([]EvalOutcomeInput{
		{
			Command:  "go test -unknownflag bogus_token ./internal/wrong",
			Packages: []string{"example.com/app/internal/real"},
			Passed:   true,
		},
		{
			Command:  "go test ./pkg/go && cd web && bun test src/app.test.ts",
			Packages: []string{"example.com/app/pkg/go"},
			Passed:   true,
		},
	}, "example.com/app")

	want := []string{"internal/real", "pkg/go", "web/src/app.test.ts"}
	if !slices.Equal(got, want) {
		t.Fatalf("collectEvaluatedPackages = %v, want %v", got, want)
	}
}

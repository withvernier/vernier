package preflight

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writePreflightFixtureFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func filterWarningsByCode(warnings []PlanPreflightWarning, code string) []PlanPreflightWarning {
	var out []PlanPreflightWarning
	for _, w := range warnings {
		if w.Code == code {
			out = append(out, w)
		}
	}
	return out
}

func TestRunPlanPreflightOverlyBroadDirectoryScope(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"internal/alpha/a.go":           "package alpha\n",
		"internal/desk/dbgen/models.go": "package dbgen\n",
		"cmd/app/main.go":               "package main\n",
		"web/src/App.tsx":               "export const App = () => null;\n",
		"web/src/api/generated/sdk.ts":  "export const sdk = {};\n",
	}
	for i := 0; i < 4; i++ {
		for j := 0; j < 7; j++ {
			rel := fmt.Sprintf("custom/monolith/sub%d/file%d.go", i, j)
			files[rel] = fmt.Sprintf("package sub%d\n", i)
		}
	}
	writePreflightFixtureFiles(t, repo, files)

	// 1. Umbrella directories, repo root, and structurally broad directories warn.
	w1 := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{
			Part: "R1",
			Paths: []string{
				"internal/",
				"internal/",
				"cmd/",
				"web/src/",
				".",
				"custom/monolith/",
			},
		},
	}, PlanPreflightOptions{}), OverlyBroadDirectoryScopeCode)

	if len(w1) != 5 {
		t.Fatalf("expected 5 overly_broad_directory_scope warnings (deduped), got %d: %+v", len(w1), w1)
	}
	gotPaths := make([]string, 0, len(w1))
	for _, w := range w1 {
		gotPaths = append(gotPaths, w.Path)
		if w.Path == "custom/monolith/" && w.FileCount != 28 {
			t.Fatalf("expected FileCount=28 for custom/monolith/, got %d", w.FileCount)
		}
	}
	for _, want := range []string{"internal/", "cmd/", "web/src/", ".", "custom/monolith/"} {
		if !slices.Contains(gotPaths, want) {
			t.Fatalf("expected overly_broad_directory_scope for %q, got %v", want, gotPaths)
		}
	}

	// 2. Bare existing umbrella directory without trailing slash also warns.
	wBare := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal"}},
	}, PlanPreflightOptions{}), OverlyBroadDirectoryScopeCode)
	if len(wBare) != 1 || wBare[0].Path != "internal" {
		t.Fatalf("expected overly_broad_directory_scope for bare existing dir 'internal', got %+v", wBare)
	}

	// 3. Narrow leaf directories and concrete files must NOT warn.
	wNarrow := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{
			Part: "R1",
			Paths: []string{
				"internal/alpha/",
				"internal/desk/dbgen/",
				"web/src/api/generated/",
				"internal/alpha/a.go",
				"web/src/App.tsx",
			},
		},
	}, PlanPreflightOptions{}), OverlyBroadDirectoryScopeCode)
	if len(wNarrow) != 0 {
		t.Fatalf("expected 0 overly_broad_directory_scope warnings for narrow scopes, got %+v", wNarrow)
	}
}

func TestRunPlanPreflightMissingPartDependencyGoImports(t *testing.T) {
	repo := t.TempDir()
	writePreflightFixtureFiles(t, repo, map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.24\n",
		"internal/core/service.go": `package core

type Service struct{}
`,
		"internal/core/sub/helper.go": "package sub\n",
		"internal/app/handler.go": `package app

import "example.com/demo/internal/core"

var _ core.Service
`,
		"internal/cli/run.go": `package cli

import _ "example.com/demo/internal/core/sub"
`,
	})

	// 1. Missing -depends R1 when R2 imports package modified/extended by R1.
	w1 := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/new_feature.go"}},
		{Part: "R2", Paths: []string{"internal/app/handler.go"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(w1) != 1 || w1[0].Part != "R2" || !slices.Equal(w1[0].Overlaps, []string{"R1"}) || !slices.Contains(w1[0].Candidates, "internal/core/") {
		t.Fatalf("expected missing_part_dependency R2 -> R1 for internal/core/, got %+v", w1)
	}

	// 2. Direct -depends R1 suppresses warning.
	wDirect := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/service.go"}},
		{Part: "R2", Paths: []string{"internal/app/handler.go"}, Depends: []string{"R1"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wDirect) != 0 {
		t.Fatalf("direct Depends must suppress missing_part_dependency, got %+v", wDirect)
	}

	// 3. Transitive -depends (R3 -> R2 -> R1) suppresses warning.
	wTrans := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/service.go"}},
		{Part: "R2", Paths: []string{"docs/notes.md"}, Depends: []string{"R1"}},
		{Part: "R3", Paths: []string{"internal/app/handler.go"}, Depends: []string{"R2"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wTrans) != 0 {
		t.Fatalf("transitive Depends must suppress missing_part_dependency, got %+v", wTrans)
	}

	// 4. Directory reservation in R1 covers subpackage import in R2.
	wSub := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/"}},
		{Part: "R2", Paths: []string{"internal/cli/run.go"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wSub) != 1 || wSub[0].Part != "R2" || !slices.Equal(wSub[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for subpackage under reserved dir, got %+v", wSub)
	}

	// 5. Test-only change in R1 does not create package dependency for R2.
	wTestOnly := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/service_test.go"}},
		{Part: "R2", Paths: []string{"internal/app/handler.go"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wTestOnly) != 0 {
		t.Fatalf("test-only change in R1 must not trigger missing_part_dependency, got %+v", wTestOnly)
	}

	// 6. Cyclic Depends does not loop infinitely.
	wCycle := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/core/service.go"}, Depends: []string{"R2"}},
		{Part: "R2", Paths: []string{"internal/app/handler.go"}, Depends: []string{"R1"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wCycle) != 0 {
		t.Fatalf("cyclic Depends should terminate and suppress already-declared edge, got %+v", wCycle)
	}
}

func TestRunPlanPreflightMissingPartDependencySamePkgAndTests(t *testing.T) {
	repo := t.TempDir()
	writePreflightFixtureFiles(t, repo, map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.24\n",
		"internal/orders/types.go": `package orders

type OrderPayload struct {
	ID string
}
`,
		"internal/orders/handler.go": `package orders

func HandleOrder(p OrderPayload) string { return p.ID }
`,
	})

	// 1. Same-package symbol usage across parts without -depends.
	wSym := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/orders/types.go"}},
		{Part: "R2", Paths: []string{"internal/orders/handler.go"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wSym) != 1 || wSym[0].Part != "R2" || !slices.Equal(wSym[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for same-pkg symbol usage R2 -> R1, got %+v", wSym)
	}

	// 2. New production file in R1 + new test-only file in same package in R2 without -depends.
	wNewTest := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/newpkg/logic.go"}},
		{Part: "R2", Paths: []string{"internal/newpkg/logic_test.go"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wNewTest) != 1 || wNewTest[0].Part != "R2" || !slices.Equal(wNewTest[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for test-only part R2 -> R1, got %+v", wNewTest)
	}
}

func TestRunPlanPreflightMissingPartDependencyWebAndCodegen(t *testing.T) {
	repo := t.TempDir()
	writePreflightFixtureFiles(t, repo, map[string]string{
		"web/src/lib/client.ts":       "export const fetchTasks = () => [];\n",
		"web/src/api/generated/sd.ts": "export const getTask = () => null;\n",
		"web/src/pages/Home.tsx": `import { fetchTasks } from "@/lib/client";
import { getTask } from "@/api/generated/sd";
export const Home = () => [fetchTasks, getTask];
`,
		"web/openapi.json":                `{"openapi":"3.1.0","components":{"schemas":{}}}`,
		"internal/desk/sql/queries/w.sql": "-- name: GetWork :one\nSELECT 1;\n",
		"internal/desk/dbgen/w.sql.go":    "package dbgen\n",
	})

	// 1. TS module import across parts.
	wTS := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/src/lib/client.ts"}},
		{Part: "R2", Paths: []string{"web/src/pages/Home.tsx"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wTS) != 1 || wTS[0].Part != "R2" || !slices.Equal(wTS[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for TS import R2 -> R1, got %+v", wTS)
	}

	// 2. Orval generated client -> web consumer.
	wOrvalUse := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/src/api/generated/"}},
		{Part: "R2", Paths: []string{"web/src/pages/Home.tsx"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wOrvalUse) != 1 || wOrvalUse[0].Part != "R2" || !slices.Equal(wOrvalUse[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for Orval import R2 -> R1, got %+v", wOrvalUse)
	}

	// 3. OpenAPI spec -> Orval generated client pipeline.
	wOpenAPI := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/openapi.json"}},
		{Part: "R2", Paths: []string{"web/src/api/generated/"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wOpenAPI) != 1 || wOpenAPI[0].Part != "R2" || !slices.Equal(wOpenAPI[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for OpenAPI -> Orval R2 -> R1, got %+v", wOpenAPI)
	}

	// 4. SQL -> dbgen pipeline.
	wSQL := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/desk/sql/queries/w.sql"}},
		{Part: "R2", Paths: []string{"internal/desk/dbgen/"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wSQL) != 1 || wSQL[0].Part != "R2" || !slices.Equal(wSQL[0].Overlaps, []string{"R1"}) {
		t.Fatalf("expected missing_part_dependency for SQL -> dbgen R2 -> R1, got %+v", wSQL)
	}

	// 5. SQL -> dbgen with -depends R1 suppressed.
	wSQLDep := filterWarningsByCode(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/desk/sql/queries/w.sql"}},
		{Part: "R2", Paths: []string{"internal/desk/dbgen/"}, Depends: []string{"R1"}},
	}, PlanPreflightOptions{}), MissingPartDependencyCode)
	if len(wSQLDep) != 0 {
		t.Fatalf("expected 0 warnings when Depends includes R1, got %+v", wSQLDep)
	}
}

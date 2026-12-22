package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func setupPreflightRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile := func(rel, content string) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("internal/desk/work_plan.go", "package desk\n")
	writeFile("internal/agentcli/cmd_write.go", strings.Repeat("// line\n", 540))
	writeFile("internal/alpha/a.go", "package alpha\n")
	writeFile("internal/beta/b.go", "package beta\n")
	writeFile("internal/gamma/g.go", "package gamma\n")
	writeFile("openspec/architecture.yaml", `system:
  id: demo
  name: Demo
people:
  - id: dev
    name: Dev
external:
  - id: git
    name: Git
containers:
  - id: app
    name: App
components:
  - id: alpha
    name: Alpha
    container: app
    code: [internal/alpha]
    capabilities: [core]
  - id: beta
    name: Beta
    container: app
    code: [internal/beta]
    capabilities: [core]
  - id: gamma
    name: Gamma
    container: app
    code: [internal/gamma]
    capabilities: [core]
relations:
  - from: alpha
    to: beta
    label: calls
traces:
  - component: alpha
    file: internal/alpha/a.go
    symbol: A
    test: internal/alpha/a_test.go
`)
	return dir
}

func TestRunPlanPreflightGhostPathTypo(t *testing.T) {
	repo := setupPreflightRepo(t)
	warnings := RunPlanPreflight(repo, []PlanPreflightPart{
		{
			Part: "R1",
			Paths: []string{
				"internal/desk/work_paln.go",
				"desk/work_plan.go",
				"internal/agent/cmd_write.go",
				"internal/desk/brand_new_feature.go",
			},
		},
	}, PlanPreflightOptions{})

	var typos []PlanPreflightWarning
	for _, w := range warnings {
		if w.Code == "ghost_path_typo" {
			typos = append(typos, w)
		}
	}
	if len(typos) != 3 {
		t.Fatalf("expected 3 ghost_path_typo warnings, got %d: %+v", len(typos), typos)
	}
	wantByPath := map[string]string{
		"internal/desk/work_paln.go":  "internal/desk/work_plan.go",
		"desk/work_plan.go":           "internal/desk/work_plan.go",
		"internal/agent/cmd_write.go": "internal/agentcli/cmd_write.go",
	}
	for _, w := range typos {
		want, ok := wantByPath[w.Path]
		if !ok {
			t.Fatalf("unexpected ghost_path_typo for %q: %+v", w.Path, w)
		}
		if !slices.Contains(w.Candidates, want) {
			t.Fatalf("for %q expected candidate %q, got %v", w.Path, want, w.Candidates)
		}
	}
}

func TestRunPlanPreflightErosionHeadroomLow(t *testing.T) {
	repo := setupPreflightRepo(t)

	// 1. >= 520 lines without sibling -> warning
	w1 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/agentcli/cmd_write.go"}},
	}, PlanPreflightOptions{})
	if len(w1) != 1 || w1[0].Code != "erosion_headroom_low" || w1[0].LineCount != 540 {
		t.Fatalf("expected erosion_headroom_low with 540 lines, got %+v", w1)
	}

	// 2. >= 520 lines WITH new sibling file in same dir -> no erosion warning
	w2 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{
			"internal/agentcli/cmd_write.go",
			"internal/agentcli/cmd_write_helper.go",
		}},
	}, PlanPreflightOptions{})
	for _, w := range w2 {
		if w.Code == "erosion_headroom_low" {
			t.Fatalf("expected no erosion_headroom_low when sibling file is present, got %+v", w)
		}
	}

	// 3. >= 520 lines WITH covering directory -> no erosion warning
	w3 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{
			"internal/agentcli/cmd_write.go",
			"internal/agentcli/",
		}},
	}, PlanPreflightOptions{})
	for _, w := range w3 {
		if w.Code == "erosion_headroom_low" {
			t.Fatalf("expected no erosion_headroom_low when covering dir is present, got %+v", w)
		}
	}
}

func TestRunPlanPreflightErosionHeadroomSkipsNonCodeFiles(t *testing.T) {
	repo := setupPreflightRepo(t)
	writeLarge := func(rel string, lines int) {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(strings.Repeat("line\n", lines)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeLarge("docs/runbook.md", 1300)
	writeLarge("config/application.yaml", 800)
	writeLarge("config/schema.json", 700)
	writeLarge("docs/notes.txt", 650)
	writeLarge("src/Service.java", 550)
	writeLarge("internal/large/handler.go", 550)

	// Non-code files must never emit erosion_headroom_low regardless of line count.
	nonCodeWarnings := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R2", Paths: []string{
			"docs/runbook.md",
			"config/application.yaml",
			"config/schema.json",
			"docs/notes.txt",
		}},
	}, PlanPreflightOptions{})
	for _, w := range nonCodeWarnings {
		if w.Code == "erosion_headroom_low" {
			t.Fatalf("expected 0 erosion_headroom_low warnings for non-code files, got %+v", w)
		}
	}

	// Large recognized source files (.go and .java) without a sibling source file still warn.
	codeWarnings := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R2", Paths: []string{
			"docs/runbook.md",
			"src/Service.java",
			"src/README.md",
			"internal/large/handler.go",
		}},
	}, PlanPreflightOptions{})
	var erosion []PlanPreflightWarning
	for _, w := range codeWarnings {
		if w.Code == "erosion_headroom_low" {
			erosion = append(erosion, w)
		}
	}
	if len(erosion) != 2 {
		t.Fatalf("expected 2 erosion_headroom_low warnings for .java and .go files, got %d: %+v", len(erosion), erosion)
	}
	gotPaths := map[string]int{}
	for _, w := range erosion {
		gotPaths[w.Path] = w.LineCount
	}
	for _, want := range []string{"src/Service.java", "internal/large/handler.go"} {
		if gotPaths[want] != 550 {
			t.Fatalf("expected erosion_headroom_low for %q with 550 lines, got %+v", want, gotPaths)
		}
	}
}

func TestRunPlanPreflightMissingC4Manifest(t *testing.T) {
	repo := setupPreflightRepo(t)

	// 1. New code directory without C4 owner
	w1 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/billing/invoice.go"}},
	}, PlanPreflightOptions{})
	if len(w1) != 1 || w1[0].Code != "missing_c4_manifest" {
		t.Fatalf("expected missing_c4_manifest for unowned new dir, got %+v", w1)
	}

	// 2. Two components WITHOUT directed edge (alpha & gamma)
	w2 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/alpha/a.go", "internal/gamma/g.go"}},
	}, PlanPreflightOptions{})
	if len(w2) != 0 {
		t.Fatalf("expected no warnings for jointly edited components, got %+v", w2)
	}

	// 3. Two components WITH directed edge (alpha -> beta) -> no warning
	w3 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/alpha/a.go", "internal/beta/b.go"}},
	}, PlanPreflightOptions{})
	for _, w := range w3 {
		if w.Code == "missing_c4_manifest" {
			t.Fatalf("expected no missing_c4_manifest for connected components, got %+v", w)
		}
	}

	// 4. Including openspec/architecture.yaml suppresses warning
	w4 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{
			"internal/billing/invoice.go",
			"internal/alpha/a.go",
			"internal/gamma/g.go",
			"openspec/architecture.yaml",
		}},
	}, PlanPreflightOptions{})
	for _, w := range w4 {
		if w.Code == "missing_c4_manifest" {
			t.Fatalf("expected no missing_c4_manifest when architecture.yaml is in paths, got %+v", w)
		}
	}

	// 5. Dot-directories (.vernier/policy.yaml) do not trigger missing_c4_manifest
	w5 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{".vernier/policy.yaml"}},
	}, PlanPreflightOptions{})
	for _, w := range w5 {
		if w.Code == "missing_c4_manifest" {
			t.Fatalf("unexpected missing_c4_manifest for dotdir: %+v", w)
		}
	}
}

func TestRunPlanPreflightPerformanceOnVernierRepo(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = RunPlanPreflight(root, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/openspec/plan_preflight.go", "internal/desk/work_plan.go"}},
	}, PlanPreflightOptions{})
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("RunPlanPreflight too slow on Vernier repo: %v", elapsed)
	}
}

func TestRunPlanPreflightIntegrationSize(t *testing.T) {
	repo := setupPreflightRepo(t)
	warn := []string{"orders.go", "orders_test.go", "integration/orders.go", "src/test/OrdersTest.java"}
	skip := []string{"orders_integration_test.go", "src/integrationTest/java/Orders.java", "src/test/OrdersIT.java", "orders.integration.test.ts", "integration/orders_test.go"}
	paths := slices.Concat(warn, skip)
	for _, file := range paths {
		writeTestFiles(t, repo, map[string]string{file: strings.Repeat("// line\n", 550)})
	}
	warnings := RunPlanPreflight(repo, []PlanPreflightPart{{Part: "R1", Paths: paths}}, PlanPreflightOptions{})
	var got []string
	for _, w := range warnings {
		if w.Code == "erosion_headroom_low" {
			got = append(got, w.Path)
		}
	}
	slices.Sort(got)
	slices.Sort(warn)
	if !slices.Equal(got, warn) {
		t.Fatalf("size warnings %v, want %v", got, warn)
	}
}

func setupDepsPreflightFixtureRepo(t *testing.T, syncedOpenAPI bool) string {
	t.Helper()
	dir := t.TempDir()
	req := `["date","rev","priorities","active_runs","telemetry","merges","zones"]`
	extraProps := ""
	if syncedOpenAPI {
		req = `["date","rev","priorities","active_runs","telemetry","merges","zones","return_codes","stage_latencies"]`
		extraProps = `,"return_codes":{"type":"object"},"stage_latencies":{"type":"object"}`
	}
	writeTestFiles(t, dir, map[string]string{
		"internal/desk/api_metrics.go": `package desk
import (
	"context"
	"github.com/danielgtaylor/huma/v2"
)
func init() { RegisterFeatureAPI("metrics", registerMetricsAPI) }
type OptimizationMetricsResponse struct {
	Window string ` + "`json:\"window\"`" + `
	Score  int    ` + "`json:\"score\"`" + `
}
type metricsOut struct { Body OptimizationMetricsResponse }
func registerMetricsAPI(api huma.API, _ string) {
	huma.Register(api, huma.Operation{Path: "/api/metrics/optimization"}, func(ctx context.Context, _ *struct{}) (*metricsOut, error) {
		res, err := (&App{}).buildOptimizationMetrics(ctx)
		return &metricsOut{Body: res}, err
	})
}
`,
		"internal/desk/metrics_optimization.go": `package desk
import "context"
type App struct{}
func (a *App) buildOptimizationMetrics(_ context.Context) (OptimizationMetricsResponse, error) {
	return OptimizationMetricsResponse{Window: "7d", Score: 99}, nil
}
`,
		"internal/desk/plan_preflight.go": `package desk
const sharedCheckScenarioCode = "shared_check_scenario"
`,
		"internal/desk/work_auto_accept.go": `package desk
func isBlockingCode(code string) bool { return code != sharedCheckScenarioCode }
`,
		"internal/desk/day_summary.go": `package desk
type daySummaryResponse struct {
	Date           string ` + "`json:\"date\"`" + `
	Rev            int64  ` + "`json:\"rev\"`" + `
	Priorities     []int  ` + "`json:\"priorities\"`" + `
	ActiveRuns     []int  ` + "`json:\"active_runs\"`" + `
	Telemetry      int    ` + "`json:\"telemetry\"`" + `
	Merges         int    ` + "`json:\"merges\"`" + `
	Zones          int    ` + "`json:\"zones\"`" + `
	ReturnCodes    int    ` + "`json:\"return_codes\"`" + `
	StageLatencies int    ` + "`json:\"stage_latencies\"`" + `
}
func buildDaySummary() daySummaryResponse { return daySummaryResponse{} }
`,
		"internal/desk/api_zones.go": `package desk
import (
	"context"
	"github.com/danielgtaylor/huma/v2"
)
type daySummaryOut struct { Body daySummaryResponse }
func registerZonesAPI(api huma.API) {
	huma.Register(api, huma.Operation{Path: "/api/day"}, func(_ context.Context, _ *struct{}) (*daySummaryOut, error) {
		return &daySummaryOut{Body: buildDaySummary()}, nil
	})
}
`,
		"internal/desk/zones_test.go": `package desk
import "testing"
func TestZones(t *testing.T) { _ = daySummaryResponse{Date: "2026-12-18"} }
`,
		"internal/desk/internal_helper.go": `package desk
type localScratch struct { key string }
func trimScratch(s string) string { return localScratch{key: s}.key }
`,
		"docs/notes.md": "# Notes\n",
		"web/openapi.json": `{"components":{"schemas":{
			"OptimizationMetricsResponse":{"properties":{"window":{"type":"string"},"score":{"type":"integer"}},"required":["window","score"]},
			"DaySummaryResponse":{"properties":{"date":{"type":"string"},"rev":{"type":"integer"},"priorities":{"type":"array"},"active_runs":{"type":"array"},"telemetry":{"type":"object"},"merges":{"type":"object"},"zones":{"type":"object"}` + extraProps + `},"required":` + req + `}
		}}}`,
		"web/src/api/generated/desk.ts":                     "export const getDaySummary = () => {};\n",
		"web/src/api/generated/model/daySummaryResponse.ts": "export interface DaySummaryResponse { date: string; rev: number; priorities: unknown[]; active_runs: unknown[]; telemetry: object; merges: object; zones: object; }\n",
		"web/test/app-stream-regression.test.tsx":           `const summary = { active_runs: [], date: "2026-12-17", merges: {}, priorities: [], rev: 1, telemetry: {}, zones: {} };`,
		"web/test/coordinator.test.tsx":                     `const daySummary = { date: "2026-12-17", rev: 42, priorities: [], telemetry: {}, zones: {}, active_runs: [], merges: {} };`,
		"web/test/unrelated.test.tsx":                       `const badge = { label: "ok", color: "blue" };`,
	})
	return dir
}

func collectDepCandidates(warnings []PlanPreflightWarning) ([]string, string) {
	var cands []string
	var msgs []string
	for _, w := range warnings {
		if w.Code == "missing_coupled_paths" && strings.HasPrefix(w.Message, "Проверка зависимостей:") {
			cands = append(cands, w.Candidates...)
			msgs = append(msgs, w.Message)
		}
	}
	return cands, strings.Join(msgs, "\n")
}

func TestRunPlanPreflightReport3GoTypesAndAPIHandlers(t *testing.T) {
	repo := setupDepsPreflightFixtureRepo(t, false)
	origPaths := []string{"internal/desk/metrics_optimization.go", "internal/desk/plan_preflight.go"}
	parts := []PlanPreflightPart{{Part: "R1", Paths: slices.Clone(origPaths)}}

	warnings := RunPlanPreflight(repo, parts, PlanPreflightOptions{})
	cands, combined := collectDepCandidates(warnings)

	for _, want := range []string{
		"internal/desk/api_metrics.go",
		"internal/desk/work_auto_accept.go",
		"web/openapi.json",
		"web/src/api/generated/",
	} {
		if !slices.Contains(cands, want) {
			t.Fatalf("Report #3 regression: missing expected candidate %q in %v\nmessages:\n%s", want, cands, combined)
		}
	}
	for _, token := range []string{"OptimizationMetricsResponse", "sharedCheckScenarioCode"} {
		if !strings.Contains(combined, token) {
			t.Fatalf("expected dependency explanation to mention %q, got:\n%s", token, combined)
		}
	}
	if !slices.Equal(parts[0].Paths, origPaths) {
		t.Fatalf("preflight must never auto-expand paths: got %v, want %v", parts[0].Paths, origPaths)
	}
}

func TestRunPlanPreflightReport8OpenAPIRequiredFieldsAndFixtures(t *testing.T) {
	repo := setupDepsPreflightFixtureRepo(t, false)

	// 1. Report #8 exact scenario: regenerating web/openapi.json + web/src/api/generated/
	// picks up un-synced required fields return_codes and stage_latencies from day_summary.go.
	wDrift := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/openapi.json", "web/src/api/generated/"}},
	}, PlanPreflightOptions{})
	driftCands, driftMsg := collectDepCandidates(wDrift)
	for _, want := range []string{
		"internal/desk/day_summary.go",
		"web/test/app-stream-regression.test.tsx",
		"web/test/coordinator.test.tsx",
	} {
		if !slices.Contains(driftCands, want) {
			t.Fatalf("Report #8 drift: missing %q in %v\nmessages:\n%s", want, driftCands, driftMsg)
		}
	}
	if !strings.Contains(driftMsg, "return_codes") || !strings.Contains(driftMsg, "stage_latencies") {
		t.Fatalf("Report #8 drift explanation must list un-synced required fields, got:\n%s", driftMsg)
	}
	if slices.Contains(driftCands, "web/test/unrelated.test.tsx") {
		t.Fatalf("unrelated web test must not be flagged: %v", driftCands)
	}

	// 2. Direct Go DTO edit without API handler, OpenAPI/Orval, Go test, or web fixtures.
	wGo := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/desk/day_summary.go"}},
	}, PlanPreflightOptions{})
	goCands, goMsg := collectDepCandidates(wGo)
	for _, want := range []string{
		"internal/desk/api_zones.go",
		"internal/desk/zones_test.go",
		"web/openapi.json",
		"web/src/api/generated/",
		"web/test/app-stream-regression.test.tsx",
		"web/test/coordinator.test.tsx",
	} {
		if !slices.Contains(goCands, want) {
			t.Fatalf("Report #8 Go edit: missing %q in %v\nmessages:\n%s", want, goCands, goMsg)
		}
	}

	// 3. OpenAPI <-> Orval symmetry when only one side is declared.
	wSpecOnly, _ := collectDepCandidates(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/openapi.json"}},
	}, PlanPreflightOptions{}))
	if !slices.Contains(wSpecOnly, "web/src/api/generated/") {
		t.Fatalf("editing web/openapi.json without Orval dir must suggest web/src/api/generated/, got %v", wSpecOnly)
	}
	wOrvalOnly, _ := collectDepCandidates(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/src/api/generated/"}},
	}, PlanPreflightOptions{}))
	if !slices.Contains(wOrvalOnly, "web/openapi.json") {
		t.Fatalf("editing web/src/api/generated/ without spec must suggest web/openapi.json, got %v", wOrvalOnly)
	}
}

func TestRunPlanPreflightDepsNegativeNoSpuriousWarnings(t *testing.T) {
	syncedRepo := setupDepsPreflightFixtureRepo(t, true)

	cases := []struct {
		name  string
		paths []string
	}{
		{
			name: "all_exact_dependents_covered",
			paths: []string{
				"internal/desk/day_summary.go",
				"internal/desk/api_zones.go",
				"internal/desk/zones_test.go",
				"web/openapi.json",
				"web/src/api/generated/",
				"web/test/app-stream-regression.test.tsx",
				"web/test/coordinator.test.tsx",
			},
		},
		{
			name:  "enclosing_directories_cover_all_dependents",
			paths: []string{"internal/desk/", "web/"},
		},
		{
			name:  "internal_unreferenced_helper",
			paths: []string{"internal/desk/internal_helper.go"},
		},
		{
			name:  "leaf_doc_and_test_files",
			paths: []string{"docs/notes.md", "web/test/unrelated.test.tsx"},
		},
		{
			name:  "synced_openapi_and_orval_without_drift",
			paths: []string{"web/openapi.json", "web/src/api/generated/"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warnings := RunPlanPreflight(syncedRepo, []PlanPreflightPart{{Part: "R1", Paths: tc.paths}}, PlanPreflightOptions{})
			cands, msg := collectDepCandidates(warnings)
			if len(cands) != 0 {
				t.Fatalf("expected 0 dependency warnings for %s, got candidates %v:\n%s", tc.name, cands, msg)
			}
		})
	}
}

func TestRunPlanPreflightSharedDirectoryReservation(t *testing.T) {
	repo := setupPreflightRepo(t)
	writeTestFiles(t, repo, map[string]string{"tests/a.go": "package tests\n", "tests/b.go": "package tests\n"})

	filter := func(ws []PlanPreflightWarning) []PlanPreflightWarning {
		var out []PlanPreflightWarning
		for _, w := range ws {
			if w.Code == "shared_directory_reservation" {
				out = append(out, w)
			}
		}
		return out
	}

	// 1. Both parts reserve the same directory -> warning for each part.
	w1 := filter(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"tests/"}},
		{Part: "R2", Paths: []string{"tests/"}},
	}, PlanPreflightOptions{}))
	if len(w1) != 2 || !slices.Equal(w1[0].Overlaps, []string{"R2"}) || !slices.Equal(w1[1].Overlaps, []string{"R1"}) {
		t.Fatalf("both dirs: got %+v", w1)
	}

	// 2. Directory reservation vs concrete file (including dir without trailing slash present in repo).
	raw2 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R2", Paths: []string{"tests"}},
		{Part: "R3", Paths: []string{"tests/b.go"}},
	}, PlanPreflightOptions{})
	w2 := filter(raw2)
	if len(w2) != 1 || w2[0].Part != "R2" || w2[0].Path != "tests" || !slices.Equal(w2[0].Overlaps, []string{"R3"}) {
		t.Fatalf("dir vs file: got %+v", w2)
	}
	if !slices.ContainsFunc(raw2, func(w PlanPreflightWarning) bool {
		return w.Code == "directory_missing_trailing_slash" && w.Part == "R2" && w.Path == "tests" && slices.Contains(w.Candidates, "tests/")
	}) {
		t.Fatalf("expected directory_missing_trailing_slash for bare existing dir: %+v", raw2)
	}
	if slices.ContainsFunc(w1, func(w PlanPreflightWarning) bool { return w.Code == "directory_missing_trailing_slash" }) {
		t.Fatalf("trailing slash dir must not emit directory_missing_trailing_slash: %+v", w1)
	}

	// 3. Disjoint concrete files in same directory -> no shared_directory_reservation warning.
	w3 := filter(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R2", Paths: []string{"tests/a.go"}},
		{Part: "R3", Paths: []string{"tests/b.go"}},
	}, PlanPreflightOptions{}))
	if len(w3) != 0 {
		t.Fatalf("disjoint files must not warn, got %+v", w3)
	}
}

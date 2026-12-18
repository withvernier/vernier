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
	if elapsed > 200*time.Millisecond {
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

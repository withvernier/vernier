package openspec

import (
	"slices"
	"strings"
	"testing"
)

func setupGranularityPreflightRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"openspec/architecture.yaml": `system:
  id: demo
  name: Demo
people:
  - id: dev
    name: Dev
external:
  - id: git
    name: Git
containers:
  - id: server
    name: Server
  - id: mailbox
    name: Mailbox
components:
  - id: desk
    name: Desk
    container: server
    code: [internal/desk]
    capabilities: [core]
  - id: security
    name: Security
    container: server
    code: [internal/security]
    capabilities: [core]
  - id: ui-api
    name: UI API
    container: mailbox
    code: [web/src/api]
    capabilities: [core]
  - id: ui-desk
    name: UI Desk
    container: mailbox
    code: [web/src/features/desk]
    capabilities: [core]
  - id: ui-hq
    name: UI HQ
    container: mailbox
    code: [web/src/features/coordinator]
    capabilities: [core]
relations:
  - from: ui-api
    to: desk
    label: calls
  - from: ui-desk
    to: ui-api
    label: reads
  - from: ui-hq
    to: ui-api
    label: reads
traces:
  - component: desk
    file: internal/desk/a.go
    symbol: A
    test: internal/desk/a_test.go
`,
		"internal/desk/a.go":                    "package desk\n",
		"internal/desk/b.go":                    "package desk\n",
		"internal/desk/c.go":                    "package desk\n",
		"internal/desk/d.go":                    "package desk\n",
		"internal/desk/a_test.go":               "package desk\n",
		"internal/desk/b_test.go":               "package desk\n",
		"internal/desk/c_test.go":               "package desk\n",
		"internal/desk/d_test.go":               "package desk\n",
		"internal/security/audit.go":            "package security\n",
		"web/src/api/client.ts":                 "export const x = 1;\n",
		"web/src/features/desk/panel.tsx":       "export const Panel = () => null;\n",
		"web/src/features/coordinator/chat.tsx": "export const Chat = () => null;\n",
		"web/src/locales/ru.json":               "{}\n",
		"docs/guide.md":                         "# Guide\n",
	})
	return dir
}

func filterGranularityWarnings(warnings []PlanPreflightWarning) []PlanPreflightWarning {
	var out []PlanPreflightWarning
	for _, w := range warnings {
		if w.Code == OversizedPlanPartCode || w.Code == MixedPartConcernsCode {
			out = append(out, w)
		}
	}
	return out
}

func TestRunPlanPreflightGranularityAtomicPartHasNoWarnings(t *testing.T) {
	repo := setupGranularityPreflightRepo(t)
	warnings := RunPlanPreflight(repo, []PlanPreflightPart{
		{
			Part: "R1",
			Paths: []string{
				"internal/desk/a.go",
				"internal/desk/b.go",
				"internal/desk/c.go",
				"internal/desk/d.go",
				"internal/desk/a_test.go",
				"internal/desk/b_test.go",
				"internal/desk/c_test.go",
				"internal/desk/d_test.go",
			},
		},
	}, PlanPreflightOptions{})
	if got := filterGranularityWarnings(warnings); len(got) != 0 {
		t.Fatalf("atomic 4 prod + 4 test part must emit 0 granularity warnings, got %+v", got)
	}
}

func TestRunPlanPreflightGranularityOversizedPart(t *testing.T) {
	repo := setupGranularityPreflightRepo(t)

	// 1. >= 8 unique prod paths -> oversized_plan_part with FileCount == 8.
	prod8 := []string{
		"internal/desk/f1.go", "internal/desk/f2.go", "internal/desk/f3.go", "internal/desk/f4.go",
		"internal/desk/f5.go", "internal/desk/f6.go", "internal/desk/f7.go", "internal/desk/f8.go",
	}
	wProd := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: prod8},
	}, PlanPreflightOptions{}))
	if len(wProd) != 1 || wProd[0].Code != OversizedPlanPartCode || wProd[0].Part != "R1" ||
		wProd[0].Path != prod8[0] || wProd[0].FileCount != DefaultMaxProdPathsPerPart {
		t.Fatalf("expected oversized_plan_part with FileCount=%d, got %+v", DefaultMaxProdPathsPerPart, wProd)
	}
	if !strings.Contains(wProd[0].Suggestion, "-depends R1") {
		t.Fatalf("expected split suggestion with -depends R1, got %q", wProd[0].Suggestion)
	}

	// 2. < 8 prod paths but >= 15 unique total paths -> oversized_plan_part with FileCount == prodCount.
	total15 := []string{
		"internal/desk/p1.go", "internal/desk/p2.go", "internal/desk/p3.go",
		"internal/desk/t1_test.go", "internal/desk/t2_test.go", "internal/desk/t3_test.go",
		"internal/desk/t4_test.go", "internal/desk/t5_test.go", "internal/desk/t6_test.go",
		"internal/desk/t7_test.go", "internal/desk/t8_test.go", "internal/desk/t9_test.go",
		"internal/desk/t10_test.go", "internal/desk/t11_test.go", "internal/desk/t12_test.go",
	}
	wTotal := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R2", Paths: total15},
	}, PlanPreflightOptions{}))
	if len(wTotal) != 1 || wTotal[0].Code != OversizedPlanPartCode || wTotal[0].FileCount != 3 {
		t.Fatalf("expected oversized_plan_part with FileCount=3 for 3 prod + 12 test, got %+v", wTotal)
	}

	// 3. 15 test-only paths (prodCount == 0) -> FileCount falls back to totalCount (15).
	testsOnly15 := make([]string, 0, DefaultMaxTotalPathsPerPart)
	for i := range DefaultMaxTotalPathsPerPart {
		testsOnly15 = append(testsOnly15, "internal/desk/only_"+string(rune('a'+i))+"_test.go")
	}
	wTestsOnly := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R3", Paths: testsOnly15},
	}, PlanPreflightOptions{}))
	if len(wTestsOnly) != 1 || wTestsOnly[0].Code != OversizedPlanPartCode || wTestsOnly[0].FileCount != DefaultMaxTotalPathsPerPart {
		t.Fatalf("expected oversized_plan_part with FileCount=%d for test-only part, got %+v", DefaultMaxTotalPathsPerPart, wTestsOnly)
	}
}

func TestRunPlanPreflightGranularityMixedContainersAndSplit(t *testing.T) {
	repo := setupGranularityPreflightRepo(t)
	mixed := []string{
		"internal/desk/a.go",
		"internal/desk/b.go",
		"web/src/api/client.ts",
	}
	got := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: mixed},
	}, PlanPreflightOptions{}))
	if len(got) != 1 || got[0].Code != MixedPartConcernsCode {
		t.Fatalf("expected mixed_part_concerns for 2 containers, got %+v", got)
	}
	wantCands := []string{"container:mailbox (1)", "container:server (2)"}
	if !slices.Equal(got[0].Candidates, wantCands) {
		t.Fatalf("candidates = %v, want %v", got[0].Candidates, wantCands)
	}

	// Splitting the same files into R1 (server) + R2 (mailbox) emits 0 granularity warnings.
	split := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/desk/a.go", "internal/desk/b.go"}},
		{Part: "R2", Paths: []string{"web/src/api/client.ts"}},
	}, PlanPreflightOptions{}))
	if len(split) != 0 {
		t.Fatalf("splitting by container must emit 0 granularity warnings, got %+v", split)
	}
}

func TestRunPlanPreflightGranularityMixedComponents(t *testing.T) {
	repo := setupGranularityPreflightRepo(t)
	got := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{
			Part: "R1",
			Paths: []string{
				"web/src/api/client.ts",
				"web/src/features/desk/panel.tsx",
				"web/src/features/coordinator/chat.tsx",
			},
		},
	}, PlanPreflightOptions{}))
	if len(got) != 1 || got[0].Code != MixedPartConcernsCode {
		t.Fatalf("expected mixed_part_concerns for 3 components, got %+v", got)
	}
	wantCands := []string{"component:ui-api (1)", "component:ui-desk (1)", "component:ui-hq (1)"}
	if !slices.Equal(got[0].Candidates, wantCands) {
		t.Fatalf("candidates = %v, want %v", got[0].Candidates, wantCands)
	}
}

func TestRunPlanPreflightGranularityMixedRiskLayersAndSplit(t *testing.T) {
	repo := setupGranularityPreflightRepo(t)

	// 1. security/schema + i18n/docs within a single part -> mixed_part_concerns.
	cases := []struct {
		name  string
		paths []string
		want  []string
	}{
		{
			name:  "security_and_docs",
			paths: []string{"internal/security/audit.go", "docs/guide.md"},
			want:  []string{"i18n/docs (1)", "security/schema (1)"},
		},
		{
			name:  "auth_and_locales",
			paths: []string{"internal/desk/auth/login.go", "web/src/locales/ru.json"},
			want:  []string{"i18n/docs (1)", "security/schema (1)"},
		},
		{
			name:  "migration_and_readme",
			paths: []string{"internal/desk/sql/migrations/001_init.sql", "README.md"},
			want:  []string{"i18n/docs (1)", "security/schema (1)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
				{Part: "R1", Paths: tc.paths},
			}, PlanPreflightOptions{}))
			if len(got) != 1 || got[0].Code != MixedPartConcernsCode {
				t.Fatalf("expected mixed_part_concerns for %s, got %+v", tc.name, got)
			}
			if !slices.Equal(got[0].Candidates, tc.want) {
				t.Fatalf("candidates = %v, want %v", got[0].Candidates, tc.want)
			}
		})
	}

	// 2. Single doc file under docs/security/ must NOT trigger mixed_part_concerns by itself.
	docOnly := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"docs/security/threat-model.md"}},
	}, PlanPreflightOptions{}))
	if len(docOnly) != 0 {
		t.Fatalf("single docs/security file must not trigger mixed_part_concerns, got %+v", docOnly)
	}

	// 3. Splitting security/schema into R1 and i18n/docs into R2 emits 0 granularity warnings.
	split := filterGranularityWarnings(RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/security/audit.go"}},
		{Part: "R2", Paths: []string{"docs/guide.md", "web/src/locales/ru.json"}},
	}, PlanPreflightOptions{}))
	if len(split) != 0 {
		t.Fatalf("splitting security and i18n/docs into R1 + R2 must emit 0 granularity warnings, got %+v", split)
	}
}

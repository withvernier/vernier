package openspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPlanPreflightExtReverseWebTests(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"web/src/app/desk-commands.tsx": `export function DeskCommands() { return null; }`,
		"web/src/features/desk/index.ts": `export const deskFeature = true;`,
		"web/src/app/desk-commands.test.tsx": `import { DeskCommands } from "./desk-commands";
export const ok = DeskCommands;`,
		"web/test/desk-commands-topbar.test.tsx": `import {
  DeskCommands,
} from "@/app/desk-commands";
export const topbar = DeskCommands;`,
		"web/test/desk-commands-rel.test.ts": `import { DeskCommands } from "../src/app/desk-commands";
export const rel = DeskCommands;`,
		"web/test/desk-barrel.test.ts": `import { deskFeature } from "@/features/desk";
export const b = deskFeature;`,
		"web/test/unrelated.test.tsx": `import { other } from "@/app/other-commands";
export const u = other;`,
	})

	// 1. Editing web/src/app/desk-commands.tsx flags all 3 importing tests, not unrelated or barrel test.
	w := RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/src/app/desk-commands.tsx"}},
	}, PlanPreflightOptions{})
	cands, msg := collectDepCandidates(w)
	for _, want := range []string{
		"web/src/app/desk-commands.test.tsx",
		"web/test/desk-commands-rel.test.ts",
		"web/test/desk-commands-topbar.test.tsx",
	} {
		if !slices.Contains(cands, want) {
			t.Fatalf("missing reverse web test %q in %v\nmessages:\n%s", want, cands, msg)
		}
	}
	for _, unwanted := range []string{"web/test/unrelated.test.tsx", "web/test/desk-barrel.test.ts"} {
		if slices.Contains(cands, unwanted) {
			t.Fatalf("unexpected reverse web test %q in %v", unwanted, cands)
		}
	}

	// 2. Barrel index.ts matches "@/features/desk".
	wBarrel := RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"web/src/features/desk/index.ts"}},
	}, PlanPreflightOptions{})
	barrelCands, _ := collectDepCandidates(wBarrel)
	if !slices.Equal(barrelCands, []string{"web/test/desk-barrel.test.ts"}) {
		t.Fatalf("expected barrel reverse web test only, got %v", barrelCands)
	}

	// 3. Zero warnings when tests are already covered (exact or enclosing dirs).
	coveredCases := [][]string{
		{
			"web/src/app/desk-commands.tsx",
			"web/src/app/desk-commands.test.tsx",
			"web/test/desk-commands-rel.test.ts",
			"web/test/desk-commands-topbar.test.tsx",
		},
		{
			"web/src/app/desk-commands.tsx",
			"web/src/app/",
			"web/test/",
		},
	}
	for i, paths := range coveredCases {
		got, gotMsg := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{{Part: "R1", Paths: paths}}, PlanPreflightOptions{}))
		if len(got) != 0 {
			t.Fatalf("case %d: expected 0 warnings when web tests are covered, got %v\n%s", i, got, gotMsg)
		}
	}
}

func TestPlanPreflightExtArchADRAndGenPages(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"scripts/gen_pages_test.go": "package main\n",
		"internal/viking/client.go": "package viking\n",
		"internal/desk/work.go":     "package desk\n",
		"openspec/architecture.yaml": `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: git, name: Git}]
containers: [{id: srv, name: Server}]
components:
  - id: viking
    name: Viking
    container: srv
    code: [internal/viking]
    capabilities: [context-sources]
  - id: desk
    name: Desk
    container: srv
    code: [internal/desk]
    capabilities: [work-review]
relations:
  - {from: desk, to: viking, label: search}
traces:
  - {component: desk, file: internal/desk/work.go, symbol: Work, test: internal/desk/work_test.go}
`,
		"docs/adr/ADR-0010-viking-search.md": `---
status: accepted
affects_c4: [desk, viking]
---
# ADR-0010
`,
		"docs/adr/ADR-0011-unrelated.md": `---
status: accepted
affects_c4: [desk]
---
# ADR-0011
`,
		"openspec/specs/context-sources/spec.md": "# context-sources\nUses `internal/viking` for retrieval.\n",
		"openspec/specs/work-review/spec.md":     "# work-review\nUses `internal/desk` for workflow.\n",
	}
	// Add 7 ADRs referencing "desk" so desk exceeds maxArchRefADRFanout and does not flood.
	for i := 1; i <= 7; i++ {
		files[fmt.Sprintf("docs/adr/ADR-000%d-desk-core.md", i)] = "---\nstatus: accepted\naffects_c4: [desk]\n---\n# Core\n"
	}
	writeTestFiles(t, dir, files)

	// 1. Editing docs/adr/ADR-*.md flags scripts/gen_pages_test.go.
	wADR, _ := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"docs/adr/ADR-0010-viking-search.md"}},
	}, PlanPreflightOptions{}))
	if !slices.Equal(wADR, []string{"scripts/gen_pages_test.go"}) {
		t.Fatalf("expected scripts/gen_pages_test.go for ADR edit, got %v", wADR)
	}

	// 2. Removing/editing component dir + openspec/architecture.yaml flags gen_pages_test.go, matching ADR, and matching spec.
	wArch, archMsg := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"openspec/architecture.yaml", "internal/viking/"}},
	}, PlanPreflightOptions{}))
	for _, want := range []string{
		"scripts/gen_pages_test.go",
		"docs/adr/ADR-0010-viking-search.md",
		"openspec/specs/context-sources/spec.md",
	} {
		if !slices.Contains(wArch, want) {
			t.Fatalf("missing %q in %v\nmessages:\n%s", want, wArch, archMsg)
		}
	}
	for _, unwanted := range []string{"docs/adr/ADR-0011-unrelated.md", "openspec/specs/work-review/spec.md"} {
		if slices.Contains(wArch, unwanted) {
			t.Fatalf("unexpected cross-ref %q in %v", unwanted, wArch)
		}
	}

	// 3. High-fanout component (desk in >6 ADRs) does not spam ADRs, only warns gen_pages_test.go and desk spec.
	wDesk, _ := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"openspec/architecture.yaml", "internal/desk/work.go"}},
	}, PlanPreflightOptions{}))
	if !slices.Contains(wDesk, "scripts/gen_pages_test.go") {
		t.Fatalf("expected scripts/gen_pages_test.go for architecture.yaml edit, got %v", wDesk)
	}
	for _, c := range wDesk {
		if strings.HasPrefix(c, "docs/adr/") {
			t.Fatalf("high-fanout desk component must not flood ADRs, got %v", wDesk)
		}
	}

	// 4. Zero warnings when scripts/gen_pages_test.go, ADR, and spec are covered.
	wCovered, coveredMsg := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{
			"openspec/architecture.yaml",
			"internal/viking/",
			"scripts/gen_pages_test.go",
			"docs/adr/ADR-0010-viking-search.md",
			"openspec/specs/context-sources/spec.md",
		}},
	}, PlanPreflightOptions{}))
	if len(wCovered) != 0 {
		t.Fatalf("expected 0 warnings when arch/ADR/spec/gen_pages_test are covered, got %v\n%s", wCovered, coveredMsg)
	}
}

func TestPlanPreflightExtGoPackageDirMigration(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module vernier\n\ngo 1.26\n",
		"internal/viking/client.go": `package viking
func Search() {}
`,
		"internal/viking/sub/sub.go": `package sub
func Helper() {}
`,
		"internal/vikingutil/util.go": `package vikingutil
func Util() {}
`,
		"experiments/project-retrieval/viking.go": `package main
import "vernier/internal/viking"
func main() { viking.Search() }
`,
		"internal/desk/search.go": `package desk
import "vernier/internal/viking/sub"
func Run() { sub.Helper() }
`,
		"internal/other/keep.go": `package other
import "vernier/internal/vikingutil"
func Keep() { vikingutil.Util() }
`,
		"mk/test.mk": "T1_PACKAGES := ./internal/desk ./internal/viking ./internal/rag\n",
		"mk/other.mk": "OTHER := ./internal/vikingutil\n",
		"Makefile":   "test:\n\tgo test ./internal/viking/...\n",
	})

	// 1. Declaring internal/viking/ catches experiments/, internal/desk/, mk/test.mk, and Makefile — not vikingutil.
	w, msg := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/viking/"}},
	}, PlanPreflightOptions{}))
	for _, want := range []string{
		"experiments/project-retrieval/viking.go",
		"internal/desk/search.go",
		"mk/test.mk",
		"Makefile",
	} {
		if !slices.Contains(w, want) {
			t.Fatalf("missing Go package dependent %q in %v\nmessages:\n%s", want, w, msg)
		}
	}
	for _, unwanted := range []string{
		"internal/other/keep.go",
		"mk/other.mk",
		"internal/viking/client.go",
		"internal/viking/sub/sub.go",
	} {
		if slices.Contains(w, unwanted) {
			t.Fatalf("unexpected Go package dependent %q in %v", unwanted, w)
		}
	}

	// 2. Zero warnings when all dependents are covered via exact paths or directories.
	wCovered, coveredMsg := collectDepCandidates(RunPlanPreflight(dir, []PlanPreflightPart{
		{Part: "R1", Paths: []string{
			"internal/viking/",
			"experiments/project-retrieval/",
			"internal/desk/search.go",
			"mk/test.mk",
			"Makefile",
		}},
	}, PlanPreflightOptions{}))
	if len(wCovered) != 0 {
		t.Fatalf("expected 0 warnings when Go package dependents are covered, got %v\n%s", wCovered, coveredMsg)
	}
}

func TestGoModulePathPreflightAndReflexion(t *testing.T) {
	for raw, want := range map[string]string{
		"\uFEFFmodule\t\"example.test/project\" // note\r\n": "example.test/project",
		"// module ignored\nmodule example.test/real\n":      "example.test/real",
		"module \"unterminated\n":                            "",
		"require example.test/dep v1.2.3\n":                  "",
	} {
		ctx := &depAnalysisCtx{fileBytes: map[string][]byte{"go.mod": []byte(raw)}}
		if got := readGoModulePath(ctx); got != want {
			t.Errorf("preflight %q: got %q, want %q", raw, got, want)
		}
		got, err := readGoModuleFS(fstest.MapFS{"go.mod": {Data: []byte(raw)}})
		if err != nil || got != want {
			t.Errorf("reflexion %q: got %q, %v, want %q", raw, got, err, want)
		}
	}
}

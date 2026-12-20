package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func materialsFixture(t *testing.T) Library {
	t.Helper()
	files := map[string]string{
		manifest: `system: {id: exporter, name: Exporter}
people: [{id: user, name: User}]
external: [{id: fs, name: Storage}]
containers: [{id: app, name: App}]
components:
  - id: csv-export
    name: Экспорт CSV
    container: app
    code: [internal/csv]
    capabilities: [csv-export]
  - id: excel-export
    name: Экспорт Excel
    container: app
    code: [internal/excel]
    capabilities: [excel-export]
relations:
  - {from: user, to: app, label: Запрашивает отчёт}
  - {from: csv-export, to: fs, label: Пишет CSV}
  - {from: excel-export, to: fs, label: Пишет XLSX}
traces:
  - {component: csv-export, file: internal/csv/writer.go, symbol: WriteCSV, test: internal/csv/writer_test.go#TestWriteCSV}
  - {component: csv-export, file: internal/csv/format.go, symbol: FormatRow, test: internal/csv/format_test.go#TestFormatRow}
  - {component: excel-export, file: internal/excel/sheet.go, symbol: BuildSheet, test: internal/excel/sheet_test.go#TestBuildSheet}
  - {component: excel-export, file: internal/excel/style.go, symbol: ApplyStyle, test: internal/excel/style_test.go#TestApplyStyle}
`,
		"openspec/specs/csv-export/spec.md": `# csv-export
## Requirements
### Requirement: Формат CSV
Экспорт SHALL формировать корректный CSV.
#### Scenario: Разделитель
- **WHEN** выгружается таблица
- **THEN** используется точка с запятой
- Test: ` + "`internal/csv/writer_test.go#TestWriteCSV`" + `
- Test: ` + "`internal/csv/extra_test.go#TestCSVDelimiter`" + `
`,
		"openspec/specs/excel-export/spec.md": `# excel-export
## Requirements
### Requirement: Лист Excel
Экспорт SHALL формировать лист XLSX.
#### Scenario: Форматирование чисел
- **WHEN** выгружаются суммы
- **THEN** сохраняются два знака после запятой
- Test: ` + "`internal/excel/sheet_test.go#TestBuildSheet`" + `
- Test: ` + "`internal/excel/numbers_test.go#TestExcelDecimals`" + `
`,
		"docs/adr/ADR-0001-csv-delimiter.md": `---
status: accepted
affects_c4: [csv-export]
capabilities: [csv-export]
---
# ADR-0001: Разделитель CSV
`,
		"docs/adr/ADR-0002-excel-engine.md": `---
status: accepted
affects_c4: [excel-export]
capabilities: [excel-export]
---
# ADR-0002: Библиотека XLSX
`,
	}
	lib, err := ReadLibrary(files)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func TestSelectMaterialsStagesAndIsolation(t *testing.T) {
	lib := materialsFixture(t)
	const ver = "git:0123456789ab"

	t.Run("planning returns specs and ADRs for focused paths only", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      NormalizeStage("plan"),
			Paths:      []string{"internal/excel/"},
			PartScoped: true,
			Version:    ver,
		})
		if sel.Stage != StagePlanning || sel.Version != ver || len(sel.Items) != 2 || sel.Omitted != 0 {
			t.Fatalf("unexpected planning selection: %+v", sel)
		}
		if sel.Items[0].Kind != "spec" || sel.Items[0].ID != "excel-export" || sel.Items[0].Open != "spec show excel-export" {
			t.Fatalf("unexpected spec hint: %+v", sel.Items[0])
		}
		if sel.Items[1].Kind != "adr" || sel.Items[1].ID != "ADR-0002" || sel.Items[1].Open != "adr show ADR-0002" {
			t.Fatalf("unexpected adr hint: %+v", sel.Items[1])
		}
		for _, item := range sel.Items {
			if item.Reason == "" || item.Version != ver || item.Open == "" {
				t.Fatalf("missing provenance on %+v", item)
			}
			if strings.Contains(item.ID+item.Path+item.Reason, "csv") || strings.Contains(item.ID, "ADR-0001") {
				t.Fatalf("unrelated csv material leaked: %+v", item)
			}
		}
	})

	t.Run("implementation returns C4 components and symbols with direct file first", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:        NormalizeStage("implement"),
			Paths:        []string{"internal/excel/style.go"},
			Capabilities: []string{"csv-export", "excel-export"}, // must not leak csv-export!
			PartScoped:   true,
			Version:      ver,
		})
		if sel.Stage != StageImplementation || len(sel.Items) != 3 {
			t.Fatalf("unexpected implementation selection: %+v", sel)
		}
		if sel.Items[0].Kind != "component" || sel.Items[0].ID != "excel-export" || sel.Items[0].Open != "arch trace excel-export" || len(sel.Items[0].Relations) == 0 {
			t.Fatalf("unexpected component hint: %+v", sel.Items[0])
		}
		// Direct file match style.go must rank before sibling sheet.go.
		if sel.Items[1].Kind != "symbol" || sel.Items[1].Symbol != "ApplyStyle" || sel.Items[1].Open != "internal/excel/style.go" {
			t.Fatalf("expected direct file trace first, got %+v", sel.Items[1])
		}
		if sel.Items[2].Kind != "symbol" || sel.Items[2].Symbol != "BuildSheet" {
			t.Fatalf("expected second trace BuildSheet, got %+v", sel.Items[2])
		}
		for _, item := range sel.Items {
			if item.Reason == "" || item.Version != ver || item.Open == "" {
				t.Fatalf("missing provenance on %+v", item)
			}
			if item.Component == "csv-export" || strings.Contains(item.Path, "csv") {
				t.Fatalf("unrelated csv component/symbol leaked: %+v", item)
			}
		}
	})

	t.Run("review returns deduplicated test references marked unverified", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:        StageReview,
			Paths:        []string{"internal/excel/"},
			Capabilities: []string{"csv-export", "excel-export"},
			PartScoped:   true,
			Version:      ver,
		})
		if sel.Stage != StageReview || len(sel.Items) != 3 {
			t.Fatalf("expected 3 unique excel test refs (2 traces + 1 extra scenario test), got %+v", sel)
		}
		gotIDs := make([]string, 0, len(sel.Items))
		for _, item := range sel.Items {
			gotIDs = append(gotIDs, item.ID)
			if item.Kind != "test" {
				t.Fatalf("expected test kind, got %+v", item)
			}
			if item.Verified == nil || *item.Verified {
				t.Fatalf("test reference MUST be verified=false: %+v", item)
			}
			if !strings.Contains(item.Note, "не подтверждает") {
				t.Fatalf("missing unverified note: %+v", item)
			}
			if item.Reason == "" || item.Version != ver || item.Open == "" {
				t.Fatalf("missing provenance on %+v", item)
			}
			if strings.Contains(item.ID, "csv") {
				t.Fatalf("unrelated csv test leaked: %+v", item)
			}
		}
		for _, want := range []string{
			"internal/excel/sheet_test.go#TestBuildSheet",
			"internal/excel/style_test.go#TestApplyStyle",
			"internal/excel/numbers_test.go#TestExcelDecimals",
		} {
			if !slices.Contains(gotIDs, want) {
				t.Fatalf("missing %s in %v", want, gotIDs)
			}
		}
	})

	t.Run("unknown path in scoped part does not leak other components", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      StageImplementation,
			Paths:      []string{"docs/notes.md"},
			PartScoped: true,
			Version:    ver,
		})
		if len(sel.Items) != 0 {
			t.Fatalf("expected empty items for unmatched path, got %+v", sel.Items)
		}
	})
}

func TestSelectMaterialsBudgetBalancing(t *testing.T) {
	lib := materialsFixture(t)
	// Add several extra specs and ADRs to verify balanced budget under Limit=4.
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		lib.Specs = append(lib.Specs, SpecDocument{Spec: Spec{Name: name, Path: "openspec/specs/" + name + "/spec.md"}})
	}
	for _, id := range []string{"ADR-0003", "ADR-0004", "ADR-0005"} {
		lib.ADRs = append(lib.ADRs, DecisionDocument{ADR: ADR{ID: id, Title: id, Path: "docs/adr/" + id + "-x.md", Status: "accepted"}})
	}
	sel := lib.SelectMaterials(MaterialQuery{
		Stage:   StagePlanning,
		Version: "git:abc",
		Limit:   4,
	})
	if len(sel.Items) != 4 || sel.Total != 11 || sel.Omitted != 7 {
		t.Fatalf("unexpected budget result: len=%d total=%d omitted=%d", len(sel.Items), sel.Total, sel.Omitted)
	}
	specs, adrs := 0, 0
	for _, item := range sel.Items {
		switch item.Kind {
		case "spec":
			specs++
		case "adr":
			adrs++
		}
	}
	if specs == 0 || adrs == 0 {
		t.Fatalf("expected both specs and ADRs under tight budget, got specs=%d adrs=%d", specs, adrs)
	}
}

func TestBundleScopeAndLibrary(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cmd/vrn-agent/context.go", "package main\nfunc buildContext() {}\n")
	write("cmd/vrn-agent/context_test.go", "package main\nimport \"testing\"\nfunc TestBuildContext(t *testing.T) {}\n")
	write("internal/openspec/select.go", "package openspec\nfunc Select() {}\n")
	write("internal/openspec/select_test.go", "package openspec\nimport \"testing\"\nfunc TestSelect(t *testing.T) {}\n")
	write(manifest, `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: repo, name: Repo}]
containers: [{id: cli, name: CLI}]
components:
  - id: agent
    name: Agent CLI
    container: cli
    code: [cmd/vrn-agent]
    capabilities: [agent-inbox, context-sources]
  - id: spec-catalog
    name: Spec Catalog
    container: cli
    code: [internal/openspec]
    capabilities: [agent-inbox, context-sources]
relations:
  - {from: dev, to: cli, label: Runs CLI}
  - {from: agent, to: spec-catalog, label: Reads catalog}
  - {from: agent, to: repo, label: Reads repository}
traces:
  - {component: agent, file: cmd/vrn-agent/context.go, symbol: buildContext, test: cmd/vrn-agent/context_test.go#TestBuildContext}
  - {component: spec-catalog, file: internal/openspec/select.go, symbol: Select, test: internal/openspec/select_test.go#TestSelect}
`)
	write("openspec/specs/agent-inbox/spec.md", "# agent-inbox\n## Requirements\n### Requirement: Контекст этапа\nКлиент SHALL подбирать материалы для этапа.\n#### Scenario: Планирование\n- **WHEN** агент запрашивает контекст\n- **THEN** возвращается набор материалов\n- Test: `cmd/vrn-agent/context_test.go#TestBuildContext`\n")
	write("openspec/specs/context-sources/spec.md", "# context-sources\n## Requirements\n### Requirement: Подбор источников\nБиблиотека SHALL возвращать релевантные источники.\n#### Scenario: Выбор источников\n- **WHEN** вызывается Select\n- **THEN** возвращаются связанные документы\n- Test: `internal/openspec/select_test.go#TestSelect`\n")
	write("docs/adr/ADR-0002-agent-inbox.md", "---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [agent-inbox]\n---\n# ADR-0002: Входящие агента\n")
	write("docs/adr/ADR-0004-context-sources.md", "---\nstatus: accepted\naffects_c4: [spec-catalog]\ncapabilities: [context-sources]\n---\n# ADR-0004: Источники контекста\n")
	write("docs/adr/ADR-0005-spec-governance.md", "---\nstatus: accepted\naffects_c4: [agent, spec-catalog]\ncapabilities: [agent-inbox, context-sources]\n---\n# ADR-0005: Версионированные контракты\n")
	write("openspec/changes/stage-aware-context-materials/proposal.md", "---\ntask: VRN-123\nadrs:\n  - ADR-0002\n  - ADR-0004\n  - ADR-0005\n---\n# Подбирать материалы под текущий этап\n")
	write("openspec/changes/stage-aware-context-materials/design.md", "# Design\nПодбор материалов строится по C4 и спецификациям.\n")
	write("openspec/changes/stage-aware-context-materials/tasks.md", "# Tasks\n- [x] Реализовать подбор материалов.\n")
	write("openspec/changes/stage-aware-context-materials/specs/agent-inbox/spec.md", "# agent-inbox\n## ADDED Requirements\n### Requirement: Этапные материалы\nКлиент SHALL фильтровать материалы по этапу.\n#### Scenario: Реализация\n- **WHEN** часть в работе\n- **THEN** возвращаются символы компонента\n")
	write("openspec/changes/stage-aware-context-materials/specs/context-sources/spec.md", "# context-sources\n## ADDED Requirements\n### Requirement: Фильтр источников\nБиблиотека SHALL изолировать материалы части.\n#### Scenario: Изоляция\n- **WHEN** заданы пути части\n- **THEN** лишние компоненты исключаются\n")

	b, err := Change(dir, "stage-aware-context-materials", "VRN-123")
	if err != nil {
		t.Fatal(err)
	}
	scope := b.Scope()
	if scope.Change != "stage-aware-context-materials" {
		t.Fatalf("unexpected change %+v", scope)
	}
	if !slices.Equal(scope.Capabilities, []string{"agent-inbox", "context-sources"}) {
		t.Fatalf("unexpected capabilities %v", scope.Capabilities)
	}
	if !slices.Equal(scope.ADRs, []string{"ADR-0002", "ADR-0004", "ADR-0005"}) {
		t.Fatalf("unexpected adrs %v", scope.ADRs)
	}
	lib, err := b.Library()
	if err != nil {
		t.Fatal(err)
	}
	planSel := lib.SelectMaterials(MaterialQuery{
		Stage:        StagePlanning,
		Capabilities: scope.Capabilities,
		ADRs:         scope.ADRs,
		Version:      "plan v1",
	})
	if len(planSel.Items) == 0 {
		t.Fatal("expected planning materials from bundle library")
	}
	implSel := lib.SelectMaterials(MaterialQuery{
		Stage:      StageImplementation,
		Paths:      []string{"cmd/vrn-agent/"},
		PartScoped: true,
		Version:    "plan v1",
	})
	if len(implSel.Components) != 1 || implSel.Components[0] != "agent" {
		t.Fatalf("expected only agent component, got %+v", implSel.Components)
	}
}

func TestSelectMaterialsSharedCapabilityIsolation(t *testing.T) {
	cat, err := Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	lib := Library{Architecture: cat.Architecture}
	for _, s := range cat.Specs {
		lib.Specs = append(lib.Specs, SpecDocument{Spec: s})
	}
	for _, a := range cat.ADRs {
		lib.ADRs = append(lib.ADRs, DecisionDocument{ADR: a})
	}

	// Whole-task planning with explicit bundle capabilities and ADRs includes context-sources and ADR-0005.
	plan := lib.SelectMaterials(MaterialQuery{
		Stage:        StagePlanning,
		Paths:        []string{"internal/openspec/", "cmd/vrn-agent/"},
		Capabilities: []string{"agent-inbox", "context-sources"},
		ADRs:         []string{"ADR-0002", "ADR-0004", "ADR-0005"},
		Version:      "git:repo",
		Limit:        8,
	})
	hasSpec, hasADR := false, false
	for _, item := range plan.Items {
		if item.Kind == "spec" && item.ID == "context-sources" {
			hasSpec = true
		}
		if item.Kind == "adr" && item.ID == "ADR-0005" {
			hasADR = true
		}
	}
	if !hasSpec || !hasADR {
		t.Fatalf("expected context-sources and ADR-0005 in whole-task planning, got %+v", plan.Items)
	}

	// Part-scoped review for internal/openspec/ must exclude internal/desk tests from shared spec-governance.
	rev := lib.SelectMaterials(MaterialQuery{
		Stage:      StageReview,
		Paths:      []string{"internal/openspec/"},
		PartScoped: true,
		Version:    "git:repo",
	})
	if len(rev.Items) == 0 {
		t.Fatal("expected test declarations for spec-catalog")
	}
	for _, item := range rev.Items {
		if strings.HasPrefix(item.Path, "internal/desk/") || strings.HasPrefix(item.Path, "cmd/vrn-agent/") {
			t.Fatalf("unrelated component test leaked into spec-catalog review: %+v", item)
		}
		if item.Verified == nil || *item.Verified {
			t.Fatalf("expected unverified test declaration: %+v", item)
		}
	}
}

func TestSelectMaterialsEmbeddedDeskUIMapsToMailUINotDesk(t *testing.T) {
	cat, err := Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	lib := Library{Architecture: cat.Architecture}
	for _, s := range cat.Specs {
		lib.Specs = append(lib.Specs, SpecDocument{Spec: s})
	}
	for _, a := range cat.ADRs {
		lib.ADRs = append(lib.ADRs, DecisionDocument{ADR: a})
	}

	uiPathCases := []struct {
		name      string
		paths     []string
		wantComps []string
	}{
		{name: "embedded ui dir only", paths: []string{"internal/desk/ui/"}, wantComps: []string{"ui-desk"}},
		{name: "embedded ui file", paths: []string{"internal/desk/ui/app.js"}, wantComps: []string{"ui-desk"}},
		{name: "web src and embedded ui dir", paths: []string{"web/src/components/App.tsx", "internal/desk/ui/"}, wantComps: []string{"ui-kit", "ui-desk"}},
		{name: "web dir and embedded ui dir", paths: []string{"web/", "internal/desk/ui/"}, wantComps: []string{"ui-kit", "ui-api", "ui-hq", "ui-desk"}},
	}

	for _, tc := range uiPathCases {
		t.Run("implementation "+tc.name, func(t *testing.T) {
			sel := lib.SelectMaterials(MaterialQuery{
				Stage:      StageImplementation,
				Paths:      tc.paths,
				PartScoped: true,
				Version:    "git:repo",
			})
			if !slices.Equal(sel.Components, tc.wantComps) {
				t.Fatalf("expected %v components, got %v", tc.wantComps, sel.Components)
			}
			for _, item := range sel.Items {
				if item.Component == "desk" || item.ID == "desk" {
					t.Fatalf("server desk material leaked into UI context: %+v", item)
				}
				if item.Kind == "symbol" && strings.HasPrefix(item.Path, "internal/desk/") {
					t.Fatalf("Go desk symbol leaked into UI context: %+v", item)
				}
			}
		})
	}

	t.Run("review for UI paths excludes Go desk tests", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      StageReview,
			Paths:      []string{"web/src/app.tsx", "internal/desk/ui/"},
			PartScoped: true,
			Version:    "git:repo",
		})
		if !slices.Equal(sel.Components, []string{"ui-desk"}) {
			t.Fatalf("expected only [ui-desk], got %v", sel.Components)
		}
		for _, item := range sel.Items {
			if item.Component == "desk" || (strings.HasPrefix(item.Path, "internal/desk/") && !strings.HasPrefix(item.Path, "internal/desk/ui/")) {
				t.Fatalf("unrelated Go desk test leaked into UI review: %+v", item)
			}
		}
	})

	t.Run("backend Go file still maps to desk and not ui-desk", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      StageImplementation,
			Paths:      []string{"internal/desk/work.go"},
			PartScoped: true,
			Version:    "git:repo",
		})
		if !slices.Equal(sel.Components, []string{"desk"}) {
			t.Fatalf("expected only [desk], got %v", sel.Components)
		}
		hasAuthorize := false
		for _, item := range sel.Items {
			if item.Kind == "symbol" && item.Symbol == "Authorize" {
				hasAuthorize = true
			}
		}
		if !hasAuthorize {
			t.Fatalf("expected desk symbol Authorize, got %+v", sel.Items)
		}
	})

	t.Run("full-stack task with both desk Go file and embedded UI maps to both", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      StageImplementation,
			Paths:      []string{"internal/desk/work.go", "internal/desk/ui/"},
			PartScoped: true,
			Version:    "git:repo",
		})
		if !slices.Equal(sel.Components, []string{"ui-desk", "desk"}) {
			t.Fatalf("expected [ui-desk desk], got %v", sel.Components)
		}
	})

	t.Run("nested sql path prefers more specific model component over desk", func(t *testing.T) {
		sel := lib.SelectMaterials(MaterialQuery{
			Stage:      StageImplementation,
			Paths:      []string{"internal/desk/sql/queries/search.sql"},
			PartScoped: true,
			Version:    "git:repo",
		})
		if !slices.Equal(sel.Components, []string{"model"}) {
			t.Fatalf("expected only [model] via longest-prefix specificity, got %v", sel.Components)
		}
	})
}

func TestSelectMaterialsTieredBudgetFreshnessAndUShaped(t *testing.T) {
	lib := materialsFixture(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Enrich bodies so one spec exceeds the 40% soft-cap under a bounded budget.
	largeSpec := "# excel-export\n\nКраткий контракт экспорта Excel.\n\n## Requirements\n### Requirement: Лист Excel\n" +
		strings.Repeat("Подробное описание форматирования ячеек XLSX. ", 90)
	for i := range lib.Specs {
		if lib.Specs[i].Name == "excel-export" {
			lib.Specs[i].Body = largeSpec
		}
	}
	lib.Specs = append(lib.Specs, SpecDocument{
		Spec: Spec{Name: "audit-log", Path: "openspec/specs/audit-log/spec.md"},
		Body: "# audit-log\n\nКороткая спецификация аудита.\n\n## Requirements\nДетали.",
	})
	lib.ADRs = append(lib.ADRs, DecisionDocument{
		ADR:  ADR{ID: "ADR-0003", Title: "Кэш", Path: "docs/adr/ADR-0003-cache.md", Status: "accepted"},
		Body: "---\nstatus: accepted\n---\n# ADR-0003: Кэш\n\nРешение по кэшированию.",
	})

	updatedAt := map[string]time.Time{
		"openspec/specs/csv-export/spec.md":   now.Add(-2 * 24 * time.Hour),
		"openspec/specs/excel-export/spec.md": now.Add(-14 * 24 * time.Hour),
		"openspec/specs/audit-log/spec.md":    now.Add(-45 * 24 * time.Hour),
		"docs/adr/ADR-0001-csv-delimiter.md":  now.Add(-1 * 24 * time.Hour),
		"docs/adr/ADR-0002-excel-engine.md":   now.Add(-20 * 24 * time.Hour),
		"docs/adr/ADR-0003-cache.md":          now.Add(-60 * 24 * time.Hour),
	}

	selAuto := lib.SelectMaterials(MaterialQuery{
		Stage:       StagePlanning,
		Version:     "git:tier",
		Limit:       6,
		Tier:        TierAuto,
		BudgetBytes: 3000, // 40% soft-cap = 1200B -> excel-export degrades L2->L1
		UpdatedAt:   updatedAt,
		Now:         now,
		UShaped:     true,
	})
	if selAuto.Tier != TierAuto || selAuto.UsedBytes <= 0 || selAuto.UsedBytes > 3000 {
		t.Fatalf("unexpected auto selection stats: %+v", selAuto)
	}
	if len(selAuto.Items) < 4 {
		t.Fatalf("expected >=4 items in auto selection, got %d", len(selAuto.Items))
	}
	byID := map[string]Material{}
	for _, m := range selAuto.Items {
		byID[m.ID] = m
		if m.Tier == "" || m.Content == "" {
			t.Fatalf("missing tier or content on %+v", m)
		}
	}
	if byID["excel-export"].Tier != TierL1 || byID["excel-export"].Freshness != FreshnessAging {
		t.Fatalf("expected excel-export degraded to l1 and aging, got %+v", byID["excel-export"])
	}
	if byID["csv-export"].Freshness != FreshnessFresh || byID["audit-log"].Freshness != FreshnessStale {
		t.Fatalf("unexpected freshness markers: csv=%s audit=%s", byID["csv-export"].Freshness, byID["audit-log"].Freshness)
	}
	// Edges must hold higher-tier (L2) items after U-shaped ordering.
	if selAuto.Items[0].Tier != TierL2 || selAuto.Items[len(selAuto.Items)-1].Tier != TierL2 {
		t.Fatalf("expected L2 items at edges, got start=%s end=%s", selAuto.Items[0].Tier, selAuto.Items[len(selAuto.Items)-1].Tier)
	}

	selL0 := lib.SelectMaterials(MaterialQuery{
		Stage:   StagePlanning,
		Version: "git:tier",
		Limit:   4,
		Tier:    TierL0,
	})
	for _, m := range selL0.Items {
		if m.Tier != TierL0 {
			t.Fatalf("expected all items at tier l0, got %+v", m)
		}
	}
}

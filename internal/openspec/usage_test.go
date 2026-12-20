package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuiltinUsageSpecsValidAndMappedToVernierComponents(t *testing.T) {
	builtins := BuiltinUsageSpecs()
	if len(builtins) < 4 {
		t.Fatalf("expected at least 4 built-in usage specs, got %d", len(builtins))
	}
	ids := make([]string, 0, len(builtins))
	for _, b := range builtins {
		ids = append(ids, b.ID)
		if b.Dependency == "" || b.Title == "" || b.Summary == "" || len(b.Components) == 0 || len(b.Guidelines) == 0 {
			t.Fatalf("incomplete built-in usage spec %+v", b)
		}
		if b.Source != "builtin" {
			t.Fatalf("expected source=builtin for %s, got %q", b.ID, b.Source)
		}
	}
	for _, want := range []string{"huma-v2", "react-19", "sqlc", "tailwind-v4"} {
		if !slices.Contains(ids, want) {
			t.Fatalf("missing built-in usage spec %s in %v", want, ids)
		}
	}

	cat, err := Load("../..")
	if err != nil {
		t.Fatalf("Load repo catalog: %v", err)
	}
	lib := Library{Architecture: cat.Architecture}

	deskSpecs := lib.SelectUsageSpecs([]string{"desk"}, "git:abc123456789")
	deskIDs := usageSpecIDs(deskSpecs)
	if !slices.Equal(deskIDs, []string{"huma-v2", "sqlc"}) {
		t.Fatalf("desk usage specs = %v, want [huma-v2 sqlc]", deskIDs)
	}

	orchSpecs := lib.SelectUsageSpecs([]string{"desk-orchestration"}, "git:abc123456789")
	if got := usageSpecIDs(orchSpecs); !slices.Equal(got, []string{"huma-v2", "sqlc"}) {
		t.Fatalf("desk-orchestration usage specs = %v, want [huma-v2 sqlc]", got)
	}

	txSpecs := lib.SelectUsageSpecs([]string{"desk-transaction"}, "git:abc123456789")
	if got := usageSpecIDs(txSpecs); !slices.Equal(got, []string{"sqlc"}) {
		t.Fatalf("desk-transaction usage specs = %v, want [sqlc]", got)
	}

	modelSpecs := lib.SelectUsageSpecs([]string{"model"}, "git:abc123456789")
	if got := usageSpecIDs(modelSpecs); !slices.Equal(got, []string{"sqlc"}) {
		t.Fatalf("model usage specs = %v, want [sqlc]", got)
	}

	for _, comp := range []string{"ui-kit", "ui-hq", "ui-desk"} {
		uiSpecs := lib.SelectUsageSpecs([]string{comp}, "git:abc123456789")
		if got := usageSpecIDs(uiSpecs); !slices.Equal(got, []string{"react-19", "tailwind-v4"}) {
			t.Fatalf("%s usage specs = %v, want [react-19 tailwind-v4]", comp, got)
		}
		for _, s := range uiSpecs {
			if !strings.Contains(s.Reason, comp) || s.Version != "builtin" {
				t.Fatalf("unexpected provenance on %+v", s)
			}
		}
	}
	apiSpecs := lib.SelectUsageSpecs([]string{"ui-api"}, "git:abc123456789")
	if got := usageSpecIDs(apiSpecs); !slices.Equal(got, []string{"react-19"}) {
		t.Fatalf("ui-api usage specs = %v, want [react-19]", got)
	}

	if none := lib.SelectUsageSpecs([]string{"spec-catalog"}, "git:abc123456789"); len(none) != 0 {
		t.Fatalf("expected no built-in usage specs for spec-catalog, got %+v", none)
	}
}

func TestSelectUsageSpecsRepoOverrideAndCustomComponent(t *testing.T) {
	if !IsDocument("openspec/usage/excelize.md") || !IsUsageSpecPath("openspec/usage/excelize.md") {
		t.Fatal("expected openspec/usage/excelize.md to be recognized as catalog document")
	}
	if IsUsageSpecPath("openspec/usage/README.md") || IsUsageSpecPath("openspec/usage/nested/a.md") {
		t.Fatal("unexpected match for invalid usage spec path")
	}

	files := map[string]string{
		manifest: `system: {id: exporter, name: Exporter}
people: [{id: user, name: User}]
external: [{id: fs, name: Storage}]
containers: [{id: app, name: App}]
components:
  - id: desk
    name: API
    container: app
    code: [internal/api]
    capabilities: [api]
  - id: excel-export
    name: Экспорт Excel
    container: app
    code: [internal/excel]
    capabilities: [excel-export]
relations:
  - {from: user, to: app, label: Запрос}
  - {from: desk, to: excel-export, label: Вызов}
  - {from: excel-export, to: fs, label: Запись}
traces:
  - {component: desk, file: internal/api/server.go, symbol: Serve, test: internal/api/server_test.go#TestServe}
  - {component: excel-export, file: internal/excel/sheet.go, symbol: BuildSheet, test: internal/excel/sheet_test.go#TestBuildSheet}
`,
		"openspec/specs/api/spec.md": `# api
## Requirements
### Requirement: API ответ
Сервер SHALL возвращать JSON-ответ по HTTP.
#### Scenario: Успешный вызов
- **WHEN** клиент отправляет GET /api/ping
- **THEN** сервер возвращает HTTP 200
- Test: ` + "`internal/api/server_test.go#TestServe`" + `
`,
		"openspec/specs/excel-export/spec.md": `# excel-export
## Requirements
### Requirement: Лист Excel
Экспорт SHALL формировать лист XLSX.
#### Scenario: Выгрузка таблицы
- **WHEN** запускается выгрузка
- **THEN** формируется файл XLSX с заголовками
- Test: ` + "`internal/excel/sheet_test.go#TestBuildSheet`" + `
`,
		"openspec/usage/excelize.md": `---
dependency: Excelize v2
version: v2.9
components: [excel-export]
summary: Потоковая запись XLSX через StreamWriter
---
# Excelize v2 Usage Spec

## Правила
- Используйте StreamWriter для таблиц > 1000 строк.
- Всегда вызывайте f.Close() в defer.
`,
		"openspec/usage/huma-v2.md": `---
dependency: Huma v2 Custom
version: v2.40
components: [desk]
summary: Переопределённый локальный usage-спек Huma v2
---
# Custom Huma v2 Usage Spec

## Правила
- Локальное правило проекта перекрывает встроенный usage-спек.
`,
	}

	lib, err := ReadLibrary(files)
	if err != nil {
		t.Fatalf("ReadLibrary failed: %v", err)
	}
	if len(lib.UsageSpecs) != 2 {
		t.Fatalf("expected 2 repo usage specs, got %d", len(lib.UsageSpecs))
	}

	excelSpecs := lib.SelectUsageSpecs([]string{"excel-export"}, "git:1234567890ab")
	if got := usageSpecIDs(excelSpecs); !slices.Equal(got, []string{"excelize"}) {
		t.Fatalf("excel-export usage specs = %v, want [excelize]", got)
	}
	if excelSpecs[0].Source != "repo" || excelSpecs[0].Version != "git:1234567890ab" || excelSpecs[0].Path != "openspec/usage/excelize.md" {
		t.Fatalf("unexpected repo usage spec metadata: %+v", excelSpecs[0])
	}
	if len(excelSpecs[0].Guidelines) != 2 {
		t.Fatalf("expected 2 guidelines, got %+v", excelSpecs[0].Guidelines)
	}

	// Repo-local huma-v2.md must override built-in huma-v2 while preserving built-in sqlc for desk.
	deskSpecs := lib.SelectUsageSpecs([]string{"desk"}, "git:1234567890ab")
	if got := usageSpecIDs(deskSpecs); !slices.Equal(got, []string{"huma-v2", "sqlc"}) {
		t.Fatalf("desk usage specs = %v, want [huma-v2 sqlc]", got)
	}
	if deskSpecs[0].Source != "repo" || deskSpecs[0].Dependency != "Huma v2 Custom" {
		t.Fatalf("expected repo override for huma-v2, got %+v", deskSpecs[0])
	}
	if deskSpecs[1].Source != "builtin" {
		t.Fatalf("expected builtin fallback for sqlc, got %+v", deskSpecs[1])
	}
}

func TestReadLibraryRejectsInvalidUsageSpecComponent(t *testing.T) {
	files := map[string]string{
		manifest: `system: {id: demo, name: Demo}
people: [{id: user, name: User}]
external: [{id: fs, name: Storage}]
containers: [{id: app, name: App}]
components:
  - id: core
    name: Core
    container: app
    code: [internal/core]
    capabilities: [core]
relations:
  - {from: user, to: app, label: Use}
  - {from: core, to: fs, label: Save}
traces:
  - {component: core, file: internal/core/run.go, symbol: Run, test: internal/core/run_test.go#TestRun}
`,
		"openspec/specs/core/spec.md": `# core
## Requirements
### Requirement: Выполнение
Модуль SHALL выполнять задачу и возвращать код ответа.
#### Scenario: Старт
- **WHEN** вызван Run
- **THEN** возвращается nil
- Test: ` + "`internal/core/run_test.go#TestRun`" + `
`,
		"openspec/usage/bad.md": `---
dependency: UnknownLib
components: [nonexistent-comp]
---
# UnknownLib Usage Spec
- Правило.
`,
	}
	if _, err := ReadLibrary(files); err == nil || !strings.Contains(err.Error(), "неизвестный компонент C4") {
		t.Fatalf("expected unknown C4 component error, got %v", err)
	}
}

func TestLoadValidatesRepoUsageSpecs(t *testing.T) {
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

	write("internal/core/run.go", "package core\nfunc Run() error { return nil }\n")
	write("internal/core/run_test.go", "package core\nimport \"testing\"\nfunc TestRun(t *testing.T) {}\n")
	write("docs/adr/README.md", "# ADRs\n")
	write(manifest, `system: {id: demo, name: Demo}
people: [{id: user, name: User}]
external: [{id: fs, name: Storage}]
containers: [{id: app, name: App}]
components:
  - id: core
    name: Core
    container: app
    code: [internal/core]
    capabilities: [core]
relations:
  - {from: user, to: app, label: Use}
  - {from: core, to: fs, label: Save}
traces:
  - {component: core, file: internal/core/run.go, symbol: Run, test: internal/core/run_test.go#TestRun}
`)
	write("openspec/specs/core/spec.md", `# core
## Requirements
### Requirement: Выполнение
Модуль SHALL выполнять задачу и возвращать nil при успехе.
#### Scenario: Старт
- **WHEN** вызван Run
- **THEN** возвращается nil
- Test: `+"`internal/core/run_test.go#TestRun`"+`
`)
	write("openspec/usage/pgx.md", `---
dependency: pgx v5
version: v5.7
components: [core]
summary: Параметризованные запросы pgx v5
---
# pgx v5 Usage Spec

- Всегда закрывайте pgx.Rows.
`)

	cat, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed on valid usage spec: %v", err)
	}
	if len(cat.UsageSpecs) != 1 || cat.UsageSpecs[0].ID != "pgx" {
		t.Fatalf("expected 1 usage spec pgx in Catalog, got %+v", cat.UsageSpecs)
	}

	// Corrupt usage spec referencing unknown C4 component must fail Load / spec validate.
	write("openspec/usage/broken.md", `---
dependency: Broken
components: [missing-c4]
---
# Broken Usage Spec
- Правило.
`)
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "неизвестный компонент C4") {
		t.Fatalf("expected Load to fail on unknown C4 component in usage spec, got %v", err)
	}
}

func usageSpecIDs(specs []UsageSpecHint) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.ID)
	}
	return out
}

func TestSelectUsageSpecsDeskComponents(t *testing.T) {
	legacy := Library{Architecture: Architecture{Components: []Component{{ID: "desk"}, {ID: "model"}}}}
	split := Library{Architecture: Architecture{Components: []Component{
		{ID: "desk"}, {ID: "desk-orchestration"}, {ID: "desk-transaction"}, {ID: "model"}, {ID: "knowledge"}, {ID: "merge"}, {ID: "coord"}, {ID: "desk-shared"},
	}}}
	const version = "git:abc123456789"
	for _, tc := range []struct {
		component string
		want      []string
	}{
		{"desk-orchestration", []string{"huma-v2", "sqlc"}},
		{"desk-transaction", []string{"sqlc"}},
		{"knowledge", []string{"huma-v2", "sqlc"}},
		{"merge", []string{"huma-v2", "sqlc"}},
		{"coord", []string{"sqlc"}},
		{"desk-shared", []string{"sqlc"}},
	} {
		t.Run(tc.component, func(t *testing.T) {
			target := []string{tc.component}
			if got := legacy.SelectUsageSpecs(target, version); len(got) != 0 {
				t.Fatalf("legacy catalog selected unknown component: %v", usageSpecIDs(got))
			}
			specs := split.SelectUsageSpecs(target, version)
			if got := usageSpecIDs(specs); !slices.Equal(got, tc.want) {
				t.Fatalf("usage specs = %v, want %v", got, tc.want)
			}
			for _, spec := range specs {
				if spec.Source != "builtin" || spec.Version != "builtin" || !slices.Equal(spec.Components, target) {
					t.Fatalf("unexpected built-in selection: %+v", spec)
				}
			}
		})
	}
	mixed := legacy.SelectUsageSpecs([]string{"desk", "desk-orchestration", "desk-transaction", "knowledge", "merge", "coord", "desk-shared"}, version)
	if got := usageSpecIDs(mixed); !slices.Equal(got, []string{"huma-v2", "sqlc"}) {
		t.Fatalf("legacy desk specs = %v", got)
	}
	for _, spec := range mixed {
		if !slices.Equal(spec.Components, []string{"desk"}) {
			t.Fatalf("legacy selection included %v", spec.Components)
		}
	}
	for _, id := range []string{"huma-v2", "sqlc"} {
		t.Run("override-"+id, func(t *testing.T) {
			local := split
			local.UsageSpecs = []UsageSpecDocument{{UsageSpec: UsageSpec{ID: id, Components: []string{"knowledge"}}, Body: "local rule"}}
			selected := local.SelectUsageSpecs([]string{"knowledge", "merge"}, version)
			if got := usageSpecIDs(selected); !slices.Equal(got, []string{"huma-v2", "sqlc"}) {
				t.Fatalf("overridden specs = %v", got)
			}
			for _, spec := range selected {
				if spec.ID == id {
					if spec.Source != "repo" || spec.Version != version || spec.Body != "local rule" || !slices.Equal(spec.Components, []string{"knowledge"}) {
						t.Fatalf("local override lost: %+v", spec)
					}
				} else if spec.Source != "builtin" || !slices.Equal(spec.Components, []string{"knowledge", "merge"}) {
					t.Fatalf("unrelated built-in changed: %+v", spec)
				}
			}
		})
	}
}

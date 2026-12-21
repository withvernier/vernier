package openspec

func materialsFixtureFiles() map[string]string {
	return map[string]string{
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
}

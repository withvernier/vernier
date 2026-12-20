# spec-governance Delta Specification (agent-dx-and-autonomy-dial)

## ADDED Requirements

### Requirement: Полиглотный includeInErosionTree и явный -base main

Компонент `spec-catalog` SHALL включать в дерево проверки эрозии (`includeInErosionTree`) исходные файлы всех языков, поддерживаемых `internal/langast` (Go, TypeScript/TSX, JavaScript/JSX, Swift, Java, Kotlin, Python, Rust), исключая сгенерированные и игнорируемые каталоги по `.gitignore` и `.ctxignore`, а промпт диспатча SHALL явно задавать `-base main` (или целевую базовую ветку) для сравнения.

#### Scenario: Проверка эрозии для полиглотного коммита
- **WHEN** изменение затрагивает файлы `.go`, `.tsx` и `.swift` и запускается `vrn agent arch check -erosion -base main`
- **THEN** `includeInErosionTree` анализирует все три языка с бюджетом `600/120` и игнорирует `web/node_modules` и сгенерированные артефакты

### Requirement: Сжатие вывода CLI-диагностики на 95–98% по умолчанию

Компоненты `agent` и `spec-catalog` SHALL по умолчанию выдавать компактное структурированное резюме для команд `vrn agent arch trace`, `arch check -erosion`, `arch check -reflexion`, `brief` и `context --tier l0`, сокращая объём вывода на 95–98% относительно полных дампов и оставляя полный граф доступным только по явному флагу `--verbose` / `--full`.

#### Scenario: Компактный вывод arch check -reflexion -strict при зелёной проверке
- **WHEN** агент запускает `vrn agent arch check -reflexion -strict` без флага `--verbose` на согласованной архитектуре
- **THEN** команда возвращает компактный JSON с `ok: true`, счётчиками рёбер и пустыми списками нарушений объёмом менее 5% от полного графа `convergences`

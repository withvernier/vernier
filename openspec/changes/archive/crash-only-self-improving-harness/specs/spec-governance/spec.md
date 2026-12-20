# spec-governance Delta Specification (crash-only-self-improving-harness)

## ADDED Requirements

### Requirement: Полиглотный глубокий анализ кода vrn agent code map|outline|refs|impact в spec-catalog без новых C4-рёбер

Компоненты `spec-catalog` (`internal/langast`) и `agent` (`cmd/vrn-agent/code.go`) SHALL предоставлять read-only подкоманды `vrn agent code map`, `vrn agent code outline <file>`, `vrn agent code refs <symbol>` и `vrn agent code impact [paths|ref]` для всех поддерживаемых языков `internal/langast` (Go, TS/TSX/JS/JSX, Java 21, Kotlin, Swift, Python, Rust) поверх существующего C4-ребра `agent -> spec-catalog` без добавления новых рёбер в `openspec/architecture.yaml`.

#### Scenario: Полиглотный outline и refs по AST без ложных совпадений в комментариях

- **WHEN** выполняется `vrn agent code outline` для `.go`, `.ts` или `.java` файла и `vrn agent code refs <symbol>` по репозиторию
- **THEN** команда возвращает точные объявления с диапазонами строк и AST-ссылки, исключая упоминания внутри комментариев и строковых литералов, не нарушая `arch check -reflexion -strict`

#### Scenario: Расчёт графа влияния vrn agent code impact для изменённых файлов

- **WHEN** выполняется `vrn agent code impact` для набора изменённых файлов или Git-ревизии
- **THEN** команда возвращает список затронутых экспортируемых символов, C4-компонентов и связанных тестовых файлов в пределах заданного бюджета вывода

### Requirement: Декларативные миграции 021–024 через sqlc и анти-эрозийное разбиение sibling-файлов

Все изменения схемы БД (миграции `021`–`024`) MUST размещаться в `internal/desk/sql/migrations/` с декларативными запросами в `internal/desk/sql/queries/` и кодогенерацией `make sqlc` в `internal/desk/dbgen/` без inline SQL в `internal/desk/*.go` (`TestNoInlineSQLInDeskGoFiles`). Все новые модули реализации MUST распределяться по sibling-файлам в пределах бюджета `arch check -erosion` (`<= 600` строк на продакшен-файл и `<= 120` строк на функцию).

#### Scenario: Проверка sqlc-гигиены и бюджета эрозии при добавлении миграций 021–024 и sibling-файлов

- **WHEN** выполняются `vrn agent spec validate crash-only-self-improving-harness`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`
- **THEN** каталог OpenSpec валиден без ошибок, C4-граф не содержит несогласованных рёбер, а каждый продакшен-файл укладывается в лимиты эрозии

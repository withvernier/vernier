---
task: VRN-383
adrs: [ADR-0022]
---

# Полиглотный AST-движок на gotreesitter (Java 21 / Spring, Swift, TS/JS, Kotlin, Python, Rust) и C4-декомпозиция UI

## Why

Аудит сенсоров Vernier (`internal/openspec/` и `internal/gitcheck/`) выявил 7 захардкоженных ограничений под Go/TS: `SourceTreeFS` оставляет non-Go/TS файлы нулевыми заглушками, `validateTraces` и `CheckTest` не поддерживают Java/Swift/Kotlin/Python/Rust и TS вне `web/`, `reflexion_typescript.go` работает на регулярках, `erosion` проверяет клоны только через `go/scanner`, `test-guard` молча пропускает Java/Swift тесты, а `mail-ui` склеивает весь UI и macOS-оболочку в один C4-монолит. Для работы с промышленными Java 21 / Spring / Gradle сервисами и модульным фронтендом Vernier требуется единый pure-Go полиглотный AST-слой поверх уже встроенного `gotreesitter v0.59.0`.

## What Changes

- Зафиксировать [ADR-0022](../../../docs/adr/ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md) и обновить реестр `docs/adr/README.md`.
- Спроектировать единый пакет `internal/langast` (в составе `spec-catalog`) на `gotreesitter v0.59.0` (без CGO) для Go, TS/TSX/JS/JSX, Java 21, Kotlin, Swift, Python и Rust.
- Определить поэтапный план миграции всех 6 сенсоров Vernier (`SourceTreeFS`, `C4 traces` & `CheckTest`, `reflexion`, `erosion`, `test-guard`, `request_trace`) и 5-компонентной C4-декомпозиции контейнера `mailbox` (`ui-kit`, `ui-api`, `ui-hq`, `ui-desk`, `macos-shell`).

## Impact

- Затронутые компоненты C4: `spec-catalog`, `gitcheck`, `ui-kit`, `ui-api`, `ui-hq`, `ui-desk`, `macos-shell`, `agent`, `desk`.
- На текущем этапе (`Stage 0`) создаются только архитектурные и контрактные артефакты (`ADR-0022`, `docs/adr/README.md`, `openspec/changes/polyglot-treesitter-and-ui-c4/`); кодовая реализация разнесена по независимым этапам J1–J4 в `tasks.md`.

---
task: CTX-187
adrs: [ADR-0005, ADR-0006]
---
# Автономный локальный поиск по текущему репозиторию и сканер безопасности навыков/входящих (audit)

## Why

1. Когда внешний OpenViking не запущен, резервный локальный BM25-поиск в `internal/desk/search.go` индексирует только `openspec/architecture.yaml`, `openspec/specs` и `docs/adr`, пропуская `openspec/changes/`, `docs/*.md` и `README.md`, а диагностика ограничений не возвращает структурированный список проблем (`issues`).
2. `internal/security` сегодня проверяет только секреты (`gitleaks/v8`), но не выявляет скрытые Unicode-символы (BiDi-переопределения, zero-width, Unicode Tag-блок U+E0000..U+E007F) и паттерны prompt-injection в файлах навыков (`.SKILL.md` / `SKILL.md`), входящих `.eml` и документах репозитория.

## What Changes

- Расширить `internal/security/audit.go` (и тесты `audit_test.go`): добавить сканер `AuditText` / `AuditPath` для обнаружения скрытых BiDi-символов, zero-width символов, невидимого блока Unicode Tags (U+E0000..U+E007F), паттернов prompt-injection и секретов (через существующий `ScanString`) с безопасной редакцией фрагментов.
- Добавить CLI-команду `ctx-agent audit [paths...]` (`internal/agentcli/audit.go`, `internal/agentcli/cli.go`, `cmd/ctx-agent/audit_test.go`) с JSON-отчётом (`ok`, `scanned_files`, `findings`, `issues`) и флагом `-warn-only`.
- Расширить автономный локальный поиск по репозиторию в `internal/desk/search.go` (индексация `openspec/architecture.yaml`, `openspec/specs`, `openspec/changes`, `docs/adr`, `docs/`, `README.md`, структурное поле `issues` рядом с `truncated`) и подключить аудит входящих `.eml` в `internal/desk/import.go` (`internal/desk/search_test.go`, `internal/desk/import_test.go`).

## Impact

Затронутые компоненты C4: `desk`, `agent`, `viking`. Обратная совместимость: существующие поля `SearchResponse` и импорт `.eml` сохраняются; новые поля (`issues`) аддитивны, а команда `audit` добавляется без изменения прежних команд CLI.

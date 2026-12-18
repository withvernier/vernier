## ADDED Requirements

### Requirement: Автономный локальный поиск с явными issues и сканер безопасности audit

Система SHALL обеспечивать автономный локальный BM25-поиск по документам текущего репозитория (`openspec/`, `docs/`, `README.md`) с явными полями `truncated` и `issues` при отсутствии внешнего индекса, а также предоставлять сканер `ctx-agent audit` и проверку входящих `.eml` на скрытые Unicode-символы (BiDi, zero-width, Unicode Tags), prompt-injection и секреты.

#### Scenario: Обнаружение скрытых Unicode BiDi и prompt-injection в audit

- **WHEN** `ctx-agent audit` сканирует `.SKILL.md` или `.eml` со скрытым BiDi-символом (`U+202E`), Unicode Tag (`U+E0001`) или директивой переопределения инструкций
- **THEN** отчёт содержит структурированные находки с `rule_id`, `severity`, `path` и `line`, а команда завершается с ненулевым кодом без `-warn-only`

#### Scenario: Локальный поиск работает без OpenViking и сообщает issues

- **WHEN** внешний индекс OpenViking не настроен и выполняется поисковый запрос по документам в `docs/` или `openspec/changes/`
- **THEN** Desk выполняет локальный BM25-поиск по репозиторию и возвращает найденные результаты вместе со структурированными полями `truncated` и `issues`

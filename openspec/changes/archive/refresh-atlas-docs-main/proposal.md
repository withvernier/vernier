---
task: CTX-170
adrs: [ADR-0005]
---
# Обновить атлас CTX Next (docs/diagrams/atlas.html) и связанную документацию до текущего main

## Why

Атлас `docs/diagrams/atlas.html`, карта `docs/c4.html`, описания в `docs/diagrams/*.md`, печатные руководства в `output/pdf/` и смежные документы зафиксированы на ревизии `fa97a3b` (`CTX-135`). После неё в `main` (`4098806`) вошли версионные перепроверки пар входов, планировщик совместимых частей, `handoff`/`consult`, доказательства сценариев и смешанные решения по частям, inline-предпросмотр, приоритет разблокирующих решений, автопредложения на обновление знаний после слияния, бесконтактный 3-way `git merge-tree` / `merge-sync`, SSE `/api/events`, Huma v2 + Chi + `goose/v3` + `problem+json`, MCP `/mcp` на `modelcontextprotocol/go-sdk`, Kong CLI, хуки PreToolUse / Stop-gate / AST-guard и обновлённый UI Почты. Читатель по схемам видит устаревшие метки «Частично» и «Модель» там, где функции уже работают в `main`.

## What Changes

- Актуализировать базовую ревизию (`4098806`) и статусы 15 схем в `docs/diagrams/atlas.html` и `docs/diagrams/*.md` с сохранением всех якорей (`#s0`..`#s14`, `#chart0`..`#chart14`), разделив архив прежнего CTX (`01–04`), работающие возможности `main` и оставшиеся проектные планы.
- Согласовать карту `docs/c4.html`, `docs/c4.md`, `docs/architecture/c4.md`, `docs/agent.md`, `docs/data-model.md`, `docs/scenarios.md`, `docs/comparison.md`, `docs/simplification.md` и `README.md` с текущей архитектурой, CLI, UI и API `main`.
- Обновить генераторы `docs/print/atlas.py`, `docs/print/data_model.py`, `docs/print/work_context.py` и пересобрать `output/pdf/ctx-atlas.pdf`, `output/pdf/ctx-data-model.pdf`, `output/pdf/ctx-work-context.pdf` и `output/pdf/ctx-work-context.png`.
- Подтвердить корректность HTML-навигации, 15 SVG-схем, ссылок и постраничной вёрстки всех PDF через `python3 docs/print/check_guides.py`.

## Impact

Меняются только документация, генераторы PDF/HTML и само OpenSpec-изменение `openspec/changes/refresh-atlas-docs-main/`. Код приложения, схема БД, ADR и `openspec/architecture.yaml` не изменяются. Затрагиваемые в описании компоненты C4: `mail-ui`, `agent`, `desk`, `spec-catalog`, `gitcheck`, `jira`, `viking`, `model`.

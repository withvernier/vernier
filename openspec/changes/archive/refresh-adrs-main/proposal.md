---
task: CTX-190
adrs: [ADR-0001, ADR-0002, ADR-0003, ADR-0004, ADR-0005, ADR-0006, ADR-0007]
---
# Актуализировать ADR-0001..0005 до текущего main и оформить ADR-0006 и ADR-0007

## Why

Все пять ADR в `docs/adr/` (`ADR-0001`..`ADR-0005`) остаются в статусе `proposed` и описывают раннее состояние проекта — до внедрения 3-way `git merge-tree` / `updateCheckout` / `merge-sync`, смешанных решений по частям, версионных входов `-input` и доказательств сценариев, 5-событийных хуков (`PreToolUse`, `Stop-gate`, `gotreesitter` AST-guard, `gitleaks/v8`, IFC) с разделением `ctx` / `ctx agent`, SSE `/api/events`, MCP `/mcp` и автопредложений на обновление знаний.

## What Changes

- Обновить тексты `ADR-0001..0005` под фактическую реализацию `main` и перевести их в статус `accepted` (по явному утверждению этого плана разработчиком).
- Добавить `ADR-0006-hooks-and-cli-split.md` (контур хуков безопасности, AST-guard и разделение `ctx` / `ctx agent`, статус `proposed`) и `ADR-0007-contactless-merge-and-sync.md` (бесконтактный 3-way merge, `updateCheckout` и `merge-sync`, статус `proposed`).
- Обновить сводную таблицу в `docs/adr/README.md` и проверить каталог через `spec validate`.

## Impact

Меняются только файлы в `docs/adr/` и OpenSpec-изменение `openspec/changes/refresh-adrs-main/`. Код приложения, БД и `openspec/architecture.yaml` не изменяются. Описываемые компоненты C4: `mail-ui`, `agent`, `desk`, `spec-catalog`, `gitcheck`, `jira`, `viking`, `model`.

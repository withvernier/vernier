---
task: VRN-216
adrs: [ADR-0005, ADR-0006, ADR-0007]
---
# Doc-Gardening: консолидировать openspec/specs, заархивировать changes, обновить C4/ADR и добавить doctor -garden

## Why

В `openspec/changes/` накопилось 70 открытых дельт, базовые спецификации `openspec/specs/` устарели относительно `main` (в т.ч. противоречие `worktree-git/spec.md` и `ADR-0007`), `internal/security` не отражён в `openspec/architecture.yaml`, а `ADR-0006`/`ADR-0007` остались `proposed`.

## What Changes

- R1: Обновить базовые `openspec/specs/*/spec.md`, добавить `internal/security` в `openspec/architecture.yaml`, перевести `ADR-0006` и `ADR-0007` в статус `accepted`, добавить read-only флаг `-garden` в `vrn doctor`.
- R2: Перенести завершённые исторические дельты из `openspec/changes/` в `openspec/changes/archive/` с сохранением `vrn agent spec validate`.

## Impact

Затронутые компоненты C4: `openspec`, `agent`. Поведение сервера `vrn-desk` и БД не изменяется.

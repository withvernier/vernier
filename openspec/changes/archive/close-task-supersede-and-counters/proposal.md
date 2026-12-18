---
task: VRN-218
adrs: [ADR-0002, ADR-0006]
---
# Закрытие/отмена задач (cancel/supersede) и счётчики только открытых в шапке Почты

## Why

В Vernier отсутствует штатный способ закрыть или пометить дубликатом уже созданную задачу без полного цикла реализации и слияния, из-за чего старые дубликаты «Обновить знания проекта после слияния» бесконечно висят в `needs_plan`. Одновременно счётчики в шапке Почты показывают всё историческое количество задач и предложений вместе с завершёнными/принятыми.

## What Changes

- Добавить аддитивные поля закрытия задачи (`closed_status`, `closed_reason`, `superseded_by_task`, `closed_at`) в `ctx_next.task` (идемпотентно в `internal/desk/migrations.go` без поломки версий goose `[1, 2]`).
- Добавить operator-only действие `close_task` (`cancelled` / `superseded`, опционально `superseded_by` и `reason`) в `internal/desk/work.go` и `internal/desk/state.sql`, с жёстким запретом для `X-VRN-Actor: agent` (`403 Forbidden`) в `internal/desk/api.go`. Закрытые задачи возвращают `state: "cancelled"` / `"superseded"`, исключаются из `brief` открытых задач и `schedule`.
- Добавить операторскую команду `vrn close` (`internal/agentcli/operator.go`) для единичного и пакетного закрытия задач-дублей с флагами `-status cancelled|superseded`, `-by VRN-N`, `-reason TEXT`.
- В Почте (`web/src/model.ts`, `web/src/sections.tsx`, `web/src/inbox.tsx`): отображать закрытые задачи в группе «Закрытые» (а не «Открытые»), добавить кнопку «Закрыть задачу» в карточке открытой задачи и считать в бейджах шапки только открытые задачи и ожидающие предложения.

## Impact

Затронутые компоненты C4: `model`, `desk`, `agent`, `mail-ui`. Обратная совместимость сохранена: существующие задачи имеют `closed_status = NULL`, миграция идемпотентна.

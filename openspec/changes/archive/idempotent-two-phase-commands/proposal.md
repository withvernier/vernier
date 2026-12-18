---
task: CTX-183
adrs: [ADR-0001, ADR-0002]
---
# Двухфазные идемпотентные команды (commandId) в Desk и Почте с переживанием перезагрузки

## Why

При сетевом обрыве, таймауте или перезапуске `ctx-desk` во время выполнения `POST /api/action` или `POST /api/git/merge` браузер не знает, применилась ли команда на сервере. Повторный клик создаёт новую попытку или возвращает конфликт ревизии, а перезагрузка вкладки полностью теряет сведения о незавершённой команде.

## What Changes

- Добавить через миграцию `goose/v3` таблицу `ctx_next.desk_commands` (`actor`, `operation`, `command_id`, `request_sha256`, `status`: `reserved|succeeded|failed|uncertain`, `result_json`, `error_text`, `created_at`, `updated_at`).
- Добавить опциональное поле `command_id` в `POST /api/action` и `POST /api/git/merge`, а также эндпоинт `GET /api/commands/{id}` для сверки исхода команды.
- Реализовать двухфазную семантику: резервирование `command_id` до выполнения, повтор с совпадающим `(command_id, request_sha256)` возвращает сохранённый результат без дублирования, повтор с другим `request_sha256` возвращает `409 Conflict`, статус `uncertain` требует сверки без слепого повтора.
- В Почте (`web/src/command-queue.ts`, `web/src/model.ts`, `web/src/inbox.tsx`) сохранять незавершённые команды в `sessionStorage` через reload и показывать кнопку «Проверить статус» при потере ответа.

## Impact

Затронутые компоненты C4: `desk`, `model`, `mail-ui`. Обратная совместимость: `command_id` опционален, клиенты без `command_id` и CLI работают без изменений.

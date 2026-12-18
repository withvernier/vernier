# Архитектура двухфазных идемпотентных команд

1. **Схема PostgreSQL (`goose/v3` миграция v3 в `internal/desk/migrations.go`):**
   - Таблица `ctx_next.desk_commands`:
     - `command_id text PRIMARY KEY`
     - `actor text NOT NULL`
     - `operation text NOT NULL` (`action` | `git_merge`)
     - `request_sha256 text NOT NULL`
     - `status text NOT NULL CHECK (status IN ('reserved','succeeded','failed','uncertain'))`
     - `result_json jsonb`
     - `error_text text NOT NULL DEFAULT ''`
     - `created_at timestamptz NOT NULL DEFAULT now()`
     - `updated_at timestamptz NOT NULL DEFAULT now()`
2. **Серверная логика (`internal/desk/commands.go`, `internal/desk/api.go`, `internal/desk/merge.go`):**
   - `reserveCommand(ctx, actor, operation, commandID, requestSHA)`:
     - Если `command_id == ""` — обходим реестр (полная обратная совместимость).
     - Если запись уже существует:
       - при несовпадении `operation` или `request_sha256` → `409 Conflict` («Команда с этим command_id уже использована с другими параметрами»);
       - при `status == 'succeeded'` → вернуть сохранённый `result_json` без повторного выполнения;
       - при `status == 'failed'` → вернуть сохранённую ошибку;
       - при `status == 'reserved'` или `'uncertain'` → `409 Conflict` («Исход команды не подтверждён. Проверьте статус и обновите почту.»).
     - Иначе вставить запись со статусом `reserved`, выполнить операцию и зафиксировать `succeeded` (с `result_json`), `failed` (если операция безопасно отклонена до внешнего эффекта) или `uncertain` (если внешний эффект Git/Jira мог произойти, но фиксация/ответ прервались).
   - Эндпоинт `GET /api/commands/{id}` (через Huma v2) возвращает `{command_id, operation, status, request_sha256, result, error}` для сверки из браузера.
3. **Фронтенд (`web/src/command-queue.ts`, `web/src/model.ts`, `web/src/inbox.tsx`):**
   - Перед отправкой `POST /api/action` или `POST /api/git/merge` генерировать устойчивый `command_id` (UUID) и сохранять `{command_id, operation, label, createdAt}` в `sessionStorage`.
   - При получении подтверждённого ответа (`succeeded` или предсказуемая ошибка валидации до отправки) — удалять запись из `sessionStorage`.
   - При сетевом обрыве (`TypeError`) или перезагрузке вкладки с незавершённой командой — показывать баннер с кнопкой «Проверить статус», вызывающей `GET /api/commands/{id}` и обновляющей `/api/state` без повторного создания новой команды.
4. **Проверки:** `go test -race ./internal/desk/...`, `bun test` в `web/`, `bun run --cwd web build` (только `internal/desk/ui/app.js`).

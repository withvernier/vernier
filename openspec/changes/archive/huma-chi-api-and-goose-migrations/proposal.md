---
task: CTX-154
adrs:
  - ADR-0001
  - ADR-0002
  - ADR-0005
---
# Перевод JSON API ctx-desk на Huma v2 + Chi и миграций PostgreSQL на goose/v3

## Why

Локальный сервер `ctx-desk` сейчас регистрирует все JSON-маршруты вручную на стандартном `http.ServeMux` с повторяющимся разбором JSON, ручной проверкой обязательных полей и разрозненным маппингом ошибок, а машинно-читаемая спецификация API отсутствует. Одновременно инициализация и эволюция схемы PostgreSQL в `internal/desk/db.go` опирается на разовую проверку `to_regclass('ctx_next.desk_meta')` и повторное выполнение монолитного `extensions.sql` при каждом запуске без журнала версий миграций.

Переход на типизированный стек Huma v2 + Chi и версионированные миграции `goose/v3` убирает самописный бойлерплейт маршрутизации и декодирования, публикует актуальную схему OpenAPI 3.1 (`/api/openapi.json`) и переводит эволюцию схемы локальной БД на воспроизводимые, идемпотентные, пронумерованные миграции с сохранением полной обратной совместимости Web UI, `ctx-agent` и резервного копирования.

## What Changes

- **Миграции PostgreSQL (`github.com/pressly/goose/v3 v3.30.2`)**:
  - В `internal/desk/migrations.go` вводятся пронумерованные идемпотентные Go/SQL миграции через изолированный `goose.Provider` (без глобального реестра) поверх `pgx/v5/stdlib` и таблицы версий `ctx_next.goose_db_version`.
  - Миграция `00001` разворачивает базовую схему (`experiments/data-model/schema.sql` и `internal/desk/tables.sql`) на пустой БД и безопасно проходит без перезаписи на уже существующей живой БД (`desk_meta.schema_version = 1`).
  - Миграция `00002` идемпотентно применяет `reply` и `internal/desk/extensions.sql`.
  - `internal/desk/db.go` автоматически обновляет схему до актуальной версии при старте `ctx-desk`, сохраняя проверку `desk_project`, `desk_meta.schema_version = 1` и совместимость с `backup`/`restore`.
- **JSON API и OpenAPI 3.1 (`github.com/danielgtaylor/huma/v2 v2.41.0` + `github.com/go-chi/chi/v5 v5.5.0`)**:
  - Все JSON-маршруты `ctx-desk` (`/api/state`, `/api/revision`, `/api/knowledge`, `/api/git/{sha}`, `/api/plan-diff/{id}`, `/api/action`, `/api/find`, `/api/search`, `/api/check-write`, `/api/check-outcome`, `/api/git/merge`) переводятся на Huma v2 + Chi с декларативными типами ввода/вывода, валидацией, защитой заголовков безопасности (`Host`, `Origin`, `X-CTX-Desk`, `Sec-Fetch-Site`) и публикацией OpenAPI 3.1 на `GET /api/openapi.json`.
  - Статика UI (`GET /`), выдача бинарных PDF (`GET /files/{id}/{name}`) и MCP JSON-RPC (`/mcp`) остаются напрямую на роутере Chi без JSON-обёртки Huma.
  - Вводится единый маппинг ошибок HTTP `400/403/409/422/500` (RFC 9457 `application/problem+json` без утечки внутренних деталей при 500) и совместимое извлечение текста ошибки в `cmd/ctx-agent/client.go` и `web/src/model.ts`.

## Impact

Изменения затрагивают компоненты C4 `desk` (`internal/desk/http.go`, `internal/desk/api.go`, `internal/desk/db.go`, `internal/desk/migrations.go` и обработчики), `model` (управление применением `experiments/data-model/schema.sql`, `internal/desk/tables.sql`, `internal/desk/extensions.sql` через `goose/v3`), `agent` (`cmd/ctx-agent/client.go`) и `mail-ui` (`web/src/model.ts` и собранный `internal/desk/ui/app.js`).

Существующие форматы успешных ответов `/api/*` (включая скалярный `int64` для `/api/revision`), защита от cross-site/DNS-rebinding, строгая проверка `confirm_l4` в `/api/git/merge` и совместимость с уже существующими базами данных PostgreSQL сохраняются без ломающих изменений.

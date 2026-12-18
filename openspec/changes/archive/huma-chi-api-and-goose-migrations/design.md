# Архитектура: Huma v2 + Chi JSON API и миграции PostgreSQL на goose/v3

## Компоненты C4 и границы

- **`model` и `desk` (хранилище и миграции)**:
  - `internal/desk/migrations.go` — декларативный провайдер миграций на базе `github.com/pressly/goose/v3 v3.30.2` (`goose.NewProvider(goose.DialectPostgres, sqlDB, nil, goose.WithTableName("ctx_next.goose_db_version"), goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(...))`).
  - Подключение к существующему пулу `pgxpool.Pool` выполняется через `github.com/jackc/pgx/v5/stdlib.OpenDBFromPool(a.db)` (с закрытием обёртки `*sql.DB` после завершения миграций; базовый пул `a.db` остаётся открытым).
  - `internal/desk/db.go` — после проверки/создания схемы и привязки каталога запускает `a.migrate(ctx)` вместо ручного `tx.Exec(schema/tables/extensions)`.
- **`desk` (HTTP и маршрутизация)**:
  - `internal/desk/http.go` — корневой роутер `chi.NewRouter()` (`github.com/go-chi/chi/v5 v5.5.0`) с глобальным middleware безопасности (выполняется ДО разбора тела и ДО диспетчеризации Huma).
  - `internal/desk/api.go` — инициализация `humachi.New(r, cfg)` (`github.com/danielgtaylor/huma/v2 v2.41.0`) и регистрация типизированных операций `huma.Register` для всех JSON-маршрутов `/api/*`.
  - Обработчики `knowledge.go`, `plan_diff.go`, `merge.go`, `writecheck.go`, `hook_checks.go`, `search.go` выносят бизнес-логику в чистые методы `App`, вызываемые из типизированных Huma-хендлеров.
  - Не-JSON маршруты (`GET /files/{id}/{name}`, `POST/GET/DELETE /mcp`, `GET /*` для статики `embed.FS` `ui/*`) монтируются напрямую на `chi.Router` минуя Huma.
- **`agent` (`cmd/ctx-agent/client.go`)**:
  - Обновлённая функция `refusalReason(res *http.Response)` извлекает поле `detail` из `application/problem+json` (RFC 9457) с сохранением fallback на `text/plain` для совместимости с прежними серверами и middleware-ответами.
- **`mail-ui` (`web/src/model.ts`, `internal/desk/ui/app.js`)**:
  - Функция `api<T>()` при `!res.ok` разбирает `application/problem+json` и возвращает человекочитаемый `detail` (или `title`), сохраняя fallback на `await res.text()` для `text/plain`.

## Точные версии библиотек

- `github.com/danielgtaylor/huma/v2 v2.41.0`
- `github.com/go-chi/chi/v5 v5.5.0`
- `github.com/pressly/goose/v3 v3.30.2`

## Детали реализации

### 1. Миграции PostgreSQL (`goose/v3`)

- **Отсутствие глобального состояния**: используется исключительно `goose.NewProvider` с `goose.WithDisableGlobalRegistry(true)` и явным списком `goose.WithGoMigrations(...)`, что исключает гонки при параллельных тестах (`go test -race`).
- **Таблица версий**: `ctx_next.goose_db_version`. Перед запуском провайдера на пустой БД выполняется `CREATE SCHEMA IF NOT EXISTS ctx_next`, чтобы таблица версий создавалась внутри приватной схемы `ctx_next`, а не в `public`.
- **Пронумерованные миграции**:
  1. `00001` (`upBaseSchema`): проверяет `SELECT to_regclass('ctx_next.desk_meta') IS NOT NULL`. Если таблица отсутствует, в транзакции миграции применяет `experiments/data-model/schema.sql` (убирая или делая безопасным `CREATE SCHEMA IF NOT EXISTS ctx_next` / `SET LOCAL search_path = ctx_next, pg_catalog`) и `internal/desk/tables.sql`. Если `ctx_next.desk_meta` уже существует (живая БД до перехода на `goose`), миграция завершается успешно без изменения данных, фиксируя версию `1` в `ctx_next.goose_db_version`.
  2. `00002` (`upExtensions`): идемпотентно создаёт таблицу `reply` и применяет `internal/desk/extensions.sql` (`CREATE TABLE IF NOT EXISTS`, `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`, `CREATE OR REPLACE VIEW/TRIGGER`).
- **Совместимость с `desk_meta.schema_version` и `backup.go`**:
  - `desk_meta.schema_version` остаётся `1` (`SupportedSchemaVersion = 1`), поэтому `ctx-desk backup create/verify/restore` и `App.checkVersion` работают без изменений.
  - После `migrate(ctx)` для новой БД выполняется привязка `desk_project` (в проектном режиме) или `a.seed(ctx, tx)` (в демо-режиме), а для существующей БД — проверка `checkVersion` (совпадение `desk_project` и `schema_version`).

### 2. Маршрутизация Chi + Huma v2 и OpenAPI 3.1

- **Конфигурация Huma v2**:
  - `cfg := huma.DefaultConfig("CTX Next Desk API", "1.0.0")`
  - `cfg.OpenAPIPath = "/api/openapi"` — публикует спецификацию OpenAPI 3.1 по пути `GET /api/openapi.json` (и `/api/openapi.yaml`).
  - `cfg.DocsPath = ""` — отключает встроенный HTML-просмотрщик со ссылками на внешние CDN, чтобы не нарушать строгий локальный CSP `default-src 'self'`.
  - `cfg.SchemasPath = ""` (или встроенные схемы без внешних зависимостей) и ограничение тела запроса `128 << 10` байт (128 КиБ).
- **Middleware безопасности на Chi** (до маршрутизации Huma и до декодирования тела):
  - На каждый ответ выставляются заголовки `Cache-Control: no-store`, `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.
  - Проверка `r.Host != host` -> HTTP `403`.
  - Для `/mcp`: запрет `Sec-Fetch-Site: cross-site`, проверка `Origin` (`""` или `"http://" + host`), лимит тела `128 << 10`.
  - Для `/api/*` (включая `/api/openapi.json`): запрет `Sec-Fetch-Site: cross-site`, обязательный заголовок `X-CTX-Desk: 1`, для `POST` обязательный `Origin: http://<host>`, лимит тела `128 << 10`.
- **Список JSON-маршрутов на Huma v2**:
  - Всегда доступны:
    - `GET /api/revision` -> `struct { Body int64 }` (сериализуется как скалярное число JSON, 100% совместимо с `ctx-agent` и `web/src/inbox.tsx`).
    - `GET /api/state` -> `struct { Body StateSnapshot }` (`merges`, `unblocks`, `project`, `data`, `repos`, `scope`, `mergeOrigin`).
    - `POST /api/action` -> вход `Command`, выход `actionResult`.
    - `POST /api/find` -> вход `{Query string}`, выход `[]viking.Hit` (обратная совместимость прежнего эндпоинта).
    - `POST /api/search` -> вход `{Query string}`, выход `SearchResponse` с сохранением кодов ответа `200 / 400 / 501 / 503`.
  - При `a.project != ""`:
    - `GET /api/knowledge` -> `{openspec.Library, sha, branch}` (`404 / 422 / 503`).
    - `GET /api/plan-diff/{id}` -> `{from, to, files}` (`404` при невалидном/отсутствующем `id`).
    - `GET /api/git/{sha}` -> `{target, branches}`.
    - `POST /api/git/merge` -> строгая проверка заголовка `Sec-Fetch-Site: same-origin`, `Content-Type: application/json`, запрет неизвестных полей и `confirm_l4: true`; выход `{merged, verified}`.
    - `POST /api/check-write` -> строгий разбор `writeRequest` с запретом неизвестных полей; выход `{allowed, rev, holder}`.
    - `POST /api/check-outcome` -> строгий разбор `checkOutcomeRequest`; выход с записанными проверками и новой ревизией.
- **Единый маппинг ошибок (`mapAPIError`)**:
  - `stale` / `pgx.ErrNoRows` -> `409 Conflict` (`huma.Error409Conflict(stale.Error())`)
  - `missingConfirmation` -> `422 Unprocessable Entity` (`huma.Error422UnprocessableEntity(...)`)
  - `problem` -> `400 Bad Request` (`huma.Error400BadRequest(p.Error())`)
  - Нарушение заголовков/политики доступа -> `403 Forbidden` (`huma.Error403Forbidden(...)`)
  - Прочие ошибки -> `500 Internal Server Error` (`huma.Error500InternalServerError("Не удалось обработать запись. Проверьте данные и обновите страницу.")`) с логированием только типа `%T` без утечки внутренних деталей БД/путей.

## Граничные случаи и риски

- **Существующая живая БД без `goose_db_version`**: при первом запуске `ctx-desk` на каталоге, созданном прежней версией, миграция `00001` видит существующую `ctx_next.desk_meta`, не пытается пересоздать схему `ctx_next` и таблицы, а миграция `00002` идемпотентно сверяет `reply` и `extensions.sql`. Повторный запуск не выполняет ни одной миграции.
- **Неизвестные поля в `POST /api/git/merge` и `POST /api/check-write`**: в Huma v2 на этих операциях сохраняется строгий запрет дополнительных полей (`additionalProperties: false` / валидация структуры), возвращающий `400` или `422` вместо молчаливого игнорирования.
- **Ошибки валидации Huma (422) vs ожидаемый 400**: клиенты `ctx-agent` и Web UI обрабатывают оба статуса (`400` и `422`) через единый парсер `application/problem+json`, а для бизнес-отказов `problem` сохраняется HTTP `400`.
- **Защита `/mcp` и статики UI**: маршруты `/`, `/files/{id}/{name}` и `/mcp` зарегистрированы напрямую на `chi.Router`, поэтому `GET /` возвращает `text/html` / `application/javascript`, `/files/{id}/{name}` возвращает `application/pdf`, а `/mcp` — нативный JSON-RPC 2.0 без вмешательства Huma.

## План проверки

1. `internal/desk/migrations_test.go`:
   - запуск `Open` / `OpenProject` на пустом каталоге (проверка применения всех миграций и записей в `ctx_next.goose_db_version`);
   - обновление предварительно созданной «легаси» БД без `goose_db_version` с сохранением всех данных, `desk_meta.schema_version = 1` и идемпотентным повторным открытием.
2. `internal/desk/http_test.go`:
   - проверка заголовков безопасности и `403` для всех маршрутов (включая `/api/openapi.json` и `/mcp`);
   - проверка `GET /api/openapi.json` (валидный OpenAPI `3.1`, наличие всех 11 JSON-путей `/api/*`, отсутствие `/files/*`, `/` и `/mcp`);
   - проверка маппинга ошибок `400 / 403 / 409 / 422 / 500`, скалярного ответа `/api/revision` и не-JSON маршрутов `/`, `/files/{id}/{name}`, `/mcp`.
3. `cmd/ctx-agent/inbox_test.go` и `web/test/model.test.ts`:
   - разбор `application/problem+json` и `text/plain` в `ctx-agent` и Web UI.
4. Полный прогон:
   - `go test -race ./internal/desk/... ./cmd/ctx-agent/...`
   - `cd web && bun test && bun run build`
   - `ctx-agent spec validate huma-chi-api-and-goose-migrations`

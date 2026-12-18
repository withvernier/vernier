# Задачи реализации

## R1: Версионированные миграции PostgreSQL на `goose/v3`

- [ ] Добавить `github.com/pressly/goose/v3 v3.30.2` в `go.mod` и `go.sum`.
- [ ] Создать `internal/desk/migrations.go` с изолированным `goose.Provider` (`ctx_next.goose_db_version`) и пронумерованными идемпотентными миграциями (`00001` базовая схема/таблицы, `00002` `reply` и `extensions.sql`).
- [ ] Интегрировать автоматический запуск миграций в `internal/desk/db.go` с сохранением `desk_meta.schema_version = 1`, проверки `desk_project` и совместимости с `backup`/`restore`.
- [ ] Добавить тесты в `internal/desk/migrations_test.go` (новая БД, обновление существующей БД без `goose_db_version`, идемпотентный повторный старт).

## R2: Перевод JSON API `ctx-desk` на Huma v2 + Chi и OpenAPI 3.1

- [ ] Добавить `github.com/danielgtaylor/huma/v2 v2.41.0` и `github.com/go-chi/chi/v5 v5.5.0` в `go.mod` и `go.sum`.
- [ ] Перевести корневой роутер в `internal/desk/http.go` на `chi.Router` с сохранением middleware безопасности, статики UI (`GET /`), выдачи PDF (`GET /files/{id}/{name}`) и `/mcp` вне Huma.
- [ ] Создать `internal/desk/api.go` и зарегистрировать все JSON-маршруты (`/api/state`, `/api/revision`, `/api/knowledge`, `/api/git/{sha}`, `/api/plan-diff/{id}`, `/api/action`, `/api/find`, `/api/search`, `/api/check-write`, `/api/check-outcome`, `/api/git/merge`) на Huma v2 с публикацией `GET /api/openapi.json` и единым маппингом ошибок `400/403/409/422/500`.
- [ ] Адаптировать обработчики в `internal/desk/knowledge.go`, `plan_diff.go`, `merge.go`, `writecheck.go`, `hook_checks.go`, `search.go` и расширить тесты в `internal/desk/http_test.go`.

## R3: Совместимость обработки ошибок `problem+json` в `ctx-agent` и Web UI

- [ ] Обновить `refusalReason` в `cmd/ctx-agent/client.go` для извлечения `detail` из `application/problem+json` с fallback на `text/plain` и добавить тест в `cmd/ctx-agent/inbox_test.go`.
- [ ] Обновить `api()` в `web/src/model.ts` для разбора `application/problem+json` с fallback на текст, добавить тест в `web/test/model.test.ts` и пересобрать `internal/desk/ui/app.js`.
- [ ] Прогнать `go test -race ./internal/desk/... ./cmd/ctx-agent/...`, `cd web && bun test && bun run build` и `ctx-agent spec validate huma-chi-api-and-goose-migrations`.

## Утверждённые пути записи

- **R1**: `openspec/changes/huma-chi-api-and-goose-migrations/`, `go.mod`, `go.sum`, `internal/desk/migrations.go`, `internal/desk/migrations_test.go`, `internal/desk/db.go`
- **R2**: `go.mod`, `go.sum`, `internal/desk/http.go`, `internal/desk/api.go`, `internal/desk/http_test.go`, `internal/desk/knowledge.go`, `internal/desk/plan_diff.go`, `internal/desk/merge.go`, `internal/desk/writecheck.go`, `internal/desk/hook_checks.go`, `internal/desk/search.go`
- **R3**: `cmd/ctx-agent/client.go`, `cmd/ctx-agent/inbox_test.go`, `web/src/model.ts`, `web/test/model.test.ts`, `internal/desk/ui/app.js`

# Задачи реализации CTX-184 (R1)

- [x] Добавить идемпотентные таблицы `desk_blobs`, `context_zones`, `run_telemetry` и индексы в `internal/desk/migrations.go` с сохранением совместимости версий goose.
- [x] Реализовать сервисный слой в `internal/desk/zones.go` и зарегистрировать маршруты Huma v2 в `internal/desk/api.go`: `/api/blobs`, `/api/blobs/{sha256}`, `/api/zones`, `/api/telemetry`, `/api/day`, `/api/sync/snapshot`.
- [x] Покрыть Go-тестами `internal/desk/zones_test.go` (дедупликация blobs, строгая изоляция `private`/`derived` в `GET /api/sync/snapshot`, детерминированность `snapshot_sha256`, телеметрия, режим «День»).
- [x] Реализовать компонент `web/src/day-view.tsx` и тесты `web/test/day-view.test.tsx`.
- [x] Проверить `go vet ./...`, `go test -race ./internal/desk/...`, `tsc --noEmit`, `bun test`, `ctx agent spec validate zones-blobs-telemetry-day-hub` и `ctx agent test-guard -worktree`.

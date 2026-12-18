# Задачи

- [x] Добавить миграцию `goose/v3` v3 (`ctx_next.desk_commands`) в `internal/desk/migrations.go`.
- [x] Реализовать двухфазный реестр команд в `internal/desk/commands.go` и подключить к `/api/action`, `/api/git/merge` и `GET /api/commands/{id}` в `internal/desk/api.go`.
- [x] Написать Go-тесты `internal/desk/commands_test.go` (идемпотентный повтор, конфликт `request_sha256`, статус `uncertain`, чтение `GET /api/commands/{id}`).
- [x] Реализовать хранение незавершённых команд в `sessionStorage` и проверку статуса в `web/src/command-queue.ts`, `web/src/model.ts`, `web/src/inbox.tsx`, добавить unit-тесты `web/test/command-queue.test.ts` и пересобрать `internal/desk/ui/app.js`.
- [x] Прогнать `go test ./internal/desk/...`, `bun test` и `ctx-agent spec validate`.

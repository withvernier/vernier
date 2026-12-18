# Задачи реализации

## R1: Серверный SSE-брокер и `GET /api/events` (`go-sse`) в `ctx-desk`

- [ ] Добавить `github.com/tmaxmax/go-sse v0.12.0` в `go.mod` и `go.sum`.
- [ ] Создать `internal/desk/sse.go` с брокером событий на `go-sse` (`sse.Server`, `sse.Joe`, `FiniteReplayer`, heartbeat, `Publish` и `Shutdown`).
- [ ] Смонтировать `GET /api/events` в `internal/desk/http.go` с политикой безопасности (`Host`, запрет `cross-site`/чужого `Origin`, допуск `X-CTX-Desk: 1` или `Sec-Fetch-Site: same-origin`) и снятием `WriteTimeout` через `http.ResponseController`.
- [ ] Интегрировать публикацию событий строго после коммита `desk_meta.rev` в `http.go`, `gitwatch.go`, `import.go`, `refresh.go`, `publication.go`, `hook_checks.go`, `mcp.go`, и подключить корректный `Shutdown` в `db.go` и `cmd/ctx-desk/main.go`.
- [ ] Добавить тесты в `internal/desk/sse_test.go` и `internal/desk/http_test.go`.

## R2: Подписка `ctx-agent watch` на `/api/events` с fallback на `/api/revision`

- [ ] Создать `cmd/ctx-agent/sse.go` с потоковым SSE-клиентом (`go-sse`, `Timeout: 0`, `X-CTX-Desk: 1`, `Last-Event-ID`).
- [ ] Переключить цикл ожидания `watch` в `cmd/ctx-agent/inbox.go` (и при необходимости хелперы `cmd/ctx-agent/client.go`) на `/api/events` с автоматическим откатом на polling `/api/revision` при разрыве или недоступности SSE.
- [ ] Добавить тесты мгновенного пробуждения и fallback в `cmd/ctx-agent/inbox_test.go`.

## R3: Подписка Почты в браузере (`EventSource`) с fallback на polling

- [ ] Создать `web/src/inbox-query.ts` с подпиской на same-origin `EventSource("/api/events")`, мгновенным обновлением состояния и безопасным fallback на polling.
- [ ] Подключить `web/src/inbox-query.ts` в `web/src/inbox.tsx`, добавить тесты в `web/test/inbox-query.test.ts` и пересобрать `internal/desk/ui/app.js`.
- [ ] Прогнать `go test -race ./internal/desk/... ./cmd/ctx-agent/...`, `cd web && bun test && bun run build` и `ctx-agent spec validate sse-live-events-and-instant-watch`.

## Утверждённые пути записи

- **R1**: `openspec/changes/sse-live-events-and-instant-watch/`, `go.mod`, `go.sum`, `internal/desk/sse.go`, `internal/desk/sse_test.go`, `internal/desk/http.go`, `internal/desk/http_test.go`, `internal/desk/db.go`, `internal/desk/gitwatch.go`, `internal/desk/import.go`, `internal/desk/refresh.go`, `internal/desk/publication.go`, `internal/desk/hook_checks.go`, `internal/desk/mcp.go`, `cmd/ctx-desk/main.go`
- **R2**: `cmd/ctx-agent/sse.go`, `cmd/ctx-agent/inbox.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/inbox_test.go`
- **R3**: `web/src/inbox-query.ts`, `web/src/inbox.tsx`, `web/test/inbox-query.test.ts`, `internal/desk/ui/app.js`

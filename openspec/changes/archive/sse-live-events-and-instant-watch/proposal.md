---
task: CTX-153
adrs:
  - ADR-0001
  - ADR-0002
  - ADR-0004
---
# Живой SSE-стрим `/api/events` в ctx-desk (`go-sse`) для мгновенного `ctx-agent watch` и обновлений Почты

## Why

Сейчас и клиент `ctx-agent watch`, и веб-интерфейс Почты (`web/src/inbox.tsx`) обнаруживают новые письма, решения и подтверждения Git через периодический polling `GET /api/revision` (каждую 1 секунду в CLI и каждые 4 секунды на активной вкладке браузера). Это создаёт лишнюю задержку реакции агента и пользователя, постоянную фоновую нагрузку на локальный сервер и PostgreSQL, а также не использует потоковую доставку событий после коммита транзакций `desk_meta.rev`.

Внедрение Server-Sent Events на базе `github.com/tmaxmax/go-sse` позволяет мгновенно пробуждать `ctx-agent watch` и обновлять очередь Почты сразу после фиксации изменений в PostgreSQL и срабатывания `gitwatch`, сохраняя полную отказоустойчивость за счёт автоматического fallback на polling `/api/revision`.

## What Changes

- **Сервер `ctx-desk` (`github.com/tmaxmax/go-sse v0.12.0`, `internal/desk/sse.go`, `internal/desk/http.go`, `cmd/ctx-desk/main.go`)**:
  - Добавляется локальный SSE-эндпоинт `GET /api/events` на базе `go-sse` с публикацией компактных событий обновления ревизии (новые письма, решения, подтверждения Git, результаты проверок), периодическим heartbeat, поддержкой `Last-Event-ID` и корректным завершением подписок при отмене контекста и остановке сервера.
  - Для `/api/events` снимается 25-секундный `WriteTimeout` через `http.ResponseController`, а политика безопасности разрешает локальных клиентов с `X-CTX-Desk: 1` и same-origin браузерный `EventSource` (`Sec-Fetch-Site: same-origin`) при строгом запрете `cross-site`, чужих `Origin` и нелокального `Host`.
  - Публикация событий встраивается строго **после успешного коммита** транзакций, инкрементирующих `desk_meta.rev` (`App.change`, `observeGit`, `ImportMail`, `refreshKnowledge`, `publishComment`, `recordCheckOutcome`, `mcpProposeNote`).
- **Клиент `ctx-agent watch` (`cmd/ctx-agent/sse.go`, `cmd/ctx-agent/inbox.go`, `cmd/ctx-agent/client.go`)**:
  - `watch` подписывается на `GET /api/events` через `go-sse` для мгновенного пробуждения при изменении ревизии, с автоматическим откатом на периодический опрос `/api/revision` при разрыве соединения или недоступности SSE-эндпоинта.
- **Почта в браузере (`web/src/inbox-query.ts`, `web/src/inbox.tsx`, `internal/desk/ui/app.js`)**:
  - Логика синхронизации выносится в `web/src/inbox-query.ts` и использует same-origin `EventSource("/api/events")` для мгновенного обновления очереди без 4-секундной задержки, с безопасным fallback на polling при ошибках или отсутствии `EventSource`.

## Impact

Изменения затрагивают компоненты C4 `desk` (`internal/desk/sse.go`, `http.go`, `db.go`, `gitwatch.go`, `import.go`, `refresh.go`, `publication.go`, `hook_checks.go`, `mcp.go`, `cmd/ctx-desk/main.go`), `agent` (`cmd/ctx-agent/sse.go`, `inbox.go`, `client.go`) и `mail-ui` (`web/src/inbox-query.ts`, `web/src/inbox.tsx`, `internal/desk/ui/app.js`).

Схема PostgreSQL не изменяется; семантика курсоров `inbox`/`watch`/`ack`, scoped-подписок (`--task`, `--run`), скрытия приватных писем (в SSE передаются только метаданные ревизии/события без содержимого писем) и fallback на `/api/revision` полностью сохраняются.

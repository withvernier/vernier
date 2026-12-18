# Архитектура: Живой SSE-стрим `/api/events` (`go-sse`) для `ctx-agent watch` и Почты

## Компоненты C4 и границы

- **`desk` (`internal/desk/sse.go`, `internal/desk/http.go`, `internal/desk/db.go`, `cmd/ctx-desk/main.go`)**:
  - `eventBroker` в `internal/desk/sse.go` инкапсулирует `sse.Server` и провайдер `sse.Joe` из `github.com/tmaxmax/go-sse v0.12.0` с ограниченным буфером повтора `sse.NewFiniteReplayer(128, false)` на едином топике `"events"`.
  - Публикует события `StreamEvent` (`rev`, `kind`, `task`, `letter`, `request`, `ts`) с SSE `EventID = strconv.FormatInt(rev, 10)` и `EventType = "update"`. Никакие тексты приватных писем, секреты или содержимое файлов в SSE не передаются — событие служит только мгновенным сигналом обновления с номером ревизии.
  - Фоновый heartbeat (по умолчанию каждые 15 секунд, настраиваемо в тестах) отправляет `EventType = "ping"` с текущей меткой времени для поддержания живых соединений и раннего обнаружения обрыва.
  - `App.Close()` и остановка `cmd/ctx-desk/main.go` вызывают `broker.Shutdown(ctx)` до `srv.Shutdown(ctx)`, чтобы активные SSE-хендлеры завершились немедленно без ожидания 8-секундного таймаута остановки.
- **`agent` (`cmd/ctx-agent/sse.go`, `cmd/ctx-agent/inbox.go`, `cmd/ctx-agent/client.go`)**:
  - `cmd/ctx-agent/sse.go` реализует подписку на `GET /api/events` с использованием `sse.Read` из `github.com/tmaxmax/go-sse v0.12.0` поверх отдельного потокового `*http.Client` с `Timeout: 0`, `Transport: &http.Transport{Proxy: nil}` и заголовками `X-CTX-Desk: 1`, `Origin: c.origin`, `Accept: text/event-stream`, `Last-Event-ID`.
  - `delivery()` в `cmd/ctx-agent/inbox.go` сохраняет первичное чтение `GET /api/state` (для мгновенной выдачи уже накопленных изменений) и переключает фазу ожидания на SSE-поток; при разрыве, ошибке сети или статусах `404/405/501` автоматически откатывается к polling `GET /api/revision` с backoff (1s..8s) и периодической попыткой повторного подключения к SSE.
- **`mail-ui` (`web/src/inbox-query.ts`, `web/src/inbox.tsx`, `internal/desk/ui/app.js`)**:
  - `web/src/inbox-query.ts` инкапсулирует подписку на `new EventSource("/api/events")` (same-origin) и адаптивный fallback на polling `/api/revision` (`POLL_INTERVAL_VISIBLE_MS` / `POLL_INTERVAL_HIDDEN_NOTIFY_MS`), а также обновление `state.merges` и обработку `visibilitychange`.
  - `web/src/inbox.tsx` использует хук/контроллер из `web/src/inbox-query.ts` вместо встроенного таймера polling.

## Точные версии библиотек

- `github.com/tmaxmax/go-sse v0.12.0`

## Детали реализации

### 1. Контракт `GET /api/events` и безопасность

- **Политика доступа**:
  - Native browser `EventSource` не умеет добавлять кастомный заголовок `X-CTX-Desk: 1`, но отправляет `Sec-Fetch-Site: same-origin` (в современных браузерах) и не отправляет чужой `Origin`.
  - Поэтому в `internal/desk/http.go` для `GET /api/events`:
    1. Обязательна проверка `r.Host == host` (защита от DNS-rebinding).
    2. Обязательный запрет `Sec-Fetch-Site` со значениями `cross-site` или `same-site`, а также любого непустого `Origin != "http://" + host` -> HTTP `403`.
    3. Допуск разрешается, если выполняется `r.Header.Get("X-CTX-Desk") == "1"` (CLI `ctx-agent`) **либо** `r.Header.Get("Sec-Fetch-Site") == "same-origin"` (same-origin браузерный `EventSource`); остальные запросы отклоняются с HTTP `403`.
    4. Для `/api/events` middleware не перезаписывает `Content-Type` на `application/json` (используется `text/event-stream`).
- **Снятие `WriteTimeout` на длинном потоке**:
  - В `cmd/ctx-desk/main.go` у `http.Server` задан `WriteTimeout: 25 * time.Second`. Внутри обработчика `GET /api/events` до передачи управления `go-sse` выполняется `http.NewResponseController(w).SetWriteDeadline(time.Time{})`, чтобы длительное SSE-соединение не обрывалось через 25 секунд при сохранении таймаута для обычных API-запросов.
- **Начальное событие и реплей**:
  - При установке соединения клиент получает текущую ревизию (событие `event: update`, `id: <rev>`, `data: {"rev":<rev>,"kind":"connected","ts":"..."}`), либо реплей пропущенных событий из `FiniteReplayer` при наличии `Last-Event-ID`.

### 2. Точки публикации после коммита `desk_meta.rev`

Публикация в `eventBroker` выполняется строго **после** успешного возврата `pgx.BeginFunc` (откатившиеся транзакции никогда не публикуют события):

1. `internal/desk/http.go` (`App.change`): `kind` определяется по `Command.Action` (`"mail"`, `"decision"`, `"revision"`), передаются `rev`, `task`, `letter`, `request`.
2. `internal/desk/gitwatch.go` (`App.observeGit`): при `RowsAffected() > 0` и увеличении `desk_meta.rev` публикуется `kind: "git"`.
3. `internal/desk/import.go` (`App.ImportMail`): при импорте новых `.eml` публикуется `kind: "mail"`.
4. `internal/desk/refresh.go` (`App.refreshKnowledge`): при создании предложения обновления знаний публикуется `kind: "mail"`.
5. `internal/desk/publication.go` (`App.publishComment`): при фиксации отправки комментария Jira публикуется `kind: "decision"`.
6. `internal/desk/hook_checks.go` (`App.recordCheckOutcome`): при записи исхода проверок публикуется `kind: "check"`.
7. `internal/desk/mcp.go` (`App.mcpProposeNote`): при создании pending-письма через MCP публикуется `kind: "mail"`.

### 3. `ctx-agent watch` и fallback

- В `cmd/ctx-agent/inbox.go`:
  - `watch` сначала вызывает `c.read(ctx)` и `c.inboxFor(s, sub)`. Если есть неподтверждённые изменения (`ready == true`), возвращается сразу без открытия SSE.
  - Если изменений нет, запускается ожидание следующей ревизии: сначала через SSE-поток `GET /api/events` (с `Last-Event-ID: <last>`). Как только приходит событие `update` с `rev > last` (или срабатывает 30-секундный safety-таймер `refresh`), клиент немедленно перечитывает `GET /api/state`, проверяет неизменность проекта и вызывает `c.inboxFor(s, sub)`.
  - При ошибке подключения, разрыве потока или статусе `404/405/501` клиент без выхода из `watch` переключается на цикл опроса `GET /api/revision` с backoff (1s..8s) и после окна охлаждения повторно пробует открыть SSE.
  - Все гарантии `ADR-0004` (атомарный курсор, scoped `--task`/`--run`, контроль смены проекта, `--timeout`) сохраняются без изменений.

### 4. Web UI (`web/src/inbox-query.ts`)

- `createInboxLiveSync` открывает `new EventSource("/api/events")` (если `EventSource` доступен в окружении).
- На событие `update`: разбирает JSON `{ rev, kind }`; если `!lock.current` и (`rev > currentRev` или `kind === "git"`), при видимой вкладке (или активных фоновых уведомлениях `pollNotify`) сразу загружает `api<State>("state")` и применяет состояние (если `fresh.data.rev > old.data.rev` или изменился `merges`).
- При `onerror`: закрывает проблемный `EventSource`, активирует fallback-polling (`POLL_INTERVAL_VISIBLE_MS` / `POLL_INTERVAL_HIDDEN_NOTIFY_MS`) и планирует попытку переподключения SSE с ограниченным backoff (например 3s -> 15s -> 30s).
- При возврате на вкладку (`visibilitychange`) и наличии `state.merges?.length` сохраняется сверка состояния Git. При размонтировании закрывает `EventSource` и очищает все таймеры.

## Граничные случаи и риски

- **Откат транзакции PostgreSQL**: если `pgx.BeginFunc` вернул ошибку (например, конфликт `stale` или ошибка валидации), `publishEvent` не вызывается — подписчики не получают ложных ревизий.
- **Гонка между начальным `GET /api/state` и подпиской на `/api/events`**: клиент передаёт `Last-Event-ID: <last>` либо получает стартовое событие с текущей `rev` из БД; если за время между чтением `state` и открытием SSE ревизия уже выросла (`event.rev > last`), пробуждение происходит мгновенно.
- **Приватность**: события SSE содержат только `rev`, `kind` и публичные числовые идентификаторы без заголовков и тел приватных писем.
- **Скрытая вкладка браузера**: когда вкладка скрыта и браузерные уведомления выключены, `inbox-query.ts` не спамит `GET /api/state` на каждое событие, а синхронизируется при `visibilitychange`.

## План проверки

1. `internal/desk/sse_test.go` и `internal/desk/http_test.go`:
   - мгновенная доставка события `update` после `POST /api/action` и после `observeGit`;
   - отсутствие события при откате транзакции (`409 stale` / `400`);
   - доставка `ping` heartbeat, реплей по `Last-Event-ID`, чистое завершение при отмене контекста и `Shutdown`;
   - проверка политики безопасности `/api/events`: `200` при `X-CTX-Desk: 1` и при `Sec-Fetch-Site: same-origin`, `403` при `Sec-Fetch-Site: cross-site`, чужом `Origin`, нелокальном `Host` и при отсутствии обоих признаков.
2. `cmd/ctx-agent/inbox_test.go`:
   - мгновенное пробуждение `ctx-agent watch` через SSE (без ожидания секундного интервала);
   - автоматический fallback `watch` на `/api/revision` при ответе `404` на `/api/events` и при обрыве SSE-потока.
3. `web/test/inbox-query.test.ts`:
   - мгновенное обновление состояния по событию `EventSource`, безопасный fallback на polling при `onerror` и при отсутствии `EventSource`, очистка ресурсов при размонтировании.
4. Полный прогон:
   - `go test -race ./internal/desk/... ./cmd/ctx-agent/...`
   - `cd web && bun test && bun run build`
   - `ctx-agent spec validate sse-live-events-and-instant-watch`

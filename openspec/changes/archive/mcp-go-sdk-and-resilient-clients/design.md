# Архитектура: Официальный MCP Go SDK (`/mcp`) и отказоустойчивые клиенты OpenViking / Jira

## Компоненты C4 и границы

- **`desk` (`internal/desk/mcp.go`, `internal/desk/http.go`)**:
  - `App.newMCPServer()` создаёт `*mcp.Server` из `github.com/modelcontextprotocol/go-sdk v1.9.0` (`mcp.NewServer(&mcp.Implementation{Name: "ctx-desk", Version: "1.0.0"}, nil)`) и регистрирует строго 6 инструментов через `mcp.AddTool`:
    1. `sdd_get_spec` (read-only: `capability`, опциональный `change`)
    2. `sdd_get_adr` (read-only: `id` формата `ADR-NNNN`)
    3. `sdd_list_adrs` (read-only: опциональный `status`)
    4. `sdd_get_context_pack` (read-only: опциональные `query`, `task`, `capability`)
    5. `sdd_search_context` (read-only: обязательный `query`)
    6. `sdd_propose_note` (ограниченная запись: `title`, `body`, `provenance`, `endorsed`, `source`; создаёт только входящее письмо `status='pending'` с проверкой `viking.CheckWriteProvenance`).
  - `App.mcpHandler()` монтирует `mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})`.
  - В `internal/desk/http.go` все проверки безопасности `/mcp` (`Host == host`, запрет `Sec-Fetch-Site: cross-site`, `Origin == "" || Origin == "http://"+host`, лимит тела `128 << 10`) выполняются **до** вызова SDK-хендлера.
- **`viking` (`internal/viking/circuit_breaker.go`, `internal/viking/viking.go`)**:
  - `CircuitBreaker` в `internal/viking/circuit_breaker.go` переводится на `github.com/sony/gobreaker/v2 v2.4.0` (`gobreaker.TwoStepCircuitBreaker[any]` / `gobreaker.CircuitBreaker[SearchResult]`) с сохранением потокобезопасных состояний `Closed -> Open -> HalfOpen -> Closed`, порога `DefaultFailureThreshold = 3`, окна `DefaultCooldown = 30s` и `ErrCircuitOpen`.
  - В `internal/viking/viking.go` вызов `searchOpenViking` оборачивается в `backoff.Retry` из `github.com/cenkalti/backoff/v5 v5.0.3` с ограниченным числом попыток и жёстким таймаутом.
- **`jira` (`internal/jira/client.go`)**:
  - `Client.PostComment` оборачивается в `backoff.Retry` из `github.com/cenkalti/backoff/v5 v5.0.3` с детектором отправки запроса `httptrace.ClientTrace.WroteRequest` для строгой защиты от дублирования комментариев.

## Точные версии библиотек

- `github.com/modelcontextprotocol/go-sdk v1.9.0`
- `github.com/sony/gobreaker/v2 v2.4.0`
- `github.com/cenkalti/backoff/v5 v5.0.3`

## Детали реализации

### 1. Официальный MCP Go SDK на `/mcp`

- **Регистрация инструментов**:
  - Для каждого из 6 инструментов определяются типизированные Go-структуры аргументов с `json` и `jsonschema` тегами (`mcp.AddTool[In, Out]` автоматически генерирует строгие JSON Schema для `tools/list` и валидирует входные аргументы до вызова обработчика).
  - Для 5 read-only инструментов задаются аннотации `ReadOnlyHint: true`, `DestructiveHint: ptr(false)`, `IdempotentHint: true`, `OpenWorldHint: ptr(false)`. Для `sdd_propose_note`: `ReadOnlyHint: false`, `DestructiveHint: ptr(false)`, `IdempotentHint: false`, `OpenWorldHint: ptr(false)`.
  - Ошибки предметной области (например, невалидный `capability`, отсутствующий ADR, отказ `CheckWriteProvenance` для `untrusted_external` без `endorsed: true`) возвращаются как `CallToolResult{IsError: true, Content: ...}` с кодом и текстом, не паникуя и не обрывая сессию.
- **Совместимость заголовков Streamable HTTP**:
  - `mcp.StreamableHTTPHandler` в `go-sdk v1.9.0` проверяет наличие `Content-Type: application/json` и `Accept`, включающего `application/json` и `text/event-stream`.
  - Чтобы обеспечить 100% совместимость как со стандартными MCP-клиентами (включая `mcp.StreamableClientTransport` из `go-sdk`), так и с минимальными локальными JSON-RPC клиентами, тонкий адаптер в `internal/desk/mcp.go` для `POST /mcp` нормализует пустой или `application/json` / `*/*` заголовок `Accept` в `application/json, text/event-stream` (и при отсутствии `Content-Type` выставляет `application/json`) перед передачей в `StreamableHTTPHandler`.
  - Заголовок `MaxBytesReader` (128 КиБ) проверяется до SDK, возвращая `413 Request Entity Too Large` при переполнении.
  - В `Stateless: true` режиме `GET /mcp` возвращает `405 Method Not Allowed`, а для `DELETE /mcp` сохраняется явный ответ `204 No Content` (или стандартное поведение без состояния).
- **Принцип минимальных привилегий**:
  - В списке `tools/list` отсутствуют инструменты утверждения планов/результатов, слияния Git, публикации в Jira или изменения существующих записей.

### 2. `sony/gobreaker/v2` и `cenkalti/backoff/v5` в `internal/viking/`

- **Circuit Breaker на `gobreaker/v2`**:
  - `NewCircuitBreaker(cfg BreakerConfig)` создаёт `gobreaker.TwoStepCircuitBreaker[any]` (или `gobreaker.CircuitBreaker[SearchResult]`) с настройками:
    - `Name: "openviking"`
    - `MaxRequests: 1` (ровно один пробный запрос в `HalfOpen`)
    - `Timeout: cooldown` (по умолчанию `DefaultCooldown = 30s`)
    - `ReadyToTrip: func(c gobreaker.Counts) bool { return c.ConsecutiveFailures >= uint32(threshold) }` (по умолчанию `threshold = DefaultFailureThreshold = 3`)
    - `IsSuccessful: func(err error) bool { return err == nil || errors.Is(err, ErrBadQuery) }`
  - Маппинг состояний: `gobreaker.StateClosed -> StateClosed`, `gobreaker.StateOpen -> StateOpen`, `gobreaker.StateHalfOpen -> StateHalfOpen`. Ошибки `gobreaker.ErrOpenState` и `gobreaker.ErrTooManyRequests` преобразуются в `ErrCircuitOpen`, что мгновенно активирует локальный BM25 fallback (`degraded: true`) в `viking.go` и `desk/search.go`.
  - Примечание по тестированию: `gobreaker/v2` использует системные часы `time.Now()`, поэтому юнит-тесты переходов `Closed -> Open -> HalfOpen -> Closed` в `internal/viking/circuit_breaker_test.go` используют короткий `Cooldown` (например, `25ms`) без `sleep` на секунды.
- **Ограниченные ретраи `backoff/v5` в `internal/viking/viking.go`**:
  - Один вызов `searchOpenViking` выполняет `backoff.Retry(ctx, op, backoff.WithBackOff(exp), backoff.WithMaxTries(3), backoff.WithMaxElapsedTime(3*time.Second))`, где `exp := backoff.NewExponentialBackOff()` с `InitialInterval: 100 * time.Millisecond`, `MaxInterval: 500 * time.Millisecond`.
  - Классификация ошибок:
    - `HTTP 400` (`ErrBadQuery`) -> `backoff.Permanent(ErrBadQuery)` (без ретраев, breaker не инкрементирует сбой).
    - `ctx.Err() != nil` (`context.Canceled` / `context.DeadlineExceeded`) -> `backoff.Permanent(ctx.Err())` (без ретраев).
    - Временный сетевой сбой или `HTTP 429 / 502 / 503 / 504 / 5xx` -> ретрай до исчерпания `MaxTries` / `MaxElapsedTime`.
  - **Взаимодействие retry и circuit breaker**: цикл `backoff.Retry` выполняется *внутри* одного прохода `breaker.Execute(...)`, поэтому один пользовательский запрос, исчерпавший ретраи, фиксируется как **1** сбой в `gobreaker`, а не мгновенно размыкает контур с первого же вызова. При открытом контуре ретраи не запускаются вовсе — сразу работает BM25 fallback (`degraded: true`).

### 3. Идемпотентные ограниченные ретраи `backoff/v5` в `internal/jira/client.go`

- **Строгая защита от дублирования комментариев (`ADR-0001`)**:
  - Перед каждой попыткой в `PostComment` создаётся `httptrace.ClientTrace` с флагом `var wroteRequest atomic.Bool`, устанавливаемым в колбэке `WroteRequest`.
  - `backoff.Retry` вызывается с `backoff.WithBackOff(exp)` (`InitialInterval: 150ms`, `MaxInterval: 1s`, настраивается для быстрых тестов), `backoff.WithMaxTries(3)` и `backoff.WithMaxElapsedTime(8*time.Second)` (при пер-запросном `http.Client.Timeout = 5s` и соблюдении `ctx`).
  - **Разрешён повтор ТОЛЬКО в трёх безопасных случаях**:
    1. Ошибка `c.http.Do(req)` при `!wroteRequest.Load()` (запрос не был отправлен на сервер — например, отказ TCP-подключения или временный сетевой сбой до записи байтов) и `ctx.Err() == nil`.
    2. Явный ответ `HTTP 429 Too Many Requests`: если задан числовой `Retry-After` (в разумных пределах, например <= 3s), передаётся `backoff.RetryAfter(sec)`, иначе используется экспоненциальный backoff.
    3. Явный ответ `HTTP 503 Service Unavailable` (сервер отклонил запрос до создания комментария).
  - **Немедленный `backoff.Permanent` (строго 1 попытка, БЕЗ ретрая)**:
    - Невалидный ключ задачи или тело (`ValidateComment`).
    - Редиректы (`3xx`, `CheckRedirect` по-прежнему возвращает `http.ErrUseLastResponse`).
    - Ошибки `400`, `401`, `403`, `404`, `500`, неожиданный `200`, неполный/невалидный JSON в `201`.
    - Любая ошибка I/O или таймаут **после** того, как `wroteRequest.Load() == true` (например, сервер принял тело и разорвал соединение до отправки ответа — сохраняется инвариант `TestResponseLostAfterRead`: статус остаётся `unknown`, дубликата комментария не возникает).
  - Тексты ошибок по-прежнему **никогда** не содержат `token`, `issue`, `baseURL` или `body` комментария.

## Граничные случаи и риски

- **Различие `429` и `500` в `jira/client_test.go`**: существующий тест `TestFailureNeverFollowsRedirectOrRetries` ранее проверял `calls == 1` в том числе для `429`. В R3 этот тест явно разделяется на две группы: (а) не-повторяемые статусы и post-write разрывы (`302`, `307`, `400`, `401`, `403`, `404`, `500`, `200`, невалидный `201`, `TestResponseLostAfterRead`), где строго `calls == 1`; и (б) безопасные временные отказы (`429`, `503`, pre-write ошибка соединения), где выполняется не более `MaxTries` попыток с экспоненциальным backoff и успешным восстановлением при 201 на повторной попытке.
- **Конкурентный доступ к `/mcp` и `viking.Client`**: `mcp.Server`, `gobreaker` и `BM25Index` потокобезопасны и проверяются под `go test -race`.
- **Отмена контекста во время ожидания backoff**: `backoff.Retry(ctx, ...)` немедленно прерывает ожидание при `ctx.Done()` и возвращает `ctx.Err()`.

## План проверки

1. `internal/desk/mcp_test.go` и `internal/desk/http_test.go`:
   - интеграционный тест с официальным клиентом `mcp.NewClient` + `mcp.StreamableClientTransport` из `go-sdk` (вызов `Initialize`, `ListTools`, `CallTool` для всех 6 инструментов);
   - совместимость с простыми JSON-RPC POST-запросами, проверка схем аргументов, `sdd_propose_note` (статус `pending`, no-write-up для `untrusted_external` без `endorsed`), запрет `cross-site` / чужого `Origin` / `Host` (403) и лимит 128 КиБ (413).
2. `internal/viking/circuit_breaker_test.go`, `internal/viking/viking_test.go`, `internal/desk/search_test.go`:
   - переходы `gobreaker/v2` (`Closed -> Open -> HalfOpen -> Closed`) и конкурентная гонка под `-race`;
   - ретраи OpenViking при временных 503/сетевых сбоях и успешное восстановление на 2-й попытке, отсутствие ретраев при `400 Bad Request` (`ErrBadQuery`) и `context.Canceled`, переключение на BM25 fallback (`degraded: true`) при исчерпании попыток или разомкнутом breaker.
3. `internal/jira/client_test.go` и `internal/desk/features_test.go`:
   - ретраи `backoff/v5` при `HTTP 429` / `HTTP 503` (восстановление на 2-й попытке и ограничение `MaxTries` при постоянном 503 без утечки токена/URL);
   - строго 1 попытка при `302/307/400/401/403/404/500/200`/невалидном `201` и при потере соединения после отправки тела (`TestResponseLostAfterRead`).
4. Полный прогон:
   - `go test -race ./internal/desk/... ./internal/viking/... ./internal/jira/...`
   - `ctx-agent spec validate mcp-go-sdk-and-resilient-clients`

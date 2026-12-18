---
task: CTX-152
adrs:
  - ADR-0001
  - ADR-0004
  - ADR-0005
---
# Перевод `/mcp` на официальный MCP Go SDK и OpenViking/Jira на `gobreaker/v2` + `backoff/v5`

## Why

Встроенный MCP-сервер `internal/desk/mcp.go` сейчас реализует транспорт JSON-RPC 2.0, диспетчеризацию методов и JSON-схемы инструментов вручную (~750 строк бойлерплейта), что усложняет сопровождение совместимости со спецификацией MCP Streamable HTTP. Одновременно `internal/viking/circuit_breaker.go` содержит самописный автомат состояний circuit breaker, а кратковременные сетевые сбои при обращении к OpenViking и безопасных (до отправки / 429 / 503) отказах Jira не обрабатываются ограниченными ретраями с экспоненциальным backoff.

Перевод `/mcp` на официальный `github.com/modelcontextprotocol/go-sdk`, замена ручного circuit breaker на `github.com/sony/gobreaker/v2` и внедрение ограниченных ретраев `github.com/cenkalti/backoff/v5` заменяют самописную инфраструктуру проверенными библиотеками, сохраняя принцип минимальных привилегий, provenance no-write-up, локальный BM25 fallback (`degraded: true`) и строгие гарантии идемпотентности Jira.

## What Changes

- **Встроенный MCP-сервер (`github.com/modelcontextprotocol/go-sdk v1.9.0`, `internal/desk/mcp.go`, `internal/desk/http.go`)**:
  - Ручной JSON-RPC роутер заменяется на `mcp.Server` и `mcp.NewStreamableHTTPHandler` (`Stateless: true, JSONResponse: true`) из официального Go SDK.
  - Все 6 инструментов (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`, `sdd_propose_note`) регистрируются через типизированный `mcp.AddTool` с декларативными Go-структурами ввода/вывода, аннотациями `ToolAnnotations`, проверкой provenance no-write-up, без автоодобрения, без публикаций в Jira и без прямой записи в Git.
  - Сохраняется защита `/mcp` в `internal/desk/http.go` от cross-site запросов (`Sec-Fetch-Site: cross-site`), чужих `Origin`, DNS-rebinding (`Host`) и превышения лимита тела 128 КиБ до передачи запроса в SDK.
- **Отказоустойчивость `internal/viking/` (`github.com/sony/gobreaker/v2 v2.4.0` + `github.com/cenkalti/backoff/v5 v5.0.3`)**:
  - Ручной circuit breaker в `internal/viking/circuit_breaker.go` переводится на потокобезопасный `gobreaker` с переходами `Closed -> Open -> HalfOpen -> Closed`, подсчётом последовательных сбоев и исключением `ErrBadQuery` из аварийных отказов, с сохранением локального BM25 fallback (`degraded: true`).
  - В `internal/viking/viking.go` добавляются ограниченные ретраи с экспоненциальным backoff (`backoff.Retry`) для временных сетевых и 5xx/429 сбоев OpenViking (без ретраев для `ErrBadQuery`, `ErrCircuitOpen` и отменённого контекста, со строгим общим бюджетом времени).
- **Отказоустойчивость `internal/jira/` (`github.com/cenkalti/backoff/v5 v5.0.3`)**:
  - В `internal/jira/client.go` добавляются ограниченные ретраи с экспоненциальным backoff **исключительно** для гарантированно безопасных с точки зрения идемпотентности отказов: сбои подключения до отправки тела запроса (отслеживается через `httptrace.ClientTrace.WroteRequest`) и явные отказы перегрузки `HTTP 429` / `HTTP 503`.
  - Любые редиректы (`3xx`), клиентские ошибки (`400/401/403/404`), `HTTP 500`, невалидные ответы `201` и любые сетевые ошибки/таймауты **после** отправки тела запроса (`WroteRequest` сработал) немедленно заворачиваются в `backoff.Permanent` — повтор запрещён, статус доставки остаётся `unknown`.

## Impact

Изменения затрагивают компоненты C4 `desk` (`internal/desk/mcp.go`, `internal/desk/http.go`), `viking` (`internal/viking/circuit_breaker.go`, `internal/viking/viking.go`) и `jira` (`internal/jira/client.go`), а также соответствующие тесты и `go.mod`/`go.sum`.

Схема PostgreSQL, `gitcheck`, CLI `ctx-agent` и Web UI Почты не требуют изменений. Все инварианты безопасности (`ADR-0001`, `ADR-0004`, `ADR-0005`), включая запрет дублирования комментариев Jira при неизвестном исходе и запрет записи `untrusted_external` без `Endorsed`, сохраняются.

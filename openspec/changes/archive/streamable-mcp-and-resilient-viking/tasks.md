# Задачи реализации

## R1: Отказоустойчивый `internal/viking/` (circuit breaker, path traversal, BM25 fallback, provenance) и `desk/search.go`

- [ ] Создать `internal/viking/circuit_breaker.go` с потокобезопасным автоматом `Closed`/`Open`/`HalfOpen` и покрыть тестами в `internal/viking/circuit_breaker_test.go`.
- [ ] Создать `internal/viking/bm25.go` с потокобезопасным локальным индексом Okapi BM25 поверх OpenSpec/ADR и покрыть тестами в `internal/viking/bm25_test.go`.
- [ ] Создать `internal/viking/provenance.go` с проверкой no-write-up (`untrusted_external` без `Endorsed` отклоняется) и тестами в `internal/viking/provenance_test.go`.
- [ ] Усилить валидацию `viking://resources/` против path traversal, интегрировать circuit breaker и `Degraded` в `internal/viking/viking.go` и `internal/desk/search.go`, обновить `internal/viking/viking_test.go` и `internal/desk/search_test.go`.

## R2: Встроенный Streamable HTTP MCP-сервер `/mcp` в `ctx-desk`

- [ ] Создать `internal/desk/mcp.go` с обработчиком Streamable HTTP JSON-RPC 2.0 и 6 инструментами least privilege (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`, `sdd_propose_note` с provenance no-write-up).
- [ ] Смонтировать `/mcp` в `internal/desk/http.go` с защитой от cross-site и DNS-rebinding и лимитом тела запроса.
- [ ] Добавить тесты в `internal/desk/mcp_test.go` и `internal/desk/http_test.go`.
- [ ] Прогнать `go test -race ./internal/viking/... ./internal/desk/...` и `ctx-agent spec validate streamable-mcp-and-resilient-viking`.

## Утверждённые пути записи

- **R1**: `openspec/changes/streamable-mcp-and-resilient-viking/`, `internal/viking/viking.go`, `internal/viking/viking_test.go`, `internal/viking/circuit_breaker.go`, `internal/viking/circuit_breaker_test.go`, `internal/viking/bm25.go`, `internal/viking/bm25_test.go`, `internal/viking/provenance.go`, `internal/viking/provenance_test.go`, `internal/desk/search.go`, `internal/desk/search_test.go`
- **R2**: `internal/desk/mcp.go`, `internal/desk/mcp_test.go`, `internal/desk/http.go`, `internal/desk/http_test.go`

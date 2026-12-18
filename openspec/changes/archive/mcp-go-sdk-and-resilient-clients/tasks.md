# Задачи реализации

## R1: Перевод `/mcp` на официальный `modelcontextprotocol/go-sdk v1.9.0`

- [ ] Добавить `github.com/modelcontextprotocol/go-sdk v1.9.0` в `go.mod` и `go.sum`.
- [ ] Переписать `internal/desk/mcp.go` на `mcp.Server` + `mcp.NewStreamableHTTPHandler` (`Stateless: true, JSONResponse: true`) и зарегистрировать 6 типизированных инструментов (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`, `sdd_propose_note`) с принципом минимальных привилегий и проверкой provenance no-write-up.
- [ ] Сохранить защитный периметр `/mcp` в `internal/desk/http.go` (`Host`, `Sec-Fetch-Site`, `Origin`, лимит 128 КиБ) до передачи в SDK-хендлер.
- [ ] Обновить и расширить тесты в `internal/desk/mcp_test.go` (включая проверку официальным `mcp.StreamableClientTransport`) и `internal/desk/http_test.go`.

## R2: Отказоустойчивый `internal/viking/` на `sony/gobreaker/v2` и `cenkalti/backoff/v5`

- [ ] Добавить `github.com/sony/gobreaker/v2 v2.4.0` и `github.com/cenkalti/backoff/v5 v5.0.3` в `go.mod` и `go.sum`.
- [ ] Заменить ручной circuit breaker в `internal/viking/circuit_breaker.go` на `sony/gobreaker/v2` с сохранением потокобезопасных состояний, `ErrCircuitOpen` и BM25 fallback (`degraded: true`).
- [ ] Добавить ограниченные экспоненциальные ретраи (`cenkalti/backoff/v5`) для временных сбоев OpenViking в `internal/viking/viking.go` без ретраев для `ErrBadQuery`, `ErrCircuitOpen` и отменённого контекста.
- [ ] Обновить и дополнить тесты в `internal/viking/circuit_breaker_test.go`, `internal/viking/viking_test.go` и `internal/desk/search_test.go`.

## R3: Ограниченные идемпотентные ретраи `cenkalti/backoff/v5` в `internal/jira/`

- [ ] Убедиться в наличии `github.com/cenkalti/backoff/v5 v5.0.3` в `go.mod` и `go.sum`.
- [ ] Внедрить ограниченные экспоненциальные ретраи в `internal/jira/client.go` только для pre-write ошибок подключения (`!WroteRequest`) и явных `HTTP 429` / `HTTP 503`, гарантируя немедленный `backoff.Permanent` для редиректов, 4xx, 500, невалидных 201 и post-write разрывов.
- [ ] Обновить тесты в `internal/jira/client_test.go` и проверить сценарии публикации в `internal/desk/features_test.go`.
- [ ] Прогнать `go test -race ./internal/desk/... ./internal/viking/... ./internal/jira/...` и `ctx-agent spec validate mcp-go-sdk-and-resilient-clients`.

## Утверждённые пути записи

- **R1**: `openspec/changes/mcp-go-sdk-and-resilient-clients/`, `go.mod`, `go.sum`, `internal/desk/mcp.go`, `internal/desk/mcp_test.go`, `internal/desk/http.go`, `internal/desk/http_test.go`
- **R2**: `go.mod`, `go.sum`, `internal/viking/circuit_breaker.go`, `internal/viking/circuit_breaker_test.go`, `internal/viking/viking.go`, `internal/viking/viking_test.go`, `internal/desk/search_test.go`
- **R3**: `go.mod`, `go.sum`, `internal/jira/client.go`, `internal/jira/client_test.go`, `internal/desk/features_test.go`

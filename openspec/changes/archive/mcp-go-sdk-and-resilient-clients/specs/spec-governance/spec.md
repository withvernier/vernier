# spec-governance Delta Specification

## ADDED Requirements

### Requirement: Встроенный MCP-сервер `/mcp` на официальном `modelcontextprotocol/go-sdk`

Локальный сервер `ctx-desk` SHALL обслуживать эндпоинт `/mcp` через официальный Streamable HTTP транспорт из `github.com/modelcontextprotocol/go-sdk` с типизированными схемами ровно 6 инструментов (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`, `sdd_propose_note`), сохраняя принцип минимальных привилегий, provenance no-write-up и защиту от межсайтовых запросов до передачи запроса в SDK.

#### Scenario: Взаимодействие официального MCP-клиента с `/mcp` и проверка минимальных привилегий

- **WHEN** MCP-клиент подключается к `/mcp` через Streamable HTTP, запрашивает список инструментов и вызывает read-only инструменты или `sdd_propose_note`
- **THEN** сервер возвращает типизированные схемы ровно 6 инструментов, read-only вызовы возвращают актуальные данные OpenSpec/ADR/C4/поиска, а `sdd_propose_note` создаёт только `pending`-письмо и отклоняет `untrusted_external` без `endorsed: true`

#### Scenario: Блокировка межсайтовых и некорректных запросов до SDK

- **WHEN** на `/mcp` поступает запрос с `Sec-Fetch-Site: cross-site`, чужим `Origin`, нелокальным `Host` или телом более 128 КиБ
- **THEN** сервер отклоняет межсайтовый или чужой запрос с HTTP 403, а превышение лимита тела — с HTTP 413 до вызова обработчика MCP SDK

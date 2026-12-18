## ADDED Requirements

### Requirement: Встроенный Streamable HTTP MCP-сервер (/mcp) по принципу least privilege

Сервер `ctx-desk` SHALL предоставлять локальный Streamable HTTP MCP эндпоинт `/mcp` (JSON-RPC 2.0) со строго ограниченным набором read-only инструментов (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`) и инструментом предложения заметки `sdd_propose_note` без операций автоодобрения, слияния и внешней публикации.

#### Scenario: MCP-клиент читает спецификации, ADR и context pack через /mcp

- **WHEN** MCP-клиент выполняет `initialize`, `tools/list` и `tools/call` для `sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs` и `sdd_get_context_pack` по адресу `/mcp`
- **THEN** сервер возвращает актуальные спецификации, ADR и контекстный пакет проекта в формате JSON-RPC 2.0 без изменения состояния задач и репозитория

#### Scenario: Эндпоинт /mcp защищён от cross-site и нелокальных запросов

- **WHEN** на `/mcp` приходит HTTP-запрос с заголовком `Sec-Fetch-Site: cross-site` или сторонним `Host`/`Origin`
- **THEN** сервер отклоняет запрос со статусом 403 до разбора тела JSON-RPC

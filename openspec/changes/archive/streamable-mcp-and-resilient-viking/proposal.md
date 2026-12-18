---
task: CTX-138
adrs:
  - ADR-0004
  - ADR-0005
---
# Встроенный Streamable HTTP MCP (/mcp) и отказоустойчивый OpenViking (circuit breaker + BM25 fallback)

## Why

Агенты `agy` и `codex` сейчас обращаются к контексту CTX Next исключительно через shell-команды `ctx-agent`, что усложняет стандартизированное чтение спецификаций, ADR и поиск знаний из инструментов MCP. Одновременно при недоступности или деградации OpenViking поиск через `ctx-desk` сразу возвращает ошибку 503 без локального резервного поиска по каталогу OpenSpec/ADR, без защиты circuit breaker от каскадных задержек и без provenance-барьера no-write-up перед записью.

## What Changes

- В `internal/viking/` добавляются:
  - потокобезопасный circuit breaker (состояния `Closed`, `Open`, `HalfOpen`) для защиты от недоступного OpenViking;
  - усиленная валидация URI `viking://resources/` против path traversal (включая percent-encoded сегменты `%2e`, `%2f`, `..`, `.`, `\\`, NUL, управляющие символы и выход за пределы `scope`);
  - потокобезопасный локальный резервный индекс Okapi BM25 поверх каталога OpenSpec/ADR с явной пометкой `degraded: true` и честной диагностикой в `SearchResult` / `SearchResponse`;
  - provenance-проверка no-write-up, отклоняющая запись данных с меткой `untrusted_external` без явного подтверждения `Endorsed`.
- В `internal/desk/` на эндпоинте `/mcp` монтируется тонкий Streamable HTTP MCP-сервер (JSON-RPC 2.0 по принципу least privilege) с read-only инструментами `sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context` и ограниченным инструментом предложения заметки `sdd_propose_note` (без автоодобрения, без публикаций в Jira и без прямой записи в Git).

## Impact

Изменения затрагивают компоненты C4 `viking` (`internal/viking/`) и `desk` (`internal/desk/mcp.go`, `internal/desk/http.go`, `internal/desk/search.go` и тесты). Схема PostgreSQL, `gitcheck`, CLI `ctx-agent` и веб-интерфейс Почты не требуют ломающих изменений.

Проверка охватит работу MCP-клиента с `/mcp` (чтение спецификаций, ADR, context pack, поиск, предложение заметки без self-approve), переключение поиска на локальный BM25 с `degraded: true` при отключённом OpenViking и восстановление после перехода circuit breaker, а также отклонение path traversal и записи `untrusted_external` без `Endorsed`.

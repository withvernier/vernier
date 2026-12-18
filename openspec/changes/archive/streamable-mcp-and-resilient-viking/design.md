# Архитектура Streamable HTTP MCP (/mcp) и отказоустойчивого OpenViking

## Компоненты C4 и границы

- **`viking` (`internal/viking/`)**:
  - `circuit_breaker.go` — потокобезопасный circuit breaker (`Closed` -> `Open` после `failureThreshold` последовательных ошибок -> `HalfOpen` по истечении `cooldown` -> `Closed` после успешного пробного запроса или обратно `Open` при ошибке).
  - `bm25.go` — потокобезопасный локальный индекс Okapi BM25 (`k1 = 1.5`, `b = 0.75`, токенизация UTF-8 для латиницы и кириллицы, защищённый `sync.RWMutex`) поверх документов OpenSpec (`openspec/specs/*/spec.md`, `openspec/architecture.yaml`) и ADR (`docs/adr/ADR-*.md`).
  - `provenance.go` — модель provenance (`TrustLevel`: `trusted_local`, `endorsed`, `untrusted_external`) и проверка no-write-up `CheckWriteProvenance(p Provenance) error`: запрещает любую запись (в индекс, заметки или кэш знаний), если источник имеет метку `untrusted_external` без подтверждённого флага `Endorsed`.
  - `viking.go` — строгая проверка URI `ValidateResourceURI(uri, scope string) error` против path traversal (декодирование percent-encoding до нормализации, отказ при `%2e`/`%2f`/`%5c`, `..`, `.`, двойных слэшах, NUL, CR/LF, обратных слэшах, query/fragment и выходе за пределы `viking://resources/` и `scope`); интеграция circuit breaker и BM25 fallback в `Client.Search`, добавление поля `Degraded bool` (`json:"degraded,omitempty"`) и режима `ModeBM25Fallback = "bm25_fallback"` в `SearchResult`.
- **`desk` (`internal/desk/`)**:
  - `search.go` — проброс `Degraded` в `SearchResponse`; при недоступности OpenViking (или отсутствии настроенного внешнего индекса при наличии локального каталога OpenSpec/ADR) переключение на локальный Okapi BM25 fallback с явными `degraded: true`, `mode: "bm25_fallback"`, `status: "ok"`/`"no_matches"` и понятной причиной деградации в `reason` и `limitation` вместо голого 503.
  - `mcp.go` — тонкий Streamable HTTP MCP-сервер (JSON-RPC 2.0 поверх стандартного `net/http`, без сторонних тяжёлых SDK).
  - `http.go` — монтирование `/mcp` (`POST /mcp`, опционально `GET /mcp` / `DELETE /mcp`) с защитой от cross-site и DNS-rebinding (проверка `r.Host == host`, запрет `Sec-Fetch-Site: cross-site`, проверка локального `Origin` если заголовок передан, лимит тела 128 КиБ), без требования браузерного заголовка `X-CTX-Desk`, чтобы стандартные MCP-клиенты `agy` и `codex` могли подключаться напрямую.

## Детали Streamable HTTP MCP (`/mcp`)

Поддерживается протокол JSON-RPC 2.0 (Streamable HTTP, `application/json`, заголовок `MCP-Protocol-Version`):
- Методы: `initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`.
- Строгий набор инструментов (принцип least privilege — без `approve`, без `merge`, без публикации в Jira, без записи в Git):
  1. `sdd_get_spec` (`name` — slug спецификации) — возвращает текст `openspec/specs/<name>/spec.md` и SHA целевой ветки из репозитория проекта.
  2. `sdd_get_adr` (`id` — `ADR-NNNN`) — возвращает текст соответствующего ADR из каталога.
  3. `sdd_list_adrs` (без обязательных аргументов) — возвращает метаданные всех ADR (ID, заголовок, статус, `affects_c4`, `capabilities`).
  4. `sdd_get_context_pack` (`query` / `task` / `capability`, опционально) — собирает компактный срез контекста: карта C4, релевантные спецификации, связанные ADR и статус активных задач (строго read-only).
  5. `sdd_search_context` (`query`) — вызывает единый поисковый конвейер `desk` (`OpenViking` с circuit breaker и локальным BM25 fallback), возвращая `hits`, `degraded`, `mode`, `reason`, `limitation`.
  6. `sdd_propose_note` (`title`, `body`, `provenance`, `endorsed`) — проверяет `viking.CheckWriteProvenance` (no-write-up: отклоняет `untrusted_external` без `endorsed: true`) и создаёт входящее письмо-предложение (`receive` со статусом `pending`, отправитель `MCP`), требующее явного решения разработчика в Почте. Никогда не выполняет автоодобрение и не меняет утверждённые артефакты.

## Детали отказоустойчивого OpenViking и BM25

1. **Circuit Breaker**:
   - Настраиваемые пороги (по умолчанию `failureThreshold = 3`, `cooldown = 30s`, инъектируемые часы для детерминированных тестов без `time.Sleep`).
   - Пока breaker в `Open`, вызов OpenViking не совершается — поиск мгновенно переходит на локальный BM25 fallback.
   - После `cooldown` breaker переходит в `HalfOpen` и допускает один пробный запрос к OpenViking; успех возвращает `Closed`, сбой снова переводит в `Open`.
2. **Валидация URI против path traversal**:
   - Проверяется как исходная строка, так и пошаговое URL-декодирование (`url.PathUnescape` до сходимости, максимум 2 итерации; невалидное %-кодирование отклоняется).
   - Отклоняются любые URI без префикса `viking://resources/`, содержащие `..`, `.`, `//`, `\`, `?`, `#`, NUL, `\r`, `\n` или выходящие за пределы настроенного `scope`.
3. **Локальный Okapi BM25 fallback**:
   - Строится из документов OpenSpec и ADR (из `repo.Documents` на `HEAD` целевой ветки или из переданного списка `openspec.File`), кэшируется с привязкой к SHA ветки для избежания лишней переиндексации.
   - Потокобезопасен под конкурентным чтением и обновлением (`sync.RWMutex`).
   - Каждый результат fallback помечается `degraded: true`, `mode: "bm25_fallback"` и честной диагностикой причины деградации.
4. **Provenance no-write-up**:
   - Любая попытка записи через `viking` или `sdd_propose_note` с `TrustLevel == "untrusted_external"` и `Endorsed == false` возвращает ошибку `ErrProvenanceDenied` без побочных эффектов.

## Граничные случаи

- **Одинаково недоступны OpenViking и локальный каталог (например, пустой проект без `openspec/`)**: возвращается `status: "index_unavailable"`, `degraded: true`, пустой `hits` и диагностика (честный отказ без паники).
- **Одновременные вызовы `sdd_search_context` и `POST /api/search`**: circuit breaker и BM25 индекс защищены мьютексами и проверяются под `go test -race`.
- **Неизвестный метод или инструмент MCP**: возвращается корректная ошибка JSON-RPC (`-32601` / `-32602`), сервер не падает.
- **Попытка cross-site POST на `/mcp` из браузера**: отклоняется с HTTP 403 при `Sec-Fetch-Site: cross-site` или стороннем `Origin`.

## План проверки

1. Тесты в `internal/viking/circuit_breaker_test.go`, `bm25_test.go`, `provenance_test.go`, `viking_test.go`:
   - переходы `Closed -> Open -> HalfOpen -> Closed` под конкурентной нагрузкой (`-race`);
   - path traversal (включая `../`, `%2e%2e%2f`, `%252e%252e`, `\`, выход за `scope`);
   - ранжирование Okapi BM25 по OpenSpec/ADR (латиница + кириллица), потокобезопасность;
   - no-write-up: отклонение `untrusted_external` без `Endorsed`, пропуск `trusted_local` и `untrusted_external` + `Endorsed`.
2. Тесты в `internal/desk/search_test.go`:
   - при падении/недоступности OpenViking `POST /api/search` переключается на локальный BM25 с `degraded: true` и честной диагностикой.
3. Тесты в `internal/desk/mcp_test.go` и `internal/desk/http_test.go`:
   - JSON-RPC цикл `initialize`, `tools/list`, `tools/call` для всех 6 инструментов (`sdd_get_spec`, `sdd_get_adr`, `sdd_list_adrs`, `sdd_get_context_pack`, `sdd_search_context`, `sdd_propose_note`);
   - проверка least privilege (`sdd_propose_note` создаёт `pending`-письмо, отклоняет `untrusted_external` без `Endorsed`);
   - проверка защиты `/mcp` от `Sec-Fetch-Site: cross-site` и нелокального `Host`/`Origin`.
4. Прогон `go test -race ./internal/viking/... ./internal/desk/...` и `ctx-agent spec validate streamable-mcp-and-resilient-viking`.

# HTTP API, SSE, OpenAPI/Orval и MCP в `vrn-desk`

Локальный сервер `vrn-desk` построен на **Chi v5** + **Huma v2** (автоматическая генерация OpenAPI 3.1 и ошибки в формате RFC 9457 `application/problem+json`), **go-sse** для потока обновлений и **official Go MCP SDK** (`github.com/modelcontextprotocol/go-sdk`) для Streamable HTTP MCP.

Все маршруты обслуживаются строго на локальном адресе `127.0.0.1:<port>` (по умолчанию `8791`).

## Защитный HTTP-слой (`internal/desk/http.go`, `principal.go`)

Middleware `securityMiddleware(host)` применяет единые инварианты на все запросы:

- **Заголовки ответа:** `Cache-Control: no-store`, строгий `Content-Security-Policy` (без внешних шрифтов и скриптов), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, а для `/api/*` дополнительно `X-VRN-UI-Version` (детерминированный SHA-256 хеш дерева `internal/desk/ui/`).
- **Проверка `Host` и CSRF:** `Host` обязан точно совпадать с `host`; межсайтовые запросы (`Sec-Fetch-Site: cross-site`) отклоняются с `403 Forbidden`.
- **Fail-closed аутентификация (`ResolvePrincipal`, [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)):** сервер устанавливает субъект (`operator`, `agent`, `connector`, `unknown`) криптографически, не доверяя клиентским декларациям роли:
  - **`operator`:** браузер при открытии `/` или `/index.html` получает `HttpOnly; SameSite=Strict` cookie `vrn_operator_session` (HMAC-SHA256, привязанный к `host`, в сочетании с `Sec-Fetch-Site: same-origin` и `X-VRN-Desk: 1`); локальный CLI/прокси (в том числе Vite dev proxy) может предъявить `Authorization: Bearer <token>` из файла `0600` `$DATA_DIR/operator.token`;
  - **`connector`:** внешний коннектор предъявляет `Authorization: Bearer <token>` из `0600` `$DATA_DIR/connector.token` — допущен исключительно к `POST /api/ingest`;
  - **`agent`:** клиент `vrn agent` / хуки (`X-VRN-Actor: agent` + `X-VRN-Desk: 1`) и loopback `/mcp` работают строго под субъектом `agent`;
  - **`unknown`:** любой неидентифицированный запрос (включая `X-VRN-Actor: operator` без токена/cookie) получает **`403 Forbidden`**.
- **Обязательные заголовки для `/api/*`:** без Bearer-токена JSON-запросы обязаны передавать `X-VRN-Desk: 1`, а `POST`-запросы — `Origin: http://<host>`.
- **Лимит тела:** `maxAPIBodyBytes = 128 KiB` для `/api/*` (включая `POST /api/ingest`) и `/mcp`.
- **Особая защита A4-слияния (`POST /api/git/merge`):** дополнительно требует `Content-Type: application/json`, `Sec-Fetch-Site: same-origin` и субъект `operator` (запрещён для `agent` и `connector`).

## Политика субъекта `agent` (`ADR-0006`, `ADR-0011`, `ADR-0013`)

Клиент `vrn agent` всегда отправляет заголовок `X-VRN-Actor: agent`. Сервер применяет fail-closed allowlist маршрутов (`Principal.canAccessAPI` в `internal/desk/principal.go`) и команд (`agentAllowedActions` в `internal/desk/api.go`):

| Эндпоинт | Поведение для субъекта `agent` |
| :--- | :--- |
| `GET /api/state` | Серверная проекция `filterStateForAgent` (`internal/desk/state_projection.go`): `private`-письма исключаются, у публичных `untrusted`-писем тело маскируется (`body: ""`, `body_redacted: true`). |
| `POST /api/action` | Разрешён только строгий allowlist `agentAllowedActions` (`receive`, `ask`, `critical`, `plan`, `start`, `stop`, `submit`, `taint_run`, `consult`, `handoff_offer`, `handoff_accept`, `handoff_decline`, `handoff_cancel`, `record_input_check`, `sync_input_checks`). Все операторские решения (`approve`, `return`, `decide`, `decide_critical`, `answer`, `take`, `link`, `dismiss`, `endorse_run`, `verify`, `request_sync`, `close_task`, `create`, `note`) → **`403 Forbidden`**. |
| `POST /api/git/merge` | Всегда **`403 Forbidden`** (A4-слияние доступно только оператору в Почте или через серверную проверку `control_level = a4` с окном вето). |
| `POST /api/ingest` | Всегда **`403 Forbidden`** (доступно только `operator` и `connector`). |
| `GET /api/claims` / `POST /api/claims*` | `GET /api/claims` возвращает утверждения с `claim_state`, вычисленным без `private`-оснований; `POST /api/claims*` → **`403 Forbidden`**. |
| `GET /api/blobs/{sha256}` | Проверка ACL: `private`- и «сиротские» блобы → **`403 Forbidden`**. |
| `POST /api/zones` | Запись с `zone: "confirmed"` → **`403 Forbidden`**. Разрешены только `derived` и `private` (при отсутствии секретов). |
| `GET /api/zones` | Запрос с `?zone=private` → **`403 Forbidden`**; при чтении без фильтра записи зоны `private` автоматически исключаются. |
| `GET /api/sync/snapshot` | Всегда **`403 Forbidden`** (экспорт `confirmed`-снимка Team Hub доступен только оператору). |
| `/api/coordinator/*`, `/api/runners/*`, `/api/pair/*`, `/api/oob/{id}/check-drift` | Всегда **`403 Forbidden`** (управление встроенным Координатором, Chief of Staff, Action Cards, профилями раннеров, `vrn pair` и OOB-дрейфом доступно только оператору). |
| `GET /api/hook/binding`, `POST /api/waves/spawn`, `GET /api/waves/{wave_id}` | Доступны `agent` и `operator` с проверкой `taint` (при `tainted` запуск `wave spawn` отклоняется с `403 ErrTaintBlocked`) и строго монотонным сужением `allowed_paths`. |

## HTTP-маршруты (Huma v2 + Chi)

### 1. Почта, состояние, команды и поиск (`internal/desk/api_mail.go`)

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/revision` | `get-revision` | Возвращает текущую монотонную ревизию `desk_meta.rev`. |
| `GET /api/state` | `get-state` | Возвращает снимок `StateSnapshot` с проекцией по субъекту: `operator` видит все треды, а для `agent` сервер исключает `private`-письма и маскирует сырое тело (`body_redacted: true`) публичных `untrusted`-сигналов ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)). |
| `POST /api/action` | `post-action` | Выполняет команду рабочего процесса в транзакции с блокировкой `SELECT rev FROM desk_meta FOR UPDATE`, проверкой `rev` (`409 Conflict` при устаревшем снимке) и опциональной идемпотентностью `command_id`. |
| `GET /api/commands/{id}` | `get-command-status` | Возвращает сохранённый статус (`reserved`, `succeeded`, `failed`, `uncertain`) и результат идемпотентной команды из таблицы `desk_commands`. |
| `POST /api/find` | `post-find` | Совместимый поиск аннотаций по базе знаний (`[]viking.Hit`). |
| `POST /api/search` | `post-search` | Структурированный поиск с диагностикой встроенного гибридного индекса PostgreSQL 17 / локального Okapi BM25 fallback (`ADR-0026`) и проверкой Git-ссылок (`SearchResponse`). |

### 2. Рабочий проект, OpenSpec, Git и хуки (`api_work.go`, `plan_check.go`, `merge_rev_check.go`)

Регистрируются в проектном режиме (`a.project != ""`):

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/knowledge` | `get-knowledge` | Читает каталог OpenSpec, `ADR-0001..ADR-0029` (29 ADR), 19 C4-компонентов (19/19 ADR-медиированы), мультисигнальный `Reflexion` AST и чек-листы (`Checklist.adrs`, `Checklist.capabilities`) из одного коммита целевой ветки Git. |
| `GET /api/knowledge/doc` | `get-knowledge-doc` | Читает содержимое выбранного документа OpenSpec, ADR или архитектурного файла из целевой ветки Git. |
| `GET /api/git/diff` | `get-git-diff` | Возвращает дифф предъявленного коммита или рабочей ветки относительно целевой ветки. |
| `GET /api/plan-diff/{id}` | `get-plan-diff` | Сравнивает соседние снимки OpenSpec-планов одной задачи (`go-udiff`). |
| `GET /api/plan-check/{id}` | `check-prepared-commit` | Проверяет подготовленный коммит по запросу плана. |
| `GET /api/git/{sha}` | `get-git-status` | Возвращает актуальные вершины целевой и рабочих веток для коммита `sha`. |
| `POST /api/git/merge` | `post-git-merge` | Выполняет подтверждённое оператором слияние (A4: fast-forward или 3-way `git merge-tree` с проверкой по [`merge-checks.md`](merge-checks.md)), валидируя задачную ревизию `updated_rev <= input.Rev` и живые Git-пины (`internal/desk/merge_rev_check.go`) вместо жёсткого `desk_meta.rev == input.Rev`; поддерживает `command_id`. |
| `POST /api/git/merge-batch` | `post-git-merge-batch` | Пакетное локальное слияние (A4) нескольких принятых веток с тем же механизмом проверки `updated_rev` и живых Git-пинов (только `operator`). |
| `POST /api/decisions/batch` | `post-decisions-batch` | Пакетное принятие однородных операторских решений в Потоке (только `operator`). |
| `POST /api/check-write` | `post-check-write` | Проверяет разрешённую область путей и отсутствие `taint` для активного `work_run` (вызывается из `vrn agent check-write` и `vrn hook`). |
| `POST /api/check-outcome` | `post-check-outcome` | Записывает авторитетные результаты проверок Stop-gate для активного `work_run`. |
| `GET /api/hook/binding` | `get-hook-binding` | Возвращает активные привязки `work_run`, `allowed_paths`, фазу и статус `taint` для нативных хуков `agy`/Git (`internal/desk/api_hook.go`). |
| `POST /api/pair/start\|finish\|abort` | `post-pair-*` | Операторский fast-track `vrn pair` с автоэскалацией A2/A3 по `.vernier/policy.yaml` ([ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md); только `operator`). |
| `POST /api/waves/spawn`, `GET /api/waves/{wave_id}` | `post-wave-spawn`, `get-wave-status` | Монотонные параллельные волны `vrn agent wave` с проверкой непересечения `allowed_paths` и lineage-scoped `taint`. |
| `POST /api/oob/{id}/check-drift` | `post-oob-check-drift` | Проверка дрейфа внеполосного коммита `Git · main` по `Reflexion` AST, C4/OpenSpec/ADR и `stale_claims` (только `operator`). |
| `GET/POST /api/project/branch`, `/api/pr/*` | `*-project-branch`, `*-pr-*` | Управление целевой веткой проекта и операторская публикация/синхронизация PR (только `operator`). |

### 3. Встроенный Координатор («Штаб»), Control Level A0-A4 и Chief Coordinator (`api_coordinator*.go`, `coordinator_chief*.go`, `autonomy_override.go`, `ADR-0021`, `ADR-0029`)

Все маршруты `/api/coordinator/*` и `/api/runners/*` — **строго `operator-only`** (`403 Forbidden` для `agent` и `connector`). Для агентов выделены отдельные read-only проекции под префиксом `/api/agent/coordinator/*`.

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/coordinator/status` | `get-coordinator-status` | Состояние встроенного Координатора, очередь MWIS-диспатчей, `waiting`-задачи с причинами, бюджет волн, статус `FailFastBreaker` и обнаруженные раннеры. |
| `POST /api/coordinator/mode` | `post-coordinator-mode` | Переключение режима (`suggest` / `armed` / `paused`), настройка `max_parallel` (`1..32`), `wave_budget` и `default_profile`. |
| `POST /api/coordinator/refresh` | `post-coordinator-refresh` | Принудительный пересчёт MWIS-планировщика и обновление предложений. |
| `POST /api/coordinator/stop-all` | `post-coordinator-stop-all` | Аварийная остановка: переводит Координатор в `paused` и завершает все активные process groups (`-pgid`). |
| `POST /api/coordinator/dispatches/approve` | `post-coordinator-dispatches-approve` | Подтверждение одного или нескольких предложений `suggested` с выбранным профилем CLI-агента и запуском через `DeskCoordinatorSupervisor`. |
| `POST /api/coordinator/dispatches/skip` | `post-coordinator-dispatches-skip` | Пропуск выбранных предложений для текущей версии плана. |
| `POST /api/coordinator/dispatches/{id}/stop\|retry\|resume` | `post-coordinator-dispatch-*` | Остановка (`-pgid`), повторный запуск или возобновление конкретного диспатча. |
| `GET /api/coordinator/dispatches/{id}/logs` | `get-coordinator-dispatch-logs` | Чтение хвоста логов (`?tail=`) конкретного диспатча. |
| `GET/PUT /api/coordinator/runners`, `POST .../dry-run` | `*-coordinator-runner*` | Список профилей CLI-агентов (`codex`, `claude`, `agy`), проверка хуков, dry-run бинарника и атомарное сохранение `runners.yaml` с правами `0600`. |
| `GET /api/runners`, `POST /api/runners/launch`, `POST /api/runners/{id}/stop` | `get-runners`, `post-runners-*` | Точечный запуск и остановка CLI-раннеров из карточки задачи в Sliding Desk. |
| `GET /api/coordinator/autonomy`, `PUT /api/coordinator/autonomy` | `get-coordinator-autonomy`, `put-coordinator-autonomy` | Чтение и смена `control_level` (`a0\|a1\|a2\|a4`; гейт `A3` всегда заблокирован для делегирования), `audit_sample_pct`, `merge_veto_seconds`, журнала делегированных решений и метрик калибровки (`agreement_rate`, `override_rate`, `delegated_count`, рекомендательный `suggested_level`) ([ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)). |
| `POST /api/coordinator/autonomy/override` | `post-coordinator-autonomy-override` | Операторская отмена делегированного A1/A2/A4-решения координатора в 1 клик (обновляет метрики калибровки, помечает карточку `overridden` и немедленно рассылает SSE-уведомление активным воркерам). |
| `POST /api/coordinator/autonomy/veto`, `POST /api/coordinator/autonomy/undo` | `post-coordinator-autonomy-veto`, `post-coordinator-autonomy-undo` | Вето на ожидающее A4 авто-слияние до истечения окна вето и откат уже выполненного A4 авто-слияния (`git update-ref`/`git revert`). |
| `GET /api/coordinator/chief/stream` | Chi SSE (`handleCoordinatorChiefStream`) | Живой операторский SSE-поток ходов Chief Coordinator (`internal/desk/coordinator_chief_stream.go`): опциональный `?turn_id=`, replay-буфер до 512 событий / 128 KiB, keepalive каждые 15 с, события `connected`, `turn_start`, `step` (`thinking`, `tool_start`, `tool_end`, `progress`, `cards_generating`), `text_delta`, `usage`, `turn_end`; клиент `use-chief-stream.ts` передаёт `after_seq` при переподключении. |
| `POST /api/coordinator/chief/turns/{id}/cancel` | `post-coordinator-chief-turn-cancel` | Реальная отмена активного хода Chief Coordinator (отменяет контекст и завершает процесс CLI-раннера с публикацией `turn_end`). |
| `GET /api/coordinator/chief/status`, `POST .../wake`, `POST .../session/reset`, `GET .../turns`, `GET .../sessions` | `*-coordinator-chief-*` | Состояние, пробуждение, сброс сессии и история ходов/сессий Chief Coordinator. |
| `GET /api/coordinator/cards`, `POST /api/coordinator/cards/{id}/decide` | `get-coordinator-cards`, `post-coordinator-card-decide` | Просмотр Action Cards (включая видимые карточки `gate_decision`) и принятие решения с проверкой `expected_state_digest`. |
| `GET /api/coordinator/intake*`, `POST /api/coordinator/intake/enqueue`, `/api/coordinator/journal*` | `*-coordinator-intake*`, `*-coordinator-journal*` | Контур карантинного приёма (`Quarantined Intake Spoke`) и журнал координатора. Read-only агентские проекции: `GET /api/agent/coordinator/{intake,fleet/status,fleet/logs/{id},journal}`. |

### 4. Встроенный RAG (`ADR-0026`), входящие сигналы, утверждения, блобы, зоны и телеметрия (`rag.go`, `ingest.go`, `claims_http.go`, `api_zones.go`, `api_metrics.go`)

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/rag/sources`, `GET /api/rag/search`, `GET /api/rag/read` | Chi feature mux (`rag.go`) | Встроенный гибридный RAG на PostgreSQL 17 ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)): список источников и статус эмбеддера/runtime, гибридный поиск и чтение фрагментов (`operator` и `agent`). |
| `POST /api/rag/sources`, `DELETE /api/rag/sources/{key}`, `POST /api/rag/reindex`, `POST /api/rag/models/pull` | Chi feature mux (`rag.go`, `http.go`) | Регистрация/удаление локальных источников RAG, переиндексация и загрузка локальной модели `llama.cpp` (только `operator`). |
| `POST /api/ingest` | `post-ingest` | Приём внешних сообщений (`eml`, `jira`, `messenger`; [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)): дедупликация по `(channel, external_id, external_revision)`, fail-closed аудит, очистка невидимого Unicode (`StripIngressUnicode`), редактирование секретов до записи `sanitized_blob_sha256`, карантин без автопривязки к задачам. |
| `GET /api/claims` | `get-claims` | Список структурированных утверждений (`claim`) и субъектно-вычисляемых состояний `claim_state` (с фильтрацией `private`-оснований для `agent`, поддержкой `?origin_message_id=`, `?topic_key=`, `?recorded_at=`, `?valid_at=`). |
| `POST /api/claims` | `create-claim` | Создание утверждения из выделенной цитаты письма/сигнала (только `operator`). |
| `POST /api/claims/{id}/evidence` | `add-claim-evidence` | Добавление основания (`observation`/`attestation`/`decision`, `supports`/`contradicts`/`supersedes`, `input_digest`, би-темпоральные границы). |
| `POST /api/claims/{id}/draft` | `draft-claim-criterion` | Идемпотентная подготовка черновика критерия (`plan`/`openspec`/`adr`) без мутации `plan_rev`/`current_plan`. |
| `POST /api/blobs` | `post-blob` | Сохраняет content-addressed блоб с дедупликацией по SHA-256 (`desk_blobs`). |
| `GET /api/blobs/{sha256}` | `get-blob` | Читает и верифицирует целостность блоба по SHA-256; для `agent` проверяет ACL и отклоняет `private` и «сиротские» блобы (`403`). |
| `POST /api/zones`, `GET /api/zones` | `post-context-zone`, `get-context-zones` | Создаёт, обновляет или читает записи в зонах `confirmed`, `private` или `derived`. |
| `POST /api/telemetry`, `GET /api/telemetry`, `POST /api/telemetry/event`, `GET /api/metrics/optimization` | `*-telemetry*`, `get-optimization-metrics` | Ресурсная телеметрия запусков (`tokens_in`, `tokens_out`, `duration_ms`, `cost_usd`), события и метрики оптимизации. |
| `GET/POST /api/agent/friction`, `GET /api/coordinator/friction`, `/api/review-artifacts*` | `*-friction*`, `*-review-artifacts*` | Регистрация и просмотр отчётов о трении агента и вложений ревью. |
| `GET /api/day` | `get-day-summary` | Формирует сводку режима «День»: приоритеты A1-A3, активные запуски с телеметрией, ожидающие слияния и состояние зон. |
| `GET /api/sync/snapshot` | `get-sync-snapshot` | Детерминированный экспорт Team Hub, включающий строго зону `confirmed` (только `operator`). |

### 5. Служебные маршруты, OpenAPI и SSE (`http.go`, `sse.go`)

| Метод и путь | Назначение |
| :--- | :--- |
| `GET /api/openapi.json` | Спецификация OpenAPI 3.1, сгенерированная Huma v2 (`OpenAPIPath = "/api/openapi"`). |
| `GET /api/events` | Поток Server-Sent Events (`text/event-stream`) на базе `tmaxmax/go-sse`, разделённый на два независимых канала `events:operator` и `events:agent` (у каждого своё кольцо воспроизведения на 128 событий и `Last-Event-ID`). События с флагом `Private` (личные письма и `.eml`) маршрутизируются строго в `events:operator`. |
| `GET /api/coordinator/chief/stream` | Операторский SSE-поток живого выполнения хода Chief Coordinator (`connected`, `turn_start`, `step`, `text_delta`, `usage`, `turn_end`). |
| `GET /metrics` | Метрики в формате Prometheus. |
| `GET /files/{id}/{name}` | Отдача приложенных PDF-файлов задачи. |
| `POST /mcp`, `DELETE /mcp` | Streamable HTTP MCP-сервер (`GET /mcp` возвращает `405 Method Not Allowed`). |
| `GET /*` | Статические файлы встроенного Sliding Desk UI (`internal/desk/ui/`). |

## Конвейер OpenAPI 3.1 и кодогенерация Orval

Единый источник контракта между Go-сервером `vrn-desk` и фронтендом `web/` — схема Huma v2:

```sh
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

1. [`scripts/gen_openapi.go`](../../scripts/gen_openapi.go) вызывает `desk.OpenAPISpecJSON()` (`internal/desk/openapi_export.go`) и записывает форматированный OpenAPI 3.1 в `web/openapi.json`.
2. `bun run generate:api` запускает **Orval** (`web/orval.config.ts`) и перегенерирует типизированные хуки TanStack Query в `web/src/api/generated/desk.ts` и модели TypeScript в `web/src/api/generated/model/` (включая уже подключённые `/api/claims`, `/api/ingest`, `Checklist.adrs` и `Checklist.capabilities`).
3. Поверх сгенерированных хуков работает адаптер [`web/src/api/use-desk-data.ts`](../../web/src/api/use-desk-data.ts), а транспортный мутатор `web/src/api/mutator.ts` добавляет `X-VRN-Desk: 1`, отслеживает `X-VRN-UI-Version` и разбирает RFC 9457 `problem+json`.

## Идемпотентность команд (`command_id`)

Мутирующие вызовы `POST /api/action`, `POST /api/git/merge` и `POST /api/claims*` поддерживают поле `command_id` (шаблон `^[A-Za-z0-9._:-]{1,128}$`, реализация в `internal/desk/commands.go`):

1. Сервер вычисляет канонический `request_sha256` полезной нагрузки (без самого `command_id`) и резервирует запись в `desk_commands` со статусом `reserved`.
2. При повторной отправке того же `command_id`:
   - если изменились `actor`, `operation` или `request_sha256` → **`409 Conflict`**;
   - если статус `succeeded` → возвращается сохранённый JSON-результат без повторного выполнения;
   - если статус `failed` или `uncertain` → **`409 Conflict`** с предложением проверить статус через `GET /api/commands/{id}` и обновить снимок Почты.
3. При таймауте или отмене контекста статус фиксируется как `uncertain` (через `context.WithoutCancel`), чтобы исключить «тихое» дублирование.

## Streamable HTTP MCP (`/mcp`, `internal/desk/mcp*.go`)

`vrn-desk` поднимает stateless JSON-RPC 2.0 MCP-сервер (`MCP-Protocol-Version: 2025-03-26`, `Stateless: true`, `JSONResponse: true`) на `POST /mcp` строго под субъектом `agent:mcp`. Ограничение тела — `128 KiB`, проверка `Origin` и `Sec-Fetch-Site` обязательна.

Сервер регистрирует ровно **6 инструментов**:

| Инструмент | Режим | Входные параметры | Что делает и гарантии безопасности |
| :--- | :--- | :--- | :--- |
| **`sdd_get_spec`** | `read-only` | `name` (или `capability`), опционально `change` | Читает `openspec/specs/<name>/spec.md` (или delta в `openspec/changes/<change>/specs/<name>/spec.md`) из коммита целевой ветки Git, возвращает `sha`, требования и текст. |
| **`sdd_get_adr`** | `read-only` | `id` (`ADR-NNNN`) | Читает документ ADR из каталога проекта целевой ветки, возвращает метаданные (`status`, `affects_c4`, `capabilities`), `sha` и тело. |
| **`sdd_list_adrs`** | `read-only` | опционально `status` | Возвращает список метаданных всех ADR целевой ветки с опциональной фильтрацией по статусу (`accepted`, `proposed`, `deprecated`). |
| **`sdd_get_context_pack`** | `read-only` | опционально `query`, `task`, `capability` | Собирает компактный срез: граф C4, релевантные спецификации (с фильтрацией по capability или локальному BM25), связанные ADR и статусы задач (`VRN-N`). Проверяет `query` через `gitleaks/v8`. |
| **`sdd_search_context`** | `read-only` | `query` (до 1000 байт) | Выполняет поиск по встроенному гибридному индексу PostgreSQL 17 с автоматическим локальным Okapi BM25 fallback ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)). Отклоняет запросы с секретами (`secret_detected`) и редактирует секреты в выдаче. |
| **`sdd_propose_note`** | `propose-only` | `title` (≤ 160), `body` (≤ 32 KiB), `provenance`, `endorsed`, `source` | Создаёт входящее письмо со статусом `pending` (`auto_approved: false`, `sender: "MCP"`) для решения человека. По [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) сервер **игнорирует** клиентские флаги доверия (`endorsed: true` / `provenance: trusted_local`), всегда записывает `channel='mcp'`, `integrity='untrusted'` в `message_provenance` и сканирует текст на секреты (`secret_detected`). Никогда не пишет в Git или Jira напрямую. |

> [!TIP]
> Ошибки аргументов, `provenance_denied`, `secret_detected` и `not_found` возвращаются внутри `CallToolResult` с `isError: true` и структурированным объектом `{"error": "...", "code": "..."}`, не разрывая MCP-сессию.

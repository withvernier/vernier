# HTTP API, SSE, OpenAPI/Orval и MCP в `vrn-desk`

Локальный сервер `vrn-desk` построен на **Chi v5** + **Huma v2** (автоматическая генерация OpenAPI 3.1 и ошибки в формате RFC 9457 `application/problem+json`), **go-sse** для потока обновлений и **official Go MCP SDK** (`github.com/modelcontextprotocol/go-sdk`) для Streamable HTTP MCP.

По умолчанию (`--mode=local`) все маршруты обслуживаются строго на локальном адресе `127.0.0.1:<port>` (порт `8791`). Для командного и headless-развёртывания поддерживается fail-closed режим **`--mode=remote`** (`VRN_MODE=remote`, `-listen`, `-public-host`, внешний PostgreSQL 17 через `-database-url` / `DATABASE_URL`) с OIDC/OAuth2 сессиями, scoped PAT/agent/MCP токенами и RBAC ([ADR-0050](../adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0051](../adr/ADR-0051-external-postgresql-and-headless-server-deployment.md)).

## Защитный HTTP-слой (`internal/desk/routes/`, `internal/desk/auth/`, `internal/desk/deskkit/`)

Единый реестр маршрутов и ACL-правил (`RouteRegistry`, `DefaultACLRules`) реализован в `internal/desk/routes/registry.go` и `internal/desk/routes/acl_rules.go`, общий защитный middleware — в `internal/desk/routes/security.go`, аутентификация субъектов — в `internal/desk/auth/principal.go`, а единые структурированные ошибки API — в `internal/desk/deskkit/errors.go`.

Middleware `SecurityMiddleware` (`internal/desk/routes/security.go`) применяет единые инварианты на все запросы:

- **Заголовки ответа:** `Cache-Control: no-store`, строгий `Content-Security-Policy` (без внешних шрифтов и скриптов), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, а для `/api/*` дополнительно `X-VRN-UI-Version` (детерминированный SHA-256 хеш встроенного дерева `internal/desk/ui/`).
- **Проверка `Host` и CSRF (`http.CrossOriginProtection`):** `Host` обязан точно совпадать с `host`; межсайтовые запросы (`Sec-Fetch-Site: cross-site`) и нарушения `http.CrossOriginProtection` отклоняются с `403 Forbidden`.
- **Fail-closed аутентификация (`ResolvePrincipal` в `internal/desk/auth/principal.go`, [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0050](../adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)):** сервер устанавливает субъект (`operator`, `agent`, `connector`, `unknown`) криптографически, не доверяя клиентским декларациям роли:
  - **`operator`:** в `--mode=local` браузер при открытии `/` или `/index.html` получает `HttpOnly; SameSite=Strict` cookie `vrn_operator_session` (HMAC-SHA256, привязанный к `host`, в сочетании с `Sec-Fetch-Site: same-origin` и `X-VRN-Desk: 1`), а локальный CLI/прокси (в том числе Vite dev proxy) может предъявить `Authorization: Bearer <token>` из файла `0600` `$DATA_DIR/operator.token`; в `--mode=remote` используются OIDC/OAuth2 сессии (`/api/auth/login/{provider}`, `/api/auth/callback/{provider}`, `/api/auth/session`, `/api/auth/me`, `/api/capabilities`), scoped PAT-токены (`/api/auth/tokens`) и проектный RBAC (`/api/auth/members`);
  - **`connector`:** внешний коннектор предъявляет `Authorization: Bearer <token>` из `0600` `$DATA_DIR/connector.token` (для `POST /api/ingest`) или scoped API-токен коннектора с правом `signals:connection:<connection_id>` (для `POST /api/signals`, [ADR-0054](../adr/ADR-0054-external-signals-shared-context-and-pluggable-memory.md));
  - **`agent`:** клиент `vrn agent` / хуки (`X-VRN-Actor: agent` + `X-VRN-Desk: 1`, либо scoped agent-токен в `--mode=remote`) и `/mcp` работают строго под субъектом `agent` (для внешних потребителей опубликованных результатов — отдельный `external_consumer` по [ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md));
  - **`unknown`:** любой неидентифицированный запрос (включая `X-VRN-Actor: operator` без токена/cookie) получает **`403 Forbidden`**.
- **Deny-by-default ACL (`internal/desk/routes/acl_rules.go`):** каждый маршрут `/api/*` обязан быть явно объявлен в `DefaultACLRules()`; правило действует fail-closed для всех ролей, включая `operator`.
- **Обязательные заголовки для `/api/*`:** без Bearer-токена JSON-запросы обязаны передавать `X-VRN-Desk: 1`, а `POST`-запросы — `Origin: http://<host>`.
- **Лимит тела:** `MaxAPIBodyBytes = 128 KiB` (`internal/desk/deskkit/`) для `/api/*` (включая `POST /api/ingest`) и `/mcp`.
- **Особая защита A4-слияния (`POST /api/git/merge`, `POST /api/git/merge-batch`, `POST /api/git/merge-batch/plan`):** дополнительно требует `Content-Type: application/json`, `Sec-Fetch-Site: same-origin` и субъект `operator` (запрещён для `agent` и `connector`).

## Политика субъекта `agent` (`ADR-0006`, `ADR-0011`, `ADR-0013`)

Клиент `vrn agent` всегда отправляет заголовок `X-VRN-Actor: agent`. Сервер применяет fail-closed allowlist маршрутов (`RouteRegistry.CanAccess` и `DefaultACLRules` в `internal/desk/routes/acl_rules.go`) и команд (`AgentAllowedActions` в `internal/desk/routes/security.go`):

| Эндпоинт | Поведение для субъекта `agent` |
| :--- | :--- |
| `GET /api/state`, `GET /api/tasks/{id}`, `GET /api/letters/{id}`, `GET /api/reviews/{id}` | Серверная проекция `filterStateForAgent` (`internal/desk/projection/state_projection.go`): `private`-письма исключаются, у публичных `untrusted`-писем тело маскируется (`body: ""`, `body_redacted: true`). |
| `POST /api/action` | Разрешён только строгий allowlist `AgentAllowedActions` (`receive`, `ask`, `critical`, `plan`, `start`, `stop`, `submit`, `taint_run`, `consult`, `handoff_offer`, `handoff_accept`, `handoff_decline`, `handoff_cancel`, `record_input_check`, `sync_input_checks`). Все операторские решения (`approve`, `return`, `decide`, `decide_critical`, `answer`, `take`, `link`, `dismiss`, `endorse_run`, `verify`, `request_sync`, `close_task`, `create`, `note`) возвращают **`403 Forbidden`**. |
| `POST /api/git/merge`, `POST /api/git/merge-batch`, `POST /api/git/merge-batch/plan` | Всегда **`403 Forbidden`** (A4-слияние и read-only BLRD-планирование батчей доступны только оператору в Sliding Desk или через серверную проверку осей автономности `auto_stage = merge` / `control_level = a4` с окном вето и откатом в 1 клик по [ADR-0046](../adr/ADR-0046-orthogonal-autonomy-axes.md)). |
| `POST /api/ingest`, `POST /api/signals` | Всегда **`403 Forbidden`** (`POST /api/ingest` доступен только `operator` и `connector`, `POST /api/signals` — только `connector` со скоупом `signals:connection:<connection_id>` по [ADR-0054](../adr/ADR-0054-external-signals-shared-context-and-pluggable-memory.md)). |
| `GET /api/signals`, `GET /api/signals/{id}/revisions`, `POST /api/trace/import` | Всегда **`403 Forbidden`** (только `operator`; `POST /api/trace/import` дополнительно ограничен режимом `--mode=local`). |
| `GET /api/claims` / `POST /api/claims*` | `GET /api/claims` возвращает утверждения с `claim_state`, вычисленным без `private`-оснований; `POST /api/claims*` возвращает **`403 Forbidden`**. |
| `GET /api/blobs/{sha256}` | Проверка ACL: `private`- и «сиротские» блобы возвращают **`403 Forbidden`**. |
| `POST /api/zones` | Запись с `zone: "confirmed"` возвращает **`403 Forbidden`**. Разрешены только `derived` и `private` (при отсутствии секретов). |
| `GET /api/zones` | Запрос с `?zone=private` возвращает **`403 Forbidden`**; при чтении без фильтра записи зоны `private` автоматически исключаются. |
| `GET /api/sync/snapshot`, `POST /api/search/universal`, `GET /api/git/file`, `POST /api/workspace`, `GET /api/graph/http`, `/api/onboarding/*` | Всегда **`403 Forbidden`** (только `operator`). |
| `/api/coordinator/*`, `/api/runners/*`, `/api/pair/*` | Всегда **`403 Forbidden`** (управление встроенным Координатором, Chief Coordinator, Action Cards, профилями раннеров и `vrn pair` доступно только оператору; для агентов доступны отдельные read-only маршруты `/api/agent/coordinator/*`). |
| `GET /api/hook/binding`, `POST /api/waves/plan`, `POST /api/waves/spawn`, `GET /api/waves/{wave_id}`, `POST /api/oob/{id}/check-drift`, `GET /api/agent/merge-checks`, `GET /api/reports/activity-timeline` | Доступны `agent` и `operator`: `POST /api/waves/plan` работает строго read-only без мутаций Git/БД ([ADR-0035](../adr/ADR-0035-wave-conventions-and-dag-scheduling.md)), а `POST /api/waves/spawn` проверяет `taint` (при `tainted` отклоняется с `403 ErrTaintBlocked`) и строго монотонное сужение `allowed_paths`. |

## HTTP-маршруты (Huma v2 + Chi)

### 1. Почта, состояние, детализация, команды и поиск (`internal/desk/orchestration/mail/`, `internal/desk/orchestration/search/`)

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/revision` | `get-revision` | Возвращает текущую монотонную ревизию `desk_meta.rev`. |
| `GET /api/state` | `get-state` | Возвращает снимок `StateSnapshot` с проекцией по субъекту (`internal/desk/projection/state_projection.go`). Поддерживает параметры `mode=full\|summary` (по умолчанию `full`), `closed_limit` (`-1` все, `0` без закрытых, `N > 0` последние `N` закрытых) и `include_sources` (по умолчанию `true` в `full`, `false` в `summary`). В режиме `mode=summary` (`internal/desk/orchestration/mail/slim.go`) отдаёт облегчённый снимок без тяжёлых тел и артефактов для быстрого старта UI. |
| `GET /api/actionability` | `get-actionability` | Единая серверная проекция следующего шага задач и точных счётчиков групп (`mine`, `other`, `past`) в единой ревизии `rev` с пагинацией (`repo`, `group`, `include_closed`, `offset`, `limit`, `internal/desk/api_actionability.go`, `internal/desk/projection/actionability.go`, [ADR-0060](../adr/ADR-0060-unified-task-actionability-and-next-step-projection.md); `operator` и `agent`). |
| `GET /api/tasks/{id}` | `get-task-detail` | Детальная карточка задачи для ленивой гидратации (`internal/desk/orchestration/mail/detail.go`, `operator` и `agent`). |
| `GET /api/letters/{id}` | `get-letter-detail` | Детальная карточка письма с учётом субъектной проекции `operator`/`agent`. |
| `GET /api/reviews/{id}` | `get-review-detail` | Детальная карточка ревью и артефактов проверки (`operator` и `agent`). |
| `POST /api/action` | `post-action` | Выполняет команду рабочего процесса в транзакции с блокировкой `SELECT rev FROM desk_meta FOR UPDATE`, проверкой `rev` (`409 Conflict` при устаревшем снимке) и опциональной идемпотентностью `command_id`. |
| `GET /api/commands/{id}` | `get-command-status` | Возвращает сохранённый статус (`reserved`, `succeeded`, `failed`, `uncertain`) и результат идемпотентной команды из таблицы `desk_commands`. |
| `POST /api/find` | `post-find` | Совместимый поиск аннотаций по базе знаний (`[]rag.Hit`, реализован в `internal/desk/orchestration/search/routes.go` поверх `internal/rag/search_types.go`). |
| `POST /api/search` | `post-search` | Структурированный поиск с диагностикой встроенного гибридного индекса PostgreSQL 17 / локального Okapi BM25 fallback (`ADR-0026`) и проверкой Git-ссылок (`knowledge.SearchResponse` с полем `hits: []rag.Hit`). |
| `POST /api/search/universal` | `post-search-universal` | Единый операторский поиск по документации, ADR, OpenSpec, задачам, зонам, C4 и коду (`internal/desk/knowledge/universal_search.go`, только `operator`). |

### 2. Рабочий проект, OpenSpec, Git, рабочее пространство и хуки (`internal/desk/api_work.go`, `internal/desk/orchestration/integration/`, `internal/desk/runtime/`, `internal/desk/workspace/`, `internal/desk/onboarding/`)

Регистрируются в проектном режиме (`a.project != ""`) или через модульные feature-mounts в `RouteRegistry`:

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/knowledge` | `get-knowledge` | Читает каталог OpenSpec (8 спецификаций, 178 требований, 338 сценариев, поле `SpecDocument.invariants` с 16 проверяемыми инвариантами `INV-001..INV-016` по [ADR-0044](../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)), `ADR-0001..ADR-0060` (60 ADR: 56 `accepted`, 2 `proposed`, 2 `superseded`), 23 C4-компонента (`23/23` ADR-медиированы, 115 трасс код -> тест), мультисигнальный `Reflexion` AST, чек-листы (`Checklist.adrs`, `Checklist.capabilities`) и канонические URI ресурсов `vernier://` v3 ([ADR-0057](../adr/ADR-0057-canonical-vernier-uri-and-resource-addressing.md), с обратной совместимостью dual-accept для `viking://`) из одного коммита целевой ветки Git. |
| `GET /api/knowledge/doc` | `get-knowledge-doc` | Читает содержимое выбранного документа OpenSpec, ADR или архитектурного файла из целевой ветки Git. |
| `GET /api/git/diff` | `get-git-diff` | Возвращает дифф предъявленного коммита или рабочей ветки относительно целевой ветки. |
| `GET /api/git/file` | `get-git-file` | Читает предпросмотр файла репозитория из целевой ветки или рабочей копии (`internal/desk/knowledge/git_file_preview.go`, только `operator`). |
| `GET /api/plan-diff/{id}` | `get-plan-diff` | Сравнивает соседние снимки OpenSpec-планов одной задачи (`go-udiff`). |
| `GET /api/plan-check/{id}` | `check-prepared-commit` | Проверяет подготовленный коммит по запросу плана. |
| `GET /api/git/{sha}` | `get-git-status` | Возвращает актуальные вершины целевой и рабочих веток для коммита `sha`. |
| `POST /api/git/merge` | `post-git-merge` | Выполняет подтверждённое оператором слияние (A4: fast-forward или 3-way `git merge-tree` с проверкой по [`merge-checks.md`](merge-checks.md)), валидируя задачную ревизию `updated_rev <= input.Rev` и живые Git-пины (`internal/desk/orchestration/integration/merge_rev_check.go`) вместо жёсткого `desk_meta.rev == input.Rev`; поддерживает `command_id`. |
| `POST /api/git/merge-batch` | `post-git-merge-batch` | Пакетное локальное слияние (A4) нескольких принятых веток с тем же механизмом проверки `updated_rev` и живых Git-пинов (только `operator`). |
| `POST /api/git/merge-batch/plan` | `post-git-merge-batch-plan` | Read-only расчёт профиля риска BLRD (`BatchRiskProfile`) и детерминированное разбиение кандидатов на безопасные подпачки (`PartitionSafeBatches`, [ADR-0038](../adr/ADR-0038-speculative-batch-bisection-and-blrd.md); только `operator`). |
| `GET /api/agent/merge-checks` | `get-agent-merge-checks` | Read-only статус обязательных команд проверки слияния проекта для агента (`internal/desk/merge/api_checks.go`, `operator` и `agent`). |
| `POST /api/decisions/batch` | `post-decisions-batch` | Пакетное принятие однородных операторских решений в Потоке (только `operator`). |
| `POST /api/check-write` | `post-check-write` | Проверяет разрешённую область путей и отсутствие `taint` для активного `work_run` (вызывается из `vrn agent check-write` и `vrn hook`). |
| `POST /api/check-outcome` | `post-check-outcome` | Записывает авторитетные результаты проверок Stop-gate для активного `work_run`. |
| `GET /api/hook/binding` | `get-hook-binding` | Возвращает активные привязки `work_run`, `allowed_paths`, фазу и статус `taint` для нативных хуков `agy`/Git (`internal/desk/runtime/api_hook.go`). |
| `POST /api/pair/start\|finish\|abort` | `post-pair-*` | Операторский fast-track `vrn pair` с автоэскалацией A2/A3 по `.vernier/policy.yaml` ([ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md); только `operator`). |
| `POST /api/waves/plan` | `post-wave-plan` | Read-only предпросмотр волны без мутаций Git/БД: канонический список воркеров, пересечения путей (`overlaps`), рекомендуемые DAG-слои (`suggested_layers`), оценка связности пакетов (`package_coupling`) и кэш-дружелюбный `Shared Convention Block` (`convention_block`, [ADR-0035](../adr/ADR-0035-wave-conventions-and-dag-scheduling.md); `operator` и `agent`). |
| `POST /api/waves/spawn`, `GET /api/waves/{wave_id}` | `post-wave-spawn`, `get-wave-status` | Монотонные параллельные волны `vrn agent wave` с проверкой непересечения `allowed_paths` и lineage-scoped `taint`. |
| `POST /api/oob/{id}/check-drift` | `post-oob-check-drift` | Проверка дрейфа внеполосного коммита `Git · main` по `Reflexion` AST, C4/OpenSpec/ADR и `stale_claims` (`operator` и `agent`). |
| `GET/POST /api/project/branch`, `/api/pr/*` | `*-project-branch`, `*-pr-*` | Управление целевой веткой проекта и операторская публикация/синхронизация PR (`internal/desk/integrations/api_pr.go`, `GET /api/project/branch` доступен `operator` и `agent`, мутации и `/api/pr/*` — только `operator`). |
| `POST /api/workspace` | `post-workspace` | Операторские действия рабочего пространства (`internal/desk/workspace/api.go`: открытие файла в редакторе, предпросмотр, действия macOS, только `operator`). |
| `GET /api/graph/http` | `get-http-graph` | Реестр HTTP-маршрутов и графа вызовов для инспектора HTTP Registry (`only operator`). |
| `GET /api/onboarding/status`, `POST /api/onboarding/{dismiss,init-repo,prepare-project,setup-skills}` | `*-onboarding-*` | Пошаговый мастер настройки проекта и установки навыков ([ADR-0030](../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md), `internal/desk/onboarding/api.go`, только `operator`). |

### 3. Встроенный Координатор, ортогональные оси автономности и Chief Coordinator (`internal/desk/orchestration/coordination/`, `internal/desk/coord/`, `ADR-0021`, `ADR-0046`, `ADR-0048`)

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
| `GET /api/runners`, `POST /api/runners/launch`, `POST /api/runners/{id}/stop` | `get-runners`, `post-runners-*` | Точечный запуск и остановка CLI-раннеров из карточки задачи в Sliding Desk (`internal/desk/runtime/api_runner.go`). |
| `GET /api/coordinator/autonomy`, `PUT /api/coordinator/autonomy` | `get-coordinator-autonomy`, `put-coordinator-autonomy` | Чтение и смена ортогональных осей автономности ([ADR-0046](../adr/ADR-0046-orthogonal-autonomy-axes.md): `auto_stage`, `max_auto_risk`, `merge_target_mode`, `hedwig_policy`, `lease_until`) с совместимым маппингом `control_level` (`a0\|a1\|a2\|a3\|a4`, по умолчанию `a0`): машинные проверки `A0` всегда обязательны и не отключаются; на `a0..a2` гейт `A3` остаётся за оператором, а при явном выборе `a3` или `a4` делегируется и `A3` (`a4` дополнительно включает локальное слияние `A4` с окном вето и обратимым откатом в 1 клик). Также управляет `audit_sample_pct`, `merge_veto_seconds`, журналом делегированных решений, метриками калибровки и агент-ориентированной live-сводкой `hedwig` (`HedwigLiveSummary`: `decision_count`, `recent_returns`, `eval_failures`, `test_guard_findings`, `spec_test_conflicts`, `clean_streak`, `agreement_rate`, `false_positive_rate`, `suggested_level`, `direction`, `recommendation`, `degraded`, `reasons` — строго по объективным сбоям агента и кода без слежки за человеком, [ADR-0048](../adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)). |
| `POST /api/coordinator/autonomy/override` | `post-coordinator-autonomy-override` | Операторская отмена делегированного A1/A2/A3/A4-решения координатора в 1 клик (обновляет метрики калибровки, помечает карточку `overridden` и немедленно рассылает SSE-уведомление активным воркерам). |
| `POST /api/coordinator/autonomy/veto`, `POST /api/coordinator/autonomy/undo` | `post-coordinator-autonomy-veto`, `post-coordinator-autonomy-undo` | Вето на ожидающее A4 авто-слияние до истечения окна вето и откат уже выполненного A4 авто-слияния (`git update-ref`/`git revert`). |
| `GET /api/coordinator/chief/stream` | Chi SSE (`internal/desk/coord/chief_stream.go`) | Живой операторский SSE-поток ходов Chief Coordinator: опциональный `?turn_id=`, replay-буфер до 512 событий / 128 KiB, keepalive каждые 15 с, события `connected`, `turn_start`, `step` (`thinking`, `tool_start`, `tool_end`, `progress`, `cards_generating`), `text_delta`, `usage`, `turn_end`; клиент `use-chief-stream.ts` передаёт `after_seq` при переподключении. |
| `POST /api/coordinator/chief/turns/{id}/cancel` | `post-coordinator-chief-turn-cancel` | Реальная отмена активного хода Chief Coordinator (отменяет контекст и завершает процесс CLI-раннера с публикацией `turn_end`). |
| `GET /api/coordinator/chief/status`, `POST .../wake`, `POST .../session/reset`, `GET .../turns`, `GET .../sessions` | `*-coordinator-chief-*` | Состояние, пробуждение, сброс сессии и история ходов/сессий Chief Coordinator. |
| `GET /api/coordinator/cards`, `POST /api/coordinator/cards/{id}/decide` | `get-coordinator-cards`, `post-coordinator-card-decide` | Просмотр Action Cards (включая видимые карточки `gate_decision`) и принятие решения с проверкой `expected_state_digest`. |
| `GET /api/coordinator/intake*`, `POST /api/coordinator/intake/enqueue`, `/api/coordinator/journal*` | `*-coordinator-intake*`, `*-coordinator-journal*` | Контур карантинного приёма (`Quarantined Intake Spoke`) и журнал координатора. Read-only агентские проекции: `GET /api/agent/coordinator/{intake,intake/{id},fleet/status,fleet/logs/{id},journal,journal/{id}}`. |

### 4. Встроенный RAG (`ADR-0026`), научный поиск, входящие сигналы, утверждения, блобы, зоны и телеметрия (`internal/desk/knowledge/`, `internal/desk/orchestration/intake/`, `internal/desk/observability/`, `internal/desk/artifacts/`)

| Метод и путь | OperationID | Назначение |
| :--- | :--- | :--- |
| `GET /api/rag/sources`, `GET /api/rag/search`, `GET /api/rag/read` | Feature mux (`internal/desk/knowledge/rag_http.go`, `internal/desk/rag.go`) | Встроенный гибридный RAG на PostgreSQL 17 ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)): список источников и статус эмбеддера/runtime, гибридный поиск и чтение фрагментов (`operator` и `agent`). |
| `POST /api/rag/sources`, `DELETE /api/rag/sources/{key}`, `POST /api/rag/reindex`, `POST /api/rag/models/pull` | Feature mux (`internal/desk/knowledge/rag_http.go`) | Регистрация/удаление локальных источников RAG, переиндексация и загрузка локальной модели `llama.cpp` (только `operator`). |
| `POST /api/agent/research/search`, `GET /api/agent/research/paper/*` | Feature mux (`internal/desk/knowledge/research_http.go`) | Поиск по внешним научным источникам (arXiv, OpenAlex) и чтение кэшированной метаинформации статей (`operator` и `agent`). |
| `POST /api/ingest` | `post-ingest` | Приём внешних сообщений (`eml`, `jira`, `messenger`; [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md), `internal/desk/orchestration/intake/ingest.go`): дедупликация по `(channel, external_id, external_revision)`, fail-closed аудит, очистка невидимого Unicode (`StripIngressUnicode`), редактирование секретов до записи `sanitized_blob_sha256`, карантин без автопривязки к задачам. |
| `POST /api/signals`, `GET /api/signals`, `GET /api/signals/{id}/revisions` | Feature mux (`internal/desk/api_signals.go`, `internal/desk/knowledge/signal_v1_http.go`) | Приём структурированных внешних сигналов `Signal v1` с версионированием, отзывами и outbox-распространением ([ADR-0054](../adr/ADR-0054-external-signals-shared-context-and-pluggable-memory.md)): `POST /api/signals` доступен строго `connector` со скоупом `signals:connection:<connection_id>`, а чтение `GET /api/signals` и истории ревизий `GET /api/signals/{id}/revisions` — только `operator`. |
| `GET /api/claims` | `get-claims` | Список структурированных утверждений (`claim`) и субъектно-вычисляемых состояний `claim_state` (`internal/desk/knowledge/api_claims.go`, с фильтрацией `private`-оснований для `agent`, поддержкой `?origin_message_id=`, `?topic_key=`, `?recorded_at=`, `?valid_at=`). |
| `POST /api/claims` | `create-claim` | Создание утверждения из выделенной цитаты письма/сигнала (только `operator`). |
| `POST /api/claims/{id}/evidence` | `add-claim-evidence` | Добавление основания (`observation`/`attestation`/`decision`, `supports`/`contradicts`/`supersedes`, `input_digest`, би-темпоральные границы). |
| `POST /api/claims/{id}/draft` | `draft-claim-criterion` | Идемпотентная подготовка черновика критерия (`plan`/`openspec`/`adr`) без мутации `plan_rev`/`current_plan`. |
| `POST /api/blobs` | `post-blob` | Сохраняет content-addressed блоб с дедупликацией по SHA-256 (`desk_blobs`). |
| `GET /api/blobs/{sha256}` | `get-blob` | Читает и верифицирует целостность блоба по SHA-256; для `agent` проверяет ACL и отклоняет `private` и «сиротские» блобы (`403`). |
| `POST /api/zones`, `GET /api/zones` | `post-context-zone`, `get-context-zones` | Создаёт, обновляет или читает записи в зонах `confirmed`, `private` или `derived` (`internal/desk/knowledge/api_zones.go`). |
| `POST /api/telemetry`, `GET /api/telemetry`, `POST /api/telemetry/event`, `GET /api/metrics/optimization`, `GET /api/metrics/otel` | `*-telemetry*`, `get-optimization-metrics`, `get-otel-metrics` | Ресурсная телеметрия запусков (`tokens_in`, `tokens_out`, `duration_ms`, `cost_usd`), события, метрики оптимизации и OTel-снимок (`internal/desk/api_metrics.go`, `internal/desk/observability/otel.go`). |
| `GET /api/reports/activity-timeline` | `get-activity-timeline` | Сменный таймлайн активности (`window=1h\|6h\|12h\|24h`, активные и завершённые `runs`, коммиты целевой ветки `commits`) и сводка `friction` (`ActivityTimelineFriction`: `returns`, `failed_runs`, `test_guard_fails`, `waivers`, `pending_reviews`, `total_events` и лента событий `items` — без метрик слежки за человеком по [ADR-0048](../adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md); `operator` и `agent`). |
| `POST /api/trace/import` | `import-trace` | Импорт канонических внешних трасс эпизодов `EpisodeTrace` (`application/json`, [ADR-0049](../adr/ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md)) в выбранный локальный проект (`internal/desk/api_metrics.go`; строго `operator` в `--mode=local`, в `--mode=remote` отклоняется с `403`). |
| `GET/POST /api/agent/friction`, `GET /api/coordinator/friction`, `/api/review-artifacts*` | `*-friction*`, `*-review-artifacts*` | Регистрация и просмотр отчётов о трении агента (`internal/desk/observability/friction_http.go`) и вложений ревью (`internal/desk/artifacts/http.go`). |
| `GET /api/day` | `get-day-summary` | Формирует сводку режима «День»: приоритеты A1-A3, активные запуски с телеметрией, ожидающие слияния и состояние зон. |
| `GET /api/sync/snapshot` | `get-sync-snapshot` | Детерминированный экспорт Team Hub, включающий строго зону `confirmed` (`internal/desk/knowledge/api_sync.go`, только `operator`). |

### 5. Служебные маршруты, OpenAPI и SSE (`internal/desk/routes/`, `internal/desk/events/`)

| Метод и путь | Назначение |
| :--- | :--- |
| `GET /api/openapi.json`, `/api/openapi.yaml`, `/api/openapi-3.0.{json,yaml}` | Спецификация OpenAPI 3.1 / 3.0, сгенерированная Huma v2 (`OpenAPIPath = "/api/openapi"`). |
| `GET /api/events` | Поток Server-Sent Events (`text/event-stream`) на базе `tmaxmax/go-sse` (`internal/desk/events/broker.go`), разделённый на два независимых канала `events:operator` и `events:agent` (у каждого своё кольцо воспроизведения на 128 событий и `Last-Event-ID`). События с флагом `Private` (личные письма и `.eml`) маршрутизируются строго в `events:operator`. |
| `GET /api/coordinator/chief/stream` | Операторский SSE-поток живого выполнения хода Chief Coordinator (`connected`, `turn_start`, `step`, `text_delta`, `usage`, `turn_end`). |
| `GET /metrics` | Метрики в формате Prometheus (`internal/desk/observability/metrics_prometheus.go`). |
| `GET /files/{id}/{name}` | Отдача приложенных PDF-файлов задачи. |
| `POST /mcp`, `DELETE /mcp` | Streamable HTTP MCP-сервер (`GET /mcp` возвращает `405 Method Not Allowed`). |
| `GET /*` | Статические файлы встроенного Sliding Desk UI (`internal/desk/ui/`). |

## Конвейер OpenAPI 3.1 и кодогенерация Orval

Единый источник контракта между Go-сервером `vrn-desk` и фронтендом `web/` — схема Huma v2:

```sh
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

1. [`scripts/gen_openapi.go`](../../scripts/gen_openapi.go) вызывает `desk.OpenAPISpecJSON()` (`internal/desk/api.go`) и записывает форматированный OpenAPI 3.1 в `web/openapi.json`.
2. `bun run generate:api` запускает **Orval** (`web/orval.config.ts`) и перегенерирует типизированные хуки TanStack Query в `web/src/api/generated/desk.ts` и модели TypeScript в `web/src/api/generated/model/` (включая `/api/state`, `/api/tasks/{id}`, `/api/letters/{id}`, `/api/reviews/{id}`, `/api/claims`, `/api/ingest`, `/api/onboarding/*`, `Checklist.adrs` и `Checklist.capabilities`).
3. Поверх сгенерированных хуков работает адаптер [`web/src/api/use-desk-data.ts`](../../web/src/api/use-desk-data.ts) и модуль детальной гидратации `web/src/api/desk/detail.ts`, а транспортный мутатор `web/src/api/mutator.ts` добавляет `X-VRN-Desk: 1`, отслеживает `X-VRN-UI-Version` и разбирает RFC 9457 `problem+json`.

## Идемпотентность команд (`command_id`)

Мутирующие вызовы `POST /api/action`, `POST /api/git/merge` и `POST /api/claims*` поддерживают поле `command_id` (шаблон `^[A-Za-z0-9._:-]{1,128}$`, реализация в `internal/desk/commands/commands.go`):

1. Сервер вычисляет канонический `request_sha256` полезной нагрузки (без самого `command_id`) и резервирует запись в `desk_commands` со статусом `reserved`.
2. При повторной отправке того же `command_id`:
   - если изменились `actor`, `operation` или `request_sha256` -> **`409 Conflict`**;
   - если статус `succeeded` -> возвращается сохранённый JSON-результат без повторного выполнения;
   - если статус `failed` или `uncertain` -> **`409 Conflict`** с предложением проверить статус через `GET /api/commands/{id}` и обновить снимок Почты.
3. При таймауте или отмене контекста статус фиксируется как `uncertain` (через `context.WithoutCancel`), чтобы исключить «тихое» дублирование.

## Streamable HTTP MCP (`/mcp`, `internal/desk/integrations/mcp*.go`)

`vrn-desk` поднимает stateless JSON-RPC 2.0 MCP-сервер (`MCP-Protocol-Version: 2025-03-26`, `Stateless: true`, `JSONResponse: true`) на `POST /mcp` (`internal/desk/integrations/mcp.go`, `mcp_context.go`, `mcp_tasks.go`, `mcp_outbound_tools.go`, `mcp_external_tools.go`) для субъектов `agent:mcp` и `external_consumer`. Ограничение тела — `128 KiB`, проверка `Origin` и `Sec-Fetch-Site` обязательна.

Сервер поддерживает **9 инструментов** (7 инструментов внутреннего контура `agent:mcp` — 6 базовых SDD-инструментов и `sdd_publish_action` при включённом `OutboundActions` — и 2 изолированных read-only инструмента внешнего потребителя `external_consumer` по [ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)):

| Инструмент | Режим / субъект | Входные параметры | Что делает и гарантии безопасности |
| :--- | :--- | :--- | :--- |
| **`sdd_get_spec`** | `read-only` (`agent`) | `name` (или `capability`), опционально `change` | Читает `openspec/specs/<name>/spec.md` (или delta в `openspec/changes/<change>/specs/<name>/spec.md`) из коммита целевой ветки Git, возвращает `sha`, требования и текст. |
| **`sdd_get_adr`** | `read-only` (`agent`) | `id` (`ADR-NNNN`) | Читает документ ADR из каталога проекта целевой ветки, возвращает метаданные (`status`, `affects_c4`, `capabilities`), `sha` и тело. |
| **`sdd_list_adrs`** | `read-only` (`agent`) | опционально `status` | Возвращает список метаданных всех ADR целевой ветки с опциональной фильтрацией по статусу (`accepted`, `proposed`, `deprecated`, `superseded`). |
| **`sdd_get_context_pack`** | `read-only` (`agent`) | опционально `query`, `task`, `capability` | Собирает компактный срез: граф C4, релевантные спецификации (с фильтрацией по capability или локальному BM25), связанные ADR и статусы задач (`VRN-N`). Проверяет `query` через `gitleaks/v8`. |
| **`sdd_search_context`** | `read-only` (`agent`) | `query` (до 1000 байт) | Выполняет поиск по встроенному гибридному индексу PostgreSQL 17 с автоматическим локальным Okapi BM25 fallback ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)). Отклоняет запросы с секретами (`secret_detected`) и редактирует секреты в выдаче. |
| **`sdd_propose_note`** | `propose-only` (`agent`) | `title` (<= 160), `body` (<= 32 KiB), `provenance`, `endorsed`, `source` | Создаёт входящее письмо со статусом `pending` (`auto_approved: false`, `sender: "MCP"`) для решения человека. По [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) сервер **игнорирует** клиентские флаги доверия (`endorsed: true` / `provenance: trusted_local`), всегда записывает `channel='mcp'`, `integrity='untrusted'` в `message_provenance` и сканирует текст на секреты (`secret_detected`). Никогда не пишет в Git или Jira напрямую. |
| **`sdd_publish_action`** | `bound-action` (`agent`) | `payload_digest`, `target_system`, `recipient_ref`, `text`, `result_ref`, `result_revision` | Публикует точную полезную нагрузку, покрытую сохранённым прямым подтверждением человека (`mcp_bound_publication_approval`, [ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)); перепроверяет `payload_digest`, редакцию результата, права и `tool_schema_sha256` под блокировкой; при исходе `unknown` требует сверки перед повтором. |
| **`sdd_get_result`** | `read-only` (`external_consumer`) | `result_ref` или внешний ключ канала | Возвращает последний опубликованный результат (`Published Result` с раздельными осями `checks`, `acceptance`, `deployment`) в пределах разрешённого канала потребителя без утечки факта существования недоступных записей ([ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)). |
| **`sdd_list_changes`** | `read-only` (`external_consumer`) | опционально `cursor`, `limit` | Возвращает снимок или продолжение дедуплицированной ленты изменений опубликованных результатов по непрозрачному курсору с соблюдением скоупов потребителя ([ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)). |

> [!TIP]
> Ошибки аргументов, `provenance_denied`, `secret_detected` и `not_found` возвращаются внутри `CallToolResult` с `isError: true` и структурированным объектом `{"error": "...", "code": "..."}`, не разрывая MCP-сессию.

---
status: accepted
affects_c4: [desk, desk-orchestration, desk-transaction, desk-shared, security, model, agent, ui-api, ui-desk]
capabilities: [mail, agent-inbox, desk-workbench, work-review, context-sources]
---

# ADR-0050: Удалённый режим сервера (`--mode=remote`), аутентификация, RBAC и мультипользовательская идентичность

> Обновляет [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) и развивает [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md) и [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md).

## Контекст

Текущая реализация `vrn-desk` спроектирована как однопользовательский локальный сервис на `127.0.0.1`, безопасность которого опирается на предположение, что доступ к loopback-порту имеет только локальный владелец рабочей станции. Аудит кодовой базы выявил пять критических ограничений, исключающих сетевое экспонирование без пересмотра периметра аутентификации и модели субъектов:

1. **Автовыдача операторской cookie без аутентификации:** обработчик `GET /` (`internal/desk/http.go`, `internal/desk/auth/principal.go`) безусловно выдаёт бессрочную cookie `ctx_operator_session` (без `Secure: true`, на статическом HMAC от `operator.token`), мгновенно наделяя любого клиента с валидным `Host` ролью `RoleOperator`.
2. **Неаутентифицированный доступ агента, MCP и метрик:** заголовки `X-VRN-Actor: agent` + `X-VRN-Desk: 1` безусловно присваивают роль `agent:local` (`internal/desk/auth/principal.go`), маршрут `/mcp` открыт как `agent:mcp` без токена (`internal/desk/http.go`), а `/metrics` обходит `checkRequestACL` (`internal/desk/routes/security.go`).
3. **Поверхность хостового RCE, полного дампа БД и чтения произвольных путей:** `PUT /api/coordinator/runners` (`internal/desk/orchestration/coordination/api_coordinator.go`, `internal/coordinator/types.go`) не ограничивает `Binary` серверным allowlist; `POST /api/runners/launch` (`internal/desk/runtime/api_runner.go`), `POST /api/workspace` (`internal/desk/workspace/workspace.go`), `internal/eval/evaluator.go` и `internal/desk/merge/derived.go` исполняют процессы на хосте; `internal/coordinator/isolation.go` монтирует каталог worktree без `<repo>/.git/worktrees`; `GET /api/backup/export` и `POST /api/backup/restore` (`internal/desk/backup_api.go`) позволяют выгрузить или перезаписать всю БД; `POST /api/rag/sources` (`internal/desk/knowledge/rag_http.go`) принимает произвольный `root_path` на диске сервера.
4. **Отсутствие модели пользователей и хардкод `'local'`:** в PostgreSQL отсутствует таблица пользователей, а идентификатор актёра захардкожен в `'local'`, `"developer"` и `"Вы"` в SQL-запросах (`internal/desk/sql/queries/mail_work.sql`, `internal/desk/sql/queries/work_plan.sql`, `internal/desk/sql/queries/critical_question.sql`, `internal/desk/sql/queries/recheck.sql`), представлении `critical_history` (`internal/desk/sql/schema/extensions.sql`), `visible_links` (`internal/desk/sql/schema/schema.sql`), триггере `validate_answer()` (`internal/desk/sql/migrations/extra/034_control_level_and_a_gates.sql`), методе `CommandActor()` (`internal/desk/deskkit/principal.go`) и клиентских мутациях (`web/src/api/desk/use-desk-mutations.ts`).
5. **Неопределённость границы `private` в команде:** в однопользовательском контуре `confidentiality = 'private'` означало «видно локальному оператору, скрыто от агента»; в командной работе требуется однозначная семантика доступа людей и ролей.

## Решение

### 1. Явный двухрежимный запуск `--mode=local|remote` (fail-closed в `remote`)

Сервер `vrn-desk` (`cmd/vrn-desk/main.go`) вводит явный флаг `--mode=local|remote` (переменная среды `VRN_MODE`, значение по умолчанию — `local`):

- **Режим `local`:** сохраняет 100% обратную совместимость с однопользовательским локальным запуском на `127.0.0.1` (`operator.token`, `connector.token`, локальная cookie-сессия, локальный `Vernier.app`, локальный `POST /api/workspace`).
- **Режим `remote` (fail-closed):**
  - Полностью отключается автовыдача операторской cookie на `GET /`. Неаутентифицированные запросы к API возвращают `401 Unauthorized` без выдачи сессии; UI перенаправляет пользователя на поток входа OAuth2/OIDC.
  - Полностью запрещаются бестокеновый `X-VRN-Actor: agent` и открытый `/mcp`: каждый не-браузерный запрос (CLI, воркеры, коннекторы, MCP) обязан предъявлять валидный `Authorization: Bearer` токен.
  - `/metrics` и внутренние диагностические маршруты выносятся на отдельный внутренний admin-порт (привязанный к loopback/внутренней сети) либо закрываются строгой аутентификацией `admin`.
  - В `PUT /api/coordinator/runners` и `POST /api/runners/launch` запрещены произвольные пути `Binary`: допустимы только профили из серверного allowlist администратора с обязательной контейнерной/sandbox-изоляцией (с корректным монтированием `<repo>/.git/worktrees` в `internal/coordinator/isolation.go`).
  - `POST /api/workspace` (открытие локального IDE/Finder/Terminal хоста) полностью отключён и возвращает `403`/`404`.
  - `GET /api/backup/export` и `POST /api/backup/restore` доступны строго роли `admin` (либо полностью отключаются в `remote` флагом в пользу внешнего PITR PostgreSQL); внутренние пути сервера (`safety_backup_path`, `sanitized_dsn`) не раскрываются в UI.
  - `POST /api/rag/sources` доступен строго роли `admin` и валидирует `root_path` против явного серверного allowlist разрешённых корневых каталогов (по умолчанию — только каталог репозитория или выделенный volume).

### 2. Аутентификация: браузерные OIDC/OAuth2 сессии и scoped API-токены

- **Браузерные и нативные сессии (`user_session`):**
  - Выдаются исключительно после успешного входа через OAuth2/OIDC с PKCE `S256`, `state` и `nonce` (детали привязки Git-провайдеров — в [ADR-0052](ADR-0052-git-account-identity-binding-and-scoped-prpublish.md)).
  - Хранятся в PostgreSQL в таблице `user_session` (хранится только SHA-256 хеш непрозрачного идентификатора сессии, `actor_id`, `expires_at`, `revoked_at`, `user_agent`, `last_seen_at`).
  - Передаются в браузерной cookie с атрибутами `HttpOnly; Secure; SameSite=Lax`, ограниченным TTL, скользящей ротацией и немедленным серверным отзывом при выходе.
  - Контракт `GET /api/auth/me` возвращает профиль текущего `actor`, его роль в проекте и карту доступных серверных `capabilities`.
- **Scoped API-токены (`api_token`):**
  - Префиксы по назначению: `vrn_pat_` (персональный токен пользователя для CLI и `vrn mcp`), `vrn_agt_` (ограниченный токен агентского запуска/раннера), `vrn_con_` (токен внешнего коннектора для карантинного `POST /api/ingest`).
  - В БД хранится только префикс и криптографический хеш (SHA-256/Argon2), а также `actor_id`, `role`, `project_ids`, `scopes`, `expires_at` и `revoked_at`.
  - Токены `vrn_agt_` могут быть дополнительно привязаны к конкретному `run_id` или read-only MCP-скоупу (`mcp:read`).

### 3. Модель мультипользовательской идентичности и ликвидация `'local'`

В схему PostgreSQL вводятся таблицы:

| Таблица | Назначение и ключевые поля |
| :--- | :--- |
| `actor` | Канонический субъект: `id text PRIMARY KEY` (`usr:<uuidv7>` для людей, `sys:*`, `agent:*`, `connector:*` для нечеловеческих субъектов), `kind` (`human` \| `agent` \| `connector` \| `system`), `display_name`, `avatar_url`, `git_name`, `git_email`, `disabled_at`. |
| `project_member` | Членство и роль субъекта в проекте: `(project_id, actor_id, role, synced_from_git_perm, synced_at)`. |
| `user_session` | Активные и отозванные сессии пользователей с SHA-256 хешем и TTL. |
| `api_token` | Scoped Bearer-токены (`vrn_pat_`, `vrn_agt_`, `vrn_con_`) с ролями, скоупами, TTL и отзывом. |
| `security_audit_log` | Append-only журнал событий безопасности (входы, выпуски/отзывы токенов, отказы `401`/`403`, смены ролей и привилегированные операции). |

Ликвидация хардкода `'local'`:
- Для обратной совместимости исторических данных миграция создаёт запись `actor(id='local', kind='system')`.
- Из триггера `validate_answer()` (`internal/desk/sql/migrations/extra/034_control_level_and_a_gates.sql`), представления `critical_history` (`internal/desk/sql/schema/extensions.sql`), `visible_links` (`internal/desk/sql/schema/schema.sql`), SQL-запросов (`internal/desk/sql/queries/*.sql`) и `deskkit.Principal.CommandActor()` (`internal/desk/deskkit/principal.go`) удаляется литерал `'local'`/`"developer"`: права проверяются по `actor.id` и роли в `project_member` (или явно назначенному ревьюеру), а в историю команд и решений записывается реальный `actor_id`.

### 4. Ролевая матрица (RBAC)

| Роль | Область полномочий | Ограничения |
| :--- | :--- | :--- |
| `admin` | Полные права `maintainer` + настройки проекта и целевой ветки по умолчанию, управление ролями `project_member`, allowlist раннеров и `rag/sources`, аудит, бэкапы (если включены). | Не может обходить оракул `A0` и инварианты целостности Git. |
| `maintainer` | Решения `A1`–`A4`, слияние (`merge`), `prpublish`, утверждение/оспаривание `claim`, запуск и отмена воркеров, `endorse_run`, чтение и запись `private`-переписки проекта. | Нет доступа к серверному allowlist раннеров, RAG-путям диска и серверным бэкапам. |
| `member` | Чтение публичного состояния, переписка, комментарии, создание предложений (`proposal`), просмотр графа и диффов. | Запрещены решения `A2`–`A4`, `merge`, `prpublish`, смена `control_level` и доступ к `private`. |
| `viewer` | Строго read-only просмотр публичного состояния проекта, диффов, спецификаций и графа. | Запрещены любые мутации и доступ к `private`. |
| `agent` / `connector` | Системные нечеловеческие роли ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)): `agent` работает в пределах своего запуска/скоупа, `connector` — только карантинный `POST /api/ingest`. | Строгий `403 Forbidden` на `A1`–`A4`, `merge`, `private`, `/api/sync/snapshot` и администрирование. |

### 5. Граница конфиденциальности `private` (`project-human-only`) и соблюдение `ADR-0048`

- В мультипользовательском проекте метка `confidentiality = 'private'` означает **`project-human-only`**: содержимое видно авторизованным людям-участникам проекта с правом доступа к приватной зоне (`admin` и `maintainer`) и **никогда не раскрывается** акторам `agent`, `connector`, `viewer` и неаутентифицированным клиентам — включая `/api/state`, `/api/blobs/{sha256}` (без оракула существования), SSE-потоки, полнотекстовый поиск, MCP и субъектную проекцию `claim_state` ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)).
- Запись `actor_id` в `decision`, `critical_decision`, `autonomy_audit_log`, `desk_commands`, `work_run.taint_endorsed_by` и `security_audit_log` служит исключительно инженерной атрибуцией и аудитом прав. В соответствии с [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md) запрещено строить на этих данных метрики скорости ревью, продуктивности или поведенческой слежки за людьми.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Вынести аутентификацию полностью во внешний reverse-proxy (Basic Auth / ForwardAuth) без модели `actor` внутри `vrn-desk` | Не решает авторизацию `agent`/`connector`/`/mcp`, не различает роли `admin`/`maintainer`/`member`/`viewer`, оставляет хардкод `'local'` в БД и не защищает от RCE/утечки `private`. | Встроенный `--mode=remote` с fail-closed проверкой `user_session`/`api_token`, таблицей `actor` и серверным RBAC. |
| Сделать `private` видимым строго одному автору (`author-only`) | Ломает совместное ревью и эскалации между мейнтейнерами проекта в командном сервере, требуя отдельной системы ACL на каждое письмо. | Зафиксировать `private = project-human-only` (доступно `admin` и `maintainer`, полностью закрыто для агентов, коннекторов и `viewer`). |
| Оставить общий `operator.token` на всю команду в `remote` | Невозможны отзыв прав отдельного сотрудника, атрибуция решений `A1`–`A4` и разграничение `viewer`/`member`/`maintainer`/`admin`. | Индивидуальные OIDC/OAuth2 сессии (`user_session`) и отзываемые scoped токены (`api_token`). |

## Последствия и проверка

- **Положительные:**
  - Закрываются все критические блокеры сетевого периметра (автовыдача cookie, бестокеновый агент/MCP, открытый `/metrics`, хостовый RCE через раннеры и `/api/workspace`, открытые дампы БД и чтение произвольных каталогов через RAG).
  - Полностью сохраняется 100% обратная совместимость режима `local` для индивидуальной локальной работы.
  - Обеспечивается сквозная атрибуция инженерных решений и ролевой контроль без нарушения принципа *No Human Surveillance* ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).
- **Компромиссы:**
  - Требуется последовательная миграция SQL-запросов и триггеров от литерала `'local'` к `actor`/`project_member` и расширение ACL-тестов на обе ветки (`local` и `remote`).
- **Способ проверки:**
  - Автоматизированные security-тесты `remote`-режима: отказ выдачи cookie на `GET /`, `401` на бестокеновый `X-VRN-Actor: agent` и `/mcp`, защита `/metrics`, `403` на `POST /api/workspace`, allowlist для `runners` и `rag/sources`, изоляция `private` (`project-human-only`) для `agent`/`viewer` и доступность для `maintainer`/`admin`.
  - Сохранение прохождения всех существующих тестов `local`-режима (`internal/desk/orchestration/intake/provenance_claims_test.go`, `internal/desk/orchestration/intake/actor_test.go`, `internal/desk/orchestration/intake/zones_test.go`, `internal/desk/routes/acl_test.go`).
  - `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.

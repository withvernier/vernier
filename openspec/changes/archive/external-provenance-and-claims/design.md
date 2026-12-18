# Граница доверия внешних входящих, происхождение сообщений и жизненный цикл утверждений

C4. Компонент `desk` вводит серверную идентификацию субъектов и карантин входящих, `model` добавляет Goose-миграцию №3 (три неизменяемые таблицы поверх `desk_blobs` и `letter`), `security` усиливает очистку на ingress, `agent` работает через фильтрованные серверные проекции, а `mail-ui` отображает вычисляемое состояние и локальные расхождения `≠`.

Изолированный конвейер AI-извлечения (парсер без инструментов + read-only проверяльщик + узкий `endorse_artifact(content_hash)`) намеренно вынесен в отдельный Этап 3; Этапы 1–2 полностью работают и безопасны без LLM.

## 1. Серверная идентификация и матрица полномочий (Deny-by-Default)

Заголовок `X-VRN-Actor` сохраняется для обратной совместимости только как декларация клиента, но не выдаёт полномочий сам по себе. Сервер вычисляет субъекта `ResolvePrincipal(r)` из подтверждённого источника транспорта:

| Субъект | Как сервер устанавливает идентичность |
|---|---|
| `operator` | Браузер (`web/`, `web-next/`): `HttpOnly; SameSite=Strict; Path=/` cookie `ctx_operator_session` (per-process секрет, привязанный к `host`, выдаётся на `GET /` и автоматически работает в `fetch` и `EventSource("/api/events")`) + `Sec-Fetch-Site: same-origin` (+ `X-VRN-Desk: 1` для не-SSE API). Локальный `vrn` CLI: per-instance файл `$DATA_DIR/operator.token` (`0600`, запрещён для агента в `vrn.rules`) в `Authorization: Bearer` |
| `agent` | Локальный `vrn agent` / `vrn hook` (без operator/connector токена) и локальный loopback `/mcp` (ограничен read-only инструментами и `sdd_propose_note`) |
| `connector` | Выделенный per-instance `$DATA_DIR/connector.token` (Jira / почта / мессенджер), допускающий только `POST /api/ingest` |
| `unknown` | Любой запрос без подтверждённого токена/сессии (включая голый `X-VRN-Actor: operator` без токена/cookie и произвольные заголовки) |

Разделение трёх ролей идентичности:
- `ingress_principal_id` — кто доставил сообщение в Desk (например, коннектор Jira или локальный импорт EML);
- `author_principal_id` — установленный автор сообщения (`NULL`, если автор не подтверждён);
- `actor_id` — субъект, создавший свидетельство или решение.

Закрытая матрица полномочий (одинакова для `/api/action`, `/api/git/merge`, `/api/commands/{id}`, `/api/state`, `/api/day`, `/api/zones`, `/api/blobs/{sha256}`, `/files/*`, SSE и MCP):

| Операция | `operator` | `agent` | `connector` | `unknown` |
|---|---|---|---|---|
| Операторские действия (`/api/action`: `approve`, `return`, `answer`, `take`, `link`, `dismiss`, `close_task`, `endorse_run`, `decide_critical`; `/api/git/merge`; `POST /api/zones confirmed`; `/api/sync/snapshot`) | Да | `403` | `403` | `403` |
| Агентские команды (`/api/action` allowlist: `proposal`, `ask`, `critical`, `progress`, `plan`, `check`, `start`, `stop`, `submit`, `consult`, `handoff`, `taint_run`; `/api/check-write`; `POST /api/zones derived`) | Да | Да | `403` | `403` |
| Внешний приём (`POST /api/ingest`) | Да | `403` | Да (только `untrusted`) | `403` |
| Чтение `/api/state`, `/api/day`, `/api/search`, `/api/find`, `/api/knowledge`, `/api/plan-diff/{id}`, `/api/git/{sha}`, `/api/telemetry`, `/api/commands/{id}`, SSE, MCP | Полная проекция (`events:operator` SSE) | `200`, серверная проекция **без `private`**, с маскированием сырого `body` для публичных `untrusted`-писем, отдельный SSE-топик `events:agent` (с собственным `FiniteReplayer`), `/api/commands/{id}` только свои команды, `/api/day` без `Zones.Private` | `403` | `403` |
| Запись `POST /api/blobs` и чтение `/api/blobs/{sha256}`, `/files/*` | Полный доступ в проекте | `GET` только на объекты с разрешённой публичной ссылкой (никогда для orphan/`private`; знание SHA-256 не даёт доступа); `POST /api/blobs` не раскрывает `deduplicated` по `private`-блобам | `403` | `403` |

## 2. Схема данных — Goose-миграция №3 (строго после создания `desk_blobs`)

В `internal/desk/migrations.go` `extensions.sql` выполняется *до* создания `desk_blobs`. Поэтому три новые таблицы добавляются отдельной Goose-миграцией №3 после `desk_blobs`. На все три таблицы вешается существующий триггер неизменяемости `reject_edit()` (`BEFORE UPDATE OR DELETE`).

Исторические письма при миграции не получают `integrity = 'trusted'` автоматически: для ранее сохранённых записей без установленного происхождения выставляется `untrusted` (для `maildir`/внешних) или `unknown` (`sender_kind`), а новые входящие обязаны писать `message_provenance` в той же транзакции, что и `letter` (`work_submit.go`, `import.go`, `mcp.go`, `refresh.go`).

### 2.1. `message_provenance` (immutable, 1-to-1 к `letter`/`message`)

```sql
CREATE TABLE IF NOT EXISTS message_provenance (
  message_id           bigint PRIMARY KEY REFERENCES letter(id),
  channel              text NOT NULL CHECK (channel IN ('local','system','eml','jira','messenger','mcp')),
  sender_kind          text NOT NULL CHECK (sender_kind IN ('human','agent','external_ai','unknown')),
  ingress_principal_id text,
  author_principal_id  text,
  integrity            text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
  confidentiality      text NOT NULL CHECK (confidentiality IN ('public','private')),
  sanitized_blob_sha256 text REFERENCES desk_blobs(sha256),
  original_sha256      text CHECK (original_sha256 IS NULL OR original_sha256 ~ '^[0-9a-f]{64}$'),
  audit_findings       jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(audit_findings) = 'array'),
  suggested_task_id    uuid REFERENCES task(id),
  received_at          timestamptz NOT NULL DEFAULT clock_timestamp()
);
```

- **Единый источник приватности:** при записи письма `letter.private` и `message_provenance.confidentiality` задаются согласованно в одной транзакции (`private = true` ⇔ `confidentiality = 'private'`), дальнейшее изменение заблокировано триггером.
- **Секреты, Zero-Width и порядок импорта (100 КиБ в `desk_blobs` против 8 МиБ EML):** дедупликация по `(account, external_id)` выполняется **до** записи в `desk_blobs` (чтобы повторный импорт не плодил осиротевшие блобы). Очистка `StripIngressUnicode` (BiDi + Tags + non-leading `Zero-Width`) выполняется **безусловно** на каждом внешнем входе независимо от `HighCount`. Секреты редактируются **до** записи в `desk_blobs` (`sanitized_blob_sha256`, если помещается в лимит размера); для исходных байтов хранится только контрольная сумма `original_sha256` — сырой секрет никогда не сохраняется в `desk_blobs`, поиске, SSE, журнале или экспорте. При ошибке аудита сообщение отвергается fail-closed.
- **Обязательный карантин и защита `task.title`:** каналы `eml`, `jira`, `messenger`, `mcp`, а также любые `external_ai`/`unknown` всегда получают `integrity = 'untrusted'`. Привязка к задаче (`link`/`take`) распространяется на конкретный снимок цепочки и **не меняет** `integrity`; при `take` по `private`-письму запрещено автокопирование `letter.title` в публичный `task.title` (требуется явный непустой заголовок оператора). Пришедшие позднее внешние ответы сохраняют `parent` и наиболее строгую приватность/недоверенность, но остаются `pending` до явного действия оператора.
- **Статус `context_zones` и изоляция поиска:** `context_zones` сохраняется для KV-артефактов и снимков Team Hub (совместимость с `zones_test.go`), но не используется для утверждений; `claim` с `confidentiality = 'private'` или `integrity = 'untrusted'` никогда не индексируются в `search_chunks` и не отправляются в OpenViking.
- **Хранение черновика критерия:** черновик критерия (до явной подачи новой редакции плана) хранится как `claim_evidence(kind = 'decision', relation = 'supports')` с `source_ref.draft_target` (`plan` / `openspec` / `adr`) и не меняет `plan_rev`, `current_plan`, принятые части и активные запуски.

### 2.2. `claim` (immutable, без `UNIQUE(topic_key)`)

```sql
CREATE TABLE IF NOT EXISTS claim (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  statement          text NOT NULL CHECK (btrim(statement) <> ''),
  origin_message_id  bigint REFERENCES message_provenance(message_id),
  source_locator     jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source_locator) = 'object'),
  scope              jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(scope) = 'object'),
  topic_key          text,
  integrity          text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
  confidentiality    text NOT NULL CHECK (confidentiality IN ('public','private')),
  created_at         timestamptz NOT NULL DEFAULT clock_timestamp()
);
```

- `confidentiality` монотонно наследуется от `origin_message_id` (`private` не снимается подтверждением достоверности).
- `topic_key` вычисляется автоматически из устойчивых ключей объекта/свойства (или `NULL`), скрыт от пользователя и **не имеет `UNIQUE`**, чтобы противоречащие утверждения сохранялись одновременно.

### 2.3. `claim_evidence` (append-only, собственные метки доступа и канонический `input_digest`)

```sql
CREATE TABLE IF NOT EXISTS claim_evidence (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  claim_id        uuid NOT NULL REFERENCES claim(id),
  kind            text NOT NULL CHECK (kind IN ('observation','attestation','decision')),
  relation        text NOT NULL CHECK (relation IN ('supports','contradicts','supersedes')),
  source_ref      jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source_ref) = 'object'),
  actor_id        text,
  integrity       text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
  confidentiality text NOT NULL CHECK (confidentiality IN ('public','private')),
  input_digest    text CHECK (input_digest IS NULL OR input_digest ~ '^[0-9a-f]{64}$'),
  valid_from      timestamptz,
  valid_until     timestamptz,
  recorded_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
  supersedes_id   uuid REFERENCES claim_evidence(id),
  CHECK (valid_until IS NULL OR valid_from IS NULL OR valid_until > valid_from),
  CHECK ((relation = 'supersedes') = (supersedes_id IS NOT NULL)),
  CHECK (supersedes_id IS NULL OR supersedes_id <> id)
);
```

- **`supersedes`:** прекращает применимость указанного основания (`supersedes_id`) в пределах того же `claim` с момента `valid_from` нового события (при проверке полномочий и актуальности замещаемой записи). Старая запись физически не изменяется; исторический запрос на прошлую дату `recorded_at <= T` восстанавливает то, что система знала на момент `T`.
- **Канонический `input_digest` (по образцу `internal/desk/recheck_eval.go`):** для наблюдений `source_ref` содержит версионированный массив значимых входов:
  ```json
  { "version": 1, "inputs": [{ "kind": "git_file", "path": "internal/billing/legacy_handler.go", "commit": "...", "content_sha256": "..." }] }
  ```
  Сервер канонизирует и сортирует `inputs` перед хешированием. Смена `HEAD` без изменения `content_sha256` значимых входов **не** переводит наблюдение в `stale_input`.
- **Идемпотентность (3 раздельных уровня):** доставка внешнего сообщения дедуплицируется по `(channel, external_id, external_revision)` (с поддержкой новых редакций изменяемых объектов Jira); пользовательские команды — через существующий `command_id`; автоматические проверки — по идентификатору запуска и `input_digest`.

## 3. Вычисление `claim_state` отдельно для каждого субъекта

**Критическое правило:** сначала сервер фильтрует `claim` и `claim_evidence`, доступные запрашивающему субъекту (для `agent` исключаются все `confidentiality = 'private'`), и **только затем** вычисляет состояние:

| Применимые доступные основания (с учётом пересечения `scope` и времени действия) | Вычисляемое состояние |
|---|---|
| Основания отсутствуют | `unverified` |
| Есть только наблюдения с устаревшим `input_digest` | `stale_input` |
| Есть достаточная поддержка (`supports`) и нет опровержений | `verified` |
| Есть опровержение (`contradicts`) или одновременная поддержка и опровержение | `contradicted` (`≠`, обе стороны сохраняются) |

Совпадение `topic_key` само по себе лишь предлагает сопоставление; `≠` возникает при явном `contradicts` или пересечении области/времени действия. Недоступность внешнего источника сохраняет прежнюю историю и не объявляет утверждение ложным.

## 4. Минимальный UX-контракт (`mail-ui` / `web-next`)

- В визуализации достоверности утверждений единственный сигнальный цвет (`≠`) зарезервирован для установленных расхождений; пунктирная грань отмечает внешнее/неподтверждённое сообщение без снижения читаемости текста.
- На спокойной нити нет обязательных блоков подтверждения знаний. Три действия пользователя: `Проверить`, `Использовать` (создать черновик критерия плана / OpenSpec / ADR без изменения действующего плана; приватная цитата не публикуется в публичный Git-документ автоматически) и `Оспорить`.
- Архитектурное примечание: перед переносом изменений UI в базовые спеки `web-next` регистрируется в `openspec/architecture.yaml` и `internal/openspec/architecture.go` наряду с `web/src`.

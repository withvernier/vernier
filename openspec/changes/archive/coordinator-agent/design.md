# Design: Агент-Координатор (Chief of Staff) — 3 контура, Event Coalescer, Action Cards, БД и API

## 1. Трёхконтурная архитектура и границы доверия

```mermaid
flowchart LR
    EXT["Внешние входы (.eml, Jira, MCP, derived)"] --> SEC["Server Sanitizer (security.AuditText + redact secrets + desk_blobs)"]
    SEC --> C1["Контур 1: Quarantined Intake Spoke (0 тулов, Map-Reduce <= 8 KiB)"]
    C1 --> VAL["Server Schema + Audit Gate (fail-closed, IFC integrity/confidentiality)"]
    VAL -->|"IntakeBrief (public)"| SYNTH["Эфемерный синтез (CoordinatorTurnPacket <= 16 KiB)"]
    SSE["Desk SSE Broker (decision, mail, git, oob_git, taint, dispatch_*)"] --> COAL["Event Coalescer (debounce, P0..P3, Quiet Rules, Intervention Budget)"]
    COAL --> SYNTH
    SYNTH --> C2["Контур 2: Chief Coordinator (Per-Turn CLI Resume, X-VRN-Actor: agent)"]
    C2 --> CARDS["Action Cards Store (dedupe_key, state_digest, foil, risk_level)"]
    CARDS --> UI["Sliding Desk UI (Operator Accept / Edit / Reject)"]
    UI -->|"POST /api/coordinator/cards/{id}/decide"| C3["Контур 3: MWIS Scheduler + DeskCoordinatorSupervisor"]
    C3 --> WORKERS["Изолированные CLI-воркеры (worktree, -pgid, watchdog, FailFastBreaker)"]
```

### Незыблемые инварианты (CaMeL, FIDES, Dual LLM, Progent, Magentic-UI, Proactive Agent)

1. **Data Plane != Control Plane:** Контур 1 не имеет инструментов (`tools = []`), а Контур 2 никогда не получает сырой текст недоверенных писем и приватные `desk_blobs`.
2. **2D IFC (`integrity × confidentiality`):**
   - `integrity` результата Контура 1 всегда фиксируется сервером как `untrusted`; повышение до `trusted` происходит только через явное действие оператора по [ADR-0013](../../../docs/adr/ADR-0013-external-ingress-provenance-and-claims.md).
   - `confidentiality = 'private'` наследуется от исходного письма/зоны к `coordinator_intake_job` и `coordinator_action_card`; такие записи полностью отфильтровываются из `CoordinatorTurnPacket` агентского запуска и из любых не-операторских ответов.
3. **Progent Monotonic Privilege Control:** Chief Coordinator запускается через `internal/coordinator/runner.go` (`BuildAgentEnv` без `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN`, `VRN_ALLOW_DIRECT_MAIN`, `VRN_HOOK_UNBOUND_MAIN`), работает строго с `X-VRN-Actor: agent` и ограничен read-only командами `vrn agent` (`brief`, `show`, `context`, `next`, `spec`, `adr`, `arch`, `worktree audit`). Прямые мутации Git, кода и операторских эндпоинтов отклоняются (`403 Forbidden`).
4. **Детерминизм Контура 3:** принятие оператором `Action Card` типа `dispatch_batch` или `recovery_action` не обходит `schedule.Build` (MWIS), `max_parallel`, `wave_budget`, `coordinator_dispatch_active_uniq`, `taint` и `FailFastBreaker`.

---

## 2. Контур 1: Quarantined Intake Spoke (Map-Reduce, 0 тулов)

### Протокол выполнения

1. Сервер принимает внешний артефакт (`.eml`, Jira, MCP, `external_ai`, `derived`), очищает zero-width/bidi Unicode, редактирует секреты и сохраняет очищенный текст в `desk_blobs` с `source_blob_sha256` и каноническим `input_digest`.
2. Создаётся запись `coordinator_intake_job` (`status = 'queued'`, `integrity = 'untrusted'`, `confidentiality = source.confidentiality`).
3. **Map-фаза (`status = 'mapping'`):** текст разбивается на детерминированные чанки `<= 8192` байт по границам абзацев с повторением шапки метаданных. Каждый чанк отправляется в изолированный CLI/LLM-вызов с **нулевым набором инструментов** (`0 tools`) и строгим контрактом JSON Schema (`ChunkExtract`):
   ```json
   {
     "chunk_index": 0,
     "suggested_task_key": "VRN-369",
     "intent": "clarification | bug_report | scope_change | review_note | status_update | noise",
     "claims": [
       {"statement": "...", "quote_span": {"start": 120, "end": 210}, "polarity": "asserts | contradicts"}
     ],
     "risk_signals": ["breaking_change", "security", "deadline"],
     "entities": ["internal/coordinator/runner.go"]
   }
   ```
4. **Reduce-фаза (`status = 'reducing'`):** сервер детерминированно объединяет `ChunkExtract[]` (удаляет дубликаты, проверяет границы `quote_span` относительно очищенного `desk_blob`); при `chunk_count > 1` выполняется финальная схемная свёртка (`0 тулов`) в `IntakeBrief <= 4096` байт.
5. **Серверный гейт валидации (fail-closed):**
   - проверка закрытой JSON Schema (`additionalProperties: false`, лимиты длин полей и числа элементов);
   - повторный прогон всех строковых полей через `internal/security.AuditText` (`HighCount == 0`);
   - проверка отсутствия скрытых команд / директив исполнения.
   - При нарушении любого правила `status = 'failed_validation'`, `validation_error` фиксируется в БД, событие `intake_ready` в Контур 2 не публикуется.

---

## 3. Контур 2: Event Coalescer, Эфемерный синтез, Per-Turn CLI Resume и Action Cards

### 3.1. Event Coalescer (`internal/coordinator/coalescer.go`)

- **Подписка:** канал `StreamEvent` внутреннего SSE-брокера `vrn-desk` (`sseTopicOperator`).
- **Классы приоритетов и окна сброса:**
  - `P0` (`operator_message`, `taint`, `breaker_tripped`) — немедленный сброс (`0ms`), обход cooldown;
  - `P1` (`critical`, `dispatch_stalled`, `dispatch_failed`) — укороченное окно (`<= 1000ms`);
  - `P2` (`decision`, `intake_ready`, `oob_git`, `pair_finish`, `pair_abort`) — настраиваемое окно `coalesce_window_ms` (по умолчанию `3000ms`, верхний предел ожидания `max_wait_ms = 15000ms`);
  - `P3` (`mail`, `git`, `coordinator`, `revision`) — включаются в батч только при изменении канонического `state_digest`.
- **Дедупликация:** события с одинаковым `(kind, entity_key)` в пределах одного окна сворачиваются до последнего `rev` со счётчиком `collapsed_count`.
- **Intervention Budget & Quiet Rules:**
  - Вычисляется скользящая доля эскалаций (`cards_created / processed_events`) против целевого порога `intervention_budget_pct` (по умолчанию `15%`, диапазон `5..50%`).
  - При превышении бюджета карточки с `priority >= P2` и `risk_level = 'low'` подавляются или сворачиваются в единый дайджест до следующего `P0`/`P1` события.
  - Если вычисленный `state_digest` равен `input_digest` последнего завершённого хода и в батче нет `operator_message`, холостой ход Chief **не запускается**.

### 3.2. Эфемерный синтез контекста (`CoordinatorTurnPacket <= 16 KiB`)

Перед запуском хода `vrn-desk` собирает детерминированный JSON-пакет:
- `batch`: идентификатор батча, список свёрнутых событий, `trigger_rev`, `state_digest`;
- `schedule`: компактная проекция `schedule.Report` (`compatible`, `waiting` с причинами, `active` запуски);
- `open_cards`: активные `pending` карточки (`id`, `kind`, `dedupe_key`, `state_digest`, `risk_level`);
- `intake_briefs`: новые валидированные `IntakeBrief` только с `confidentiality = 'public'` (приватные остаются только для операторского UI);
- `safety`: флаги `paused_by_breaker`, активные `taint`-линии, `wave_used / wave_budget`, `max_parallel`;
- `session_handoff`: `compaction_summary` прошлой сессии при старте новой.

### 3.3. Per-Turn CLI Resume и Compaction

- Хранение сессии в `coordinator_session` (`cli_session_id`, `turn_count`, `tokens_in`, `tokens_out`).
- Адаптер флагов возобновления в `internal/coordinator/presets.go`:
  - `claude`: `--resume <cli_session_id>`
  - `codex`: `exec resume <cli_session_id>`
  - `agy`: `--resume <cli_session_id>`
- Каждый ход исполняется через `StartProcess` с `Setpgid = true`, watchdog `turn_timeout` (по умолчанию `90s`) и парсингом JSON-результата (`turn_summary`, `action_cards[]`, `session_id`, `usage`).
- **Compaction / Fallback:** при достижении `turn_count >= max_turns_per_session` (по умолчанию `20`), превышении бюджета токенов или ошибке возобновления внешнего `cli_session_id` текущая сессия переводится в `compacted` (или `failed`), сохраняется детерминированная свёртка активных задач и открытых карточек, и следующий ход стартует в чистой сессии.

### 3.4. Контракт Action Cards

| Тип (`kind`) | Назначение | Маршрут при `accept` |
| :--- | :--- | :--- |
| `dispatch_batch` | Запуск группы MWIS-совместимых частей с выбором профиля | Контур 3 (`approveDispatches` с перепроверкой MWIS, бюджета и `breaker`) |
| `plan_proposal` | Черновик нового предложения или уточнения плана | Создание/открытие черновика L1/L2 (без авто-утверждения) |
| `triage_intake` | Карточка разбора `IntakeBrief` с противоречиями `≠` | Операторские действия Проверить / Использовать / Оспорить ([ADR-0013](../../../docs/adr/ADR-0013-external-ingress-provenance-and-claims.md)) |
| `unblock_conflict` | Разбор причины `waiting`, коллизии путей или `oob_git` дрейфа | Переход в `EntitySheet` / `check-drift` / предложение точных путей L2 |
| `recovery_action` | Перезапуск `stalled`/`failed`, сброс `breaker`, `handoff` | Контур 3 (`retryDispatch` / `ResetBreaker` / `handoff`) |
| `escalation_l3` | Критическое отклонение L3 или активный `taint` | Обязательное конструктивное трение + `foil` + первоисточники ([ADR-0012](../../../docs/adr/ADR-0012-risk-proportional-decision-cockpit.md)) |

Обязательные инварианты карточек:
- Запрещён вывод голых «LLM confidence %».
- Для `risk_level = 'high'` и `kind = 'escalation_l3'` поле `foil` (контрастивная альтернатива / цена отката) и минимум одна проверяемая ссылка в `rationale` обязательны (валидируются сервером).
- Частичный уникальный индекс по `dedupe_key WHERE status = 'pending'` исключает дубликаты: новое предложение с тем же `dedupe_key` переводит прежнюю карточку в `superseded` (если изменился `state_digest`) либо пропускается.
- При `POST /api/coordinator/cards/{id}/decide` сервер проверяет `expected_state_digest`: устаревшая карточка отклоняется с `409 Conflict` и помечается `expired`.

---

## 4. Схема БД (PostgreSQL 17, `sqlc`)

Новая миграция `internal/desk/sql/migrations/019_coordinator_chief_and_intake.sql` (и запросы `internal/desk/sql/queries/coordinator_chief.sql` -> `make sqlc`, без inline SQL в `internal/desk/*.go`):

```sql
ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS chief_enabled boolean NOT NULL DEFAULT false,
	ADD COLUMN IF NOT EXISTS chief_profile text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS intake_profile text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS coalesce_window_ms integer NOT NULL DEFAULT 3000 CHECK (coalesce_window_ms BETWEEN 500 AND 60000),
	ADD COLUMN IF NOT EXISTS max_turns_per_session integer NOT NULL DEFAULT 20 CHECK (max_turns_per_session BETWEEN 1 AND 100),
	ADD COLUMN IF NOT EXISTS intervention_budget_pct integer NOT NULL DEFAULT 15 CHECK (intervention_budget_pct BETWEEN 5 AND 50);

CREATE TABLE IF NOT EXISTS coordinator_session (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	project_key text NOT NULL CHECK (btrim(project_key) <> ''),
	profile_id text NOT NULL CHECK (btrim(profile_id) <> ''),
	cli_session_id text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'compacted', 'closed', 'failed')),
	turn_count integer NOT NULL DEFAULT 0 CHECK (turn_count >= 0),
	tokens_in bigint NOT NULL DEFAULT 0 CHECK (tokens_in >= 0),
	tokens_out bigint NOT NULL DEFAULT 0 CHECK (tokens_out >= 0),
	compaction_summary text NOT NULL DEFAULT '',
	last_turn_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS coordinator_session_active_uniq
	ON coordinator_session(project_key)
	WHERE status = 'active';

CREATE TABLE IF NOT EXISTS coordinator_turn (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	session_id bigint NOT NULL REFERENCES coordinator_session(id),
	trigger_batch_id text NOT NULL CHECK (btrim(trigger_batch_id) <> ''),
	trigger_kinds jsonb NOT NULL DEFAULT '[]'::jsonb,
	trigger_rev bigint NOT NULL DEFAULT 0,
	input_digest text NOT NULL CHECK (btrim(input_digest) <> ''),
	packet_bytes integer NOT NULL DEFAULT 0 CHECK (packet_bytes >= 0),
	status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed', 'failed', 'timed_out', 'cancelled')),
	turn_summary text NOT NULL DEFAULT '',
	raw_output_blob_sha256 text NOT NULL DEFAULT '',
	error_message text NOT NULL DEFAULT '',
	started_at timestamptz NOT NULL DEFAULT now(),
	ended_at timestamptz
);

CREATE INDEX IF NOT EXISTS coordinator_turn_session_idx
	ON coordinator_turn(session_id, id DESC);

CREATE TABLE IF NOT EXISTS coordinator_action_card (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	turn_id bigint NOT NULL REFERENCES coordinator_turn(id),
	kind text NOT NULL CHECK (kind IN (
		'dispatch_batch', 'plan_proposal', 'triage_intake',
		'unblock_conflict', 'recovery_action', 'escalation_l3'
	)),
	priority integer NOT NULL DEFAULT 2 CHECK (priority BETWEEN 0 AND 3),
	risk_level text NOT NULL DEFAULT 'medium' CHECK (risk_level IN ('low', 'medium', 'high')),
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality IN ('public', 'private')),
	dedupe_key text NOT NULL CHECK (btrim(dedupe_key) <> ''),
	state_digest text NOT NULL CHECK (btrim(state_digest) <> ''),
	task_key text NOT NULL DEFAULT '',
	part_key text NOT NULL DEFAULT '',
	title text NOT NULL CHECK (btrim(title) <> ''),
	summary text NOT NULL DEFAULT '',
	rationale jsonb NOT NULL DEFAULT '[]'::jsonb,
	proposed_action jsonb NOT NULL DEFAULT '{}'::jsonb,
	foil text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'pending' CHECK (status IN (
		'pending', 'accepted', 'rejected', 'edited', 'expired', 'superseded'
	)),
	decided_by text NOT NULL DEFAULT '',
	decided_at timestamptz,
	decision_note text NOT NULL DEFAULT '',
	expires_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS coordinator_action_card_pending_dedupe_uniq
	ON coordinator_action_card(dedupe_key)
	WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS coordinator_action_card_status_idx
	ON coordinator_action_card(status, priority, id DESC);

CREATE TABLE IF NOT EXISTS coordinator_intake_job (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	source_kind text NOT NULL CHECK (source_kind IN ('eml', 'jira', 'mcp', 'external_ai', 'derived')),
	source_ref text NOT NULL CHECK (btrim(source_ref) <> ''),
	source_blob_sha256 text NOT NULL CHECK (btrim(source_blob_sha256) <> ''),
	input_digest text NOT NULL CHECK (btrim(input_digest) <> ''),
	integrity text NOT NULL DEFAULT 'untrusted' CHECK (integrity = 'untrusted'),
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality IN ('public', 'private')),
	chunk_count integer NOT NULL DEFAULT 0 CHECK (chunk_count >= 0),
	status text NOT NULL DEFAULT 'queued' CHECK (status IN (
		'queued', 'mapping', 'reducing', 'completed', 'failed_validation', 'failed'
	)),
	intake_brief jsonb NOT NULL DEFAULT '{}'::jsonb,
	validation_error text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	completed_at timestamptz
);

CREATE INDEX IF NOT EXISTS coordinator_intake_job_status_idx
	ON coordinator_intake_job(status, id DESC);
```

---

## 5. HTTP и SSE API (Huma v2, строго operator-only)

Все эндпоинты проверяют `principalFromContext(ctx).IsOperator()` и возвращают `403 Forbidden` для акторов `agent`, `connector` и `unknown`:

| Метод и путь | Назначение | Коды ответа |
| :--- | :--- | :--- |
| `GET /api/coordinator/chief/status` | Активная `coordinator_session`, статистика Coalescer, скользящий Intervention Budget и счётчики Action Cards | `200`, `403`, `500` |
| `POST /api/coordinator/chief/wake` | Немедленный операторский запуск хода Chief (`P0`, опциональная `instruction`) | `200`, `400`, `403`, `409`, `500` |
| `POST /api/coordinator/chief/session/reset` | Принудительный compaction/закрытие `coordinator_session` | `200`, `403`, `500` |
| `GET /api/coordinator/cards` | Список Action Cards (`?status=pending&kind=...&task_key=...`) | `200`, `403`, `500` |
| `POST /api/coordinator/cards/{id}/decide` | Операторское решение `accept` / `reject` / `edit` с `expected_state_digest` и опциональным `override_payload` | `200`, `400`, `403`, `404`, `409`, `500` |
| `GET /api/coordinator/intake` | Список заданий `coordinator_intake_job` и валидированных `IntakeBrief` | `200`, `403`, `500` |
| `POST /api/coordinator/intake/enqueue` | Постановка очищенного `desk_blob` в Контур 1 (Quarantined Intake Spoke) | `202`, `400`, `403`, `404`, `500` |

События SSE (топик `sseTopicOperator`, `Private: true` при `confidentiality = 'private'`):
- `coordinator_turn` — старт/завершение хода Chief (`session_id`, `turn_id`, `status`);
- `coordinator_card` — создание/обновление/решение Action Card (`card_id`, `kind`, `status`, `risk_level`);
- `coordinator_intake` — изменение статуса `coordinator_intake_job` (`job_id`, `status`, `confidentiality`).

---
status: accepted
affects_c4: [coordinator, coord, desk, desk-orchestration, desk-shared, model, agent, ui-hq, ui-api, ui-desk, security, gitcheck, spec-catalog]
capabilities: [agent-inbox, mail, work-review, worktree-git, context-sources, spec-governance]
---

# ADR-0021: Трёхконтурная архитектура Агента-Координатора (Chief of Staff), Quarantined Intake Spoke и Action Cards

> **Уточнение (дополнено ADR-0029, ADR-0031 и ADR-0032):**
> - Закрытый список типов Action Cards расширен до 9 значений (добавлены `gate_decision`, `escalation_a3` и `harness_improvement`).
> - При выборе оператором `control_level` в диапазоне `a1..a4` ([ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)) Chief Coordinator исполняет делегированные гейты через серверно проверяемый `EvaluateControlGate` (включая A3/high-risk при явном выборе `a3` или `a4`, при сохранении обязательных проверок A0).
> - `turn_timeout` разделён на `90s` для фоновых батчей SSE и `5m` для интерактивных ходов и глубокого анализа (`internal/coordinator/chief.go`).
> - Опциональный двунаправленный ACP-транспорт зафиксирован в [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md), а HTTP-маршруты и сервисы Chief/Intake вынесены в `internal/desk/orchestration/coordination/` ([ADR-0031](ADR-0031-desk-package-boundaries.md)).

## В трёх правилах (объяснение за 60 секунд)

1. **Сырой недоверенный текст никогда не попадает в мозг координатора (Dual LLM + CaMeL / FIDES).** Внешние письма `.eml`, тикеты Jira, вызовы MCP и недоверенные `derived`-входы сначала обрабатывает **Контур 1 — Quarantined Intake Spoke** со статически нулевым набором инструментов (`0 тулов`) и Map-Reduce разбором. Chief Coordinator получает только схемно-валидированный и очищенный `IntakeBrief` с метками двумерного IFC (`integrity × confidentiality`), без сырых инструкций извне.
2. **Событийный Chief of Staff на Per-Turn CLI Resume вместо «вечного» демона (Progent + Magentic-UI + Proactive Agent).** События `vrn-desk` схлопываются через **Event Coalescer** (дебаунс, дедупликация, приоритеты и правила тишины) и пробуждают короткий ход Chief Coordinator с эфемерным синтезом контекста (`CoordinatorTurnPacket <= 16 КиБ`) и сохранением `cli_session_id` (`--resume`) до лимита compaction. Chief работает строго под `X-VRN-Actor: agent` без операторских токенов и прямой записи в Git; его выход — структурированные **Action Cards** с риском, первоисточниками и контрастивной альтернативой (`foil`), не обходящие гейты L1–L4.
3. **Исполнение остаётся на 100% детерминированным (MWIS + `DeskCoordinatorSupervisor`).** Chief Coordinator не запускает дочерние процессы, не двигает ветки и не переопределяет границы путей. Любой одобренный (или допущенный в режиме `armed`) диспатч перепроверяется **Контуром 3** по актуальному снимку PostgreSQL и Git: MWIS-планировщик (`internal/schedule`), `max_parallel`, `wave_budget`, уникальность `(task_key, part_key)`, `taint`, `FailFastBreaker` и изоляция `-pgid` worktree.

## Контекст

В Vernier уже реализован детерминированный слой координации и безопасности:
- планировщик MWIS и расчёт совместимых частей без пересечений (`internal/schedule`);
- таблицы `coordinator_settings` и `coordinator_dispatch` (`018_coordinator_tables.sql`), HTTP API `/api/coordinator/*` (`internal/desk/orchestration/coordination/api_coordinator.go`) и супервизор дочерних CLI-воркеров `DeskCoordinatorSupervisor` (`internal/desk/orchestration/coordination/coordinator_supervisor.go`, `internal/coordinator/`);
- двумерный IFC и монотонное сужение `PreToolUse` ([ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)), Risk-Proportional Decision Cockpit ([ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md)), карантин внешних входящих и утверждения `claims` ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)), а также `vrn pair`, монотонные волны `wave` и OOB Git Watcher ([ADR-0017](ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)).

Однако чисто детерминированный цикл `SSE -> MWIS -> coordinator_dispatch` не умеет смыслово разбирать входящий поток (письма `.eml`, противоречия `≠`, причины `waiting`, застрявшие запуски `stalled`/`failed`, внеполосные коммиты `Git · main`), группировать рекомендации для разработчика и готовить структурированные развилки решений.

Наивная попытка подключить «автономного LLM-координатора» в виде одного долгоживущего чата с инструментами приводит к четырём системным отказам:
1. **Prompt injection через входящие данные:** прямое чтение внешнего письма или diff в привилегированном контексте позволяет злоумышленнику перехватить control flow (CaMeL, AgentDojo).
2. **Деградация контекста и шторм событий:** непрерывный демон накапливает устаревший шум, сжигает бюджет токенов на серии SSE-событий и теряет связность после рестарта `vrn-desk`.
3. **Усталость от подтверждений и rubber-stamping:** поток однотипных или прозаических советов с «уверенностью LLM %» разрушает бдительность человека ([ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), Proactive Agent).
4. **Недетерминированное исполнение:** если LLM сама рассчитывает пересечения `paths`, лимиты параллельности или перезапуски, возникают гонки worktree и каскадные отказы.

Решение развивает [ADR-0001](ADR-0001-git-and-decisions.md)–[ADR-0007](ADR-0007-contactless-merge-and-sync.md) и конкретизирует этап 3 («Изолированное AI-извлечение») из [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), карантинные spokes из [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) и бюджет вмешательств из [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md).

## Рассмотренные варианты

| Вариант | Суть | Решение |
| :--- | :--- | :--- |
| **Монолитный LLM-демон с полными тулами** | Один долгоживущий агент читает письма, запускает воркеров и общается в чате | Отклонено: смешение control/data plane, высокий ASR на prompt injection, потеря состояния при рестарте, переполнение контекста и обход MWIS. |
| **Только детерминированный автодиспетчер (без LLM)** | Текущий `SSE -> MWIS -> coordinator_dispatch` без смыслового триажа | Отклонено как финальная архитектура: не решает разбор внешних писем, дедупликацию инцидентов, подготовку Action Cards и ко-планирование. |
| **Трёхконтурная архитектура (Quarantined Intake -> Chief Per-Turn Resume -> MWIS + Supervisor)** | Изоляция недоверенных входов (0 тулов, Map-Reduce), событийный Event Coalescer + Chief на Per-Turn CLI Resume с Action Cards и детерминированный Контур 3 | **Выбрано:** сохраняет все инварианты 2D IFC, Progent, L1–L4, `sqlc` и MWIS, ограничивает расход токенов и минимизирует когнитивную нагрузку оператора. |

## Решение

Архитектура Агента-Координатора (Chief of Staff) разделяется на **три строго изолированных контура** с однонаправленными контрактами данных и серверной валидацией границ.

Проверка языка текста вынесена в `internal/desk/reviewpolicy` компонента `desk-transaction`. Компонент `coordinator` напрямую импортирует этот пакет и делегирует ему проверку Markdown через `CheckTextLanguage`. В `.vernier/policy.yaml` для документации и общения задан русский язык, а режим `block` требует блокировать несоответствия.

### Контур 1: Quarantined Intake Spoke (Map-Reduce, 0 тулов)

Реализует паттерн **Dual LLM** и data-plane изоляцию **CaMeL / FIDES**:
1. **Нулевой набор инструментов (`0 тулов`):** процесс intake запускается без доступа к shell, файловой системе, Git, сети и MCP (профиль с явным отключением инструментов, очищенное окружение `BuildAgentEnv` без секретов и токенов, `Setpgid=true`, жёсткий таймаут).
2. **Предочистка на сервере до вызова LLM:** `vrn-desk` предварительно прогоняет сырой артефакт через `internal/security` (удаление bidi/zero-width Unicode и редактирование секретов до сохранения в `desk_blobs`), вычисляет канонический `input_digest` и фиксирует серверные метки `integrity = 'untrusted'` и `confidentiality ∈ {'public', 'private'}`.
3. **Паттерн Map-Reduce для больших входов:**
   - **Map:** длинный документ, тред `.eml` или сводка артефактов детерминированно режется на чанки `<= 8 KiB` с перекрытием заголовков; каждый чанк извлекает строго типизированный `ChunkExtract` (кандидаты `claim`, `intent`, `risk_signal`, `suggested_task_key`, `entities`) по закрытой JSON Schema.
   - **Reduce:** детерминированная агрегация и (при >1 чанке) финальная схемная свёртка формируют единый `IntakeBrief` ограниченного объёма (`<= 4 KiB`), со ссылками на `source_blob_sha256` и диапазоны цитат.
4. **Серверная карантинная проверка (fail-closed):** `vrn-desk` валидирует выход по строгой JSON Schema, проверяет лимиты длины полей и прогоняет текстовые поля `IntakeBrief` через `security.AuditText` (`internal/security`). При нарушении схемы, обнаружении prompt-injection маркеров или секретов задание переводится в `failed_validation` и **не передаётся** в Контур 2.
5. **Инвариант IFC:** `IntakeBrief` никогда не получает `integrity = 'trusted'` автоматически, не привязывает письмо к рабочему треду без решения оператора ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)) и строго наследует `confidentiality = 'private'` (запрещая передачу приватного резюме в агентские проекции).

### Контур 2: Event Coalescer + Эфемерный синтез + Chief Coordinator (Per-Turn CLI Resume) + Action Cards

Реализует **Proactive Agent** (схлопывание и тишина), **Context-Folding** ([ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md)), **Progent** (монотонное ограничение прав) и **Magentic-UI** (co-planning через Action Cards):

1. **Event Coalescer (`internal/coordinator/coalescer.go`):**
   - Подписывается на внутренний SSE-брокер `vrn-desk` и принимает события: `operator_message`, `taint`, `breaker_tripped`, `critical`, `dispatch_stalled`, `dispatch_failed`, `decision`, `intake_ready`, `oob_git`, `pair_finish`, `pair_abort`, `mail`, `git`, `coordinator`.
   - Схлопывает всплески в один батч по адаптивному окну (`coalesce_window_ms`, по умолчанию `3000ms`, `max_wait_ms: 15000ms`), дедуплицируя по `(kind, entity_key, rev)`.
   - Поддерживает классы приоритетов: `P0` (`operator_message`, `taint`, `breaker_tripped`) сбрасывает окно немедленно (`0ms`); `P1` (`critical`, `dispatch_stalled`, `dispatch_failed`) — укороченное окно (`<= 1000ms`); `P2` (`decision`, `intake_ready`, `oob_git`, `pair_*`) — штатное окно; `P3` (`git`, фоновые ревизии) — только если изменился значимый `state_digest`.
   - Реализует **Intervention Budget & Quiet Rules:** отслеживает долю эскалаций (целевой коридор `10–18%`, настраивается `intervention_budget_pct`), применяет cooldown на однотипные `dedupe_key` и подавляет холостой запуск Chief, если `state_digest` совпадает с последним обработанным ходом и нет прямого `operator_message`.
2. **Эфемерный синтез контекста (`CoordinatorTurnPacket <= 16 КиБ`):**
   - Перед каждым ходом `vrn-desk` детерминированно собирает компактный JSON-пакет: батч событий Coalescer, свежий `schedule.Report` (MWIS `compatible`, `waiting`, `active`), открытые `pending` Action Cards, валидированные `IntakeBrief` (с фильтрацией `confidentiality = 'public'` для агентской сессии), сводку `taint`/`breaker` и краткий `compaction_summary` прошлой сессии.
   - Сырые тела недоверенных `.eml`, приватные письма/blobs и секреты **физически не включаются** в `CoordinatorTurnPacket`.
3. **Chief Coordinator на Per-Turn CLI Resume:**
   - Выполняется не как вечный фоновый процесс, а как последовательность ограниченных ходов (`turn`) через `internal/coordinator/runner.go` (`Setpgid=true`, очищенное окружение `BuildAgentEnv`, `X-VRN-Actor: agent`, таймаут хода `turn_timeout` по умолчанию `90s`).
   - Между ходами `vrn-desk` сохраняет идентификатор внешней CLI-сессии (`cli_session_id` для `claude --resume`, `codex exec resume`, `agy --resume`) в `coordinator_session`. При достижении `max_turns_per_session` (по умолчанию `20`), превышении бюджета токенов или сбое `--resume` выполняется детерминированный **session compaction / handoff**: текущая сессия закрывается со статусом `compacted`, а новая стартует со свёрткой открытых задач и карточек.
   - Полномочия Chief строго ограничены **Progent**: чтение состояния через непривилегированный `vrn agent` (`brief`, `show`, `context`, `next`, `spec`, `adr`, `arch`, `worktree audit`), запрет записи в репозиторий и запрет всех операторских команд (`403 Forbidden`).
4. **Action Cards (Magentic-UI Co-Planning & Risk-Proportional Decision Cockpit):**
   - Единственный продуктивный артефакт хода Chief — структурированный список Action Cards шести закрытых типов (`kind`): `dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`.
   - Карточка содержит: `kind`, `priority`, `risk_level` (`low`|`medium`|`high`), `dedupe_key`, `state_digest`, `title`, `summary`, `rationale` (ссылки на `VRN-N`, `dispatch_id`, `intake_job_id`, `claim_id`), типизированный `proposed_action`, обязательный `foil` (контрастивная альтернатива / цена отката) для `risk_level = 'high'` и `escalation_l3`, а также срок актуальности `expires_at`.
   - Запрещён вывод голых «LLM confidence %» ([ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md)). Повторная карточка с тем же `dedupe_key` не создаёт дубль, а обновляет или вытесняет (`superseded`) устаревшую.
   - При операторском `accept`/`edit` сервер сверяет `expected_state_digest` (при расхождении возвращает `409 Conflict` с предложением обновить карточку). Карточка **никогда не обходит** гейты L1–L4 и не исполняет операторские решения от имени `agent`.

### Контур 3: Детерминированный MWIS + `DeskCoordinatorSupervisor`

- Сохраняется как единственный контур запуска и контроля воркеров (`internal/schedule` + `internal/desk/coordinator.go` + `internal/desk/orchestration/coordination/coordinator_supervisor.go`).
- Принятие оператором карточки `dispatch_batch` или `recovery_action` транслируется в существующие детерминированные операции (`approveDispatches`, `retryDispatch`, `skipDispatches`, `ResetBreaker`), которые заново проверяют MWIS-совместимость путей, `max_parallel`, `wave_budget`, уникальный индекс `coordinator_dispatch_active_uniq`, отсутствие `taint` и состояние `FailFastBreaker`.
- В режиме `armed` автоматический запуск по-прежнему ограничен низкорисковыми детерминированными диспатчами Контура 3; карточки `plan_proposal`, `triage_intake`, `escalation_l3` и любые `high`-риски всегда требуют явного решения оператора.

### Схема БД (PostgreSQL 17, `sqlc`) и HTTP/SSE API (Huma v2)

Все изменения схемы и запросов ведутся строго декларативно через `internal/desk/sql/migrations/extra/019_coordinator_chief_and_intake.sql`, `internal/desk/sql/queries/coordinator_chief.sql` и `make sqlc` (`internal/desk/dbgen/`), без inline SQL в `internal/desk/*.go` (`TestNoInlineSQLInDeskGoFiles`).

1. **Новые таблицы и расширение `coordinator_settings` (поверх `018_coordinator_tables.sql`):**
   - `coordinator_settings` — добавляются настройки `chief_enabled` (по умолчанию `false`), `chief_profile`, `intake_profile`, `coalesce_window_ms` (`3000`, `500..60000`), `max_turns_per_session` (`20`, `1..100`), `intervention_budget_pct` (`15`, `5..50`).
   - `coordinator_session` — жизненный цикл Per-Turn CLI Resume (`id`, `project_key`, `profile_id`, `cli_session_id`, `status`, `turn_count`, `tokens_in`, `tokens_out`, `compaction_summary`, `last_turn_at`, `created_at`, `updated_at`) с частичным уникальным индексом одной `active`-сессии на проект.
   - `coordinator_turn` — неизменяемый журнал ходов Chief (`id`, `session_id`, `trigger_batch_id`, `trigger_kinds jsonb`, `trigger_rev`, `input_digest`, `packet_bytes`, `status`, `turn_summary`, `raw_output_blob_sha256`, `error_message`, `started_at`, `ended_at`).
   - `coordinator_action_card` — очередь и история Action Cards (`id`, `turn_id`, `kind`, `priority`, `risk_level`, `dedupe_key`, `state_digest`, `task_key`, `part_key`, `title`, `summary`, `rationale jsonb`, `proposed_action jsonb`, `foil`, `status`, `decided_by`, `decided_at`, `decision_note`, `expires_at`, `created_at`, `updated_at`) с частичным уникальным индексом `UNIQUE (dedupe_key) WHERE status = 'pending'`.
   - `coordinator_intake_job` — очередь и артефакты Контура 1 (`id`, `source_kind`, `source_ref`, `source_blob_sha256`, `input_digest`, `integrity`, `confidentiality`, `chunk_count`, `status`, `intake_brief jsonb`, `validation_error`, `created_at`, `completed_at`).
2. **HTTP/SSE API (Huma v2, строго operator-only — `403 Forbidden` для `agent`/`connector`):**
   - `GET /api/coordinator/chief/status` — состояние Chief-сессии, Event Coalescer, Intervention Budget и счётчики Action Cards.
   - `POST /api/coordinator/chief/wake` — немедленное пробуждение хода Chief оператором (с опциональной `instruction`).
   - `POST /api/coordinator/chief/session/reset` — принудительный compaction/сброс `cli_session_id`.
   - `GET /api/coordinator/cards` — список карточек с фильтрами `status`, `kind`, `task_key`.
   - `POST /api/coordinator/cards/{id}/decide` — операторское решение `accept` / `reject` / `edit` с проверкой `expected_state_digest` и маршрутизацией разрешённых действий в Контур 3.
   - `GET /api/coordinator/intake` и `POST /api/coordinator/intake/enqueue` — список и постановка артефакта в Quarantined Intake Spoke.
   - События SSE (топик `sseTopicOperator`): `coordinator_turn`, `coordinator_card`, `coordinator_intake`.

## Последствия

- **Положительные:**
  - Достигается архитектурное разделение data plane и control plane: prompt injection из внешних писем физически не имеет инструментов в Контуре 1 и отсекается схемой/аудитом до Контура 2.
  - Per-Turn CLI Resume + Event Coalescer + Context-Folding делают Chief Coordinator отказоустойчивым к рестартам `vrn-desk`, предсказуемым по расходу токенов и свободным от шторма уведомлений.
  - Action Cards встраиваются в Sliding Desk поверх существующих механизмов `Risk & Evidence`, `EntitySheet` и `DeskCoordinatorSupervisor`, не ломая действующий API `/api/coordinator/status|mode|dispatches/*`.
  - Справочник `skills/vernier/references/coordinator-chief.md` (встроенный через `skills/embed.go`) задаёт единый операционный контракт для любого CLI-профиля (`codex`, `claude`, `agy`).
- **Компромиссы и риски:**
  - Дополнительная задержка Контура 1 (`Map-Reduce`) + окна дебаунса Coalescer (`~3s`) увеличивает время от поступления внешнего письма до появления карточки на несколько секунд; компенсируется немедленным приоритетом `P0` для сообщений оператора, `taint` и `breaker`.
  - Разные CLI-агенты используют отличающиеся флаги возобновления сессии (`--resume` / `exec resume`); при сбое resume движок обязан прозрачно откатываться на новую сессию с `compaction_summary`.
  - Требуется дисциплина сохранения эрозионного бюджета (`<= 600` строк/файл, `<= 120` строк/функция) при поэтапной реализации контуров в `internal/coordinator` и `internal/desk`.

## Проверка

1. `vrn agent spec validate` и `vrn agent spec validate coordinator-agent` — подтверждают валидность `ADR-0021`, `openspec/architecture.yaml` и архивного пакета `openspec/changes/archive/coordinator-agent/` без ошибок EARS.
2. `vrn agent arch check -reflexion -strict` — подтверждает выделение компонента `coordinator` в `openspec/architecture.yaml`, его связи (`desk -> coordinator`, `coordinator -> executor`, `coordinator -> desk-transaction`) и отсутствие расхождений с реальными импортами Go.
3. `go test ./skills/... ./internal/agentcli/... -run 'TestListSkillFiles|TestSkill'` — подтверждает встраивание `skills/vernier/references/coordinator-chief.md` в `skills.FS` и индексацию в `skills/vernier/SKILL.md`.
4. На этапах реализации (см. `openspec/changes/archive/coordinator-agent/tasks.md`): `make sqlc`, `TestNoInlineSQLInDeskGoFiles`, unit-тесты Event Coalescer и Quarantined Intake (0 тулов, Map-Reduce, блокировка инъекций), тесты `403` для `agent`/`connector` на `/api/coordinator/chief/*` и `/api/coordinator/cards/*`, а также E2E-проверка `accept -> Contour 3 MWIS`.

## Исследовательские основания

Подробный контекст см. в [harness-eval-memory-and-ifc-foundations.md](../research/harness-eval-memory-and-ifc-foundations.md) и [human-ai-verification-and-criteria-drift.md](../research/human-ai-verification-and-criteria-drift.md).

- Willison, S. (2023). *The Dual LLM Pattern for Building AI Assistants That Can Resist Prompt Injection*. — разделение Quarantined LLM (0 тулов) и Privileged LLM.
- Debenedetti, E., et al. (2025). *Defeating Prompt Injections by Design (CaMeL)*. [arXiv:2503.18813](https://arxiv.org/abs/2503.18813) — структурное разделение control flow и data flow.
- Costa, M., et al. (2025). *Securing AI Agents with Information-Flow Control (FIDES)*. [arXiv:2505.23643](https://arxiv.org/abs/2505.23643) — распространение меток `integrity × confidentiality` и карантинные преобразования.
- Shi, T., et al. (2025). *Progent: Programmable Privilege Control for LLM Agents*. [arXiv:2504.11703](https://arxiv.org/abs/2504.11703) — монотонное ограничение прав агента на уровне инструментов и аргументов.
- Mozannar, H., et al. (2025). *Magentic-UI: Towards Human-in-the-Loop Agentic Systems*. [arXiv:2507.22358](https://arxiv.org/abs/2507.22358) — co-planning, action guards и редактируемые карточки решений.
- Lu, Y., et al. (2024/2025). *Proactive Agent: Shifting LLM Agents from Reactive Responses to Active Assistance*. [arXiv:2410.12361](https://arxiv.org/abs/2410.12361) — событийная активация и контроль навязчивости (silence / intervention budget).

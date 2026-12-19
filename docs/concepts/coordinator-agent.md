# Трёхконтурный Агент-Координатор (Chief of Staff)

**Агент-Координатор (Chief of Staff)** -- это событийная архитектура проактивной оркестрации в Vernier ([ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)), которая берёт на себя смысловой разбор входящих сигналов, дедупликацию инцидентов и подготовку структурированных развилок решений (**Action Cards**), **не смешивая недоверенные данные с потоком управления** и **не подменяя детерминированный планировщик MWIS**.

Вместо одного "вечного LLM-демона с полными правами" Vernier разделяет координацию на **три изолированных контура** с однонаправленными контрактами данных и серверными барьерами. В интерфейсе v0.4.0 оператор работает с Координатором через **Chat-First** оверлей (`M` / `S`) с живым SSE-стримингом ходов, отменой хода, встроенной полосой активных агентов `ChatLiveAgentsDock` и шторкой настроек `ChatSettingsDrawer`.

---

## Трёхконтурная архитектура и границы доверия

```mermaid
flowchart TB
    subgraph K1["Контур 1 - Quarantined Intake"]
        EXT["Внешние входы (.eml, Jira, MCP)"] --> SEC["Server Sanitizer + redact"]
        SEC --> C1["Map-Reduce <= 8 KiB (0 тулов)"]
        C1 --> GATE["Schema + Audit Gate (2D IFC)"]
    end

    subgraph K2["Контур 2 - Chief Coordinator"]
        SSE["Desk SSE Broker"] --> COAL["Event Coalescer (P0..P3)"]
        COAL --> SYNTH["TurnPacket <= 16 KiB"]
        SYNTH --> C2["Chief CLI (--resume, SSE stream, cancel)"]
        C2 --> CARDS["Action Cards (foil, digest, gate_decision)"]
    end

    subgraph K3["Контур 3 - MWIS + Supervisor + Control Gate"]
        OP["Оператор (Chat-First / Override / Veto / Undo)"] --> EVAL["EvaluateControlGate (A0/A1/A2/A4; A3 locked)"]
        EVAL --> MWIS["MWIS + Supervisor"]
        MWIS --> W["CLI-воркеры (worktree, -pgid)"]
    end

    GATE -->|"IntakeBrief (public)"| SYNTH
    CARDS --> EVAL
```

### Почему монолитный агент-оркестратор не работает

Наивная схема "один долгоживущий чат-агент с доступом к почте, Git и запуску воркеров" неизбежно ломается в четырёх точках:

1. **Indirect Prompt Injection:** вредоносная инструкция в теле письма `.eml`, тикете Jira или стороннем diff напрямую перехватывает control flow привилегированного координатора (*CaMeL*, *AgentDojo*).
2. **Context Rot и шторм SSE:** непрерывная сессия накапливает сотни устаревших событий, сжигает бюджет токенов и теряет связность после рестарта `vrn-desk` (*NoLiMa*, *Chroma Context Rot*).
3. **Усталость от подтверждений:** поток однотипных советов и прозаических отчётов с "уверенностью LLM 94%" разрушает бдительность человека и провоцирует слепое одобрение (*Proactive Agent*, [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
4. **Недетерминизм исполнения:** когда LLM сама вычисляет пересечения `paths`, лимиты параллельности или перезапуски, возникают гонки `worktree` и каскадные отказы.

---

## Контур 1: Quarantined Intake Spoke (`0 тулов`, Map-Reduce)

Реализует паттерн **Dual LLM** (Willison), структурное разделение потоков данных и управления **CaMeL** и детерминированный двумерный контроль потоков информации **FIDES** ([ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)):

- **Статически нулевой набор инструментов (`0 тулов`):** процесс intake запускается без доступа к shell, файловой системе, Git, сети и MCP, в очищенном окружении `BuildAgentEnv` без секретов и токенов, с `Setpgid = true` и жёстким таймаутом.
- **Серверная предочистка до вызова LLM:** `vrn-desk` заранее прогоняет сырой вход через `internal/security` (удаление скрытого bidi/zero-width Unicode и редактирование секретов до записи в `desk_blobs`), фиксирует `input_digest` и выставляет метки `integrity = untrusted` и `confidentiality` (`public` или `private`).
- **Map-Reduce для больших документов:**
  - **Map:** длинное письмо или тред детерминированно режется на чанки `<= 8 KiB` с сохранением шапки метаданных; каждый чанк извлекает строго типизированный `ChunkExtract` (`suggested_task_key`, `intent`, кандидаты `claims` с `quote_span`, `risk_signals`, `entities`) по закрытой JSON Schema.
  - **Reduce:** сервер детерминированно объединяет фрагменты, проверяет границы цитат по очищенному `desk_blob` и при нескольких чанках сворачивает их в `IntakeBrief <= 4 KiB`.
- **Fail-closed карантинный гейт:** сервер проверяет закрытую JSON Schema (`additionalProperties: false`), лимиты длины и повторно сканирует все строковые поля через `internal/security.AuditText`. Любое нарушение переводит задачу в `failed_validation` -- такой артефакт **никогда не попадает в Контур 2**.
- **Незыблемость 2D IFC:** `IntakeBrief` никогда не получает `integrity = trusted` автоматически, не привязывает письмо к задаче без оператора и при `confidentiality = private` полностью исключается из агентских проекций.

---

## Контур 2: Event Coalescer, Live SSE-стриминг, Per-Turn Resume и Action Cards

Реализует принципы **Proactive Agent** (событийная тишина и бюджет вмешательств), **Context-Folding** ([ADR-0010](../adr/ADR-0010-context-folding-and-bitemporal-memory.md)), **Progent** (монотонное ограничение прав) и **Magentic-UI** (co-planning через редактируемые Action Cards).

### 1. Event Coalescer и классы приоритетов (`P0..P3`)

Вместо реакции на каждое SSE-событие `internal/coordinator/coalescer.go` схлопывает всплески в один батч, дедуплицируя по `(kind, entity_key, rev)`:

| Приоритет | События | Окно сброса | Поведение |
| :---: | :--- | :---: | :--- |
| **`P0`** | `operator_message`, `taint`, `breaker_tripped` | `0 ms` | Немедленный сброс батча и обход cooldown. |
| **`P1`** | `critical`, `dispatch_stalled`, `dispatch_failed` | `<= 1000 ms` | Укороченное окно для быстрой реакции на сбои. |
| **`P2`** | `decision`, `intake_ready`, `oob_git`, `pair_finish`, `pair_abort` | `coalesce_window_ms` (по умолч. `3000 ms`, `max_wait: 15000 ms`) | Штатное схлопывание рабочих событий. |
| **`P3`** | `mail`, `git`, `coordinator`, `revision` | по `state_digest` | Попадают в батч только при изменении канонического `state_digest`. |

**Quiet Rules и Intervention Budget (`10-18%`):** Coalescer отслеживает долю эскалаций (`intervention_budget_pct`, по умолчанию `15%`), удерживает cooldown на однотипные `dedupe_key` и полностью подавляет холостой запуск Chief, если `state_digest` совпадает с последним обработанным ходом и нет прямого сообщения оператора.

### 2. Эфемерный синтез, Live SSE-стриминг и отмена хода

```mermaid
sequenceDiagram
    participant SSE as Desk SSE Broker
    participant Coal as Event Coalescer
    participant Synth as Ephemeral Synthesizer
    participant Chief as Chief Coordinator (CLI --resume)
    participant UI as Chat-First UI (after_seq)
    participant Store as Action Cards Store

    SSE->>Coal: Всплеск событий (mail, decision, oob_git)
    Coal->>Coal: Дедупликация + проверка Quiet Rules и state_digest
    Coal->>Synth: Сброс батча (P0..P3)
    Synth->>Synth: Сборка CoordinatorTurnPacket <= 16 KiB (без сырых .eml и private)
    Synth->>Chief: Ход (Setpgid, X-VRN-Actor: agent, --resume cli_session_id)
    Chief-->>UI: Поток шагов, тулов и Markdown (GET /api/coordinator/chief/stream?after_seq=N)
    UI-->>Chief: Опциональная остановка (POST /api/coordinator/chief/turns/{id}/cancel)
    Chief-->>Store: JSON: turn_summary + Action Cards (dedupe_key, foil, rationale)
    Note over Chief,Store: При достижении max_turns_per_session (20) -> session compaction
```

- **Компактный пакет (`CoordinatorTurnPacket <= 16 KiB`):** перед ходом сервер детерминированно собирает батч Coalescer, свежий `schedule.Report` (`compatible`, `waiting`, `active`), открытые `pending` Action Cards, ограниченный список `pending_decisions` (для `A1`/`A2`/`A4`, строго без `private` и сырых `untrusted` тел), публичные `IntakeBrief`, `safety.control_level`, флаги `taint`/`breaker` и `compaction_summary` прошлой сессии.
- **Живой SSE-стриминг с переподключением (`after_seq`):** операторский поток `GET /api/coordinator/chief/stream` транслирует каждый шаг рассуждений, вызов read-only инструмента и разэкранированный Markdown-ответ в единый живой пузырь (`ChiefLiveTurnBubble`) со сворачиваемой полосой шагов и инструментов -- без заглушек `Ход #N (running)` и без сырого JSON-каркаса. При обновлении вкладки или разрыве сети клиент переподключается с курсором `after_seq` без потери уже сгенерированных фрагментов.
- **Настоящая остановка хода (`POST /api/coordinator/chief/turns/{id}/cancel`):** кнопка **Stop** завершает process group активного хода (`-pgid`), корректно закрывает поток и сохраняет частичный ответ в истории чата.
- **Живучесть через Per-Turn CLI Resume:** каждый ход запускается коротким процессом (`claude --resume`, `codex exec resume`, `agy --resume`) с сохранением `cli_session_id` в `coordinator_session`. При достижении `max_turns_per_session` (по умолчанию `20`), лимита токенов или сбое возобновления сервер выполняет детерминированный **session compaction** и начинает чистую сессию со свёрткой.
- **Границы прав Progent:** Chief работает строго под `X-VRN-Actor: agent` без операторских токенов и имеет право только на read-only команды `vrn agent` (`brief`, `show`, `context`, `next`, `spec`, `adr`, `arch`, `worktree audit`). Любая попытка записи в Git или вызова операторского API получает `403 Forbidden`.

### 3. Семь закрытых типов Action Cards (`ADR-0021`, `ADR-0029`)

| Тип (`kind`) | Что предлагает Chief | Маршрут при исполнении / `accept` |
| :--- | :--- | :--- |
| **`dispatch_batch`** | Запуск группы MWIS-совместимых частей с выбором профиля | Контур 3 (`approveDispatches` с перепроверкой MWIS, бюджета и `breaker`) |
| **`plan_proposal`** | Черновик нового предложения или уточнения границ плана | Открытие/создание черновика A1/A2 (без автоутверждения) |
| **`triage_intake`** | Разбор проверенного `IntakeBrief` (включая расхождения `!=`) | Операторские действия Проверить / В план / Оспорить ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)) |
| **`unblock_conflict`** | Разбор причины `waiting`, коллизии путей или `oob_git` дрейфа | Переход в задачу, `check-drift` или предложение узких путей A2 |
| **`recovery_action`** | Перезапуск `stalled`/`failed`, `handoff` или сброс `breaker` | Контур 3 (`retryDispatch` / `ResetBreaker` / `handoff`) |
| **`gate_decision`** | Делегированное решение по открытому A1/A2/A4-гейту (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) | Сервер всегда сохраняет карточку и проверяет `EvaluateControlGate` по БД/Git; при разрешении `control_level` (`a1`/`a2`/`a4`) исполняет от `coordinator:chief` с 1-кликовым Override/Veto/Undo |
| **`escalation_a3`** | Критическое отклонение A3 или активный `taint` | Всегда оператор: конструктивное трение, обязательный `foil` и ссылки на первоисточники |

**Жёсткие инварианты карточек:**

- Вывод голых "LLM confidence %" запрещён -- только проверяемые ссылки (`VRN-N`, `dispatch_id`, `intake_job_id`, `claim_id`, `sha`).
- Для `risk_level = high` и `escalation_a3` поле **`foil`** (контрастивная альтернатива и цена отката) обязательно проверяется сервером.
- Частичный уникальный индекс по `dedupe_key WHERE status = 'pending'` исключает дубликаты.
- При решении оператора (`accept` / `edit`) сервер сверяет `expected_state_digest`: если состояние проекта изменилось, карточка отклоняется с `409 Conflict` (`expired`), а реальная причина показывается прямо на карточке.
- Для `gate_decision` сервер никогда не доверяет самооценке риска LLM: `EvaluateControlGate` проверяет БД, `riskpath`, `taint`, `diff_loc <= 350`, `audit_sample_pct`, `A0`-доказательства и `merge_checks`. Любое нарушение оставляет карточку в `pending` с явными блокерами.

---

## Контур 3: Детерминированное исполнение (MWIS + Supervisor + Control Gate)

Контур 3 (`internal/schedule` + `internal/desk/coordinator.go` + `internal/desk/coordinator_supervisor.go` + `internal/desk/autonomy.go`) остаётся **единственным** слоем, который создаёт `git worktree`, запускает дочерние процессы CLI-воркеров и применяет делегированные решения после серверной проверки `EvaluateControlGate`. Ни одна Action Card не способна обойти проверку пересечения путей, `max_parallel`, `wave_budget`, `taint`, `FailFastBreaker` или операторский инвариант **`A3`**.

---

## Связанные материалы

- [Руководство: Чат-Координатор и управление агентами](../guide/coordinator.md)
- [Исследование: Безопасность координатора и проактивные агенты](../research/coordinator-security-and-proactive-agents.md)
- [Доверие, карантин и утверждения (2D IFC)](trust-and-claims.md)
- [ADR-0021: Трёхконтурная архитектура Агента-Координатора](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0029: Гейты согласования A0-A4 и единый уровень контроля](../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [HTTP API `/api/coordinator/*` и политика безопасности](../dev/api-and-mcp.md)

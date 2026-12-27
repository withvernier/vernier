# coordinator-waves Specification

## Purpose

Агент-Координатор (Chief Coordinator) и оркестрация параллельных волн: Event Coalescer, Per-Turn CLI Resume, листовой stdlib-клиент ACP ([ADR-0032](../../../docs/adr/ADR-0032-acp-transport-and-coordinator-client.md)) и ACP Wave 2 Client Gatekeeper ([ADR-0042](../../../docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md), расширенный для доверенного удалённого HTTPS `vrn-desk` в [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)), структурированные Action Cards, ортогональные оси автономности и совместимый маппинг A0–A4 ([ADR-0046](../../../docs/adr/ADR-0046-orthogonal-autonomy-axes.md)), объективная калибровка надёжности агента Hedwig без слежки за человеком ([ADR-0048](../../../docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)), атомарный `resumeDispatch`, монотонный watchdog, классифицированный `FailFastBreaker` ([ADR-0066](../../../docs/adr/ADR-0066-additive-manifests-and-classified-breaker.md)), а также монотонные волны Progent, детерминированный `Shared Convention Block`, диагностика перекрытий и DAG-слои ([ADR-0035](../../../docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md)).

## Requirements

### Requirement: Событийный Event Coalescer с приоритетами P0..P3 и бюджетом вмешательств

Компонент `coordinator` SHALL принимать поток событий Desk через Event Coalescer, схлопывать повторяющиеся события в пределах настраиваемого окна `coalesce_window_ms` (по умолчанию `3000ms`, верхний предел `15000ms`), выполнять немедленный сброс (`0ms`) для приоритета `P0` (`operator_message`, `taint`, `breaker_tripped`) и подавлять запуск хода Chief Coordinator при неизменном `state_digest` и отсутствии `operator_message`.

#### Scenario: Схлопывание шторма событий P2/P3 и немедленный приоритет P0

- **WHEN** за `1500ms` поступает серия из 10 событий `mail`/`git` по одной задаче, а затем приходит событие приоритета `P0` (`taint` или `operator_message`)
- **THEN** события `P2`/`P3` дедуплицируются по `(kind, entity_key)` в один батч со счётчиком `collapsed_count`, а событие `P0` немедленно закрывает окно ожидания и передаёт батч на синтез хода Chief Coordinator
- Test: `internal/coordinator/coalescer_test.go#TestEventCoalescerStormDeduplicationAndP0ImmediateFlush`

#### Scenario: Подавление холостого хода при неизменном state_digest

- **WHEN** Event Coalescer получает фоновое событие `P3`, при котором вычисленный `state_digest` совпадает с `input_digest` последнего завершённого хода и в батче отсутствует `operator_message`
- **THEN** Event Coalescer не запускает новый ход Chief Coordinator и не создаёт новых Action Cards
- Test: `internal/coordinator/coalescer_test.go#TestEventCoalescerStateDigestQuietGuard`

### Requirement: Выполнение Chief Coordinator на Per-Turn CLI Resume с эфемерным синтезом и границами Progent

Сервер `vrn-desk` и компонент `coordinator` SHALL запускать Chief Coordinator серией ограниченных ходов (`turn`) через Per-Turn CLI Resume (`coordinator_session.cli_session_id`) с эфемерным пакетом контекста `CoordinatorTurnPacket <= 16 KiB`, очищенным окружением без `VRN_OPERATOR_TOKEN`/`VRN_CONNECTOR_TOKEN` и ролью `X-VRN-Actor: agent`. При достижении `max_turns_per_session` или ошибке возобновления CLI-сессии сервер MUST закрывать сессию со статусом `compacted`/`failed` и стартовать новую сессию со свёрткой активных задач и открытых карточек.

#### Scenario: Сохранение cli_session_id и автоматическая свёртка при достижении лимита ходов

- **WHEN** Chief Coordinator завершает `max_turns_per_session` ходов подряд в рамках одной `coordinator_session` либо внешний CLI возвращает ошибку на флаг `--resume`
- **THEN** текущая запись `coordinator_session` переводится в `compacted` (или `failed`) с сохранением `compaction_summary`, а следующий ход запускается в новой сессии без потери открытых Action Cards
- Test: `internal/coordinator/chief_test.go#TestChiefCompactionAndResumeArgs`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefPerTurnResumeCompactionAndFallback`

#### Scenario: Изоляция привилегий Chief Coordinator от операторских действий и записи в Git

- **WHEN** процесс Chief Coordinator пытается вызвать операторский эндпоинт (`/api/coordinator/chief/*`, `/api/coordinator/cards/*/decide`, `/api/pair/*`, `/api/git/merge`) или прочитать переменную `VRN_OPERATOR_TOKEN`
- **THEN** сервер отклоняет HTTP-запрос со статусом `403 Forbidden`, а `BuildAgentEnv` гарантирует отсутствие операторских и коннекторных токенов в окружении дочернего процесса
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefOperatorOnlyForbidden`
- Test: `internal/coordinator/chief_test.go#TestChiefCLIExecutorResumeEphemeralAndEnvIsolation`

### Requirement: Встроенный справочник навыка coordinator-chief.md в skills.FS и индексе SKILL.md

Пакет `skills` SHALL встраивать справочник `skills/vernier/references/coordinator-chief.md` через `//go:embed all:vernier` и возвращать путь `references/coordinator-chief.md` в `skills.ListSkillFiles()`, а `skills/vernier/SKILL.md` MUST содержать явную ссылку на `references/coordinator-chief.md` в таблице справочников.

#### Scenario: Проверка встраивания и индексации справочника coordinator-chief.md

- **WHEN** выполняются `skills.ListSkillFiles()`, `skills.ReadFile("vernier/references/coordinator-chief.md")` и проверка ссылок в `skills/vernier/SKILL.md`
- **THEN** справочник присутствует в отсортированном списке `skills.FS`, читается непустым UTF-8 документом и проиндексирован в `skills/vernier/SKILL.md` без сиротских файлов
- Test: `skills/embed_test.go#TestListSkillFilesAndReadFile`

### Requirement: Ограниченный по бюджету IFC-фильтр pending_decisions и control_level в CoordinatorTurnPacket

Компоненты `coordinator` и `desk` SHALL включать ограниченный список `pending_decisions` и поле `safety.control_level` в `CoordinatorTurnPacket` в пределах бюджета `<= 16 KiB` и MUST структурно исключать все записи с `confidentiality == "private"` и сырые тела с `integrity == "untrusted"` до сериализации.

#### Scenario: Передача pending_decisions и текущего control_level в CoordinatorTurnPacket

- **WHEN** Desk собирает `CoordinatorTurnPacket` при наличии открытых решений `A1`, `A2`, `A3` или `A4` по публичной доверенной задаче
- **THEN** `CoordinatorTurnPacket.safety.control_level` содержит канонический уровень контроля (`a0`..`a4`), `pending_decisions` помечает `A3` неделигируемыми на `a0`–`a2` и делегируемыми на `a3`/`a4` при обязательных проверках `A0`, а размер пакета не превышает `16384` байт
- Test: `internal/coordinator/chief_gate_test.go#TestChiefTurnPacketPendingDecisionsIFCAndBudget`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_gate_test.go#TestChiefPendingControlLevels`

#### Scenario: Исключение приватных записей и сырых недоверенных тел из pending_decisions

- **WHEN** среди открытых элементов есть письмо с `confidentiality == "private"` или карантинное внешнее письмо с `integrity == "untrusted"`
- **THEN** `pending_decisions` исключает приватную запись и сырой недоверенный текст, сохраняя двумерную изоляцию IFC
- Test: `internal/coordinator/chief_gate_test.go#TestChiefTurnPacketPendingDecisionsIFCAndBudget`

### Requirement: Мгновенное SSE-уведомление воркеров при делегированном решении или операторском override

Компонент `desk` SHALL немедленно публиковать SSE-событие после выполнения делегированного решения `A1`/`A2` Chief Coordinator или операторского `override` через `POST /api/coordinator/autonomy/override`, чтобы активные подписки `watch` и `wait` воркеров пробуждались без опроса.

#### Scenario: Пробуждение ожидающего воркера после ответа Координатора или override оператора

- **WHEN** воркер ожидает ответа на вопрос `A1` через `vrn agent wait` или `vrn agent watch`, а Chief Coordinator отвечает на вопрос либо оператор переопределяет ответ через `POST /api/coordinator/autonomy/override`
- **THEN** Desk немедленно публикует SSE-событие новой ревизии, и подписанный воркер получает обновлённое состояние решения в открытом потоке
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`

### Requirement: Живой SSE-стрим Chief Coordinator и отмена активного хода

Desk SHALL транслировать события активного хода Chief Coordinator через операторский поток `GET /api/coordinator/chief/stream` с догонкой mid-turn событий и схлопыванием всплесков, поддерживать отмену выполняемого хода через `POST /api/coordinator/chief/turns/{id}/cancel` и возвращать HTTP 403 для агентского актора.

#### Scenario: Стрим хода, mid-turn replay, отмена и операторская граница 403

- **WHEN** оператор подключается к `/api/coordinator/chief/stream` в начале или середине хода, вызывает `/api/coordinator/chief/turns/{id}/cancel`, либо агент обращается к этим маршрутам
- **THEN** оператор получает живые и буферизованные события хода без дублей, отмена завершает выполняемый ход, а запросы с `X-VRN-Actor: agent` отклоняются с HTTP 403
- Test: `internal/desk/orchestration/coordination/coordinator_chief_stream_test.go#TestCoordinatorChiefStreamLiveEndToEndSSE`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_stream_test.go#TestCoordinatorChiefStreamMidTurnReplayAndCoalescing`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_stream_test.go#TestCoordinatorChiefStreamAndCancelOperatorOnlyForbidden`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_stream_test.go#TestCoordinatorChiefTurnCancelAbortsInFlightTurn`

### Requirement: Структурированные Action Cards с Risk-Proportional Disclosure и дедупликацией

Ход Chief Coordinator SHALL сохранять рекомендации в `coordinator_action_card` строго в пределах закрытого набора из 9 типов (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_a3`, legacy-алиас `escalation_l3`, `harness_improvement`, `gate_decision`) с полями `priority`, `risk_level`, `dedupe_key`, `state_digest`, `rationale` и `proposed_action`. Сервер MUST отклонять карточки с сырыми процентами уверенности LLM, требовать непустой `foil` и проверяемые ссылки `rationale` для `risk_level = 'high'` и `escalation_a3`/`escalation_l3`, а также поддерживать единственную `pending`-карточку на `dedupe_key`.

#### Scenario: Валидация high-risk карточки и дедупликация по dedupe_key

- **WHEN** Chief Coordinator возвращает карточку `escalation_a3` (или `escalation_l3`) с `risk_level = 'high'` без поля `foil`, а затем исправленную карточку с тем же `dedupe_key` и обновлённым `state_digest`
- **THEN** карточка без `foil` отклоняется сервером, а при появлении валидного обновления по тому же `dedupe_key` предыдущая `pending`-карточка переводится в `superseded` с сохранением ровно одной активной записи
- Test: `internal/coordinator/chief_schema_test.go#TestChiefTurnOutputSchemaInvalidActionCards`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefCardDecideDigest409Contour3AndSSE`

#### Scenario: Соблюдение Intervention Budget при потоке низкорисковых предложений

- **WHEN** скользящая доля эскалаций превышает порог `coordinator_settings.intervention_budget_pct` и поступает низкорисковая карточка приоритета `P2`
- **THEN** сервер сворачивает или откладывает публикацию низкорисковой карточки до смены `P0`/`P1`-события, не прерывая при этом немедленную доставку `P0`-карточек (`taint`, `breaker`, `operator_message`)
- Test: `internal/coordinator/coalescer_test.go#TestInterventionBudgetRatioDeferralCooldownAndWindowPruning`

### Requirement: Операторское решение по Action Card с проверкой свежести state_digest и исполнением через Контур 3

Маршрут `POST /api/coordinator/cards/{id}/decide` SHALL принимать решения `accept`, `reject` и `edit` строго от актора `operator` (`403 Forbidden` для `agent` и `connector`) и сверять `expected_state_digest` с актуальным состоянием проекта (`409 Conflict` при расхождении). Принятые карточки исполнения (`dispatch_batch`, `recovery_action`) MUST маршрутизироваться в Контур 3 (`internal/schedule` MWIS + `DeskCoordinatorSupervisor`) без обхода `max_parallel`, `wave_budget`, `taint` и `FailFastBreaker`.

#### Scenario: Отказ на устаревшем state_digest и запрет для актора agent

- **WHEN** актор `agent` обращается к `POST /api/coordinator/cards/{id}/decide` либо оператор подтверждает карточку с устаревшим `expected_state_digest` после изменения плана/веток
- **THEN** запрос актора `agent` отклоняется с `403 Forbidden`, а устаревший `expected_state_digest` возвращает `409 Conflict` и переводит карточку в статус `expired` без запуска воркеров
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefOperatorOnlyForbidden`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefCardDecideDigest409Contour3AndSSE`

#### Scenario: Перепроверка принятой dispatch_batch в Контуре 3 (MWIS и FailFastBreaker)

- **WHEN** оператор принимает карточку `dispatch_batch`, но между генерацией карточки и кликом один из путей занят другим запуском либо сработал `FailFastBreaker`
- **THEN** Контур 3 повторно прогоняет `schedule.Build` и проверку `FailFastBreaker`, блокируя конфликтующий запуск вместо слепого исполнения payload из LLM
- Test: `internal/desk/orchestration/coordination/coordinator_guards_test.go#TestCoordinatorApproveBatchRejectsBeforeLaunch`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_test.go#TestCoordinatorChiefCardDecideDigest409Contour3AndSSE`

### Requirement: Разделение шкал глубины контекста (L0–L2) и гейтов утверждения (A0–A4)

Компоненты `desk`, `agent`, `coordinator` и `model` SHALL классифицировать полномочия утверждения исключительно гейтами `A0`, `A1`, `A2`, `A3` и `A4`, нормализуя устаревшие входные значения `L0..L4` в `A0..A4` на границах API и CLI, и оставлять шкалу `L0..L2` исключительно для флага глубины контекста `--tier l0|l1|l2` согласно [ADR-0029](../../../docs/adr/ADR-0029-control-level-and-a0-a4-gates.md).

#### Scenario: Нормализация устаревших входов L0–L4 и сохранение канонических A0–A4

- **WHEN** клиент передаёт устаревший этап `L2` или `L4` либо значения `autonomy_mode` (`strict`, `semi_auto`, `green_autopilot`) в `PUT /api/coordinator/autonomy`
- **THEN** сервер нормализует `L0..L4` в `A0..A4` и режимы `strict`/`semi_auto`/`green_autopilot` в `a0`/`a2`/`a4`, сохраняя и возвращая канонические идентификаторы
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`

#### Scenario: Неизменность флага глубины контекста --tier l0|l1|l2

- **WHEN** агент вызывает `vrn agent context VRN-561 --tier l0`, `--tier l1` или `--tier l2`
- **THEN** CLI и сервер обрабатывают `l0`, `l1` и `l2` строго как уровни раскрытия контекста без подмены на гейты `A0..A2`
- Test: `internal/agentcli/context_materials_test.go#TestTaskContextTierFlag`
- Test: `internal/agentcli/context_materials_test.go#TestContextTierL0IsStrictIndexAndMuchSmallerThanL1`

### Requirement: Единый кумулятивный уровень контроля (a0–a4) и обязательный контур A0

Компонент `desk` SHALL обеспечивать операторский кумулятивный `control_level` из `{a0, a1, a2, a3, a4}` (отклоняя неизвестные значения с `400 Bad Request`, а запросы агентов и коннекторов с `403 Forbidden`). На уровнях `a0`–`a2` гейт `A3` (критические блокеры, `risk == high`, пути защищённого периметра, `diff_loc > 350`, активный IFC taint и карантинный untrusted intake) MUST оставаться операторским, а на `a3`/`a4` ограничения `A3` снимаются при сохранении обязательных машинных проверок `A0`.

#### Scenario: Отказ на агентском изменении control_level и на неизвестном уровне

- **WHEN** актор с токеном агента вызывает `PUT /api/coordinator/autonomy` с `control_level = "a2"` либо оператор передаёт значение вне `a0..a4`
- **THEN** запрос агента отклоняется с `403 Forbidden`, неизвестное значение — с `400 Bad Request` без изменения `coordinator_settings`, а выбор оператором `a3` или `a4` сохраняется
- Test: `internal/desk/autonomy_test.go#TestAutonomyMigrationConstraintsAndRBAC`

#### Scenario: Блокировка A3 на a0–a2, делегирование на a3/a4 и обязательность проверок A0

- **WHEN** решение-кандидат затрагивает `risk == high`, защищённый периметр, `diff_loc > 350`, активный IFC taint, `critical`-блокер или карантинный untrusted intake
- **THEN** `EvaluateControlGate` возвращает `allowed = false` с явными блокерами `A3` на `a0`–`a2` и разрешает исполнение на `a3`/`a4` только при прохождении детерминированных проверок `A0`
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`
- Test: `internal/coordinator/chief_gate_test.go#TestGateDecisionCardValidationAndSchema`

### Requirement: Обязательное сохранение и серверная верификация gate_decision Chief Coordinator

Компонент `desk` SHALL сохранять каждую валидную по схеме карточку `gate_decision` (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) в `coordinator_action_card` до серверного вызова `EvaluateControlGate` и MUST проверять все условия гейта по авторитетному состоянию БД, Git и Evaluator, а не по заявленному LLM полю `risk_level`.

#### Scenario: Выполнение разрешённой A1/A2 карточки gate_decision от coordinator:chief со связанным аудитом

- **WHEN** при `control_level >= a1` Chief Coordinator выпускает валидную карточку `gate_decision` (`answer_question` или `approve_submit`), для которой серверный `EvaluateControlGate` возвращает `allowed = true`
- **THEN** Desk сохраняет карточку, исполняет решение от `actor = "coordinator:chief"`, переводит карточку в `auto_executed` и записывает связанную запись в `autonomy_audit_log` с `card_id` и `followed_recommendation`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA2DelegationAndPerimeterBlock`

#### Scenario: Удержание заблокированной gate_decision в pending вопреки низкому LLM risk_level

- **WHEN** Chief Coordinator выпускает `gate_decision` с `risk_level = "low"`, но авторитетное состояние сервера фиксирует провал `A0`, попадание в `audit_sample_pct` либо (при `control_level < a3`) `diff_loc > 350`, защищённый путь или активный taint
- **THEN** Desk оставляет карточку в статусе `pending` с вычисленными сервером `blockers`, не исполняет действие и записывает `escalated` или `audit_sample` в `autonomy_audit_log`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA2DelegationAndPerimeterBlock`
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`

### Requirement: Fail-closed фоллбек при отключённом Chief Coordinator

При `chief_enabled == false` компонент `desk` SHALL оставлять все уточнения `A1` (`ask`/`answer_question`) строго операторскими, автоматически принимать доверенные локальные низкорисковые `A1`-предложения при `control_level >= a1` (и автоутверждать приложенный зелёный черновик плана при `control_level >= a2`), а также исполнять полностью зелёные `A2`/`A4` по детерминированной политике `EvaluateControlGate` от `actor = "system:green_autopilot"` с полной записью в `autonomy_audit_log`.

#### Scenario: Сохранение ask за оператором и автоприём доверенных локальных A1-предложений без Шефа

- **WHEN** `chief_enabled == false`, воркер отправляет `vrn agent ask` с `-recommend` либо поступает доверенное локальное низкорисковое предложение на уровне `a1` или `a2`
- **THEN** Desk оставляет `ask` на рассмотрении оператора, на `a1` автоматически принимает доверенное предложение с планом на ревью, на `a2` автоутверждает зелёный черновик плана, а недоверенные и периметровые предложения оставляет в ожидании
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestProposalAutoAcceptA1AndA2Gates`

#### Scenario: Детерминированный фоллбек для зелёного A2 submit при отключённом Шефе

- **WHEN** `control_level == a2`, `chief_enabled == false` и `submit` проходит все проверки `A0` с `risk in {low, medium}`, `diff_loc <= 350`, нулевым taint, без защищённого периметра и `audit_sampled == false`
- **THEN** Desk выполняет приёмку `A2` от `actor = "system:green_autopilot"` и сохраняет полный `gate_snapshot` в `autonomy_audit_log`
- Test: `internal/desk/autonomy_test.go#TestAutonomyStrictAndSemiAutoEndToEnd`

### Requirement: Операторский override делегированных решений A1/A2/A4 и калибровка доверия

Компонент `desk` SHALL предоставлять операторский маршрут `POST /api/coordinator/autonomy/override` (`403 Forbidden` для агентов и коннекторов) для отмены или замены делегированных решений `A1`, `A2` и `A4` с транзакционной пометкой аудита и карточки статусом `overridden`, а также вычислять `AutonomyCalibrationStats` (`delegated_count`, `override_count`, `override_rate`, `a1_followed_count`, `a1_total_count`, рекомендательный `suggested_level` и `suggestion_reason`) в `GET /api/coordinator/autonomy` без автоматического повышения `control_level`.

#### Scenario: Пересмотр делегированного решения A1, A2 или A4 оператором

- **WHEN** оператор отправляет валидный запрос на `POST /api/coordinator/autonomy/override` для `auto_executed` решения `A1`, `A2` или `A4`
- **THEN** Desk транзакционно обновляет решение (записывая операторский `answer` для `A1`), переводит запись аудита и карточку `gate_decision` в `overridden`, сохраняет `override_reason` и публикует SSE-обновление
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`

#### Scenario: Калибровка доверия возвращает suggested_level без автоэскалации control_level

- **WHEN** `GET /api/coordinator/autonomy` вычисляет `AutonomyCalibrationStats` по истории делегированных решений и переопределений
- **THEN** ответ включает `delegated_count`, `override_count`, `override_rate`, `a1_followed_count`, `a1_total_count`, рекомендательный `suggested_level` (включая подсказки на `a3`/`a4`) и `suggestion_reason`, не меняя `coordinator_settings.control_level` до явного `PUT /api/coordinator/autonomy`
- Test: `web/test/control-level-and-gate-decisions.test.tsx#renders upgrade suggestion inside Coordinator chat, triggers control_level PUT on click, and rejects A3 suggestions`
- Test: `internal/desk/autonomy_test.go#TestAutonomyMigrationConstraintsAndRBAC`

### Requirement: Делегирование локального слияния A4 с окном вето и атомарным Undo

Компоненты `desk`, `gitcheck` и `model` SHALL допускать делегирование локального слияния `A4` (`merge_result`) только при `control_level == "a4"`, прохождении всех проверок `A0` и `merge_checks`, пустом `dirty_paths` и отсутствии audit-sampling блокера, всегда переводить слияние в `veto_pending` на время окна вето и сохранять `pre_merge_sha` для атомарного `Undo` в один клик.

#### Scenario: Переход A4 merge_result в veto_pending с поддержкой вето и атомарного Undo

- **WHEN** при `control_level == a4` зелёная карточка `merge_result` проходит `EvaluateControlGate` с чистой целевой веткой и пройденными `A0` и `merge_checks`
- **THEN** Desk переводит карточку и аудит в `veto_pending` на `merge_veto_seconds`, отменяет слияние без изменения ветки при вызове `POST /api/coordinator/autonomy/veto` либо выполняет слияние после истечения окна с сохранением `pre_merge_sha` для `POST /api/coordinator/autonomy/undo`
- Test: `internal/desk/autonomy_test.go#TestAutonomyGreenAutopilotL4VetoAndUndo`

#### Scenario: Блокировка A4 merge_result при уровне ниже a4 или грязной целевой ветке

- **WHEN** `control_level` равен `a2` или `a3`, либо целевая ветка имеет непустой `dirty_paths`, либо провалена проверка `A0`/`merge_checks`
- **THEN** `EvaluateControlGate` блокирует `A4`, оставляет карточку `gate_decision` в `pending` с явными блокерами и не меняет ветку Git
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`

### Requirement: Атомарный resumed_by_dispatch_id, fallback протухшей CLI-сессии и монотонный watchdog

Компоненты `desk` и `coordinator` SHALL защищать `resumeDispatch` атомарной колонкой `coordinator_dispatch.resumed_by_dispatch_id` (миграция 021, CAS `WHERE resumed_by_dispatch_id IS NULL`), выполнять автоматический fallback в свежую CLI-сессию в том же worktree при ошибке `--resume` с записью события `session_resume_fallback` и измерять `IdleTimeout`/`MaxDuration` в `RunWatchdog` по монотонным часам от `startedAt`.

#### Scenario: Отклонение конкурентного двойного resumeDispatch

- **WHEN** два параллельных запроса вызывают `resumeDispatch` для одной и той же прерванной записи `coordinator_dispatch`
- **THEN** ровно один запрос атомарно записывает `resumed_by_dispatch_id`, а второй получает конфликт `409` без создания дублирующего воркера
- Test: `internal/desk/orchestration/coordination/coordinator_supervisor_lifecycle_test.go#TestCoordinatorResumeClaimConcurrentCancellationAndRetry`
- Test: `internal/desk/orchestration/coordination/fsutil_durable_test.go#TestCoordinatorAutoResumePriorityOverMWISAndAtomicBarrier`

#### Scenario: Fallback воркера при протухшей CLI-сессии и устойчивость watchdog к скачку NTP

- **WHEN** внешний CLI отклоняет флаг `--resume` из-за устаревшей сессии либо системные часы сдвигаются вперёд на 10 минут во время работы воркера
- **THEN** супервизор запускает чистую сессию в том же worktree с git-сводкой и фиксирует `session_resume_fallback` в `harness_event`, а `RunWatchdog` не генерирует ложный таймаут при скачке wall-clock времени
- Test: `internal/coordinator/runner_test.go#TestBuildResumeCommandArgsBuiltinPresetsAndFallback`
- Test: `internal/coordinator/watchdog_test.go#TestRunWatchdogMonotonicTicksResilientToLidSleepAndClockJump`

### Requirement: UsageAccumulator без двойного счёта и детерминированный отпечаток skills.SkillSHA256()

Компонент `coordinator` SHALL агрегировать токены и стоимость потоков `claude_jsonl`, `agy` и `codex_jsonl` через `UsageAccumulator`, используя финальный `result.usage` как authoritative итог без сложения с промежуточными событиями `assistant` и учитывая `cache_read_tokens` и `cache_creation_tokens`. Пакет `skills` SHALL предоставлять детерминированный `skills.SkillSHA256()` по отсортированным файлам `embed.FS`, записываемый в `run_telemetry` и `harness_event`.

#### Scenario: Исключение двойного подсчёта assistant и result в claude_jsonl

- **WHEN** поток `claude_jsonl` содержит три события `assistant` с промежуточным usage и финальное событие `result` с кумулятивным итогом токенов и `cache_read_tokens`
- **THEN** `UsageAccumulator` возвращает значения из `result` без двойного суммирования и привязывает запись `run_telemetry` к текущему `skills.SkillSHA256()` и `profile_id`
- Test: `internal/coordinator/usage_test.go#TestUsageAccumulatorClaudeNoDoubleCounting`
- Test: `skills/embed_test.go#TestSkillSHA256Deterministic`

#### Scenario: Аварийный обрыв потока до события result

- **WHEN** дочерний CLI завершается по `SIGKILL` после двух событий `assistant` без финального события `result`
- **THEN** `UsageAccumulator` возвращает сумму уникальных промежуточных шагов без потери уже накопленной телеметрии
- Test: `internal/coordinator/usage_test.go#TestUsageAccumulatorClaudeCostOnlyResultFallsBackToSteps`
- Test: `internal/coordinator/usage_test.go#TestUsageAccumulatorCommitSegmentAndConcurrency`

### Requirement: Листовой stdlib-клиент ACP (internal/coordinator/acp, ADR-0032)

Компонент `coordinator` SHALL предоставлять листовой клиент Agent Client Protocol (`internal/coordinator/acp`) на стандартной библиотеке Go поверх NDJSON JSON-RPC 2.0 с лимитом фрейма `4 MiB`, fail-closed отказом `OnPermission` при отсутствии обработчика, изоляцией группы процессов (`Setpgid`) и санитизацией секретов окружения дочернего процесса согласно [ADR-0032](../../../docs/adr/ADR-0032-acp-transport-and-coordinator-client.md).

#### Scenario: Жизненный цикл ACP-клиента, лимит фрейма 4 MiB и fail-closed OnPermission

- **WHEN** ACP-клиент выполняет handshake `initialize`, создаёт сессию, получает уведомления `session/update`, входящий запрос `session/request_permission` без обработчика или кадр сверх лимита `4 MiB`
- **THEN** корректные вызовы доставляют обновления по порядку, запрос разрешения без обработчика отклоняется fail-closed без автоодобрения, а превышение лимита фрейма прерывает чтение с ошибкой
- Test: `internal/coordinator/acp/client_test.go#TestClientFullLifecycleUpdatesAndPermissions`
- Test: `internal/coordinator/acp/client_test.go#TestClientPermissionFailClosedByDefault`
- Test: `internal/coordinator/acp/client_test.go#TestClientOversizedFrameAndBrokenPipe`

#### Scenario: Изоляция группы процессов Setpgid и санитизация секретов окружения в Spawn

- **WHEN** `acp.Spawn` запускает дочерний агентский процесс и затем закрывает клиент или отменяет контекст
- **THEN** секреты и запрещённые ключи окружения удалены до запуска, процесс выполняется в изолированной группе (`Setpgid`), а `Close` завершает всю группу без утечки процессов
- Test: `internal/coordinator/acp/process_test.go#TestSanitizeEnvStripsSecretsAndForbiddenKeys`
- Test: `internal/coordinator/acp/process_test.go#TestSpawnSubprocessLifecycleEnvAndStderrTail`
- Test: `internal/coordinator/acp/process_test.go#TestSpawnCloseTerminatesStubbornProcessGroup`

### Requirement: Монотонные волны Progent (vrn agent wave), Shared Convention Block, диагностика перекрытий и DAG-слои (ADR-0035)

Компоненты `desk`, `desk-transaction` и `agent` SHALL ограничивать `vrn agent wave spawn|status` (`/api/waves/*`) строгим монотонным сужением `allowed_paths` родительского запуска и `lineage-scoped` распространением IFC taint, строить порядконезависимый детерминированный `Shared Convention Block` (`BuildSharedConventionBlock`) с правилами запрета перекрёстных правок, диагностировать перекрытия (`exact`/`nested`/`glob`) и пакетную связность (`RecommendSequential`) до старта и раскладывать конфликтующие воркеры на последовательные слои DAG (`SuggestedLayers`) согласно [ADR-0035](../../../docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md).

#### Scenario: Монотонное сужение Progent в vrn agent wave и lineage-scoped IFC taint

- **WHEN** родительский запуск порождает волну воркеров через `vrn agent wave spawn` и один из запусков линии получает метку IFC taint
- **THEN** попытки расширить `allowed_paths` сверх родителя или создать пересекающиеся области/worktree отклоняются, валидные попарно непересекающиеся воркеры получают суженные области и видны в `wave status`, а taint блокирует линию волны/родителя без заморозки несвязанных задач
- Test: `internal/desk/transaction/wave_test.go#TestWaveSpawnMonotonicNarrowingAndStatus`
- Test: `internal/desk/transaction/taint_test.go#TestLineageScopedIFCTaintDoesNotFreezeUnrelatedTasks`

#### Scenario: Детерминированный Shared Convention Block, диагностика exact/nested/glob, RecommendSequential и DAG-слои

- **WHEN** `BuildSharedConventionBlock` и `DiagnoseWaveParallelism` (либо `Services.WaveConventionBlock` / `Services.DiagnoseWave`) обрабатывают воркеров с разным порядком подачи, перекрытиями `exact`/`nested`/`glob`, активными воркерами задачи или высокой пакетной связностью малых задач
- **THEN** `Shared Convention Block` совпадает побайтово независимо от порядка входа, перекрытия классифицируются по виду (`exact`/`nested`/`glob`) без ложных срабатываний на непересекающихся путях, высокая пакетная связность выставляет `RecommendSequential = true`, а `SuggestedLayers` раскладывает конфликтующие воркеры на последовательные слои DAG
- Test: `internal/desk/runtime/wave_convention_test.go#TestBuildSharedConventionBlockDeterministicAndOrderIndependent`
- Test: `internal/desk/runtime/wave_convention_test.go#TestDiagnoseWaveParallelismOverlaps`
- Test: `internal/desk/runtime/wave_convention_test.go#TestDiagnoseWaveParallelismNoFalsePositives`
- Test: `internal/desk/runtime/wave_convention_test.go#TestDiagnoseWaveParallelismRecommendSequentialForSmallCoupledTasks`
- Test: `internal/desk/runtime/wave_convention_test.go#TestDiagnoseWaveParallelismDAGLayersDeterministic`
- Test: `internal/desk/transaction/wave_test.go#TestWaveConventionBlockIntegration`
- Test: `internal/desk/transaction/wave_test.go#TestWaveDiagnoseAndActiveConflictLayers`

### Requirement: ACP Wave 2 Client Gatekeeper: write-time контроль paths, LoopDetector и read-only MCP (ADR-0042, ADR-0053)

Компонент `coordinator` (`internal/coordinator/acp/gatekeeper.go`, `internal/coordinator/acp/protocol.go`, `internal/coordinator/acp/client.go`) SHALL проверять входящие запросы `session/request_permission` через `Gatekeeper.EvaluatePermission` (подключаемый через `WithGatekeeper`) с контролем `WorktreeRoot` и `AllowedPaths`, защитой `.git` и `openspec/specs`, белым списком read-only shell-команд при `DenyShellWrites`, отказом на неизвестных инструментах и возвратом `CancelledPermission` при отсутствии опции отказа, вести ограниченный журнал `AuditLog`, останавливать повторяющиеся вызовы и ошибки в скользящем окне `LoopDetector` (`DefaultMaxIdenticalCalls = 3`, `DefaultLoopWindow = 12`) и вызывать `ValidateReadOnlyMCPServers` в `Client.NewSession`: в режиме `local` допускаются исключительно read-only loopback HTTP/SSE и secret-free `stdio` MCP-серверы ([ADR-0042](../../../docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md)), а в режиме `remote` дополнительно допускается явно доверенный HTTPS URL `vrn-desk` со scoped read-only токеном (`mcp:read`) при сохранении fail-closed отклонения посторонних внешних хостов и write/exec скоупов ([ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)).

#### Scenario: Write-time проверка AllowedPaths, защищённых зон, read-only shell и fail-closed отказа

- **WHEN** `Gatekeeper.EvaluatePermission` и `WithGatekeeper` получают запросы на запись в пределах и за пределами `AllowedPaths`, правку `.git` или `openspec/specs`, read-only и мутирующие команды shell, неизвестный инструмент либо запрос без подходящего `OptionID`
- **THEN** разрешаются только операции в пределах `WorktreeRoot`/`AllowedPaths` и allowlist read-only команд, записи вне области, в `.git`/`openspec/specs`, мутирующий shell и неизвестные инструменты отклоняются с записью в `AuditLog`, а при отсутствии опции отказа возвращается `CancelledPermission`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestGatekeeperWritePathPolicyAndProtectedPaths`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestGatekeeperReadOnlyAndUnknownTools`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestGatekeeperShellCommandPolicy`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestWithGatekeeperOptionFailClosedWithoutRejectOption`

#### Scenario: Обнаружение циклов в LoopDetector и валидация loopback/read-only MCP в Client.NewSession

- **WHEN** `LoopDetector` получает `>= 3` подряд одинаковых вызова или одинаковых ошибок в скользящем окне (включая конкурентный доступ), а `ValidateReadOnlyMCPServers` и `Client.NewSession` проверяют конфигурации `stdio` и `http`/`sse` MCP-серверов
- **THEN** `LoopDetector` выставляет `LoopDetected == true` и переводит решение `Gatekeeper` в `loop_detected`, а `Client.NewSession` пропускает только `readOnly: true` серверы на loopback URL или secret-free `stdio` и отклоняет write-скоупы, внешние хосты и неразрешённые секреты до отправки JSON-RPC
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestLoopDetectorConsecutiveWindowErrorsAndConcurrency`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestValidateReadOnlyMCPServers`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestClientIntegrationWithGatekeeperAndMCPValidation`

### Requirement: Классифицированный FailFastBreaker с изоляцией dependency и backoff для transient (ADR-0066)

Компоненты `coordinator` (`internal/coordinator/watchdog.go`) и `desk-orchestration` (`DeskCoordinatorSupervisor`) SHALL классифицировать ошибки запуска в `FailFastBreaker` через `ClassifyBreakerFailure` на три класса (`dependency`, `transient`, `code`): игнорировать конфликты планирования и зависимостей (`dependency`) без срабатывания breaker, переводить транзиентные ошибки (`HTTP 504`/`429`/`502`/`503`, `context deadline exceeded`, сетевые обрывы) в ограниченный экспоненциальный backoff (`5s`..`60s`) с автоматическим восстановлением по истечении окна без ручной паузы `paused_by_breaker` и переводить breaker в `StateOpen` с вызовом `OnTrip` только после серии быстрых сбоев класса `code` согласно [ADR-0066](../../../docs/adr/ADR-0066-additive-manifests-and-classified-breaker.md).

#### Scenario: Изоляция dependency-блокеров, экспоненциальный backoff с автовосстановлением для transient и trip на code

- **WHEN** `FailFastBreaker.RecordClassifiedFailure` последовательно получает ошибки конфликта путей или зависимостей (`schedule_path_conflict`, `unmet_dependencies`), серию транзиентных ошибок (`HTTP 504`, `HTTP 429`, `context deadline exceeded`) с последующим истечением окна backoff и две быстрые ошибки исполнения кода (`exit status 1/2`)
- **THEN** ошибки `dependency` увеличивают только `DependencySkips` без открытия breaker, ошибки `transient` включают ограниченный экспоненциальный backoff без вызова `OnTrip` и автоматически возвращают `CanDispatch() == true` после истечения окна (с обнулением `TransientStreak` при `RecordSuccess`), а `Limit` быстрых ошибок `code` переводят breaker в `StateOpen` и вызывают `OnTrip`
- Test: `internal/coordinator/watchdog_test.go#TestFailFastBreakerClassifiedErrorsBackoffAndRecovery`
- Test: `internal/coordinator/watchdog_test.go#TestFailFastBreakerTripsAfterTwoRapidFailures`

#### Scenario: Интеграция классифицированного FailFastBreaker в DeskCoordinatorSupervisor

- **WHEN** `DeskCoordinatorSupervisor` сталкивается с конфликтом путей, отменой контекста запуска либо серией быстрых сбоев воркера
- **THEN** конфликт путей и отмена контекста запуска не ставят Координатор на жёсткую паузу `paused_by_breaker`, тогда как быстрые сбои кода очищают пустой worktree и активируют автопаузу breaker
- Test: `internal/desk/orchestration/coordination/coordinator_supervisor_test.go#TestCoordinatorSupervisorPathConflictDoesNotTripBreaker`
- Test: `internal/desk/orchestration/coordination/coordinator_supervisor_timeout_test.go#TestCoordinatorSupervisorLaunchContextDoesNotTripBreaker`
- Test: `internal/desk/orchestration/coordination/coordinator_supervisor_test.go#TestCoordinatorSupervisorFastFailureCleansEmptyWorktreeAndTripsBreaker`
- Test: `internal/desk/orchestration/coordination/coordinator_supervisor_timeout_test.go#TestCoordinatorSupervisorLaunchFailuresTripBreaker`

## Invariants

### Invariant: INV-005 Write-time Gatekeeper, LoopDetector и read-only MCP в ACP-раннере
- Property: ACP Client Gatekeeper отклоняет fail-closed запись вне `AllowedPaths`, правку защищённых каталогов и мутирующий shell, останавливает зацикливание в скользящем окне `LoopDetector` и допускает в `NewSession` только read-only MCP-серверы — в режиме `local` строго loopback HTTP/SSE или secret-free `stdio` (ADR-0042), а в режиме `remote` дополнительно явно доверенный HTTPS URL `vrn-desk` со scoped read-only токеном при fail-closed блокировке любых иных внешних хостов и write-скоупов (ADR-0053).
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestGatekeeperWritePathPolicyAndProtectedPaths`
- Test: `internal/coordinator/acp/gatekeeper_test.go#TestClientIntegrationWithGatekeeperAndMCPValidation`

### Invariant: INV-006 Уникальность областей воркеров, целочисленные DAG-слои и детерминированный Shared Convention Block
- Property: Волны воркеров строго сужают `allowed_paths` без пересечений, раскладывают конфликтующих исполнителей на детерминированные целочисленные слои DAG и формируют побайтово-идентичный `Shared Convention Block` независимо от порядка входа.
- Test: `internal/desk/runtime/wave_convention_test.go#TestBuildSharedConventionBlockDeterministicAndOrderIndependent`
- Test: `internal/desk/runtime/wave_convention_test.go#TestDiagnoseWaveParallelismDAGLayersDeterministic`
- Test: `internal/desk/transaction/wave_test.go#TestWaveSpawnMonotonicNarrowingAndStatus`

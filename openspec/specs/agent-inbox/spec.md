# agent-inbox Specification

## Purpose

Агент продолжает работу через vrn-agent после перезапуска, видит ответы разработчика и открывает конкретное решение. Исторические материалы: [сводка](../../../docs/specs/agent.md), [полный цикл через CLI](../../../docs/specs/agent-inbox.md).

## Requirements

### Requirement: Сводка и уровень участия

Команды `brief` и `next` SHALL показывать доступные действия и уровень участия по 5-уровневой шкале контроля `a0`/`a1`/`a2`/`a3`/`a4` и гейтам `A0`–`A4` (шкала `L0`/`L1`/`L2` используется только для глубины контекста `--tier`): `A0` — обязательные детерминированные проверки Git и кода, `A1` — уточнение или предложение, `A2` — решение по плану или результату, `A3` — критическое изменение (остаётся за оператором на `a0`–`a2` и может делегироваться Координатору при выборе оператором `a3` или `a4`), `A4` — слияние.

#### Scenario: Приёмка и слияние

- **WHEN** одна задача ожидает приёмки, а другая в рабочем проекте ждёт слияния
- **THEN** первая требует A2, вторая показывает действие A4 и независимую проверку A0
- Test: `cmd/vrn-agent/next_test.go#TestParticipationBelongsToActions`

#### Scenario: Требуется критическое решение

- **WHEN** у части утверждённого плана появился открытый запрос на критическое изменение
- **THEN** клиент отражает ограничение A3 для этой части, причём A3 остаётся операторским на `a0`–`a2` и становится делегируемым на `a3` и `a4` при сохранении обязательных проверок A0
- Test: `cmd/vrn-agent/critical_test.go#TestCriticalActions`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_gate_test.go#TestChiefPendingControlLevels`

#### Scenario: Агент пытается принять решение

- **WHEN** клиенту передают команду approve, return, answer, take или merge
- **THEN** клиент отвергает команду до отправки запроса на изменение проекта
- Test: `cmd/vrn-agent/main_test.go#TestRejectBeforePost`

### Requirement: Получение и подтверждение снимка

Команды inbox и watch SHALL возвращать изменения доступных объектов относительно подтверждённого снимка. Команда ack подтверждает получение конкретного снимка в пределах проекта и потребителя. Промежуточные изменения одного объекта могут объединиться до очередного чтения.

#### Scenario: Ответ между чтением и подтверждением

- **WHEN** разработчик ответил на вопрос после чтения пакета и клиент подтвердил прочитанный пакет
- **THEN** watch возвращает изменение answered с номером письма, thread показывает ответ, после подтверждения нового пакета повтор прекращается
- Test: `cmd/vrn-agent/workflow_test.go#TestAgentWorkflow`

#### Scenario: Чужая позиция чтения

- **WHEN** клиент подтверждает курсор другого потребителя или проекта
- **THEN** ack отклоняет курсор, непрочитанные изменения другого потребителя остаются доступными
- Test: `cmd/vrn-agent/inbox_test.go#TestInboxDelivery`

#### Scenario: Обрыв связи во время ожидания

- **WHEN** связь прерывается при ожидании, затем Desk возвращает новое письмо
- **THEN** после восстановления watch выдаёт один пакет, до ack тот же пакет можно получить через inbox
- Test: `cmd/vrn-agent/inbox_test.go#TestWatchAfterDisconnect`

### Requirement: Смена порта Desk во время ожидания

При автоматическом выборе порта `watch` SHALL восстановить подписку на события того же проекта после перезапуска Desk. Явно заданный порт SHALL оставаться фиксированным.

#### Scenario: Новое письмо появилось во время перезапуска

- **WHEN** потребитель подтвердил первый пакет, а Desk запустился на другом порту с новым письмом
- **THEN** `watch` возвращает только новое письмо и новый курсор. После его подтверждения входящие пусты
- Test: `internal/agentcli/watch_reconnect_test.go#TestWatchReconnectOnDaemonPortSwitch`

#### Scenario: На новом порту ещё нет изменений

- **WHEN** после смены порта ревизия осталась прежней
- **THEN** `watch` возобновляет подписку SSE и получает следующее письмо при поступлении события
- Test: `internal/agentcli/watch_reconnect_test.go#TestWatchReconnectResumesSSEOnSameRevNewPort`

#### Scenario: Указанный порт недоступен

- **WHEN** оператор явно задал порт, а Desk перезапустился на другом порту
- **THEN** `watch` завершает ожидание по тайм-ауту без запросов на новый порт
- Test: `internal/agentcli/watch_reconnect_test.go#TestWatchReconnectPinnedPortDoesNotSwitch`

#### Scenario: На указанном порту отвечает другой проект

- **WHEN** клиент читает состояние из рабочей копии Git и полученный `X-VRN-Repo-Hash` относится к другому репозиторию
- **THEN** чтение завершается ошибкой `ErrProjectIsolationMismatch`
- Test: `internal/agentcli/project_isolation_test.go#TestProjectIsolationAutoRouteAndFailClosedBarrier`

### Requirement: Содержание пакета и доступ к переписке

Клиент SHALL отделять уведомления от чтения текста. Для уведомления используются вид объекта, идентификатор, состояние и ссылка. В общую выдачу не входят личные сообщения. Локальная позиция чтения не содержит текста писем и требований.

#### Scenario: Только личное изменение

- **WHEN** после подтверждения пакета изменилось только тело личного письма
- **THEN** клиент не сообщает об изменении, в файле позиции чтения нет содержимого письма или спецификации
- Test: `cmd/vrn-agent/inbox_test.go#TestInboxDelivery`

#### Scenario: Личное письмо в цепочке

- **WHEN** пользователь запрашивает доступный тред с личным родительским сообщением
- **THEN** клиент возвращает видимые сообщения без ссылки на скрытого родителя
- Test: `cmd/vrn-agent/next_test.go#TestThreadReadBoundary`

### Requirement: Продолжение по конкретной версии

Клиент SHALL различать ожидание плана, исправление, активный запуск, приёмку и слияние. Команда review SHALL читать исходную версию запроса и его решение независимо от текущей редакции плана.

#### Scenario: Замена и возврат плана

- **WHEN** черновик заменён, а следующую версию разработчик вернул с замечанием
- **THEN** review исходного запроса показывает obsolete и прежний текст, новый запрос содержит причину возврата, next предлагает подготовить план
- Test: `cmd/vrn-agent/workflow_test.go#TestAgentWorkflow`

#### Scenario: Исходный план недоступен

- **WHEN** предыдущая подача больше не действует и её исходная версия плана отсутствует в истории
- **THEN** review сохраняет прежнее решение отдельно от статуса obsolete и не подставляет новую спецификацию
- Test: `cmd/vrn-agent/inbox_test.go#TestReviewCarriedAcceptance`

### Requirement: Разделение операторского vrn и агентского vrn agent

CLI SHALL разделять операторские команды верхнего уровня `vrn` (`setup`, `init`, `doctor`, `hook`, `worktree prune`, `desk`, `backup`, `open`, `status`, `close`, `pair`, `version`, `completion`) и непривилегированный интерфейс ИИ-агента `vrn agent` / `vrn-agent` согласно [ADR-0006](../../../docs/adr/ADR-0006-hooks-and-cli-split.md). Попытка вызвать операторскую команду через `vrn agent` или `vrn-agent` SHALL отклоняться до выполнения.

#### Scenario: Операторские команды запрещены в ветке агента

- **WHEN** через `vrn agent` или совместимый `vrn-agent` вызывают `setup`, `init`, `hook`, `desk`, `backup`, `open` или `status`
- **THEN** CLI отклоняет команду с указанием использовать операторский `vrn`
- Test: `cmd/vrn/main_test.go#TestCtxAgentAndAliasRejectOperatorCommands`

#### Scenario: Раздельная идентификация актора

- **WHEN** `vrn agent` и операторская команда `vrn status` обращаются к `vrn-desk`
- **THEN** агентский клиент передаёт актора `agent`, а операторская команда передаёт актора `operator`
- Test: `cmd/vrn/main_test.go#TestCtxAgentSendsAgentActorHeaderAndStatusSendsOperatorHeader`

### Requirement: Пятисобытийный цикл хуков и диагностика окружения

Операторский CLI SHALL настраивать навыки и правила через `vrn setup`, инициализировать каркас OpenSpec и пятисобытийный цикл хуков (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) через `vrn init`, обрабатывать события внешнего harness через `vrn hook` и выполнять read-only диагностику среды через `vrn doctor`.

#### Scenario: Полный цикл хуков agy и codex

- **WHEN** внешний harness вызывает `vrn hook` на событиях жизненного цикла сессии и инструментов
- **THEN** обработчик сверяет границы, политики безопасности и stop-gate в едином протоколе без посторонних побочных эффектов
- Test: `cmd/vrn-agent/hook_test.go#TestHookEndToEndAgyAndCodexLifecycle`

#### Scenario: Настройка пяти событий хуков и проверка через doctor

- **WHEN** оператор выполняет `vrn init` и `vrn setup`, а затем запускает `vrn doctor`
- **THEN** настроены все 5 событий жизненного цикла хуков и правила Codex без разрешения голого `vrn`, а `vrn doctor` проверяет их в режиме read-only без изменения файлов
- Test: `cmd/vrn/main_test.go#TestCtxInitFiveLifecycleEventsAndDoctorChecks`
- Test: `cmd/vrn-agent/doctor_test.go#TestDoctorHooksCodexRulesAndDriftReadOnly`

### Requirement: Подготовка следующего запуска

Клиент SHALL проверять пересечения ожидающих результатов до старта и сохранять локальные изменения при обновлении навыка.

#### Scenario: Общие пути

- **WHEN** входящие изменения затрагивают те же пути
- **THEN** расписание учитывает блокирующий результат
- Test: `internal/agentcli/schedule_pending_test.go#TestSchedulePendingPaths`

#### Scenario: Обновление установленного навыка

- **WHEN** локально изменён тот же фрагмент
- **THEN** конфликт сохраняет локальную редакцию
- Test: `internal/agentcli/setup_test.go#TestSetupThreeWayAutoUpgradeAndLocalConflict`

### Requirement: Фазовая политика EvaluatePreToolPolicy, привязка /api/hook/binding и липкий IFC taint (HTTP 403)

Хук `vrn hook pre_tool` SHALL применять фазовую политику `EvaluatePreToolPolicy`, получать активную привязку запуска и статус taint через read-only маршрут `GET /api/hook/binding` (fail-closed в worktree при недоступности сервера), защищать `operator.token`/`connector.token` и периметр harness, а сервер SHALL отклонять побочные эффекты tainted-запуска ошибкой `ErrTaintBlocked` (HTTP 403) и сохранять taint липко через `stop`, `start` и `handoff` до явного подтверждения человеком.

#### Scenario: Фазовая политика EvaluatePreToolPolicy, /api/hook/binding и защита токенов

- **WHEN** `pre_tool` проверяет shell-команду или обращение к файлам в рабочем worktree при активной привязке `/api/hook/binding`
- **THEN** `EvaluatePreToolPolicy` исполняется на живом пути жизненного цикла, `/api/hook/binding` отдаёт привязку и taint без чтения приватных данных, недоступность сервера в worktree блокирует запись fail-closed, а пути `operator.token` и `connector.token` защищены от доступа
- Test: `internal/hook/lifecycle_test.go#TestLifecycleEvalPreToolFiresEvaluatePreToolPolicy`
- Test: `internal/agentcli/hook_test.go#TestHookPreToolShellTaintPolicyAndFailClosedInWorktree`
- Test: `internal/agentcli/hook_test.go#TestHookBindingPreferredOverState`
- Test: `internal/desk/orchestration/integration/api_hook_test.go#TestHookBindingEndpoint`
- Test: `internal/hook/secrets_test.go#TestCheckSensitivePath`

#### Scenario: Липкий IFC taint (ErrTaintBlocked, HTTP 403) через stop, start и handoff

- **WHEN** запуск помечен IFC taint и агент пытается выполнить побочный эффект либо переоткрыть/передать запуск через `stop`, `start` или `handoff`
- **THEN** Desk возвращает `ErrTaintBlocked` как HTTP 403 Forbidden (а не 400/problem), а метка taint сохраняется через `stop`/`start`/`handoff` до явного операторского `endorse_run`
- Test: `internal/desk/transaction/taint_test.go#TestIFCTaintLifecycleAndFailClosed`
- Test: `internal/desk/transaction/taint_test.go#TestTaintBlockedMapsTo403AndNotProblem`
- Test: `internal/desk/transaction/taint_test.go#TestTaintPropagationStopStartHandoffAndSideEffects`

### Requirement: Нативный protojson Antigravity (agy) и fail-closed защита несвязанной ветки main

Генератор `vrn init` и обработчик `vrn hook` SHALL поддерживать нативный protojson-протокол Antigravity (`.agents/hooks.json` с корневой группой `"vernier"`, событиями `SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`, разбором `conversationId`/`toolCall`/`invocationNum`/`continuationActive` и миграцией устаревшей обёртки `"hooks"`), а при нахождении агента в связанном проекте на целевой ветке `main`/`master` без активного `work_run` `PreToolUse` SHALL разрешать только read-only операции и отклонять мутации fail-closed (`deny`, либо `ask` при операторском `VRN_HOOK_UNBOUND_MAIN=ask`) согласно [ADR-0017](../../../docs/adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md).

#### Scenario: Нативный protojson agy, миграция .agents/hooks.json и диагностика doctor

- **WHEN** `vrn init` настраивает или мигрирует `.agents/hooks.json`, `vrn hook` обрабатывает все пять событий `agy`, а `vrn doctor` проверяет схему
- **THEN** `.agents/hooks.json` записан в нативном формате `"vernier"` с сохранением пользовательских хуков, `.codex/hooks.json` остаётся в формате Codex, вывод `agy` соответствует строгому protojson для каждого из 5 событий (включая пропуск повторного `PreInvocation` при `invocationNum > 0`), а `vrn doctor` валидирует схему и Git-хуки
- Test: `internal/hook/protocol_test.go#TestParseInputAgyNativeProtojsonAndGitHarness`
- Test: `internal/hook/protocol_test.go#TestFormatOutputAgyAllFiveEvents`
- Test: `internal/hook/lifecycle_test.go#TestLifecycleAgyBeforeTurnSkipsSecondInvocationAndPreservesAsk`
- Test: `internal/agentcli/init_test.go#TestInitNativeAgyHooksAndCodexFormat`
- Test: `internal/agentcli/init_test.go#TestInitMigratesLegacyAgyHooksCleanly`
- Test: `internal/agentcli/doctor_test.go#TestDoctorChecksNativeAgySchemaAndGitHooks`

#### Scenario: Fail-closed блокировка мутаций на несвязанной ветке main

- **WHEN** агент в связанном проекте на ветке `main` без активного `work_run` вызывает read-only инструмент или пытается выполнить запись файла / мутирующую shell-команду
- **THEN** read-only операции разрешаются, а мутации отклоняются fail-closed (`deny`, или `ask` при `VRN_HOOK_UNBOUND_MAIN=ask`) с указанием открыть `vrn pair start` или `vrn agent start`
- Test: `internal/agentcli/hook_test.go#TestHookPreToolFailClosedOnUnboundMain`

### Requirement: Операторский режим vrn pair и монотонные волны Progent (vrn agent wave) с lineage-scoped taint

Операторский CLI `vrn pair start|finish|abort` (`/api/pair/*`) SHALL быть доступен строго оператору (HTTP `403` для `X-VRN-Actor: agent`), открывать изолированный worktree-запуск с `session_mode="pair"` и автоматически эскалировать `finish` в A2/A3 Почту при изменении защищённых контрактов (`openspec/*`, `docs/adr/*`), высоком риске (`> 400` строк или `RiskHigh`), провале `test-guard`/проверок/`reflexion` или ручном `--escalate`, разрешая `--auto-merge` только для чистого fast-forward. Команда `vrn agent wave spawn|status` (`/api/waves/*`) SHALL допускать строго монотонное сужение `allowed_paths` родительского запуска в попарно непересекающиеся worktree-воркеры и распространять IFC taint в пределах линии запусков (`lineage-scoped`), не замораживая посторонние задачи.

#### Scenario: Операторская граница vrn pair, auto-merge и автоматическая эскалация A2/A3

- **WHEN** агент обращается к `/api/pair/*`, либо оператор выполняет `vrn pair start|finish|abort` для низкорисковой правки и для правки с нарушением scope, taint, защищённых контрактов, высокого риска или проваленного `test-guard`
- **THEN** агентские запросы отклоняются с HTTP `403`, чистая низкорисковая парная правка принимается и поддерживает `--auto-merge` fast-forward, а выход за scope, taint, правка `openspec/*`/`docs/adr/*`, высокий риск или провал проверок блокируют быстрое принятие или эскалируют результат в Почту
- Test: `internal/desk/transaction/pair_test.go#TestPairOperatorOnlyBoundaryAndAutoMerge`
- Test: `internal/desk/transaction/pair_test.go#TestPairFinishEscalationTaintScopeAndAbort`

#### Scenario: Монотонное сужение Progent в vrn agent wave и lineage-scoped IFC taint

- **WHEN** родительский запуск порождает волну воркеров через `vrn agent wave spawn` и один из запусков линии получает метку IFC taint
- **THEN** попытки расширить `allowed_paths` сверх родителя или создать пересекающиеся области/worktree отклоняются, валидные попарно непересекающиеся воркеры получают суженные области и видны в `wave status`, а taint блокирует линию волны/родителя без заморозки несвязанных задач в том же проекте
- Test: `internal/desk/transaction/wave_test.go#TestWaveSpawnMonotonicNarrowingAndStatus`
- Test: `internal/desk/transaction/taint_test.go#TestLineageScopedIFCTaintDoesNotFreezeUnrelatedTasks`

### Requirement: Единый CLI Vernier (vrn и vrn agent) и операторский close

Система SHALL использовать единый бренд Vernier без legacy-алиасов (`vrn`, `vrn agent`, `vrn-agent`, `X-VRN-Desk: 1`, `X-VRN-Actor`, `VRN_*`, `~/.vernier`) и допускать команду `vrn close` исключительно в операторском CLI согласно [ADR-0018](../../../docs/adr/ADR-0018-vernier-rebrand.md).

#### Scenario: Граница операторского vrn close и протокола X-VRN-*

- **WHEN** выполняется операторский `vrn close` либо агент пытается вызвать операторские команды через `vrn agent` или HTTP API
- **THEN** Desk требует `X-VRN-Desk: 1` и отклоняет агентский актор на операторских операциях (`403`), а `vrn close` работает одиночно и пакетно с валидацией только у оператора
- Test: `internal/desk/http_test.go#TestLocalAPIHeaders`
- Test: `internal/desk/orchestration/intake/actor_test.go#TestAgentActorForbiddenOnHumanDecisionsAndMerge`
- Test: `cmd/vrn/main_test.go#TestCtxCloseOperatorCommandAndSetupDiff`
- Test: `internal/agentcli/operator_test.go#TestRunOperatorCloseSingleAndBatch`
- Test: `internal/agentcli/operator_test.go#TestRunOperatorCloseValidationErrors`

### Requirement: Синхронизация и проверка паритета модульных справочников навыка

Команды `vrn setup` и `vrn doctor` SHALL синхронизировать встроенный навык `skills/vernier/` и его модульные справочники `references/*.md`, удалять устаревшие файлы справочников без затирания локальных правок и проверять паритет описанных команд с актуальным CLI.

#### Scenario: Синхронизация модульных справочников навыка и проверка паритета с CLI

- **WHEN** `vrn setup` или `vrn doctor` сверяют установленный навык `vernier` и его справочники `references/*.md`
- **THEN** актуальные справочники синхронизируются из `skills/vernier/references/*.md`, устаревшие справочники удаляются без потери локальных правок, а паритет с командами CLI подтверждается
- Test: `internal/agentcli/setup_test.go#TestSetupPrunesStaleReferencesSafely`
- Test: `internal/agentcli/skill_parity_test.go#TestSkillCommandParity`
- Test: `internal/agentcli/skill_parity_test.go#TestSkillOperationalContracts`
- Test: `internal/agentcli/doctor_test.go#TestDoctorChecksModularReferencesDrift`
- Test: `skills/embed_test.go#TestListSkillFilesAndReadFile`

### Requirement: Встроенная справка, подсказки опечаток и эргономика CLI

Операторский `vrn` и агентский `vrn agent` SHALL поддерживать справку `-h`/`--help` с кодом возврата `0`, подсказывать опечатки подкоманд (расстояние Левенштейна `<= 2`, без раскрытия скрытого `hook`), а также предоставлять `vrn status` (human и `--json`), расширенные цели `vrn open`, `vrn version [--json]`, `vrn completion bash|zsh|fish`, переменную `VRN_PORT` и флаг `--pretty`.

#### Scenario: Справка -h/--help, опечатки и граница команды close

- **WHEN** пользователь вызывает `-h`/`--help` на подкомандах, вводит опечатку имени подкоманды или пытается вызвать `vrn agent close`
- **THEN** справка завершается кодом `0`, опечатка предлагает ближайшее публичное имя без скрытого `hook`, а `vrn agent close` отклоняется с указанием на операторский `vrn close`
- Test: `internal/agentcli/cli_ergonomics_test.go#TestAgentPassthroughHelpExitsZero`
- Test: `internal/agentcli/cli_ergonomics_test.go#TestAgentTypoSuggestionAndCloseBoundary`
- Test: `cmd/vrn/main_test.go#TestCtxPassthroughHelpTypoAndCloseBoundary`

#### Scenario: Статус, навигация, версия, автодополнение, VRN_PORT и --pretty

- **WHEN** оператор вызывает `vrn status`, `vrn open`, `vrn version`, `vrn completion` или агентский CLI запускается с `VRN_PORT` и `--pretty`
- **THEN** `status` форматирует состояние без `<nil>` с режимом слияния, `open`/`version`/`completion` возвращают корректный вывод, `VRN_PORT` задаёт порт по умолчанию с приоритетом `--port`, а `--pretty` форматирует JSON с отступами
- Test: `internal/agentcli/operator_test.go#TestRunOperatorStatusHumanAndJSON`
- Test: `cmd/vrn/main_test.go#TestCtxErgonomicsOpenVersionCompletionAndEnvPort`
- Test: `internal/agentcli/cli_ergonomics_test.go#TestAgentPrettyJSONAndEnvPort`

### Requirement: Сводка и постраничное чтение входящих

Команда `inbox` SHALL поддерживать компактную сводку в пределах бюджета (`<= 8 KiB`) и постраничное чтение закреплённого снимка с проверкой области и курсора, сохраняя новые события непрочитанными между перезапусками до явного `ack`.

#### Scenario: Эквивалентность страниц, сохранность новых событий и проверка токена страницы

- **WHEN** агент читает сводку и страницы `inbox`, в процессе приходят новые события или передаётся токен чужого снимка/проекта
- **THEN** объединённые страницы совпадают с полной выдачей, события после закрепления снимка остаются непрочитанными после перезапуска, а несовпадающий токен отклоняется с безопасным восстановлением
- Test: `internal/agentcli/inbox_pages_test.go#TestInboxSummaryAndPagesMatchFullDelivery`
- Test: `internal/agentcli/inbox_pages_test.go#TestInboxPagesKeepArrivalsUnreadAcrossRestart`
- Test: `internal/agentcli/inbox_pages_test.go#TestInboxPageTokenScopeAndRecovery`
- Test: `internal/agentcli/inbox_pages_test.go#TestInboxPageFlags`

### Requirement: Приоритет решений, бюджет материалов и планирование ожидающих результатов

Команда `vrn agent context` SHALL ставить решения, блокировки A1/A3 и `next` выше ограниченного по бюджету списка материалов (`omitted`), изолировать материалы по `--part`, не приравнивать декларативную ссылку `- Test:` к выполненному `evidence` и сохранять чтение из Git при недоступности индекса поиска. Планировщик SHALL различать принятую и неутверждённую базу родителя и блокировать старт при неподтверждённом состоянии Git.

#### Scenario: Этапный подбор материалов, бюджет, граница доказательств и отказ индекса

- **WHEN** агент вызывает `context` на этапах планирования, реализации части `--part` или при недоступном поисковом индексе
- **THEN** решения и блокировки не вытесняются материалами, контекст части изолирован, декларативная ссылка на тест не считается пройденным доказательством, а Git-материалы доступны при отказе поиска
- Test: `cmd/vrn-agent/context_materials_test.go#TestContextMaterialsThreeStages`
- Test: `cmd/vrn-agent/context_materials_test.go#TestContextMaterialsDecisionsAndBlockersPriority`
- Test: `cmd/vrn-agent/context_materials_test.go#TestContextMaterialsPartIsolation`
- Test: `cmd/vrn-agent/context_materials_test.go#TestContextMaterialsTestReferenceNotPassed`
- Test: `cmd/vrn-agent/context_materials_test.go#TestContextMaterialsGitSurvivesUnavailableSearchIndex`
- Test: `internal/openspec/materials_test.go#TestSelectMaterialsBudgetBalancing`

#### Scenario: Зависимость от ожидающего родителя и fail-safe при неподтверждённом Git

- **WHEN** дочерняя часть зависит от ожидающего результата или состояние Git не удалось подтвердить
- **THEN** планировщик учитывает статус родительского результата и не разрешает небезопасный старт при недоступном Git
- Test: `internal/agentcli/schedule_pending_test.go#TestSchedulePendingBase`
- Test: `internal/agentcli/schedule_pending_test.go#TestSchedulePendingUnverified`
- Test: `internal/gitcheck/pending_test.go#TestPendingUnavailable`

### Requirement: Серверная авторизация акторов и проекции чтения

Desk SHALL определять актора на стороне сервера (`ResolvePrincipal`) fail-closed, отклонять операторские команды, слияние, зоны и снимок синхронизации для `agent`/`connector`/`unknown` (`HTTP 403`), исключать `private`-письма и редактировать тело публичных `untrusted`-писем (`body_redacted: true`) в проекции `/api/state` для агента, разделять потоки SSE и запрещать чтение приватных blobs без оракула существования.

#### Scenario: Fail-closed авторизация, проекция /api/state, SSE и защита blobs

- **WHEN** клиент обращается с поддельным заголовком актора или от имени `agent` запрашивает операторские маршруты, `/api/state`, SSE или приватный `/api/blobs/{sha256}`
- **THEN** сервер отклоняет привилегированные операции с `HTTP 403`, скрывает `private`-письма и редактирует `untrusted`-тела в агентском снимке, изолирует SSE-поток агента и не раскрывает наличие приватных blobs
- Test: `internal/desk/orchestration/intake/provenance_claims_test.go#TestADR0013FailClosedAuthProjectionsBlobsAndSSE`
- Test: `internal/desk/orchestration/intake/actor_test.go#TestAgentActorForbiddenOnHumanDecisionsAndMerge`
- Test: `internal/desk/orchestration/intake/actor_test.go#TestAgentActorForbiddenOnZonesAndSyncSnapshot`
- Test: `internal/desk/orchestration/intake/zones_test.go#TestAgentZonesBlobBypassClosedAndNoOracle`

### Requirement: Восстановление схемы PostgreSQL с индексом pg_trgm

Операторское резервное копирование и восстановление `vrn backup` SHALL восстанавливать расширение `pg_trgm` до создания зависящих от него триграммных индексов, корректно загружать дампы без триграмм и откатывать восстановление при ошибке без повреждения рабочей базы.

#### Scenario: Порядок восстановления pg_trgm, дамп без триграмм и откат

- **WHEN** выполняется цикл резервного копирования и восстановления локального PostgreSQL 17 с `pg_trgm`, восстановление старого дампа без триграмм либо ошибка в процессе восстановления
- **THEN** `pg_trgm` создаётся до триграммных индексов, дамп без триграмм восстанавливается чисто, а сбой откатывает изменения
- Test: `internal/desk/backup_test.go#TestBackupLifecycleOnLocalPG17`
- Test: `internal/desk/backup_test.go#TestRestoreWithoutTrigrams`
- Test: `internal/desk/backup_test.go#TestRestoreRollback`

### Requirement: Выборочная публикация результата локального аудита

CLI SHALL создавать и проверять локальный JSON-черновик без Desk. Публикация требует явного выбора уникального идентификатора, текущего HEAD и ревизии Desk.

#### Scenario: Выборочная публикация результата локального аудита

- **WHEN** в черновике несколько находок и пользователь выбирает одну для публикации
- **THEN** в Desk поступает одно предложение с доказательствами выбранной находки, остальные записи остаются локальными
- Test: `internal/agentcli/discovery_test.go#TestDiscoveryDraft`

### Requirement: Событийный Event Coalescer с приоритетами P0..P3 и бюджетом вмешательств

Компонент `coordinator` SHALL принимать поток событий Desk через Event Coalescer, схлопывать повторяющиеся события в пределах настраиваемого окна `coalesce_window_ms` (по умолчанию `3000ms`, верхний предел `15000ms`), выполнять немедленный сброс (`0ms`) для приоритета `P0` (`operator_message`, `taint`, `breaker_tripped`) и подавлять запуск хода Chief Coordinator при неизменном `state_digest` и отсутствии `operator_message`.

#### Scenario: Схлопывание шторма событий P2/P3 и немедленный приоритет P0

- **WHEN** за 1500ms поступает серия из 10 событий `mail`/`git` по одной задаче, а затем приходит событие приоритета `P0` (`taint` или `operator_message`)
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

### Requirement: Bounded IFC-Filtered pending_decisions and control_level in CoordinatorTurnPacket

Components `coordinator` and `desk` SHALL include bounded `pending_decisions` and `safety.control_level` inside `CoordinatorTurnPacket` within the `<= 16 KiB` packet budget, and MUST structurally exclude all `confidentiality == "private"` records and raw `integrity == "untrusted"` bodies before serialization.

#### Scenario: CoordinatorTurnPacket exposes eligible pending_decisions and current control_level
- **WHEN** Desk builds a `CoordinatorTurnPacket` while open `A1`, `A2`, `A3`, or `A4` decision items exist on a public trusted task
- **THEN** `CoordinatorTurnPacket.safety.control_level` contains the canonical control level (`a0`, `a1`, `a2`, `a3`, or `a4`), `pending_decisions` marks `A3` items non-delegable on `a0`–`a2` and delegable on `a3`/`a4` while keeping `A0` checks mandatory, and serialized packet size does not exceed `16384` bytes
- Test: `internal/coordinator/chief_gate_test.go#TestChiefTurnPacketPendingDecisionsIFCAndBudget`
- Test: `internal/desk/orchestration/coordination/coordinator_chief_gate_test.go#TestChiefPendingControlLevels`

#### Scenario: Private records and raw untrusted bodies are excluded from pending_decisions
- **WHEN** open items include a `confidentiality == "private"` letter or a quarantined `integrity == "untrusted"` external email body
- **THEN** `pending_decisions` omits the private record and omits any raw untrusted body text, preserving 2D IFC isolation
- Test: `internal/coordinator/chief_gate_test.go#TestChiefTurnPacketPendingDecisionsIFCAndBudget`

### Requirement: Immediate Desk SSE Notification to Workers on Delegated Decision or Operator Override

Component `desk` SHALL publish an immediate SSE event whenever Chief Coordinator executes a delegated `A1`/`A2` decision or an Operator overrides a delegated decision via `POST /api/coordinator/autonomy/override` so active `watch` and `wait` worker subscriptions wake without polling.

#### Scenario: Watching worker wakes immediately after Coordinator answer or Operator override
- **WHEN** a worker is blocked on `vrn agent wait` or `vrn agent watch` for an `A1` question and Chief Coordinator answers it or the Operator later overrides that answer via `POST /api/coordinator/autonomy/override`
- **THEN** Desk publishes a new revision SSE event immediately and the subscribed worker receives the updated decision state on its open stream
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`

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

### Requirement: Двойная доказательная база (harness_event и blameless vrn agent friction) со скрытой сверкой и защитой Intervention Budget

Компоненты `desk` и `agent` SHALL вести append-only журнал объективных событий `harness_event` (миграция 022, запись только сервером/хуками) и принимать добровольные blameless-отчёты `vrn agent friction` в таблицу `harness_friction` (миграция 023). Сервер MUST выполнять внутреннюю сверку отчёта со статусом `corroborated`, `uncorroborated` или `contradicted`, **никогда не возвращать статус сверки актору `agent`**, исключать холостые/отклонённые запуски из знаменателя `Intervention Budget` (`10–18%`) и выпускать предложения улучшений только через карточку `harness_improvement` → A1-предложение оператора.

#### Scenario: Скрытие статуса corroboration_status от агента при подаче vrn agent friction

- **WHEN** агент отправляет `vrn agent friction` о ложной блокировке, а сервер при сверке с `harness_event` выставляет статус `contradicted` или `corroborated`
- **THEN** HTTP-ответ агенту содержит только `{id, recorded: true}` без `corroboration_status`, `corroborated_event_ids` и веса отчёта, а полный статус виден только оператору
- Test: `internal/desk/orchestration/coordination/friction_test.go#TestFrictionCorroborationHiddenFromAgentAndVisibleToOperator`
- Test: `internal/agentcli/friction_cmd_test.go#TestFrictionCLISubmitAndList`

#### Scenario: Защита знаменателя Intervention Budget и A1-граница для harness_improvement

- **WHEN** в проекте зафиксированы 10 холостых/отклонённых запусков и 2 содержательных завершённых цикла с 1 вмешательством оператора, а Шеф формирует карточку `harness_improvement`
- **THEN** знаменатель `Intervention Budget` равен 2 (а не 12), а карточка `harness_improvement` при одобрении оператором создаёт только A1-предложение и не может напрямую изменять `skills/` или хуки
- Test: `internal/desk/orchestration/coordination/friction_test.go#TestFrictionCoalescerPriorityAndBudgetAntiInflation`
- Test: `internal/desk/orchestration/coordination/friction_test.go#TestFrictionChiefPacketAndHarnessImprovementCardCreatesL1Proposal`

### Requirement: Низкокардинальный Prometheus GET /metrics, когортная аналитика PG17 и OTel GenAI JSONL

Компонент `desk` SHALL экспортировать метрики на `GET /metrics` со строгим allowlist низкокардинальных лейблов (`runner_profile` до 16 значений + `other`, `status`, `token_type`, `kind`, `code` до 16 значений + `other`, `phase`) и gauge `vernier_skill_info` с укороченным 12-символьным `skill_sha`, запрещая высококардинальные лейблы (`task_id`, `run_id`, `worktree`, `path`, `branch`, `holder`, `prompt`), а также предоставлять когортную аналитику по `(skill_sha, profile_id)` в PostgreSQL 17 через `sqlc` и локальный экспорт `OTel GenAI JSONL`.

#### Scenario: Отклонение высококардинальных лейблов в GET /metrics

- **WHEN** запрашивается `GET /metrics` после серии событий `harness_event` и запусков разных задач
- **THEN** вывод Prometheus содержит исключительно разрешённые низкокардинальные лейблы (`runner_profile`, `status`, `token_type`, `kind`, `code`, `phase`) и `vernier_skill_info{skill_sha="..."}` без `task_id`, `run_id` и `prompt`, а детальные срезы доступны через SQL-когорты PG17 и `OTel GenAI JSONL`
- Test: `internal/desk/observability/prometheus_test.go#TestPrometheusLabelsAndUnavailableNumbers`
- Test: `internal/desk/orchestration/coordination/metrics_optimization_test.go#TestOTelGenAIJSONLExportAndCLIMetrics`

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

# agent-inbox Specification

## Purpose

Агент продолжает работу через vrn-agent после перезапуска, видит ответы разработчика и открывает конкретное решение как в локальном режиме `local` (100% обратная совместимость), так и в удалённом режиме `remote` (`--server`, `vrn login`, `vrn mcp` и Policy Lease согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)). Исторические материалы: [сводка](../../../docs/specs/agent.md), [полный цикл через CLI](../../../docs/specs/agent-inbox.md).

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

### Requirement: Смена порта Desk (local) и удалённый транспорт CLI (remote) во время ожидания

В режиме `local` при автоматическом выборе порта `watch` SHALL восстановить подписку на события того же проекта после перезапуска Desk с барьером `X-VRN-Repo-Hash`, а явно заданный порт SHALL оставаться фиксированным. В режиме `remote` CLI SHALL подключаться по `--server`/`VRN_SERVER_URL` с `http.ProxyFromEnvironment`, `Authorization: Bearer` (`vrn login`), логической проверкой `X-VRN-Project-ID` вместо абсолютного пути диска, ретраями с backoff+jitter на `429`/`502`/`503`/`504` и явной ошибкой аутентификации при `401`/`403` в SSE согласно [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md).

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

### Requirement: Фазовая политика EvaluatePreToolPolicy, привязка /api/hook/binding (local), signed Policy Lease (remote) и липкий IFC taint (HTTP 403)

Хук `vrn hook pre_tool` SHALL применять фазовую политику `EvaluatePreToolPolicy`, защищать `operator.token`/`connector.token` и периметр harness, а сервер SHALL отклонять побочные эффекты tainted-запуска ошибкой `ErrTaintBlocked` (HTTP 403) и сохранять taint липко через `stop`, `start` и `handoff` до явного подтверждения человеком. В режиме `local` привязка запуска и статус taint запрашиваются через локальный read-only маршрут `GET /api/hook/binding` (fail-closed в worktree при недоступности сервера); в режиме `remote` клиент локально проверяет containment/symlink и опирается на короткоживущий (30–60s) подписанный Ed25519/HMAC **Policy Lease** с мгновенной инвалидацией по SSE и fail-closed блокировкой при истечении или отзыве согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md).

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

### Requirement: Операторский режим vrn pair с автоматической эскалацией A2/A3

Операторский CLI `vrn pair start|finish|abort` (`/api/pair/*`) SHALL быть доступен строго оператору (HTTP `403` для `X-VRN-Actor: agent`), открывать изолированный worktree-запуск с `session_mode="pair"` и автоматически эскалировать `finish` в A2/A3 Почту при изменении защищённых контрактов (`openspec/*`, `docs/adr/*`), высоком риске (`> 400` строк или `RiskHigh`), провале `test-guard`/проверок/`reflexion` или ручном `--escalate`, разрешая `--auto-merge` только для чистого fast-forward.

#### Scenario: Операторская граница vrn pair, auto-merge и автоматическая эскалация A2/A3

- **WHEN** агент обращается к `/api/pair/*`, либо оператор выполняет `vrn pair start|finish|abort` для низкорисковой правки и для правки с нарушением scope, taint, защищённых контрактов, высокого риска или проваленного `test-guard`
- **THEN** агентские запросы отклоняются с HTTP `403`, чистая низкорисковая парная правка принимается и поддерживает `--auto-merge` fast-forward, а выход за scope, taint, правка `openspec/*`/`docs/adr/*`, высокий риск или провал проверок блокируют быстрое принятие или эскалируют результат в Почту
- Test: `internal/desk/transaction/pair_test.go#TestPairOperatorOnlyBoundaryAndAutoMerge`
- Test: `internal/desk/transaction/pair_test.go#TestPairFinishEscalationTaintScopeAndAbort`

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

### Requirement: Серверная авторизация акторов, RBAC и проекции чтения (local и remote)

Desk SHALL определять актора на стороне сервера (`ResolvePrincipal`) fail-closed, отклонять операторские команды, слияние, зоны и снимок синхронизации для `agent`/`connector`/`unknown` (`HTTP 403`), исключать `private`-письма и редактировать тело публичных `untrusted`-писем (`body_redacted: true`) в проекции `/api/state` для агента, разделять потоки SSE и запрещать чтение приватных blobs без оракула существования. В режиме `local` сохраняется 100% обратная совместимость с локальными файлами `operator.token`/`connector.token` и loopback `X-VRN-Actor: agent`; в режиме `remote` (`--mode=remote`) автовыдача cookie на `GET /`, бестокеновый `X-VRN-Actor: agent` и открытый `/mcp` MUST быть запрещены, все не-браузерные вызовы (CLI, агенты, коннекторы, `/p/{project_id}/mcp` и `vrn mcp`) требуют `Authorization: Bearer` (`vrn_pat_`/`vrn_agt_`/`vrn_con_`), права проверяются по `actor`/`project_member` (`admin`/`maintainer`/`member`/`viewer`), а граница `private` соответствует `project-human-only` (`admin` и `maintainer`) согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md).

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

### Requirement: Принцип A0-as-Oracle и легитимный blameless Escape Hatch spec_test_conflict (ADR-0033)

Команды `vrn agent ask -reason spec_test_conflict` и `vrn agent friction -category spec_test_conflict` SHALL предоставлять агенту структурированный blameless-канал эскалации противоречий между OpenSpec, существующим тестом и требованием задачи без подгонки тестов, сохраняя детерминированный слой A0 конечным арбитром согласно [ADR-0033](../../../docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md).

#### Scenario: Эскалация конфликта спецификации и теста через vrn agent ask -reason spec_test_conflict

- **WHEN** агент вызывает `vrn agent ask -reason spec_test_conflict` либо передаёт неизвестное значение флага `-reason`
- **THEN** CLI идемпотентно размечает тело вопроса структурированным маркером `[spec_test_conflict]` поверх существующего контракта `/api/action`, а невалидное значение `-reason` отклоняет до обращения к серверу
- Test: `internal/agentcli/cmd_ask_test.go#TestAskReasonSpecTestConflict`

#### Scenario: Безоценочная фиксация конфликта через vrn agent friction -category spec_test_conflict

- **WHEN** агент отправляет отчёт через `vrn agent friction -category spec_test_conflict`
- **THEN** CLI принимает blameless-категорию `spec_test_conflict` и формирует валидный payload трения без штрафа для исполнителя
- Test: `internal/agentcli/cmd_ask_test.go#TestFrictionSpecTestConflictCategory`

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

Компонент `desk` SHALL экспортировать метрики на `GET /metrics` (в режиме `remote` — строго на внутреннем admin-порту или за аутентификацией `admin` согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)) со строгим allowlist низкокардинальных лейблов (`runner_profile` до 16 значений + `other`, `status`, `token_type`, `kind`, `code` до 16 значений + `other`, `phase`) и gauge `vernier_skill_info` с укороченным 12-символьным `skill_sha`, запрещая высококардинальные лейблы (`task_id`, `run_id`, `worktree`, `path`, `branch`, `holder`, `prompt`) и любые метрики слежки за людьми ([ADR-0048](../../../docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)), а также предоставлять когортную аналитику по `(skill_sha, profile_id)` в PostgreSQL 17 через `sqlc` и локальный экспорт `OTel GenAI JSONL`.

#### Scenario: Отклонение высококардинальных лейблов в GET /metrics

- **WHEN** запрашивается `GET /metrics` после серии событий `harness_event` и запусков разных задач
- **THEN** вывод Prometheus содержит исключительно разрешённые низкокардинальные лейблы (`runner_profile`, `status`, `token_type`, `kind`, `code`, `phase`) и `vernier_skill_info{skill_sha="..."}` без `task_id`, `run_id` и `prompt`, а детальные срезы доступны через SQL-когорты PG17 и `OTel GenAI JSONL`
- Test: `internal/desk/observability/prometheus_test.go#TestPrometheusLabelsAndUnavailableNumbers`
- Test: `internal/desk/orchestration/coordination/metrics_optimization_test.go#TestOTelGenAIJSONLExportAndCLIMetrics`

### Requirement: Cache-aware стабильный префикс контекста и PromptPrefixCacheMeta (ADR-0039)

Компонент `agent` (`internal/agentcli/contextpack/prefix_cache.go`, `internal/agentcli/contextpack/context.go`) SHALL детерминированно упорядочивать материалы контекста в канонической последовательности 6 секций (`architecture`, `adrs`, `specs`, `code_outline`, `task_state`, `dynamic_tail`) так, чтобы каждый стабильный артефакт строго предшествовал любому динамическому элементу, и SHALL вычислять метаданные `PromptPrefixCacheMeta` (`stable_prefix_sha`, `stable_items_count`, `dynamic_items_count`, `stable_bytes`, `dynamic_bytes`, `stable_prefix_ratio`, `section_order`), инвариантные к изменениям динамического хвоста и волатильных метаданных (`rev`, `updated_at`, `freshness`, `diff_comments`, `drift`, `letters`, `git`), согласно [ADR-0039](../../../docs/adr/ADR-0039-cache-aware-context-prefix.md).

#### Scenario: Детерминированный порядок стабильного префикса строго перед динамическим хвостом

- **WHEN** `PartitionAndOrderMaterials` получает смешанный набор стабильных артефактов (`architecture`, `adr`, `spec`, `symbol`, `criterion`) и динамических элементов (`diff`, `drift`, `comment`, `mail`, `recent`, `change`) в произвольной перестановке
- **THEN** результат не зависит от входного порядка, все стабильные артефакты упорядочены по каноническим рангам секций `0..4`, и ни один динамический элемент не появляется раньше стабильного
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestPartitionAndOrderMaterialsStrictPrefixBeforeDynamic`

#### Scenario: Инвариантность stable_prefix_sha к динамическому хвосту и реакция на изменение ADR или OpenSpec

- **WHEN** между ходами `RunTaskContext` или `ComputePromptPrefixMeta` изменяются только `rev`, `updated_at`, `freshness`, `diff_comments`, `drift`, `letters` и `git`, либо изменяется содержимое стабильного ADR или OpenSpec, либо проверяются граничные случаи пустого, полностью стабильного и полностью динамического пакета
- **THEN** 64-символьный `stable_prefix_sha` остаётся идентичным при изменении только динамического хвоста, меняется при правке ADR или спецификации, `stable_prefix_ratio` совпадает с `stable_bytes / (stable_bytes + dynamic_bytes)`, а `nil` `PromptCache` опускается в JSON
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestComputePromptPrefixMetaInvariantToDynamicTailAndVolatileFields`
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestComputePromptPrefixMetaChangesWhenStableADRorSpecChanges`
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestComputePromptPrefixMetaCountsBytesAndRatioEdgeCases`
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestContextPacketPromptCacheOmitEmptyAndRunTaskContextIntegration`

## Invariants

### Invariant: INV-001 Идемпотентность и монотонный порядок курсора watch/ack
- Property: Подтверждение курсора `ack` привязано к конкретному проекту и потребителю, отклоняет чужой курсор, не теряет события при обрыве связи и не дублирует уже подтверждённые пакеты после перезапуска.
- Test: `cmd/vrn-agent/inbox_test.go#TestInboxDelivery`
- Test: `cmd/vrn-agent/inbox_test.go#TestWatchAfterDisconnect`

### Invariant: INV-002 Fail-closed проверка check-write и стабильный префикс-кэш contextpack
- Property: `check-write` никогда не разрешает операцию без явного подтверждения сервера для текущего запуска, части и ревизии, а `contextpack` детерминированно размещает стабильные артефакты строго перед динамическим хвостом с `stable_prefix_sha`, инвариантным к волатильным полям.
- Test: `cmd/vrn-agent/check_write_test.go#TestCheckWrite`
- Test: `internal/agentcli/contextpack/prefix_cache_test.go#TestComputePromptPrefixMetaInvariantToDynamicTailAndVolatileFields`

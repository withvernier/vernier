# work-review Specification

## Purpose

В задаче разработчик утверждает план и проверяет каждый результат по требованиям его версии. Исторические материалы: [письмо и спецификация](../../../docs/specs/task-reader.md), [пример Excel](../../../docs/specs/guide.md), [уточнения](../../../docs/specs/inbox.md).

## Requirements

### Requirement: Двухфазные идемпотентные команды в Desk

Desk SHALL резервировать переданный command_id до изменения данных и связывать его с автором, операцией и хешем параметров. Получение статуса по идентификатору не запускает действие заново.

#### Scenario: Повторная доставка той же команды не создаёт дубль

- **WHEN** клиент повторяет успешно выполненную команду с тем же идентификатором, автором, операцией и содержимым
- **THEN** Desk возвращает сохранённый результат без повторного изменения проекта
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`

#### Scenario: Подмена параметров при том же command_id отклоняется

- **WHEN** клиент повторно использует идентификатор с другими параметрами
- **THEN** Desk возвращает HTTP 409 и сохраняет исходную запись
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`

#### Scenario: Проверка статуса незавершённой команды

- **WHEN** исход команды неизвестен и клиент запрашивает GET /api/commands/{id}
- **THEN** Desk возвращает состояние сохранённой команды. Повторное выполнение команды в состоянии uncertain отклоняется
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`

### Requirement: Ревизия при параллельной работе

При проверке ревизии для `start` и `submit` Desk SHALL отличать замену плана от запуска и сдачи независимых частей. Работа над другой частью того же плана или над отдельной задачей сама по себе не делает ревизию устаревшей.

#### Scenario: Две независимые части одного плана

- **WHEN** исполнители запускают R1 и R2 с разными путями по одной ревизии, затем читают новую общую ревизию и по ней сдают оба результата
- **THEN** Desk регистрирует оба запуска и принимает оба результата на проверку
- Test: `internal/desk/transaction/rev_floor_test.go#TestSiblingPartStartAndSubmitCAS`

#### Scenario: Параллельные задачи

- **WHEN** два исполнителя используют общую ревизию для запуска независимых задач и следующую общую ревизию для сдачи
- **THEN** запуск и сдача по первой задаче не вызывают конфликта ревизий у второй
- Test: `internal/desk/transaction/rev_floor_test.go#TestRevFloorUnrelatedTaskAndPlanMutationGuard`

#### Scenario: План заменили до запуска

- **WHEN** исполнитель запускает часть по ревизии прежнего плана после подачи новой версии плана из одной части
- **THEN** Desk возвращает HTTP 409 как во время рассмотрения нового плана, так и после его утверждения
- Test: `internal/desk/transaction/rev_floor_test.go#TestRevFloorUnrelatedTaskAndPlanMutationGuard`

### Requirement: Задачи и группы

Почта SHALL различать рабочую задачу с собственным планом и группу без самостоятельного результата. Состояние группы в интерфейсе зависит от завершения дочерней работы.

#### Scenario: Задача в группе

- **WHEN** пользователь создаёт рабочую задачу внутри группы из входящего предложения
- **THEN** задача сохраняет ссылку на группу и ожидает собственного плана
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Завершение группы

- **WHEN** завершились дочерние задачи группы
- **THEN** Почта показывает завершение группы и сохраняет ссылку на исходное предложение
- Test: `web/test/stream-contracts.test.ts#groups parent and child tasks and computes child completion progress accurately`

### Requirement: Уточнение A1

Desk SHALL принимать один ответ из предложенных вариантов для актуального вопроса. Вопрос связан с редакцией плана на момент создания, в том числе с отсутствием плана.

#### Scenario: Выбор до согласования

- **WHEN** разработчик выбирает Excel в вопросе о формате до предъявления плана
- **THEN** выбор сохранён, повторный ответ отклонён, задача по-прежнему ждёт плана
- Test: `internal/desk/orchestration/delivery/features_test.go#TestQuestionRevision`

#### Scenario: Прежний вопрос после замены плана

- **WHEN** у задачи появилась следующая версия плана, а пользователь отвечает на незакрытый вопрос прошлой версии
- **THEN** Desk отклоняет ответ, сохраняет старый вопрос в истории и помечает его устаревшим
- Test: `internal/desk/orchestration/delivery/features_test.go#TestQuestionRevision`

### Requirement: Первый чекпоинт A2

Desk SHALL зафиксировать критерии, переданный текст спецификации и приложенные PDF на момент предъявления плана. Решение относится к конкретному запросу и версии. Подача результата требует действующего утверждённого плана.

#### Scenario: Изменение PDF после предъявления

- **WHEN** на диске изменился приложенный документ и создана новая версия плана
- **THEN** каждый запрос возвращает собственные байты приложения
- Test: `internal/desk/http_test.go#TestWorkingProject`

#### Scenario: Отсутствие текста

- **WHEN** в старом плане сохранены только критерии
- **THEN** Почта показывает отсутствие текста и доступные критерии без подстановки другой спецификации
- Test: `web/test/stream-contracts.test.ts#parses criterion-only JSON plan rows without inventing prose and keeps fallback clean`

#### Scenario: Преждевременная подача

- **WHEN** исполнитель предъявляет результат до решения по первому плану
- **THEN** Desk отклоняет подачу и оставляет план на рассмотрении
- Test: `internal/desk/http_test.go#TestDeskPostgres`

### Requirement: Выборочный пересмотр и приёмка A2

Desk SHALL сохранять приёмку независимой части, если её критерий, версия источника и пути прежние и изменение материалов её не затрагивает. При изменении текста спецификации или набора PDF без явного списка затронутых частей Desk SHALL пересмотреть все части.

#### Scenario: Новая точность итогов Excel

- **WHEN** в новой версии плана изменён источник только для итоговой суммы R2, а требования к листам за месяцы R1 прежние
- **THEN** после утверждения плана R2 требует повторной проверки, у R1 сохранён исходный номер приёмки
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Неизвестная область изменения

- **WHEN** в утверждённой версии поменялся текст спецификации без указания затронутых частей
- **THEN** обе ранее принятые части получают состояние stale
- Test: `internal/desk/transaction/impact_test.go#TestPlanMaterialImpact`

#### Scenario: Чтение независимого результата прошлой версии

- **WHEN** задача уже показывает новую редакцию, а пользователь открывает ранее принятый результат
- **THEN** Почта открывает исходный снимок плана и критерий этой подачи
- Test: `web/test/stream-contracts.test.ts#keeps live review evidence pinned to its own task without leaking to sibling tasks`

#### Scenario: Разные решения в одном письме

- **WHEN** разработчик принимает R1 и возвращает R2 с причиной
- **THEN** Desk сохраняет оба решения отдельно в одной транзакции, причина относится к R2
- Test: `internal/desk/orchestration/integration/decisions_test.go#TestDecideParts`

#### Scenario: Некорректный набор решений

- **WHEN** в наборе есть устаревшая подача, повтор запроса, другая задача или возврат без причины
- **THEN** весь набор отклоняется без частичного изменения результатов
- Test: `internal/desk/orchestration/integration/decisions_test.go#TestDecideParts`

### Requirement: Критическое изменение A3

Desk SHALL отдельно запрашивать решение по указанной части утверждённой версии и проверять полномочия владельца, подтверждение последствий и отпечаток письма. Решение A3 разрешает только указанное изменение.

#### Scenario: Новое требование к формату Excel

- **WHEN** запрошено изменение R2 и агент предъявляет независимую R1
- **THEN** R1 доступна для приёмки, подача R2 блокируется до решения по её запросу
- Test: `internal/desk/transaction/critical_test.go#TestCriticalPartDecisions`

#### Scenario: Подтверждение устаревшей страницы

- **WHEN** клиент присылает другое значение SHA-256 письма или не подтверждает последствия
- **THEN** Desk отклоняет решение A3 и не снимает ограничение
- Test: `internal/desk/transaction/critical_test.go#TestCriticalPartDecisions`

#### Scenario: Чужая роль

- **WHEN** локальная роль не совпадает с владельцем или назначенным рецензентом
- **THEN** Desk отклоняет попытку решения A3
- Test: `internal/desk/transaction/critical_test.go#TestCriticalLocalAuthority`

### Requirement: Закрытие и замена задачи

Только оператор SHALL иметь право отменить задачу или пометить её заменённой с сохранением истории.

#### Scenario: Замена дубликата

- **WHEN** оператор указывает основную задачу
- **THEN** закрытая задача ссылается на основную, агент не может принять это решение
- Test: `internal/desk/transaction/close_task_test.go#TestCloseTaskSupersedeAndAgentForbidden`

#### Scenario: Закрытая работа

- **WHEN** запрошена сводка доступной работы
- **THEN** закрытые задачи исключены из планирования
- Test: `internal/agentcli/operator_test.go#TestBriefAndScheduleExcludeClosedTasks`

### Requirement: Риск по фактическому составу результата

Почта SHALL различать предварительную оценку плана, измеренный объём результата и неизвестный объём. Неизвестный объём исключает облегчённую проверку.

#### Scenario: Границы риска
- **WHEN** в одном файле документации меняются 200, 201, 500 или 501 строка
- **THEN** для результата показаны соответственно низкий, средний, средний и высокий риск
- Test: `internal/desk/transaction/result_risk_test.go#TestResultRiskLimits`

#### Scenario: Нет измерения
- **WHEN** diff нельзя измерить полностью
- **THEN** объём помечен как неизвестный, проверка как минимум стандартная, критичные пути требуют строгой проверки
- Test: `internal/desk/transaction/result_risk_test.go#TestResultRiskLimits`

#### Scenario: История
- **WHEN** для части подан новый результат
- **THEN** старое письмо сохраняет свою оценку, план остаётся предварительным
- Test: `web/test/stream-contracts.test.ts#keeps live review evidence pinned to its own task without leaking to sibling tasks`

### Requirement: Показывать измеренный объём кода отдельно от встроенной сборки

Почта SHALL сохранять измеренные строки исходников при наличии встроенной сборки и отдельно обозначать непроверенные файлы.

#### Scenario: Смешанные изменения
- **WHEN** изменены исходник и встроенная сборка
- **THEN** видны добавления и удаления по исходнику и отдельный статус сборки
- Test: `internal/desk/transaction/result_risk_test.go#TestResultRiskMixedBuild`

#### Scenario: Частичное измерение
- **WHEN** есть неизвестный файл или отсутствует база
- **THEN** неизмеренная часть обозначена явно и облегчённая проверка не назначается
- Test: `internal/gitcheck/diff_stats_test.go#TestDiffStatsSeparateBuild`

#### Scenario: Сверка сборки
- **WHEN** собранный файл отличается от встроенного
- **THEN** локальная проверка сообщает путь и завершается с ошибкой
- Test: `internal/openspec/refresh_test.go#TestBrowserAndBackgroundKnowledge`

### Requirement: Калибровка решений по риску и промоушен замечаний в черновик OpenSpec (ADR-0012)

Почта SHALL проецировать серверный `result_risk` и индикатор `Risk & Evidence` в шапке решения, применять конструктивное трение подтверждения при высоком риске или проваленном `test-guard`, а также поддерживать перевод замечания ревьюера в черновик критерия OpenSpec (`draft_link`) без автоматической мутации утверждённого плана и без ложного подтверждения утверждений.

#### Scenario: Проекция result_risk и ограничение при провале test-guard

- **WHEN** подача результата имеет вычисленный сервером `result_risk` или ослабление тестов по `test-guard`
- **THEN** клиент отображает измеренный риск и метки A2/Evidence по ключу `risks['task:id']`, а ослабление тестов требует явного решения A3 и конструктивного подтверждения
- Test: `internal/desk/transaction/result_risk_test.go#TestStateMeasuredResultRisk`
- Test: `internal/desk/orchestration/integration/testguard_test.go#TestSubmitTestWeakeningGuardAndL3Waiver`
- Test: `web/test/use-desk-data.test.ts#maps live provenance, quarantined, obsolete, superseded_by, result_risk, risks['task:id'], and ADR-0002 L2 labels`

#### Scenario: Промоушен замечания в черновик критерия OpenSpec без ложной верификации

- **WHEN** разработчик переводит замечание или утверждение в черновик критерия плана/OpenSpec (`draft_link`)
- **THEN** создаётся трассируемая ссылка на черновик без изменения утверждённого плана и без перевода `unverified`-утверждения в статус `verified`, а повторный вызов с тем же `command_id` идемпотентен
- Test: `internal/desk/orchestration/search/claims_test.go#TestClaimsCriterionDraftDoesNotVerifyUnverifiedClaim`
- Test: `internal/desk/orchestration/intake/provenance_claims_test.go#TestADR0013ClaimsPerSubjectStateInputDigestSupersedesAndIdempotentDraft`

### Requirement: Предварительная сверка плана с рабочим коммитом

Библиотека `gitcheck`, CLI `vrn agent` и сервер Desk (`GET /api/plan-check/{id}`) SHALL предварительно сверять подготовленный рабочий коммит с утверждаемым планом, разделяя покрытие путей записи (`-path`) и побайтовое совпадение закреплённых документов ADR/C4, корректно обрабатывать план без коммита и сбрасывать результат при смене версии плана или SHA.

#### Scenario: Разделение покрытия путей, закреплённых документов и смены версии при сверке плана

- **WHEN** коммит сравнивается с планом через `gitcheck`, CLI или `GET /api/plan-check/{id}`, включая случай отсутствия коммита и случай расхождения версии/SHA
- **THEN** отчёт раздельно показывает покрытие разрешённых путей и побайтовые отличия закреплённых ADR/C4, а устаревший SHA или новая версия плана исключают ложное подтверждение
- Test: `internal/gitcheck/plan_check_test.go#TestCheckPlanSeparatesScopeAndPinnedDocuments`
- Test: `internal/agentcli/plan_check_test.go#TestReviewPlanCheckCLI`
- Test: `internal/desk/transaction/plan_check_test.go#TestPreparedCommitPlan`

### Requirement: Диагностика команд перед слиянием

Когда агент создаёт план или оператор открывает его для согласования, Desk SHALL проверять настройку A4 для каждого обязательного сценария и указывать часть, точное имя сценария и локальный путь настройки при отсутствии или недоступности разрешённого правила. Диагностика доступна в Desk, `vrn agent plan` и `vrn agent next`.

#### Scenario: Обновляется локальная настройка

- **GIVEN** план содержит два сценария, а локальная настройка содержит только точное имя первого и устаревшее имя второго
- **WHEN** оператор открывает план, добавляет точное имя второго и обновляет данные Desk
- **THEN** сначала видит предупреждение только для второго, затем предупреждение исчезает. При чтении и согласовании плана команды не запускаются. При слиянии оператор отдельно подтверждает действие, и Desk повторно проверяет правила A4 и требуемые доказательства.
- Test: `internal/desk/plan_merge_diagnostics_test.go#TestPlanMergeDiagnosticsRefreshWithoutRunningChecks`
- Test: `internal/agentcli/next_test.go#TestNextShowsLiveMergeCheckWarnings`

#### Scenario: Правило A4 отсутствует при включённой автоприёмке A2

- **WHEN** агент создаёт план, удовлетворяющий правилам автоматической приёмки A2, пока в настройке A4 отсутствует правило для обязательного сценария
- **THEN** агент получает предупреждение, решение A2 определяется прежними правилами, а попытка слияния блокируется, пока не настроено подходящее правило A4
- Test: `internal/desk/plan_merge_diagnostics_test.go#TestPlanMergeDiagnosticsKeepL2AndL4Separate`

### Requirement: Предупреждения по наблюдаемым признакам плана

Компонент `spec-catalog` SHALL проверять владельца нового каталога без вывода о зависимости по совместному редактированию и пропускать явно обозначенные интеграционные тесты при предварительной оценке размера файла.

#### Scenario: Правка независимых компонентов

- **WHEN** план включает два существующих файла из компонентов без объявленного ребра
- **THEN** проверка не выдаёт `missing_c4_manifest` для этой пары
- Test: `internal/openspec/plan_preflight_test.go#TestRunPlanPreflightMissingC4Manifest`

#### Scenario: Новый каталог без владельца

- **WHEN** план добавляет новый каталог кода без владельца C4 и не включает манифест
- **THEN** проверка выдаёт `missing_c4_manifest` для нового каталога
- Test: `internal/openspec/plan_preflight_test.go#TestRunPlanPreflightMissingC4Manifest`

#### Scenario: Размер интеграционного теста

- **WHEN** план включает файлы `orders_integration_test.go`, `orders_test.go` и `orders.go` по 550 строк без новых соседних файлов
- **THEN** проверка выдаёт `erosion_headroom_low` только для `orders_test.go` и `orders.go`, а строгая проверка эрозии сохраняет свои лимиты
- Test: `internal/openspec/plan_preflight_test.go#TestRunPlanPreflightIntegrationSize`

### Requirement: Наблюдаемые условия проверки

Приёмка SHALL отделять результат от наблюдений о запуске. Наличие переменной окружения не подтверждает обращения к сервису и не меняет вердикт.

#### Scenario: Факты запуска отдельно от результата, старые отчёты, защита от подмены и утечки значений

- **WHEN** предъявлено доказательство успешного изолированного прогона с наблюдениями
- **THEN** приёмка проверяет целостность наблюдений и привязку к зарегистрированному исходу запуска, коммиту и дереву
- **AND** наблюдения содержат только разрешённые признаки команды и имена переменных без значений и вывода
- **AND** старые доказательства принимаются по прежним правилам без вывода об условиях запуска
- Test: `internal/desk/transaction/evidence_test.go#TestTreeSHAEvidenceAndCheckOutcomeBinding`
- Test: `internal/eval/observations_test.go#TestObservedEvidenceIntegrity`
- Test: `internal/agentcli/eval_observations_test.go#TestEvalScenarioOmitsRawArguments`

### Requirement: Проверка регрессии по именованному тесту

Evaluator SHALL сравнивать один тест из HEAD на BASE и HEAD в изолированных деревьях с поддержкой Go, Bun и JUnit XML.

#### Scenario: Проверка регрессии по именованному тесту

- **WHEN** один и тот же тест падает из-за нарушения утверждения на BASE и проходит на HEAD
- **THEN** статус confirmed доступен только при чистых деревьях и точном совпадении теста. Два успеха дают both_passed, пропуск или ошибка подготовки не подтверждают исправление
- Test: `internal/eval/regression_runner_test.go#TestRegressionBun`
- Test: `internal/eval/regression_runner_test.go#TestRegressionJUnitProcess`
- Test: `internal/eval/regression_junit_test.go#TestParseJUnitRegressionBun`
- Test: `internal/eval/regression_junit_test.go#TestParseJUnitRegressionJava`
- Test: `internal/eval/regression_junit_test.go#TestParseJUnitRegressionSuiteErrors`

### Requirement: Уровень контроля A0–A4, кумулятивное делегирование A3 и gate_decision (ADR-0029)

Desk и Chief Coordinator SHALL разделять кумулятивную шкалу уровней контроля A0–A4 (`a0`, `a1`, `a2`, `a3`, `a4`; на `a0`–`a2` гейт `A3` остаётся операторским, на `a3` и `a4` оператор явно делегирует `A3`, а детерминированные проверки `A0` и операторская граница `403` для смены уровня всегда обязательны) и шкалу глубины контекста `L0`–`L2` (`--tier`). Делегированные решения `gate_decision` SHALL проходить серверную проверку матрицы рисков и периметра, сохранять видимый след и поддерживать операторские `override`, вето и Undo.

#### Scenario: Кумулятивная матрица Control Level (a0–a4) и валидация gate_decision

- **WHEN** клиент настраивает `control_level` (`a0 | a1 | a2 | a3 | a4`), передаёт `gate_decision` при активном уровне `a1`, `a2`, `a3` или `a4`, либо агент пытается сменить уровень
- **THEN** на `a0`–`a2` критические/периметр-ограничения `A3` блокируют делегирование, на `a3`/`a4` блокеры `A3` снимаются при сохранении обязательных машинных проверок `A0`, а операторский `override` пересматривает делегированное решение
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA2DelegationAndPerimeterBlock`
- Test: `internal/coordinator/chief_gate_test.go#TestGateDecisionCardValidationAndSchema`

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

### Requirement: Two-Scale Disambiguation Between Context Tiers (L0-L2) and Approval Gates (A0-A4)

Components `desk`, `agent`, `coordinator`, and `model` SHALL classify approval authority exclusively with gates `A0`, `A1`, `A2`, `A3`, and `A4`, normalizing legacy `L0..L4` gate inputs to `A0..A4` at API and CLI boundaries while reserving `L0..L2` exclusively for `--tier l0|l1|l2` context disclosure.

#### Scenario: Legacy stage inputs normalize to A0-A4 while canonical responses emit A0-A4
- **WHEN** a legacy caller submits stage `L2` or `L4` to gate evaluation or `autonomy_mode` values `strict`, `semi_auto`, or `green_autopilot` to `PUT /api/coordinator/autonomy`
- **THEN** the server normalizes stages `L0..L4` to `A0..A4` and modes `strict`, `semi_auto`, `green_autopilot` to `control_level` values `a0`, `a2`, `a4` respectively, and stores and returns canonical `A*` and `a*` values
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`

#### Scenario: Context disclosure tier flags remain unchanged
- **WHEN** an agent invokes `vrn agent context VRN-561 --tier l0`, `--tier l1`, or `--tier l2`
- **THEN** the CLI and server process `l0`, `l1`, and `l2` strictly as context disclosure tiers without rewriting them into `A0..A2` approval gate identifiers
- Test: `internal/agentcli/context_materials_test.go#TestTaskContextTierFlag`
- Test: `internal/agentcli/context_materials_test.go#TestContextTierL0IsStrictIndexAndMuchSmallerThanL1`

### Requirement: Unified Cumulative Control Level (a0, a1, a2, a3, a4) and Mandatory A0 Baseline

Component `desk` SHALL enforce the operator-only cumulative `control_level` enum `{a0, a1, a2, a3, a4}` (rejecting unknown values with `400 Bad Request` and rejecting all agent or connector mutations with `403 Forbidden`). At `a0`–`a2`, gate `A3` (critical blockers, `risk == high`, protected security perimeter paths, `diff_loc > 350`, active IFC taint, and quarantined untrusted intake) MUST stay Operator-only; at `a3` and `a4`, `A3` blockers are explicitly lifted while deterministic `A0` machine checks (`Evaluator`, `test-guard`, `reflexion`, `erosion`) remain strictly mandatory.

#### Scenario: Agent attempt to change control_level or invalid level is rejected
- **WHEN** an actor with an agent token calls `PUT /api/coordinator/autonomy` with `control_level = "a2"`, or an operator calls `PUT /api/coordinator/autonomy` with an unknown value (outside `a0..a4`)
- **THEN** the agent request fails with `403 Forbidden` and the unknown level fails with `400 Bad Request` without modifying `coordinator_settings`, while operator selection of `a3` or `a4` persists cleanly
- Test: `internal/desk/autonomy_test.go#TestAutonomyMigrationConstraintsAndRBAC`

#### Scenario: A3 conditions block at a0-a2 and lift at a3/a4 while A0 checks stay mandatory
- **WHEN** a candidate decision involves `risk == high`, a protected security perimeter path, `diff_loc > 350`, active IFC taint, a `critical` blocker, or quarantined `untrusted` intake
- **THEN** `EvaluateControlGate` returns `allowed = false` with explicit `A3` blockers when `control_level` is `a0`, `a1`, or `a2`, and allows execution when `control_level` is `a3` or `a4` provided deterministic `A0` checks pass
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`

### Requirement: Always-Persist Server-Verified gate_decision Execution by Chief Coordinator

Component `desk` SHALL persist every schema-valid `gate_decision` Action Card (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) into `coordinator_action_card` before running server-verified `EvaluateControlGate`, and MUST verify all gate conditions from authoritative database, Git, and Evaluator state rather than LLM self-reported `risk_level`.

#### Scenario: Allowed A1 or A2 gate_decision executes as coordinator:chief with linked audit log
- **WHEN** `control_level` is `a1` or higher and Chief Coordinator emits a valid `gate_decision` card (`answer_question` or `approve_submit`) whose server-verified `EvaluateControlGate` check returns `allowed = true`
- **THEN** Desk persists the card, executes the decision with `actor = "coordinator:chief"`, transitions the card to `auto_executed`, and writes an `autonomy_audit_log` entry linked to `card_id` and `followed_recommendation`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA2DelegationAndPerimeterBlock`

#### Scenario: Blocked gate_decision stays pending with explicit blockers despite low LLM risk_level
- **WHEN** Chief Coordinator emits a `gate_decision` card claiming `risk_level = "low"`, while authoritative server state reports failed `A0` checks, deterministic `audit_sample_pct` selection, or (when `control_level < a3`) `diff_loc > 350`, a protected perimeter path, or active taint
- **THEN** Desk persists the card in status `pending` with explicit server-computed `blockers`, does not execute the action, and writes an `escalated` or `audit_sample` record to `autonomy_audit_log`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA2DelegationAndPerimeterBlock`
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`

### Requirement: Fail-Closed Fallback When Chief Coordinator Is Disabled

WHEN `chief_enabled == false`, component `desk` SHALL keep all `A1` clarifications (`ask` / `answer_question`) fail-closed Operator-only while auto-accepting trusted local low-risk `A1` proposals at `control_level >= a1` (and auto-approving attached green draft plans at `control_level >= a2`), and SHALL execute 100% green `A2` and `A4` items via deterministic `EvaluateControlGate` policy under `actor = "system:green_autopilot"` with full `autonomy_audit_log` visibility.

#### Scenario: A1 ask stays Operator-only while trusted local A1 proposals auto-accept when Chief is disabled
- **WHEN** `chief_enabled` is `false`, a worker submits `vrn agent ask` with `-recommend`, or a trusted local low-risk proposal arrives at `control_level == a1` or `a2`
- **THEN** Desk leaves `ask` pending for the Operator, auto-accepts the trusted local `A1` proposal at `a1` (keeping its plan in review) and auto-approves its green draft plan at `a2`, while keeping untrusted or perimeter proposals pending
- Test: `internal/desk/autonomy_test.go#TestAutonomyGateFilterAndSampling`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestControlLevelNormalizersAndGateMatrix`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestProposalAutoAcceptA1AndA2Gates`

#### Scenario: Green A2 submit executes deterministic fallback when Chief is disabled
- **WHEN** `control_level` is `a2`, `chief_enabled` is `false`, and a `submit` passes all `A0` checks with `risk in {low, medium}`, `diff_loc <= 350`, zero taint, zero protected perimeter paths, and `audit_sampled == false`
- **THEN** Desk executes `A2` acceptance with `actor = "system:green_autopilot"` and records the full `gate_snapshot` in `autonomy_audit_log`
- Test: `internal/desk/autonomy_test.go#TestAutonomyStrictAndSemiAutoEndToEnd`

### Requirement: Operator-Only Override of Delegated A1/A2/A4 Decisions and Trust Calibration

Component `desk` SHALL expose Operator-only `POST /api/coordinator/autonomy/override` (`403 Forbidden` for agents and connectors) to reverse delegated `A1`, `A2`, or `A4` decisions (applying operator `answer` on `A1` overrides and marking both the audit entry and linked `gate_decision` card `overridden`), and SHALL compute deterministic `AutonomyCalibrationStats` (`delegated_count`, `override_count`, `override_rate`, `a1_followed_count`, `a1_total_count`, advisory `suggested_level` including step-up hints to `a3`/`a4`, `suggestion_reason`) in `GET /api/coordinator/autonomy` without automatic `control_level` escalation.

#### Scenario: Operator overrides a delegated A1, A2, or A4 decision
- **WHEN** an operator posts a valid override request to `POST /api/coordinator/autonomy/override` for an `auto_executed` `A1`, `A2`, or `A4` decision
- **THEN** Desk updates the underlying decision transactionally (recording operator `answer` for `A1`), marks the audit entry and linked `gate_decision` card `overridden`, records `override_reason`, and publishes an immediate SSE update
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestChiefGateDecisionA1AutoExecuteAndOperatorOverride`

#### Scenario: Trust calibration surfaces suggested_level including A3/A4 hints without auto-escalating control_level
- **WHEN** `GET /api/coordinator/autonomy` returns `AutonomyCalibrationStats` across `delegated_count` decisions with `override_count` and `override_rate`
- **THEN** the response includes `delegated_count`, `override_count`, `override_rate`, `a1_followed_count`, `a1_total_count`, `suggested_level` (allowing advisory step-up hints including `a3` and `a4`), and `suggestion_reason` while `coordinator_settings.control_level` remains unchanged until an explicit Operator `PUT /api/coordinator/autonomy` call
- Test: `web/test/control-level-and-gate-decisions.test.tsx#renders upgrade suggestion inside Coordinator chat, triggers control_level PUT on click, and rejects A3 suggestions`
- Test: `internal/desk/autonomy_test.go#TestAutonomyMigrationConstraintsAndRBAC`

### Requirement: Фоллбек eval-* свидетельств прогона в A0-гейте (internal/desk/transaction/autonomy.go)

Компонент `desk-transaction` SHALL принимать подтверждённые записи `run_check_outcome` с префиксом `eval-` в `checkSubmitEvaluatorGate`, когда у подачи отсутствуют явные `required_checks` и записи `review_scenario_evidence`, проверяя точное совпадение `code_sha`, непустой `tree_sha` и статус `passed = true`.

#### Scenario: Привязка eval-* check outcome к code_sha и tree_sha в A0-гейте

- **WHEN** подача результата без явных `required_checks` имеет зарегистрированные записи `run_check_outcome` с `check_key = "eval-..."`, совпадающими `code_sha` и `tree_sha`
- **THEN** A0-гейт проверяет целостность и привязку всех `eval-*` записей к коммиту и дереву, отклоняя подачу при расхождении SHA или провале любой записи
- Test: `internal/desk/transaction/evidence_observations_test.go#TestSubmitObservedEvidence`
- Test: `internal/desk/transaction/evidence_test.go#TestTreeSHAEvidenceAndCheckOutcomeBinding`

### Requirement: Отбор A4-проверок слияния по paths-scoped mergepolicy и DiffStats

Компоненты `merge` и `desk-orchestration` SHALL фильтровать `paths`-scoped правила `mergepolicy` по списку изменённых файлов из `DiffStats`, выполнять проверки fail-closed при пустом списке файлов и исключать ложные попадания кэша подтверждений между ветками с разными областями путей.

#### Scenario: Фильтрация набора проверок слияния по DiffStats и изоляция кэша подтверждений

- **WHEN** планировщик слияния строит интеграционный набор проверок для веток, меняющих разные подкаталоги при наличии `paths`-scoped правил `mergepolicy`
- **THEN** запускаются только правила, совпадающие с изменёнными путями из `DiffStats` (плюс глобальные правила без `paths`), а кэш подтверждений не переиспользует доказательство для несовпадающей области путей
- Test: `internal/desk/merge/suite_test.go#TestBuildIntegrationSuitePathsFiltering`
- Test: `internal/desk/merge/suite_test.go#TestBuildIntegrationSuiteProofCacheNoFalseHitAcrossPaths`
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergePathsScopedChecks`

### Requirement: Клиентское фоновое слияние background: true с опросом GET /api/commands/{id}

Компонент `ui-api` SHALL отправлять запросы слияния A4 с параметром `background: true`, опрашивать `GET /api/commands/{id}` до терминального состояния (`succeeded`, `failed` или `uncertain`) с отслеживанием статуса по каждой задаче отдельно без блокировки остальных задач и с остановкой опроса по `AbortSignal`.

#### Scenario: Фоновое слияние с опросом статуса, ошибками failed/uncertain и изоляцией задач

- **WHEN** клиент отправляет слияние с `background: true`, получает `running`/`queued`, затем `succeeded`, `failed` или `uncertain`, либо параллельно запускает действие по другой задаче
- **THEN** опрос завершается с фактическим исходом или честной ошибкой сервера, дублирующий клик по той же задаче блокируется, а действия по другим задачам выполняются без ожидания
- Test: `web/src/api/desk/commands.test.ts#sends background: true, polls GET /api/commands/{id} from running to succeeded, and resolves`
- Test: `web/src/api/desk/commands.test.ts#propagates honest server error when GET /api/commands/{id} reports failed or uncertain`
- Test: `web/src/api/desk/commands.test.ts#tracks per-task merging state without blocking other tasks and prevents duplicate merges`

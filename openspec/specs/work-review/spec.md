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

### Requirement: Фоллбек eval-* свидетельств прогона в A0-гейте (internal/desk/transaction/autonomy.go)

Компонент `desk-transaction` SHALL принимать подтверждённые записи `run_check_outcome` с префиксом `eval-` в `checkSubmitEvaluatorGate`, когда у подачи отсутствуют явные `required_checks` и записи `review_scenario_evidence`, проверяя точное совпадение `code_sha`, непустой `tree_sha` и статус `passed = true`.

#### Scenario: Привязка eval-* check outcome к code_sha и tree_sha в A0-гейте

- **WHEN** подача результата без явных `required_checks` имеет зарегистрированные записи `run_check_outcome` с `check_key = "eval-..."`, совпадающими `code_sha` и `tree_sha`
- **THEN** A0-гейт проверяет целостность и привязку всех `eval-*` записей к коммиту и дереву, отклоняя подачу при расхождении SHA или провале любой записи
- Test: `internal/desk/transaction/evidence_observations_test.go#TestSubmitObservedEvidence`
- Test: `internal/desk/transaction/evidence_test.go#TestTreeSHAEvidenceAndCheckOutcomeBinding`

### Requirement: Объективная калибровка надёжности агента (Hedwig) и AgentReliabilityGuard (ADR-0048)

Компонент `coord` (`internal/desk/coord/hedwig.go`, `internal/desk/coord/autonomy.go`) SHALL вычислять детерминированную пошаговую рекомендацию калибровки `EvaluateHedwigCalibration` с шагом не более `+/-1` уровня в пределах `a0..a4` без автоматического изменения `control_level` исключительно по объективным сигналам агента и кода (`EvalFailures`, `TestGuardFindings`, `SpecTestConflicts`, `RecentDecisions`, `RecentReturns`, `CleanStreak`) без метрик скорости или усталости человека (повышение при чистой серии `>= 8` без инцидентов и возвратов, понижение при `EvalFailures > 0`, `TestGuardFindings > 0`, `SpecTestConflicts >= 2` или доле возвратов `>= 35%` при `>= 4` решениях), а также SHALL защищать авто-делегирование через `EvaluateAgentReliabilityGuard` и `EvaluateAutonomyGateWithHedwig` (`agent_reliability_guard`) на не-низкорисковых решениях, гейте `A3` и защищённых/критичных путях (`riskpath.Protected`, `openspec`, `docs/adr`, `internal/eval`, `internal/security`, `sql/migrations`, `testguard`) с учётом политики `hedwig_policy` (`off | warn | pause`) согласно [ADR-0048](../../../docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md).

#### Scenario: Объективная пошаговая калибровка Hedwig (+/-1) и границы a0..a4

- **WHEN** `EvaluateHedwigCalibration` получает чистую серию `>= 8` на `a0..a4`, инциденты `Evaluator`/`test-guard`, всплеск `spec_test_conflict >= 2`, высокую долю возвратов `>= 35%` при `>= 4` решениях либо сбалансированные сигналы
- **THEN** рекомендация изменяет `SuggestedLevel` строго на `+/-1` ступень с удержанием на границах `a0` и `a4`, а стабильные сигналы возвращают `direction = "hold"` с кодом `balanced`
- Test: `internal/desk/coord/hedwig_test.go#TestEvaluateHedwigCalibrationPromoteAndCeiling`
- Test: `internal/desk/coord/hedwig_test.go#TestEvaluateHedwigCalibrationDemoteAndFloor`
- Test: `internal/desk/coord/hedwig_test.go#TestEvaluateHedwigCalibrationHoldBoundaries`

#### Scenario: Fail-closed блокировка авто-делегирования AgentReliabilityGuard на объективных сбоях агента

- **WHEN** `EvaluateAgentReliabilityGuard` и `EvaluateAutonomyGateWithHedwig` оценивают решения при активных `EvalFailures > 0`, `TestGuardFindings > 0`, `SpecTestConflicts > 0` или высокой доле возвратов (`>= 35%` при `>= 4`) для high-risk, гейта `A3`, критичных путей и для низкорисковых некритичных решений в режимах `hedwig_policy = off | warn | pause`
- **THEN** в режиме `pause` для high-risk, `A3` и критичных путей выставляется `BlockAutoDelegation == true` и `Allowed == false` с блокером `agent_reliability_guard`, в режиме `warn` решение допускается с записью предупреждения, в режиме `off` тормоз отключён, а низкорисковые некритичные решения и чистая смена сохраняют штатное прохождение гейта
- Test: `internal/desk/coord/hedwig_test.go#TestEvaluateAgentReliabilityGuard`
- Test: `internal/desk/coord/autonomy_test.go#TestEvaluateAutonomyGateWithHedwig`

## Invariants

### Invariant: INV-013 Защита A0, дефолтный max_auto_risk < all и объективная калибровка надёжности агента (ADR-0046, ADR-0048)
- Property: Калибровка Hedwig опирается исключительно на объективные сигналы надёжности агента и кода (`EvalFailures`, `TestGuardFindings`, `SpecTestConflicts`, `RecentReturns`, `CleanStreak`) без слежки за человеком, никогда не повышает автономность автоматически и шагает не более чем на `+/-1` ступень; по умолчанию (`max_auto_risk < all`) критические изменения, high-risk и защищённый контур остаются за оператором, а явный операторский opt-in `max_auto_risk = all` сохраняет обязательный оракул `A0`, настраиваемую политику `hedwig_policy` (`off | warn | pause`) поверх `EvaluateAgentReliabilityGuard` и обратимый атомарный Undo.
- Test: `internal/desk/coord/autonomy_test.go#TestEvaluateAutonomyGateWithHedwig`
- Test: `internal/desk/coord/hedwig_test.go#TestEvaluateAgentReliabilityGuard`
- Test: `internal/desk/coord/autonomy_test.go#TestOrthogonalAutonomyAxesAndLease`

### Invariant: INV-014 Fail-closed diff-scoped мутационный гейт и целостность EvidenceSHA256
- Property: Мутационный гейт проверяет только изменённые строки продакшен-диффа, fail-closed переводит прогон в отказ при падении `mutation_score` ниже порога или отмене/ошибке всех мутантов, фиксирует криптографическую целостность `EvidenceSHA256` и оставляет слот чистым.
- Test: `internal/eval/mutation_test.go#TestEvaluateMutateFailClosedAuditScenario`
- Test: `internal/eval/mutation_test.go#TestEvaluateMutateEvidenceIntegrityAndValidation`

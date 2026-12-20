# Исходный CTX на 653af718

Разбор локального `sdd-harness` на `653af718e0fd152c57cb00f5eb08fc732084e873`. Пути ниже относятся к этому репозиторию. Схемы описывают проверенные пути в коде. Настройки работающего сервера и данные команды не исследовались.

[Четыре схемы исходного CTX](atlas.html#s0) | [Что уже изменилось в Vernier](atlas.html#s4)

## 1. Как сведения попадают к исполнителю

```mermaid
flowchart TD
    O["OWA или AChat"] -->|явный триггер| P["Проверка и очистка"]
    J["Jira"] -->|чтение заявки| Q["Proposal"]
    P --> Q
    Q -->|одобрение новой работы| T["Задача и черновик спецификации"]
    M["Почта задачи"] -->|нужен ID задачи| R["Тред в сервере задач"]
    R -->|событие| A["Адресная сессия или подписчики"]
    T --> C["Сбор контекста задачи"]
    S["Закрепленные версии и решения"] --> C
    F["Текстовый и семантический поиск (историч.)"] --> C
    C --> A
```

- Серверный импорт в `internal/jobs/connectors_worker.go` создает предложение. При запуске можно передать задачу. В `internal/sources/jira/client.go` реализовано чтение. В этом пути нет постоянного разбора всех личных входящих.
- В `internal/api/task_mail_messages.go` внутреннее сообщение уже адресовано задаче. Ответ может наследовать требование, версию и ограничения треда. Уведомление сессии сообщает о событии. Текст ответа сам по себе не утверждает новую версию. Вопрос можно отправить напрямую, для черновика ответа есть подтверждение.
- В `internal/api/task_mail_helpers.go` круг читателей ограниченного треда может включать участников задачи и администратора. Перенос личного письма в такой тред способен расширить аудиторию.
- В `internal/contextpack/pack.go` сборка сочетает закрепленные материалы, решения и поиск. Недоступность семантического индекса допускает выдачу оставшегося контекста.

## 2. Где лежат факты задачи

```mermaid
flowchart TD
    T["tasks / задача"] -->|parent_task_id| P["Родитель в tasks"]
    T -->|0 или 1| W["task_workflows / JSONB"]
    W --> V["Версии требований и вопросы"]
    W --> A["Поручения, подачи, решения"]
    T --> I["action_page_items"]
    I --> D["Страница согласования и хеш цели"]
    T --> L["task_spec_links"]
    L --> S["Ревизия спецификации и сценарии"]
    T -->|связь необязательна| G["admissions"]
    G --> C["Спецификация и коммит"]
```

Стрелки показывают, как от задачи найти факты. Нижние узлы описывают содержание записей. Это логическая карта, часть полей вложена в JSON.

| Путь в исходниках | Следствие |
|---|---|
| `internal/store/migrations/00007_task_workflows.sql`, `internal/store/workflow.go` | В строке Workflow по ключу задачи хранятся версии, назначения исполнителям, предъявленные работы и история событий |
| `internal/store/migrations/20261212160000_action_page_items.sql` | Ключ строки состоит из страницы и задачи. На одной странице две версии результатов одной задачи нельзя независимо выбрать двумя строками с таким ключом |
| `internal/store/migrations/20261211130000_task_spec_links_and_admission_task_id.sql`, `internal/store/task_spec_links.go` | Есть ссылки от задачи к спецификации и от допуска к задаче. Покрытие сценариев в task_assignments и поручения внутри Workflow представляют разные записи. Прямого ключа от подачи Workflow до допуска здесь нет |
| `internal/service/epic_lifecycle.go`, `internal/store/tasks_hierarchy_postgres.go` | Хранятся родительские связи, проверяются циклы. Пересчет эпика ограничен 500 детьми за запрос, глубиной обхода 16 через обычные задачи и 64 шагами очереди предков за вызов. Пустой эпик обычно остается черновиком. Пауза и архив сохраняются |

В [архиве OpenSpec](../../research/findings.md) из 386 изменений у 201 есть идентификатор задачи. В 61 из этих 201 изменений несколько спецификаций. Поэтому число файлов не определяет, сколько результатов человек принимал отдельно. Для 185 изменений без идентификатора связь нельзя достоверно восстановить из одного имени каталога.

## 3. Почему готовность и карточка расходятся

```mermaid
flowchart TD
    T["Одна задача / ревизия Workflow 9"] --> W["Workflow"]
    W --> A["Текущий план утвержден"]
    A --> B["Нет открытых блокирующих вопросов"]
    B --> C["Приняты обе части, покрыты R1 и R2"]
    C --> D["ready = true"]
    T --> S["Continuity"]
    S --> F["Статус задачи in_progress"]
    F --> H["Приемка in_progress"]
    T --> X["Traceability"]
    X --> Y["Нет связи со спецификацией"]
    Y --> Z["Проверки версии не подтверждены"]
```

`Workflow.ready()` в `internal/store/workflow.go` сверяет черновик с утвержденным планом, вопросы, принятие всех неотозванных поручений и покрытие требований. В `internal/store/workflow_coverage.go` изменение смысла R1 может оставить действующей приемку по R2.

`computeAcceptanceStatus` в `internal/service/task_continuity_facts.go` для статусов done и archived возвращает accepted. Для in_review нужны активное одобрение и подтвержденный Git-факт. Для todo и in_progress возвращается in_progress. Отдельно `internal/service/task_traceability_service.go` проверяет связь сценариев с ревизией.

| Снимок из исходного MemoryStore | Что видно при чтении в Vernier | Какое действие объяснимо |
|---|---|---|
| [8](../../examples/pending.json) | Принят contract, ожидает reader | Показать запрос рецензенту |
| [9](../../examples/approved.json) | Приняты 2 из 2, Workflow готов, карточка в работе | Показать нехватку доказательств, не выводить факт слияния |
| [11](../../examples/changed.json) | R1 перешло на версию 2, R2 осталось прежним | Вернуть contract на пересмотр, сохранить reader |

Это три разных вопроса о работе. Снимки синтетические. [Команда сравнения](../comparison.md) позволяет увидеть различия без изменения данных в Hub.

## 4. Что сегодня делает команда завершения

```mermaid
flowchart TD
    P["Чекпоинт плана"] -->|утвержден| W["Работа в worktree и проверки"]
    W --> R["Чекпоинт результата"]
    R -->|вернуть| W
    R -->|принять без слияния| A["Завершение без --merge"]
    A -->|есть связь и необходимые данные| B["Попытка перевести задачу в in_review"]
    R -->|принять и слить| C["Завершение с --merge"]
    C --> D["Блокировка и проверка Git"]
    D -->|успех| E["Слияние или подтверждение прежнего"]
    E --> F["Синхронизация отчета с Hub"]
    F -->|сбой| G["Повтор синхронизации"]
```

Показан ручной путь с чекпоинтами. В архивном CTX (`sdd-harness@653af718`) существовали три уровня риска (`internal/contracts/risk_classifier.go`) и политики приемки (в современном Vernier заменено на гейты согласования `A0–A4` по [ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)). В `internal/ctxclient/checkpoint.go` предмет решения имеет хеш. Для обзора без снимка используются другие данные, поэтому наличие хеша само по себе не доказывает интеграцию в ветку.

В `internal/harness/engine_hooks.go` изменение локальной спецификации вызывает предупреждение и блокирует допуск и завершение. При пакетном согласовании проверка утвержденного хеша защищает также запись продуктового кода. `RepinLocalSpec` в `internal/ctxclient/worktree.go` обновляет локальную привязку. Из этого действия нельзя вывести наличие нового серверного решения.

В `internal/ctxclient/agent_ops.go`, `agent_finish_merge.go` и `agent_finish_sync.go` операция Git и обновление Hub могут завершиться по-разному. При повторе можно обнаружить уже выполненное слияние. В Vernier эта проверка сохранена, а возможность прямого слияния убрана из действий агента.

## Что объединено в Vernier

Для каждой операции оставлено одно место, где принимается решение. Остальные представления читают этот факт и показывают его в нужной форме.

| Механизмы архивного CTX (653af718) | Что сохранено в модели Vernier | Что осталось способом представления или исполнения |
|---|---|---|
| Proposal, Epic, Task, Change | Предложение до принятия, задача с родителем после принятия | Эпик как группировка, Change как связанная работа в репозитории |
| Spec, WorkflowVersion, Requirement | Ссылка на утвержденную ревизию и версии критериев в задаче | Текст и история спецификации остаются в источнике |
| Checkpoint, ActionPage, WorkflowDecision | Запрос решения и ответ по конкретной версии | Чекпоинт задает момент, страница показывает один запрос или подборку |
| Submission, Evidence, Admission, ExecutionReport | Предъявленная версия, доказательства проверок и факт допуска с их точными ссылками | Отчет собирается по ссылкам. Успех теста не подменяет приемку или слияние |
| Wave, Lease, OwnedPaths, Worktree | Зависимости и действующие права записи по репозиторию, пути и сессии | Готовый к запуску набор вычисляется. Worktree служит местом выполнения |
| Continuity, Brief, ContextPack, Handoff | Задача, права, источники, версия результата и согласие получателя при передаче | Сводка для входа, повторного запуска или передачи собирается из доступных фактов |

Например, при принятии версии результата одновременно изменятся карточка и входящие рецензента. Их можно пересобрать из одного ответа. До подтверждения Git по этой же версии в карточке останется ожидание слияния. Если у старой записи нет связи с версией, сохраняем историческое решение с отметкой о недостаточности данных.

## Проверка

Прошли 30 выбранных тестов исходного CTX в восьми пакетах без пропусков. Это целевая выборка для схем. Она частично пересекается с выборкой в [исследовании архива](../../research/findings.md). Складывать счетчики двух прогонов нельзя. Для повторения из корня исходного репозитория в zsh или bash выполните следующие команды.

```sh
tests=(
  TestDeriveEpicStatusMatrix
  TestTaskHierarchyMemoryParity
  TestProposalApproveIdempotentTaskAndDraftSpecPair
  TestTaskMailUnifiedInboxACLStaleVersionAndGovernanceGuard
  TestWave4MaintainersHandoffsConsultAndDraftAnswerAPIAndUI
  TestTasksAndWebSessionsMemory
  TestLegacyWorkflowCoverage
  TestAssembleDegradesCleanlyWhenSemanticFails
  TestContextPackStrictRepoSpecNoFallbackPinnedURIsAndProjectArch
  TestIngestIssue_SuccessBearerPAT
  TestRunConnectorTriggerIngest_OWACreatesProposalOnly
  TestRunConnectorTriggerIngest_AChatBlocksSecretAndMasksPII
  TestStartWaveBatchLimitsAndOverlapsAndStatus
  TestFinishChangeVerifiedSnapshotFullFlow
  TestFinishChangeRejectsPostReviewMutationsAndPreservesUserChanges
  TestFinishChangeAlreadyMergedResumeSyncAndCleanupWithoutSecondCommit
  TestFinishChangeWithoutMergeSkipsMergeTreePrecheck
  TestFinishChangeClosesTaskWithReportAndDoesNotBlockCleanupOn409
  TestRunChecksAndFinishChangeBlockOnC3Violation
  TestActionPageServiceBatchAntiDowngradeAndPartialApprove
  TestTaskTraceabilityRevisionNonTransferabilityAndReverseProjection
  TestTaskContinuity_CompletedTaskAndLegacyMissingConfirmations
  TestCompletionFacts_VersionAndRepoIsolationAndQueuedState
  TestDaemonDeliversHumanMailToSameActorAgentSessions
  TestBatchCheckpointPartialApproveAndFailClosedSpecDriftUnder25ms
  TestLocalSpecChangeDetectedOnBeforeTurnAndBlocksStopAdmission
  TestMemoryStoreAcceptHandoffSessionConflictAtomic
  TestMemoryStoreAgentLeasesLifecycleRBACAndExpiry
  TestBuildCheckpointDocumentPopulatesTargetSHA256ForPlanAndCleanReview
  TestApplyBatchCheckpointApproval
)
pattern=$(IFS='|'; printf '%s' "${tests[*]}")
GOPROXY=off go test -count=1 -run "^(${pattern})$" -v \
  ./internal/api ./internal/service ./internal/store ./internal/contextpack \
  ./internal/sources/jira ./internal/jobs ./internal/ctxclient ./internal/harness
```

[Перейти к общей модели Vernier](README.md)

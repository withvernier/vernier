# Основания для модели CTX Next

Исследован локальный Git-снимок `sdd-harness` на `main`, коммит `653af718e0fd152c57cb00f5eb08fc732084e873`. Пути ниже указаны относительно исходного репозитория.

## Архив OpenSpec

[Воспроизводимый подсчет](archive_test.go) читает дерево коммита через Git, сверяет формат UUID и считает только каталоги возможностей с файлом `spec.md` непосредственно под `specs/`. Для полей предложения учитывается наличие ключа в заголовке.

| Наблюдение | С .task-id | Без .task-id | Всего |
|---|---:|---:|---:|
| Архивные изменения | 201 | 185 | 386 |
| Есть proposal, design, tasks и хотя бы один spec | 201 | 185 | 386 |
| Более одной спецификации | 61 | 44 | 105 |
| Есть ключ owned_paths | 105 | 31 | 136 |
| Есть ключ depends_on | 62 | 3 | 65 |

Все 201 заполненных идентификаторов уникальны. Дополнительная проверка заголовков через Git показала 86 явных значений `wave` и 63 пустых списка `depends_on: []`. Два оставшихся объявления содержат зависимости.

Из этого следуют три ограничения на интерпретацию.

- В этом архиве один каталог изменения на задачу является разумным значением по умолчанию. У 185 каталогов нет прямой связи. Выборка не показывает, сколько других каталогов та же задача имела в других репозиториях.
- 61 из 201 связанных изменений содержит несколько спецификаций. Из числа спецификаций нельзя вывести число независимо принимаемых результатов. В одном согласовании может участвовать несколько возможностей.
- Ручная нумерация волн и явные зависимости встречаются редко. История каталогов не дает числа реально параллельных сессий, конфликтов или зависимостей, которые обсуждались вне файлов.

## Какие различия нужно сохранить

| Наблюдение в коде | Следствие для модели |
|---|---|
| `internal/store/workflow.go`, метод `ready()`, сверяет утвержденную и текущую редакции, вопросы, принятие назначений и покрытие требований | Готовность имеет содержательные условия. Удаляя Assignment из интерфейса, переносим обязательства по покрытию в задачу |
| `internal/service/task_continuity_facts.go`, функция `computeAcceptanceStatus`, возвращает accepted для done и archived. В состоянии in_review учитывает решение и подтверждение коммита | Это отдельная проекция. Она не доказывает актуальное покрытие требований. Для старых записей полезно различать исторический статус и полноту подтверждения |
| `internal/store/workflow_coverage.go` сохраняет счетчики удаленных требований. `internal/store/workflow_test.go`, строка 157, проверяет сохранение R2 при смысловом изменении R1 | Хеш всего плана недостаточен для выборочной повторной приемки. Нужна связь конкретного результата с конкретными версиями критериев |
| `internal/ctxclient/checkpoint.go` при отсутствии снимка использует хеш содержания страницы. `internal/ctxclient/wave_checkpoint.go`, функция `buildSingleWaveCheckpointItem`, начинает с хеша пакета спецификации и при наличии снимка реализации использует его | У одиночной и пакетной подачи есть разные пути построения цели. Стоит разделить идентичность предмета и контроль целостности отображаемой страницы |
| `internal/store/action_pages.go` и миграция `20261212160000_action_page_items.sql` используют ключ строки из страницы и задачи | Для двух независимых решений одной задачи ключа задачи недостаточно. В новом представлении строка указывает на конкретный запрос решения |
| `internal/ctxclient/wave_ops.go`, строки 338-348, считает все рабочие деревья за исключением основного и bare | Занятость исполнителей нельзя надежно определять по наличию каталога. Нужны данные о текущей активности и правах записи |
| `internal/store/handoffs.go` различает предложение, принятие, отказ и перенос временного права. `internal/store/agent_leases.go` связывает право с сессией и временем | Простая смена поля assignee потеряет согласие получателя и результат передачи права записи |
| `internal/store/multirepo.go` содержит несколько связей задачи с репозиториями и версии публичных контрактов. `internal/store/task_spec_links.go` связывает проверки со сценарием и ревизией спецификации | Нужны точные ссылки на входы и проверяемые артефакты. Сопоставление по одному имени возможности недостаточно |

Эти расхождения описывают смысл текущих представлений. Они сами по себе не доказывают, что конкретная реализация была ошибочно принята или что можно обойти проверку.

## Что удалось проверить

На этом коммите прошли 30 выбранных тестов исходного CTX. В числе проверенных случаев есть смена версии требования при сохранении независимой части, конфликт передачи, разграничение репозиториев и частичное утверждение с учетом риска. Подсчет архива выполнялся отдельно.

| Пакет | Число тестов верхнего уровня |
|---|---:|
| internal/openspec | 7 |
| internal/contracts | 3 |
| internal/store | 8 |
| internal/service | 7 |
| internal/ctxclient | 4 |
| internal/api | 1 |

Команды для повторения из каталога `sdd-harness-next` при соседнем расположении исходного репозитория и заполненном кеше Go.

```sh
CTX_SOURCE="$PWD/../sdd-harness" go test -count=1 -v research/archive_test.go
cd ../sdd-harness
git rev-parse HEAD
git grep -h -E '^wave:|^depends_on:' 653af718 -- 'openspec/changes/archive/*/proposal.md' | sort | uniq -c
git grep -A3 '^depends_on:$' 653af718 -- 'openspec/changes/archive/*/proposal.md'
GOPROXY=off go test -count=1 -run '^(Test(GenerateTaskRegistryFromSpecs_.*|RecordScenarioVerification_.*|WaveDAGValidationOverlapsAndCycles|AnalyzeActiveWavesAcrossRootsDetectsCrossWorktreeOverlapsAndArchivedDeps|ClassifyChangeRisk|EffectiveChangeRiskEscalation|EvaluateAutoAcceptance)|Test(MemoryStoreAgentLeasesLifecycleRBACAndExpiry|MemoryStoreAcceptHandoffSessionConflictAtomic|HandoffService_LifecycleAndAuthorization|HandoffService_FailClosedValidationAndConflicts|ActionPageServiceBatchAntiDowngradeAndPartialApprove|ActionPageItemsValidationAndDecisions|MultiRepoSpecIsolation|RepositoryRegistryAndContractDrift|TaskTraceabilityRevisionNonTransferabilityAndReverseProjection|CompletionFacts_VersionAndRepoIsolationAndQueuedState|TaskContinuity_CompletedTaskAndLegacyMissingConfirmations|TaskContinuity_EnforcesViewerACLOnRestrictedPages)|Test(BuildCheckpointDocumentPopulatesTargetSHA256ForPlanAndCleanReview|BuildCheckpointDocumentPopulatesTargetSHA256ForReview|ApplyBatchCheckpointApproval|BuildReviewDiffReportMatchesCleanReviewDiffSnapshot)|Test(TaskMailLoop2CoverageAndRegressions|LegacyWorkflowCoverage|TasksAndWebSessionsMemory|TaskHierarchyMemoryParity))$' -v ./internal/openspec ./internal/contracts ./internal/store ./internal/service ./internal/ctxclient ./internal/api
```

Профильные тесты характеризуют имеющуюся реализацию. [Сценарии новой модели](../docs/scenarios.md) разобраны концептуально. Интеграционной проверки предлагаемой модели в PostgreSQL, Hub и нескольких репозиториях не было.

## Граница эксперимента

В [раннем локальном прототипе](../experiments/local-cli/contract.md) одна проверка привязана ко всему изменению в worktree. Это полезный пример ограничения такой схемы. Изменение R1 сбросит приемку R2, а результаты одного worktree не видны из другого. Прототип не задает архитектуру или интерфейс CTX Next.

## Как проверить переход без смены процесса

1. На чтении восстановить критерии, версии, проверки и решения из текущих связей. Отсутствующие связи возвращать как неизвестные. Исключить автоматическое подтверждение по свободному тексту отчета.
2. Сравнить вывод с Workflow, карточкой и фактическими проверками финализации. Разделить отличия на различие смысла, нехватку истории и воспроизводимый дефект.
3. Провести одну и ту же подачу через одиночный и пакетный интерфейс. Убедиться, что цель решения одинакова. Повторить с устаревшей строкой и возвратом результата.
4. До переноса записи проверить сценарий двух репозиториев и передачи ответственности в транзакционном хранилище. Отдельно проверить права, скрытые материалы, сбой индекса и запоздалый ответ сессии.

Критерий безопасного перехода - отсутствие необъясненной положительной приемки. Для каждой части с потерянной историей требуется явное решение о переносе. Противоречия нельзя устранять выбором наиболее благоприятного статуса.

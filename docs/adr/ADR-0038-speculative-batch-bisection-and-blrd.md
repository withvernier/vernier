---
status: accepted
affects_c4: [merge, desk-orchestration]
capabilities: [worktree-git]
---

# ADR-0038: Спекулятивная бинарная бисекция батча и Batch-Level Risk Diagnostics (BLRD)

## Контекст

При параллельном выполнении волн ([ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md)) и пакетном бесконтактном слиянии ([ADR-0007](ADR-0007-contactless-merge-and-sync.md)) в очередь интеграции одновременно поступает несколько принятых веток. Наивный пакетный прогон сталкивается с двумя системными проблемами:

1. **Простой всей очереди из-за одного дефектного кандидата.** Когда объединённый батч из `N` веток падает на интеграционных проверках, последовательный поодиночный откат требует `O(N)` прогонов и задерживает все здоровые ветки; кроме того, конфликт может возникать не в одиночном кандидате, а при взаимодействии двух по отдельности зелёных половин.
2. **Слепое объединение кандидатов в слишком рискованный батч.** Большое число затронутых файлов, разброс по пакетам, пересечения путей и касание критичных зон (`openspec/`, `docs/adr/`, `sql/migrations/`, `security/`, `eval/`, `transaction/`, `testguard/`) мультипликативно увеличивают вероятность провала и радиус поражения батча.

Промышленный опыт *Uber SubmitQueue* (спекулятивное батчирование с бинарной бисекцией) и исследование *BLRD* (Batch-Level Risk Diagnostics, ICSE 2025) показывают, что сочетание предварительного риск-ориентированного разбиения очереди на безопасные подбатчи и детерминированной бинарной бисекции падающего батча удерживает пропускную способность очереди без потери надёжности.

Данное решение развивает [ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0007](ADR-0007-contactless-merge-and-sync.md), [ADR-0017](ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md) и [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md).

## Решение

### 1. Спекулятивная бинарная бисекция падающего батча (`BisectBatch`)

В пакете `internal/desk/merge` (`internal/desk/merge/bisect.go`) реализована обобщённая детерминированная функция `BisectBatch[T any](ctx, candidates, probe, opts) (BisectResult[T], error)`:

- **Сложность `O(log N)` и немедленное продвижение зелёных половин.** При провале полного батча (или немедленно при `BisectOptions.InitialFailed = true`) батч делится пополам (`left`, `right`). Если одна половина зелёная, её кандидаты сразу добавляются в `BisectResult.Passed` с сохранением исходного порядка, а бисекция рекурсивно продолжается только на падающей половине. Для одиночного виновника среди `N` кандидатов требуется не более `2*log2(N)` проб (плюс 1 при непроверенном батче), строго меньше линейного перебора.
- **Обнаружение конфликта взаимодействия (`InteractionConflict`).** Если батч упал, но обе половины `left` и `right` по отдельности прошли пробу, выставляется `InteractionConflict = true`, а обе половины помещаются в `BisectResult.Sequential` (`[][]T`) для последовательного слияния. Ни один кандидат не теряется и не объявляется ложным виновником (`Culprits`).
- **Инвариант `probe(Passed) == true` и операционная безопасность.** Перед возвратом результата `BisectBatch` проверяет объединённый набор `passedChunks`: если две по отдельности зелёные части конфликтуют при совместном прогоне, они рекурсивно раскладываются и переводятся в `Sequential` с `InteractionConflict = true`, гарантируя, что возвращённый `Passed` действительно зелёный. Функция также проверяет `probe != nil` (`ErrNilBisectProbe`), соблюдает отмену `context.Context` до и после каждой пробы, немедленно прерывается при ошибке `probe` и поддерживает жёсткий лимит проб `BisectOptions.MaxProbes` (`ErrBisectProbeLimit`).

### 2. Batch-Level Risk Diagnostics (`EvaluateBatchRisk`, `PartitionSafeBatches`, `AssessBatchRisk`, `SelectSafeBatches`)

Модули `internal/desk/merge/bisect.go` и `internal/desk/merge/batch.go` реализуют детерминированную оценку риска батча и разбиение очереди на безопасные подбатчи:

| Функция | Назначение и контракт |
| :--- | :--- |
| `EvaluateBatchRisk(plans, cfg)` | Вычисляет `BatchRiskProfile`: `TotalFiles`, `DistinctPackages`, `HighRiskFiles`, `OverlapFiles`, `HighRiskPaths`, нормированный `RiskScore` в `[0, 1]` по взвешенным факторам (файлы `0.28`, пакеты `0.20`, критичные зоны `0.40`, размер батча `0.07`, межплановые пересечения `0.05`) и `RiskLevel` (`low`, `elevated >= 0.35`, `high >= 0.65`). |
| `PartitionSafeBatches(plans, cfg)` | Детерминированно разбивает упорядоченный список `BatchPlan` на подбатчи `[]SafeSubBatch` с сохранением исходного приоритета, соблюдая пределы `MaxBatchRisk` (`0.60`), `MaxBatchFiles` (`30`) и `MaxBatchSize` (`6`). Одиночный кандидат никогда не дробится; при превышении лимитов в одиночку он выделяется в отдельный подбатч с флагом `ExceedsLimit = true`. |
| `AssessBatchRisk(plans)` | Обёртка над `EvaluateBatchRisk` с консервативными порогами `DefaultBatchRiskConfig()` и зонами `DefaultHighRiskZones()` (`openspec/`, `docs/adr/`, `sql/migrations/`, `security/`, `eval/`, `transaction/`, `testguard/`). |
| `SelectSafeBatches(livePlans, input, items, filesBySource, cfg)` | Объединяет валидацию `SelectBatchPlans` (целевая ветка, SHA, режимы, конфликты) с привязкой изменённых путей по имени ветки или `SHA` и разбиением на безопасные подбатчи через `PartitionSafeBatches`. |

### 3. Боевое подключение BLRD-планирования и диагностики отказов батча (`merge_batch_diag.go`)

В прикладном слое интеграции (`internal/desk/orchestration/integration/merge_batch_diag.go` и `merge_batch.go`) подключены оба механизма без изменения существующего контракта успешного батч-слияния:

- Read-only метод `Service.PlanSafeBatches` оценивает кандидатов очереди через `AssessBatchCandidates` / `SelectSafeBatches`, дополнительно разбивает подбатчи при пересечении файлов (`splitOverlappingSafeBatches`) и возвращает безопасный план батчей `BatchRiskPlan`.
- При отказе проверки совместимости или интеграционного прогона батча вызывается fail-closed диагностика `diagnoseFailedBatchWithBisect`, которая прогоняет `BisectBatch` по кандидатам, локализует виновников (`Culprits`) или конфликт взаимодействия (`InteractionConflict`) и добавляет структурированную подсказку в ошибку слияния (покрыто `TestPlanSafeBatchesBLRD` и `TestMergeBatchBisectDiagnosticsFailClosed` в `internal/desk/orchestration/integration/merge_batch_test.go`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Последовательный откат батча по одному кандидату (`O(N)`) | Линейно замедляет очередь слияний при росте волны и задерживает здоровые ветки до полного перебора. | Бинарная бисекция `BisectBatch` за `O(log N)` с немедленным продвижением зелёных половин. |
| Переупорядочивать кандидатов при разбиении батча (bin packing) | Нарушает приоритет оператора и предсказуемость порядка включения коммитов в `main`. | Порядкосохраняющее жадное разбиение `PartitionSafeBatches` с детерминированным результатом. |
| Оценивать риск батча через ML-классификатор или LLM | Недетерминировано, требует обучения/внешних вызовов и нарушает локальный оффлайн-контракт пакета `merge`. | Прозрачная взвешенная формула BLRD с настраиваемыми порогами `BatchRiskConfig`. |

## Последствия и проверка

- **Положительные:** сбой одной ветки в батче локализуется за `O(log N)` проб без блокировки зелёных половин; конфликты взаимодействия двух здоровых половин честно переводятся в `Sequential`; риск-ориентированное разбиение BLRD ограничивает радиус поражения батча до запуска тяжёлых проверок слияния.
- **Компромиссы:** бисекция предполагает детерминированность функции `probe` на время одного цикла; флакирующие тесты необходимо отсекать на уровне A0 Evaluator и политики ретраев.
- **Способ проверки:**
  - `internal/desk/merge/bisect_test.go` — тесты `TestBisectBatchSingleCulpritOfEight`, `TestBisectBatchLogarithmicScalingSixteen`, `TestBisectBatchTwoCulpritsInDifferentHalves`, `TestBisectBatchAllGreen`, `TestBisectBatchAllFailing`, `TestBisectBatchInteractionConflict`, `TestBisectBatchContextCancellationAndLimits`, `TestBisectBatchEdgeCasesAndIntegrationType`, `TestEvaluateBatchRiskBLRD`, `TestPartitionSafeBatches`;
  - `internal/desk/merge/batch_test.go` — тесты `TestAssessBatchRisk` и `TestSelectSafeBatches`;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Концептуальная база опирается на промышленную архитектуру *Uber SubmitQueue* (спекулятивные батчи и бинарная бисекция очереди слияний) и исследование *BLRD* (Batch-Level Risk Diagnostics, ICSE 2025) в контексте локального бесконтактного слияния ([ADR-0007](ADR-0007-contactless-merge-and-sync.md), [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md)).

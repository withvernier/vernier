---
status: accepted
affects_c4: [gitcheck]
capabilities: [worktree-git]
---

# ADR-0041: Опциональный адаптер структурного 3-way слияния `mergiraf` с fail-safe откатом

## Контекст

Бесконтактное 3-way слияние через `git merge-tree --write-tree` ([ADR-0007](ADR-0007-contactless-merge-and-sync.md)) безопасно интегрирует разошедшиеся ветки без изменения рабочего дерева и индекса, однако при параллельных волнах ([ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md)) строчно-текстовое слияние часто останавливается на ложных синтаксических конфликтах — например, при одновременном добавлении соседних `import`, независимых методов или ключей YAML/JSON.

Исследования синтаксического слияния (*MergirafSemi*, *LastMerge*) показывают, что структурное 3-way слияние (`mergiraf`) разрешает значимую долю таких конфликтов на уровне дерева разбора. При этом внешний инструмент не должен становиться обязательной зависимостью Vernier, не должен нарушать бесконтактный контракт слияния и при любом сбое обязан откатываться fail-closed к стандартному конфликту `git merge-tree`.

Данное решение развивает [ADR-0007](ADR-0007-contactless-merge-and-sync.md), [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md) и [ADR-0038](ADR-0038-speculative-batch-bisection-and-blrd.md).

## Решение

### 1. Опциональный fail-safe адаптер `StructuralMerger` (`mergiraf`)

В пакете `internal/gitcheck/merge` (`internal/gitcheck/merge/structural.go`) реализован опциональный адаптер внешнего инструмента `mergiraf`:

- **Конфигурация и обнаружение:** `StructuralMergeConfig` (`DefaultStructuralMergeConfig()`: бинарник `mergiraf`, таймаут `DefaultStructuralMergeTimeout = 5s`, `Enabled: true`, allowlist из 12 расширений `.go`, `.ts`, `.tsx`, `.js`, `.jsx`, `.json`, `.yaml`, `.yml`, `.swift`, `.rs`, `.java`, `.py`), `DetectMergiraf(ctx)`, `SupportsStructuralMerge(relPath)` и `NewStructuralMerger(cfg)`.
- **Изолированный запуск:** `TryResolveFile(ctx, relPath, base, ours, theirs)` записывает три версии во временный каталог (`0700`) с сохранением исходного расширения файла, вызывает `mergiraf merge base<ext> ours<ext> theirs<ext> -o out<ext>` с очищенным окружением (`HOME`/`TMPDIR` указывают на `tmpDir`, `LC_ALL=C`, `LANG=C`, `NO_COLOR=1`) и жёстким таймаутом `context.WithTimeout`.
- **Fail-closed валидация выхода:** функция `validateStructuralOutput` отклоняет пустой файл при непустых входах и любой вывод, содержащий маркеры конфликта (`<<<<<<<`, `=======`, `>>>>>>>`), даже если процесс завершился с кодом `0`.
- **Явные причины отката:** любой неуспешный исход возвращает `StructuralMergeResult{Resolved: false, Tool: "mergiraf", FallbackReason: ...}` и `err == nil` с одной из машинных причин: `disabled`, `unavailable`, `unsupported_ext`, `conflict` (код выхода `1`), `timeout`, `invalid_output` или `error`.

### 2. Бесконтактная интеграция с `git merge-tree`, opt-in включение и атомарные метрики

В `internal/gitcheck/merge/threeway.go` и `internal/gitcheck/merge/structural_optin.go` структурное разрешение подключено в `writeMergeTree` (вызывается из `applyThreeWayMerge` и `CheckIntegrationWithTransform`) строго вторым эшелоном и выключено по умолчанию:

- **Opt-in через переменные окружения:** `ResolveOptInStructuralMerger` активирует `mergiraf` только при явном `VRN_STRUCTURAL_MERGE=1` (принимаются `1`, `true`, `yes`, `on` без учёта регистра; `IsStructuralMergeEnabled`). При выключенном флаге `PATH` не опрашивается. Переменная `VRN_MERGIRAF_BIN` позволяет переопределить путь к бинарнику; при отсутствии исполняемого файла возвращается безопасный `nil`-откат без вызова адаптера.
- **Абстракция и контекстная инъекция:** интерфейс `StructuralResolver` (`Available`, `SupportsPath`, `TryResolveFile`) отделяет движок `Engine` от конкретного бинарника; функции `WithStructuralMerger(ctx, resolver)` (передача `nil` принудительно отключает структурное разрешение для вызова) и `WithStructuralMergeMetrics(ctx, metrics)` позволяют подменять резолвер и изолировать сбор метрик на уровне `context.Context`.
- **Потокобезопасные атомарные метрики:** `StructuralMergeMetrics` (и пакетный реестр `DefaultStructuralMergeMetrics`) ведут счётчики `attempts`, `resolved`, `fallbacks` и `errors` на `atomic.Int64` с атомарным снимком `StructuralMergeSnapshot`.
- **Последовательность fail-closed исполнения:**
  1. Сначала выполняется стандартный `git merge-tree --write-tree --name-only --no-messages -z`. Если слияние прошло чисто, резолвер не вызывается и метрики не инкрементируются.
  2. При конфликте (`exit 1`) `writeMergeTreeWithResolver` вызывает `attemptStructuralResolve` (фиксируется `attempts`), а `tryStructuralResolveTree` разбирает дерево и список конфликтующих путей (`parseMergeTreeConflictOutput`), проверяет безопасность относительных путей (`safeStructuralRelPath`), доступность резолвера, поддержку всех расширений, единственность общего предка (`uniqueMergeBase`) и совпадение режимов обычных файлов (`100644`/`100755`) на обеих ветках (delete/modify конфликты и нестандартные объекты исключаются).
  3. Только если разрешены **все** конфликтующие файлы и прошли `validateStructuralOutput`, `writeResolvedMergeTree` формирует итоговый `treeOID` во временном изолированном индексе (`GIT_INDEX_FILE` внутри `tmpDir`: `read-tree` -> `hash-object -w` -> `update-index --cacheinfo` -> `write-tree` -> `VerifyTreeOID`), не трогая ссылки, реальный индекс и рабочее дерево, и инкрементирует `resolved`. Метод `Engine.WriteMergeTreeWithStructural(ctx, targetSHA, sourceSHA, merger)` делегирует в тот же `writeMergeTreeWithResolver`.
  4. При отсутствии `mergiraf`, таймауте, инфраструктурной ошибке, невалидном выводе, неподдерживаемом расширении или частичном разрешении происходит прозрачный откат к исходной ошибке конфликта `git merge-tree` (`vrn-agent merge-sync`) с учётом `fallbacks` (и `errors` для инфраструктурных сбоев, таймаутов и невалидного вывода). Итоговое дерево в любом случае проходит последующие обязательные проверки A0 до обновления целевой ветки.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Подключать `mergiraf` через Git `merge driver` в `.gitattributes`/`.git/config` | Противоречит политике `isolatedMergeConfigArgs`, отключающей локальные исполняемые драйверы, и зависит от локальной настройки Git. | Явный вызов адаптера из Go с очищенным окружением, таймаутом и проверкой выхода. |
| Сделать `mergiraf` обязательной зависимостью сборки или рантайма | Усложняет установку Vernier в окружениях без стороннего Rust-бинарника. | Опциональный адаптер с прозрачным откатом на стандартный `git merge-tree`. |
| Сохранять частично разрешённые файлы при отказе на остальных конфликтах | Оставляет маркеры конфликта в дереве и нарушает атомарность бесконтактного слияния. | Строгая атомарность «всё или ничего» в `tryStructuralResolveTree`. |

## Последствия и проверка

- **Положительные:** по умолчанию поведение полностью совпадает со стандартным `git merge-tree`; при явном включении `VRN_STRUCTURAL_MERGE=1` (и наличии `mergiraf` в `PATH` или `VRN_MERGIRAF_BIN`) бесконтактное 3-way слияние автоматически снимает ложные текстовые конфликты в поддерживаемых языках с атомарным учётом попыток, успехов, откатов и ошибок, не нарушая неприкосновенность рабочего дерева и обязательный гейт A0.
- **Компромиссы:** каждый конфликтующий файл при включённом opt-in добавляет запуск внешнего процесса (ограниченный `DefaultStructuralMergeTimeout = 5s`); при delete/modify конфликтах или неподдерживаемых расширениях требуется штатный `vrn agent merge-sync`.
- **Способ проверки:**
  - `internal/gitcheck/merge/structural_test.go` — тесты `TestSupportsStructuralMerge`, `TestStructuralMergerDisabledAndNil`, `TestStructuralMergerUnavailableBinary`, `TestStructuralMergerUnsupportedExtension`, `TestStructuralMergerMockSuccessPreservesExtensionAndArgs`, `TestStructuralMergerMockConflictExit1`, `TestStructuralMergerRejectsInvalidOutputFailClosed`, `TestStructuralMergerMockTimeoutAndExitError`, `TestDetectMergiraf`, `TestWriteMergeTreeWithStructuralResolvesConflictContactlessly`, `TestWriteMergeTreeWithStructuralFallsBackFailClosed`;
  - `internal/gitcheck/merge/structural_optin_test.go` — тесты `TestResolveOptInStructuralMerger`, `TestStructuralMergeMetricsConcurrentAndReset`, `TestWriteMergeTreeDefaultOptOutDoesNotInvokeMergiraf`, `TestWriteMergeTreeOptInCleanMergeSkipsResolver`, `TestMergeThreeWayOptInResolvesConflictAndTracksMetrics`, `TestMergeThreeWayOptInFailClosedFallbackAndErrors`, `TestWriteMergeTreeOptInEnvEndToEnd`;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Архитектура адаптера опирается на исследования структурного 3-way слияния с безопасным откатом (*MergirafSemi*, *LastMerge*) в развитии бесконтактного слияния ([ADR-0007](ADR-0007-contactless-merge-and-sync.md), [ADR-0038](ADR-0038-speculative-batch-bisection-and-blrd.md)).

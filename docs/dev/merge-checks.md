# Проверки слияния в локальном проекте

Для трёхстороннего слияния с изменением кода задайте разрешённые команды проверки итогового дерева. Решение A4 остаётся у оператора (или проходит через окно вето при `control_level = a4`, [ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)). Fast-forward сохраняет отдельные проверки Git.

## Валидация ревизии и живых Git-пинов (`internal/desk/orchestration/integration/merge_rev_check.go`)

При слиянии в 1 клик (`POST /api/git/merge`) и пакетном слиянии (`POST /api/git/merge-batch`) сервер больше не требует хрупкого равенства глобальной ревизии `desk_meta.rev == input.Rev`, из-за которого фоновые обновления других задач вызывали ложные `409 Conflict`. Вместо этого [`internal/desk/orchestration/integration/merge_rev_check.go`](../../internal/desk/orchestration/integration/merge_rev_check.go) совместно с доменными пакетами проверок [`internal/desk/merge/`](../../internal/desk/merge/) (политика, кандидаты, доказательства и read-only эндпоинт `GET /api/agent/merge-checks`) и [`internal/desk/mergepolicy/`](../../internal/desk/mergepolicy/) (разбор и валидация JSON-файла политики слияния) проверяет три инварианта:

1. **Нижняя граница и задачная ревизия (`validateMergeRevFloor`, `validatePlanTaskRevs`):** `0 < input.Rev <= desk_meta.rev`, а для каждой задачи, входящей в план слияния, выполняется `task.updated_rev <= input.Rev`.
2. **Точные живые Git-пины (`integrationPinsMatch`, `revalidatePreparedPlan`):** перепроверяются `Repo`, `Target`, `TargetHead`, `Source`, `SHA`, `SyncHead`, `UpdateCheckout`, список `Commits`, `Tasks`, ожидаемые принятые заявки `expectedReqs` и идентификатор набора проверок `suite.id`.
3. **Короткая синхронизация `FOR SHARE` (`pendingMergeRequests`):** перед применением слияния сервер перепроверяет `updated_rev` затронутых задач и список ожидающих заявок под `LockDeskRevForShare`, не удерживая БД-блокировку `FOR UPDATE` во время запуска Git и тестовых команд.

Во время выполнения слияния в подвале задачи Sliding Desk (`web/src/features/desk/sliding/desk-task-footer.tsx`) отображается явное состояние слияния со спиннером.

## Настройка

В выводе `vrn agent brief` скопируйте значение `project`. Оно привязано к локальному корню Git и целевой ветке. Создайте личный каталог `~/.vernier/merge-checks` с правами 0700. Сохраните в нём файл `<project>.json` с правами 0600. В имени замените `<project>` полным ключом, включая `local-`. Храните настройки вне Git. Файл и каталоги должны принадлежать пользователю процесса. Ссылки не допускаются.

Пример для Go-проекта после согласования команд с оператором.

```json
{"*":"go test ./internal/gitcheck ./internal/openspec && go build ./..."}
```

В этом формате команда со звёздочкой выполняется для каждого трёхстороннего слияния. Каждому обязательному сценарию плана нужна отдельная команда с точным именем. Это строгий режим.

## Как настроить проверку один раз

Если тесты сценариев проходят при сдаче результата, а общая команда достаточно полно проверяет совместимость веток, задайте для `*` объект. Сохраните остальные ключи файла.

```json
{
  "*": {
    "command": "go test ./internal/gitcheck ./internal/openspec && go build ./...",
    "accept_verified_scenarios": true
  },
  "Проверка формата": "go test ./internal/openspec"
}
```

При трёхстороннем слиянии Vernier один раз запускает общую команду на совместном дереве. В примере для сценария «Проверка формата» дополнительно выполняется его собственная команда. Ошибка любой команды останавливает слияние.

Для нового имени без отдельной команды Vernier сверяет успешную обязательную проверку с принятой заявкой, частью и SHA. У каждой части должно быть своё подтверждение с указанным выполненным тестом. Для зависимостей нужна актуальная успешная проверка версий входов. Если подтверждения нет, слияние блокируется. Названия и отчёты сценариев никогда не становятся командами.

Тесты сданного результата автоматически не повторяются на совместном дереве. Если конкретный сценарий нужно повторять после объединения веток, задайте ему отдельную команду. Все команды выполняются с правами пользователя в отдельной копии кандидата после подтверждения. Код тестов также может исполнять команды. Проверяйте состав изменений заранее.

Для возврата в строгий режим задайте `accept_verified_scenarios` равным `false` или верните строковое значение `*`. Перед откатом к старой версии сервера верните строковый формат.

## Приоритет и восстановление

Явно заданная переменная процесса `VRN_MERGE_CHECKS` полностью заменяет файл. Ошибка в явной настройке блокирует слияние. Для возврата к файлу уберите переменную и перезапустите процесс. Изменения файла применяются при следующей загрузке состояния и проверяются повторно перед слиянием. Обновляйте файл атомарной заменой.

При переносе репозитория или смене целевой ветки заново проверьте команды и ключ проекта. Удаление файла отключает локальную политику. Обязательные проверки при этом остаются обязательными.

## Замороженные проверки (`holdout`, `canary`) и `protected_paths` (`ADR-0044`)

Для защиты регрессионных и контрактных наборов от незаметной правки агентом в политике проверок слияния поддерживаются флаги `holdout`, `canary` и список `protected_paths` (`internal/desk/mergepolicy/holdout.go`, [ADR-0044](../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):

```json
{
  "*": "go test ./...",
  "holdout-auth": {
    "command": "go test ./tests/holdout/auth/...",
    "paths": ["internal/auth/"],
    "holdout": true,
    "protected_paths": ["tests/holdout/auth/", "internal/auth/frozen_*.go"]
  },
  "canary-api": {
    "command": "go test ./tests/canary/api/...",
    "canary": true,
    "protected_paths": ["tests/canary/api/**/*.go"]
  }
}
```

- **Безусловный отбор (`SelectChecksWithHoldouts`):** проверки с `holdout: true` или `canary: true` (`IsAlwaysRunCheck`) запускаются всегда независимо от фильтра `paths`, без дублей и в стабильном порядке объявления.
- **Fail-closed целостность (`ProtectedPaths`, `ValidateHoldoutIntegrity` / `ValidateNamedHoldoutIntegrity`):** если дифф слияния изменяет любой файл, пересекающий `protected_paths` проверки `holdout` или `canary`, сервер A4 формирует `HoldoutViolation` (`kind: "holdout" | "canary"`) и fail-closed блокирует слияние до явного вмешательства оператора.

## Структурное 3-way слияние (`VRN_STRUCTURAL_MERGE=1`, `mergiraf`, `ADR-0041`)

По умолчанию `internal/gitcheck/merge` использует стандартный 3-way `git merge-tree`. Для синтаксически-осведомлённого разрешения текстовых конфликтов (например, параллельные импорты или соседние функции) доступен opt-in режим на базе **`mergiraf`** (`internal/gitcheck/merge/structural.go`, `structural_optin.go`, [ADR-0041](../adr/ADR-0041-structural-threeway-merge-mergiraf.md)):

- Включается переменной окружения **`VRN_STRUCTURAL_MERGE=1`** (принимаются также `true`, `yes`, `on`); при необходимости путь к бинарнику переопределяется через **`VRN_MERGIRAF_BIN`** (по умолчанию ищется `mergiraf` в `PATH`).
- **Fail-closed поведение:** если `mergiraf` отсутствует, не поддерживает расширение конфликтного файла, не может разрешить конфликт, превышает таймаут или возвращает невалидный вывод (`validateStructuralOutput`), слияние безопасно откатывается к стандартному конфликту `git merge-tree` без порчи дерева и без обхода проверок A4.
- **Атомарные метрики (`StructuralMergeMetrics`):** пакет ведёт потокобезопасные атомарные счётчики `attempts`, `resolved`, `fallbacks` и `errors` (`DefaultStructuralMergeMetrics().Snapshot()`).

## Спекулятивная бисекция батча (`BisectBatch`) и BLRD (`POST /api/git/merge-batch/plan`, `ADR-0038`, `ADR-0043`)

Для устойчивого пакетного слияния нескольких веток в `internal/desk/merge/bisect.go` реализованы два взаимодополняющих механизма:

- **BLRD (`Batch-Level Risk Diagnostics` и `POST /api/git/merge-batch/plan`):** операторский read-only эндпоинт оценивает профиль риска пачки (`EvaluateBatchRisk` -> `BatchRiskProfile`: `totalFiles`, `distinctPackages`, `highRiskFiles`, `overlapFiles`, `riskScore`, `riskLevel` `low|elevated|high` с учётом зон высокого риска `openspec/`, `docs/adr/`, `sql/migrations/`, `security/`, `eval/`, `transaction/`, `testguard/`) и детерминированно делит пачку на безопасные подпачки (`PartitionSafeBatches`) с сохранением порядка и ограничением по `MaxBatchRisk` (`0.60`), `MaxBatchFiles` (`30`) и `MaxBatchSize` (`6`). Превью отображается в диалоге `BatchMergeDialog` до запуска A4 ([ADR-0038](../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0043](../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)).
- **`BisectBatch` (`O(log N)` изоляция виновника):** при отказе объединённого батча детерминированная бинарная бисекция изолирует отдельные ломающие кандидаты (`Culprits`) за `O(log N)` проб (`probe`). Соблюдается строгий инвариант: **для непустого `Passed` гарантируется `probe(ctx, Passed) == true`**. Если по отдельности здоровые подпачки падают при объединении, они классифицируются как `InteractionConflict: true` и выносятся в `Sequential` для последовательного слияния.

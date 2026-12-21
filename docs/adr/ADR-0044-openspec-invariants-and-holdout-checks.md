---
status: accepted
affects_c4: [spec-catalog, merge, desk-orchestration, agent]
capabilities: [spec-governance, worktree-git]
---

# ADR-0044: Декларативные инварианты `INV-*` в OpenSpec и frozen holdout/canary проверки

## Контекст

Спецификации OpenSpec фиксируют поведенческие требования и сценарии (`Requirement` / `Scenario`), а политика слияния `.vernier/policy.yaml` (`internal/desk/mergepolicy`) поддерживает фильтрацию проверок A4 по затронутым путям `paths`. Однако в процессе автономной разработки сохраняются два структурных риска:

1. Системные инварианты безопасности и целостности растворяются в обычном тексте требований без стабильного идентификатора `INV-NNN` и обязательной привязки к тесту или свойству (`- Test:` / `- Property:`).
2. При оптимизации слияния по `paths` агент теоретически может либо обойти ключевые приёмочные проверки, либо одновременно ослабить или переписать тесты, проверяющие инвариант, в том же диффе (reward hacking).

Для закрытия обоих рисков нужны декларативные проверяемые инварианты в `spec-catalog` и frozen holdout/canary проверки с fail-closed защитой `ProtectedPaths` в `merge`.

Данное решение развивает [ADR-0005](ADR-0005-versioned-contracts.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md) и [ADR-0009](ADR-0009-spec-traceability-ambiguity-and-decay.md).

## Решение

### 1. Декларативные инварианты `INV-*` в OpenSpec (`internal/openspec/invariants.go`, `bundle.go`, `spec_validate.go`)

В библиотеке `internal/openspec` добавлен парсер и валидатор декларативных инвариантов (`internal/openspec/invariants.go`) с интеграцией в `Bundle.ValidateFS` / `ValidateCatalogInvariants` (`internal/openspec/bundle.go`) и CLI `vrn agent spec validate` (`internal/agentcli/codecheck/spec_validate.go`):

- **Синтаксис блока:** заголовок уровня 3 вида `### Invariant: INV-NNN <title>` (где `NNN` — не менее 3 цифр) с директивами `- Test: <ref>`, `- Property: <desc>` и/или `- Verification: <desc>` (поддерживаются также выделенные формы `- **Test**:`, `- **Property**:`, `- **Verification**:`).
- **Изоляция от примеров:** парсер `ParseSpecInvariants(specName, markdown)` отслеживает fenced code blocks (` ``` ` и `~~~`) и игнорирует заголовки инвариантов внутри примеров кода.
- **Глобальная валидация и проверка путей верификации по `fs.FS`:** `ValidateInvariants(specs)` сортирует имена спецификаций для детерминизма и проверяет глобальную уникальность `INV-NNN` (`duplicate_invariant_id`) и наличие хотя бы одной привязки `- Test:`, `- Property:` или `- Verification:` (`missing_invariant_verification`). Функция `ExtractVerificationPaths` извлекает явные относительные пути файлов и каталогов Go-пакетов (игнорируя флаги CLI, имена тестов, URL и общий шаблон `./...`), а `ValidateInvariantsInFS(specs, repoFS)` проверяет существование каждого извлечённого пути в `repoFS` и fail-closed отклоняет отсутствующие пути, абсолютные пути и обход `..` с кодом `invariant_verification_missing_path`. Текстовые формулировки свойств и верификаций без явных путей остаются обратно совместимыми.
- **Интеграция в `Bundle.ValidateFS`, `ValidateCatalogInvariants` и `vrn agent spec validate`:** `Bundle.ValidateFS(task, fsys)` валидирует инварианты пакета изменения относительно `fsys` и возвращает `BundleValidationReport` (при этом `Bundle.Validate(task)` сохраняется как обёртка над `ValidateFS(task, nil)`). Функция `ValidateCatalogInvariants(dir, catalog, bundles)` проверяет `INV-*` во всех базовых спецификациях и активных изменениях через `os.OpenRoot(dir).FS()`, а `vrn agent spec validate` (`internal/agentcli/codecheck/spec_validate.go`) вызывает её и публикует число проверенных инвариантов в поле `"invariants"` JSON-сводки. Спецификации без блоков `### Invariant:` возвращают `nil` и проходят валидацию без ошибок.

### 2. Frozen holdout и canary проверки с защитой `ProtectedPaths` (`internal/desk/mergepolicy`)

Структура `mergepolicy.Check` (`internal/desk/mergepolicy/parse.go`) расширена опциональными полями `Holdout bool` (`holdout`), `Canary bool` (`canary`) и `ProtectedPaths []string` (`protected_paths`), поддерживающими строгий разбор JSON и сериализацию YAML с валидацией шаблонов путей через `NormalizePathPatterns` (запрет пустых, абсолютных и `..`-путей).

В модуле `internal/desk/mergepolicy/holdout.go` реализованы три детерминированных механизма:

| Функция | Назначение | Инвариант fail-closed |
| :--- | :--- | :--- |
| `IsAlwaysRunCheck(c)` и `Check.MatchesPaths(changedFiles)` | Признак безусловного запуска holdout/canary проверки. | Если `c.Holdout \|\| c.Canary`, проверка всегда включается независимо от `c.Paths`. |
| `SelectChecksWithHoldouts(checks, diffPaths)` | Отбор проверок для диффа с подсчётом `holdoutCount`. | Все проверки, совпадающие по `Paths`, плюс все `holdout`/`canary` проверки без дублей и с сохранением исходного порядка. |
| `ValidateHoldoutIntegrity(checks, diffPaths)` и `ValidateNamedHoldoutIntegrity(checks, diffPaths)` | Защита замороженных тестовых путей от модификации в том же диффе. | Любое пересечение нормализованных путей диффа с `ProtectedPaths` holdout/canary проверки порождает структурированное нарушение `HoldoutViolation` (`kind: "holdout" \| "canary"`, `check_name`, `violated_path`, `pattern`), позволяя A4 немедленно остановить слияние. |

### 3. Боевое принудительное исполнение в `merge` и батч-интеграции (`policy.go`, `suite.go`, `merge_batch.go`)

Правила holdout/canary и `ProtectedPaths` подключены в рабочий контур проверок слияния:

- `internal/desk/merge/policy.go` (`AlwaysRunCheckNames`, `HasProtectedHoldoutChecks`, `FilterChecksByPaths`, `CheckHoldoutIntegrity`) гарантирует, что все проверки с `holdout: true` или `canary: true` всегда попадают в исполняемый набор и никогда не пропускаются фильтром `paths`.
- `internal/desk/merge/suite.go` вычисляет дифф кандидата относительно 3-way `git merge-base`, чтобы посторонние коммиты в целевой ветке не вызывали ложных срабатываний `ProtectedPaths`, тогда как любая правка защищённого пути в диффе кандидата fail-closed отклоняет слияние.
- В `internal/desk/orchestration/integration/merge_batch.go` политика проверок и целостность `ProtectedPaths` повторно сверяются под блокировкой слияния перед публикацией батча (`internal/desk/merge/merge_policy_test.go`, `holdout_3way_test.go`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Сделать секцию `### Invariant:` обязательной для всех существующих OpenSpec-файлов сразу | Ломает обратную совместимость существующих и сторонних репозиториев. | Opt-in декларация с обязательной проверкой уникальности и `- Test:` / `- Property:` для каждого объявленного `INV-*`. |
| Запрещать правку `ProtectedPaths` только через текстовые инструкции в промпте агента | Промпт не является детерминированной границей безопасности A0/A4. | Машинная проверка `ValidateHoldoutIntegrity` на уровне `internal/desk/mergepolicy` и обязательный запуск holdout/canary в обход `paths`-фильтра. |
| Хранить holdout-правила в отдельном файле вне `.vernier/policy.yaml` | Дробит источник истины политики слияния и усложняет ревью изменений политики. | Единая схема `mergepolicy.Check` (`holdout`, `canary`, `protected_paths`) со строгой проверкой неизвестных полей. |

## Последствия и проверка

- **Положительные:** команды получают трассируемый слой формальных инвариантов `INV-*` в OpenSpec и детерминированный заслон против обхода `paths`-фильтра и подмены замороженных holdout/canary тестов в `mergepolicy` без добавления новых C4-рёбер.
- **Компромиссы:** легитимное обновление frozen holdout/canary тестов требует отдельного операторского изменения за пределами обычного агентского диффа либо явного пересмотра `protected_paths` в политике.
- **Способ проверки:**
  - `internal/openspec/invariants_test.go` — тесты `TestParseSpecInvariantsValidAndFenced`, `TestValidateInvariantsBackwardCompatibility`, `TestValidateInvariantsDuplicateIDAndMissingVerification`, `TestBundleValidateChecksInvariants`, `TestExtractVerificationPaths`, `TestValidateInvariantsInFSExistingAndMissingPaths`;
  - `internal/openspec/bundle_test.go` — тесты `TestBundleValidateFSInvariants`, `TestValidateCatalogInvariants`;
  - `internal/desk/mergepolicy/holdout_test.go` — тесты `TestParseHoldoutAndCanaryChecks`, `TestCheckYAMLRoundTripWithHoldoutFields`, `TestParseRejectsInvalidHoldoutConfig`, `TestIsAlwaysRunCheckAndMatchesPaths`, `TestSelectChecksWithHoldouts`, `TestValidateHoldoutIntegrity`;
  - `go test -race -count=1 ./internal/openspec/... ./internal/desk/mergepolicy/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Решение опирается на принципы защиты от reward hacking, формальных инвариантов и замороженных контрольных проверок из [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md) и досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).

---
status: accepted
affects_c4: [eval, agent]
capabilities: [worktree-git, agent-inbox]
---

# ADR-0036: Diff-scoped AST-мутационный гейт в изолированном A0 Evaluator

## Контекст

Изолированный read-only `Evaluator` по `tree_sha` ([ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md)) и AST-защита `test-guard` гарантируют, что тесты действительно запускались на чистом дереве без ослабления существующих ассертов. Однако при добавлении новой логики кодовый агент всё равно может написать формально «зелёные», но слабые тесты, которые не проверяют граничные условия, логические ветвления и инверсию предикатов.

Эмпирические исследования — *UTBoost* (Yu et al., ACL 2025) и промышленный опыт *Meta ACH* (Automated Compliance Hardening, FSE 2025) — показывают, что классическое полнорепозиторное мутационное тестирование слишком дорого для интерактивного цикла, тогда как **diff-scoped мутационное тестирование** (генерация ограниченного числа точечных мутантов только на добавленных и изменённых строках патча) даёт высокий сигнал против слабых тестов за предсказуемое ограниченное время.

Данное решение развивает [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md) и [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md).

## Решение

### 1. Opt-in мутационный гейт в `vrn agent evaluate`

CLI `vrn agent evaluate` (`internal/agentcli/cli_catalog_cmds.go`, `internal/agentcli/codecheck/eval.go`) и ядро `internal/eval` (`internal/eval/evaluator.go`, `internal/eval/mutation.go`, `internal/eval/mutation_ast.go`) получают опциональный режим diff-scoped AST-мутационного тестирования, управляемый четырьмя флагами:

| Флаг CLI | Поле `eval.Request` | По умолчанию | Назначение |
| :--- | :--- | :--- | :--- |
| `-mutate` | `Mutate` | `false` | Включает фазу мутационного тестирования после зелёного базового прогона и подтверждения `dirty_after_eval == false`. |
| `-mutate-base` | `MutateBaseRef` | пусто (`<ref>~1` или `HEAD~1`) | Базовый Git-ref для вычисления `git diff -U0 --no-renames <base> <head> -- *.go`. Если флаг не задан, для `HEAD` используется `HEAD~1`, а для явного `-ref` — `<commitSHA>~1`. |
| `-mutate-max` | `MaxMutants` | `16` (`DefaultMaxMutants`) | Верхний предел числа генерируемых мутантов для ограничения времени работы гейта. |
| `-mutate-min-score` | `MinMutationScore` | `0` (`[0, 1]`) | Порог блокировки: при `0` завершённый прогон носит информационный характер (но незавершённый прогон с `incomplete=true` всегда блокирует гейт); при `> 0` и `mutation_score < MinMutationScore` итог `Report.Passed` переводится в `false`. |

Невалидные параметры (`MaxMutants < 0`, `MinMutationScore` вне `[0, 1]`, опасный `MutateBaseRef`) отклоняются функцией `validateMutationRequest` до создания временного worktree. Если базовый прогон команд упал или нарушен read-only инвариант, фаза мутаций пропускается (`Report.Mutation == nil`).

### 2. Детерминированные Go AST-операторы и фильтрация целей

Функции `parseUnifiedDiffAddedLines` (`internal/eval/mutation.go`), `generateDiffMutants` и `extractGoMutants` (`internal/eval/mutation_ast.go`) выбирают только изменённые и добавленные строки продакшен Go-файлов, исключая `*_test.go`, `*.pb.go`, `*.sql.go`, удалённые файлы, файлы с заголовком `// Code generated ... DO NOT EDIT.` и объявления `const`. В детерминированном лексикографическом порядке путей и обхода AST применяются четыре оператора (`MutationKind`):

| `MutationKind` | Трансформация | Ограничения |
| :--- | :--- | :--- |
| `rel_op` | `<` ↔ `<=`, `>` ↔ `>=`, `==` ↔ `!=` | Только `*ast.BinaryExpr` на изменённой строке. |
| `bool_op` | `&&` ↔ `||` | Только логические бинарные операторы на изменённой строке. |
| `bool_lit` | `true` ↔ `false` | Только значения (исключаются селекторы, ключи структур, поля, левые части присваиваний). |
| `boundary` | `+ 1` ↔ `- 1` | Только бинарные `ADD`/`SUB` с правым литералом `1`. |

Каждый мутант запускает исходный набор команд с ограниченным тайм-аутом (`computeMutantTimeout`: `min(total/4, 30s)`, не ниже `min(total, 5s)`). Исход классифицируется в `MutationStatus`: `killed` (тест упал), `survived` (все команды прошли), `timeout` (истёк тайм-аут; учитывается отдельно в `mutants_timed_out`), `error` (ошибка сборки или инфраструктуры, отделяемая от падения ассертов через `FactsV1.TestsFailed`).

### 3. Fail-closed `MutationSummary`, канонический дайджест и диагностика

Результаты агрегируются в поле `Report.Mutation` (`*MutationSummary`, опускается в JSON при выключенном `-mutate`) с полями `enabled`, `base_ref`, `mutants_generated`, `mutants_total`, `mutants_killed`, `mutants_survived`, `mutants_timed_out`, `mutants_errored`, `mutants_skipped`, `mutation_score`, `incomplete`, `failure_reason` и `findings`.

- **Fail-closed при тайм-ауте, отмене контекста или тотальной ошибке сборки:**
  - До начала цикла фиксируется `mutants_generated = len(mutants)`.
  - Если `ctx.Err() != nil` до запуска очередного мутанта, оставшиеся мутанты фиксируются в `mutants_skipped`, выставляется `incomplete = true` и заполняется `failure_reason` (с различением `context.DeadlineExceeded` и `context.Canceled`).
  - Если `ctx.Err() != nil` наступил во время выполнения мутанта, либо `mutants_timed_out > 0`, либо `mutants_skipped > 0`, выставляется `incomplete = true` и заполняется `failure_reason`.
  - При `mutants_generated == 0` выставляется `mutation_score = 1.0`. Иначе знаменатель включает незавершённые и таймаутные мутанты: `denom = mutants_killed + mutants_survived + mutants_timed_out + mutants_skipped`, и `mutation_score = mutants_killed / denom` (таймаут и пропуск не могут завышать оценку). Если `denom == 0` (все сгенерированные мутанты завершились `MutationError`), выставляются `mutation_score = 0.0`, `incomplete = true` и `failure_reason = "все мутанты завершились ошибкой сборки или окружения"`.
  - В `evaluateWithOptions` при `mutationSummary.Enabled` любое `incomplete == true` переводит `Report.Passed` в `false` независимо от `MinMutationScore`; при нарушении порога `MinMutationScore` также выставляется `Report.Passed = false` и заполняется `failure_reason`.
- **Канонический дайджест и валидация доказательств:**
  - Структура `canonicalEvidence` (`internal/eval/evaluator.go`) включает `Mutation *MutationSummary` (`json:"mutation,omitempty"`), благодаря чему `EvidenceSHA256` криптографически защищает блок мутаций без изменения хешей отчётов с `Mutation == nil`.
  - `ValidateReportEvidence` (`internal/eval/regression_evidence.go`) проверяет диапазон `mutation_score` в `[0, 1]`, неотрицательность и согласованность счётчиков (`mutants_total == killed + survived + timed_out + errored` и при `mutants_generated > 0`: `mutants_total + mutants_skipped == mutants_generated`), а также запрещает `Report.Passed == true` при `Mutation.Incomplete == true`.
- **Поверхность диагностики в CLI и Desk `mergediag`:**
  - `FormatEvaluateFailure` (`internal/agentcli/codecheck/eval.go`) при `Mutation.Incomplete` или непустом `FailureReason` выводит причину отказа вместе со `score`, `killed`, `survived`, `timed_out`, `skipped` и `errored`.
  - Пакет `internal/desk/mergediag` (`diagnostic.go`, `artifact.go`) вводит код `MutationFailed = "l4_mutation_failed"`: если базовые `Checks` зелёные, но `!report.Passed` из-за мутационного гейта, `Suite.Diagnose` формирует диагностику со сценарием `mutation`, сводкой в `FirstFailure`, детализацией `Findings` в `Output`, `HasArtifact() == true`, а также поддержкой `Format()`, `ArtifactCaption()` и `ArtifactLog()`.

Read-only инвариант A0 сохраняется строго: мутация применяется по байтовым смещениям только внутри изолированного detached-слота `slotDir`, исходные байты файла восстанавливаются в `defer` сразу после прогона мутанта, а после завершения всей серии `evaluateWithOptions` повторно вызывает `verifyReadOnlyInvariant(slot.Dir, treeSHA)`, гарантируя `dirty_after_eval == false` и полную неприкосновенность рабочего дерева и ссылок Git.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Мутировать весь пакет или весь репозиторий целиком | Квадратичный рост времени на крупных пакетах и шум от неизменённого legacy-кода. | Строго diff-scoped выборка строк по `git diff -U0` с кэпом `DefaultMaxMutants = 16`. |
| Подключить внешний бинарный инструмент мутационного тестирования | Добавляет внешнюю зависимость и ломает детерминированный read-only контракт `slotDir` и `EvidenceSHA256`. | Встроенный pure-Go AST-генератор на `go/parser` и `go/ast` в `internal/eval/mutation_ast.go`. |
| Исключать таймаутные и пропущенные мутанты из знаменателя `mutation_score` | Создаёт fail-open дыру: при исчерпании тайм-аута после 1 убитого мутанта отчёт мог показать `score=1.0` и `passed=true`. | Fail-closed учёт `mutants_timed_out` и `mutants_skipped` в знаменателе, флаг `incomplete=true` и безусловный отказ `Passed=false`. |

## Последствия и проверка

- **Положительные:** A0 Evaluator получает детерминированный fail-closed измеритель силы новых тестов на изменённых строках без внешних зависимостей, без модификации исходного репозитория, с криптографической фиксацией `Mutation` в `EvidenceSHA256` и явной диагностикой отказа в CLI и Desk (`l4_mutation_failed`).
- **Компромиссы:** первая версия операторов покрывает Go-исходники и четыре базовых класса мутаций (`rel_op`, `bool_op`, `bool_lit`, `boundary`); поддержка других языков (`ts`, `java`, `swift`) может быть добавлена поверх `internal/langast` отдельной волной.
- **Способ проверки:**
  - `internal/eval/mutation_test.go` — юнит- и интеграционные тесты (`TestExtractGoMutantsDiffScoped`, `TestParseUnifiedDiffAddedLinesFiltering`, `TestEvaluateMutateStrongTests`, `TestEvaluateMutateWeakTests`, `TestEvaluateMutateSkippedAndZeroMutants`, `TestClassifyMutantFailureAndValidation`, а также fail-closed сценарии таймаута/отмены контекста и проверки целостности `EvidenceSHA256`);
  - `internal/agentcli/eval_test.go` и `internal/agentcli/eval_mutation_test.go` — CLI-тесты `-mutate`, автоматического базового ref `<ref>~1` при отсутствии `-mutate-base` и `FormatEvaluateFailure`;
  - `internal/desk/mergediag/diagnostic_test.go` — классификация, форматирование и артефакт `l4_mutation_failed`;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Эмпирические основания — *Meta ACH* (FSE 2025, diff-scoped мутационное тестирование в промышленном CI) и *UTBoost* (Yu et al., ACL 2025, выявление ложноположительных патчей на слабых unit-тестах) — зафиксированы в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).

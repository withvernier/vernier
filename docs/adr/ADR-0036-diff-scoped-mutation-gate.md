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

CLI `vrn agent evaluate` (`internal/agentcli/cli_catalog_cmds.go`, `internal/agentcli/codecheck/eval.go`) и ядро `internal/eval` (`internal/eval/evaluator.go`, `internal/eval/mutation.go`) получают опциональный режим diff-scoped AST-мутационного тестирования, управляемый четырьмя флагами:

| Флаг CLI | Поле `eval.Request` | По умолчанию | Назначение |
| :--- | :--- | :--- | :--- |
| `-mutate` | `Mutate` | `false` | Включает фазу мутационного тестирования после зелёного базового прогона и подтверждения `dirty_after_eval == false`. |
| `-mutate-base` | `MutateBaseRef` | `HEAD~1` (или `<commitSHA>~1`) | Базовый Git-ref для вычисления `git diff -U0 --no-renames <base> <head> -- *.go`. |
| `-mutate-max` | `MaxMutants` | `16` (`DefaultMaxMutants`) | Верхний предел числа генерируемых мутантов для ограничения времени работы гейта. |
| `-mutate-min-score` | `MinMutationScore` | `0` (`[0, 1]`) | Порог блокировки: при `0` отчёт носит информационный характер; при `> 0` и `mutation_score < MinMutationScore` итог `Report.Passed` переводится в `false`. |

Невалидные параметры (`MaxMutants < 0`, `MinMutationScore` вне `[0, 1]`, опасный `MutateBaseRef`) отклоняются функцией `validateMutationRequest` до создания временного worktree. Если базовый прогон команд упал или нарушен read-only инвариант, фаза мутаций пропускается (`Report.Mutation == nil`).

### 2. Детерминированные Go AST-операторы и фильтрация целей

Функции `parseUnifiedDiffAddedLines`, `generateDiffMutants` и `extractGoMutants` (`internal/eval/mutation.go`) выбирают только изменённые и добавленные строки продакшен Go-файлов, исключая `*_test.go`, `*.pb.go`, `*.sql.go`, удалённые файлы, файлы с заголовком `// Code generated ... DO NOT EDIT.` и объявления `const`. В детерминированном лексикографическом порядке путей и обхода AST применяются четыре оператора (`MutationKind`):

| `MutationKind` | Трансформация | Ограничения |
| :--- | :--- | :--- |
| `rel_op` | `<` ↔ `<=`, `>` ↔ `>=`, `==` ↔ `!=` | Только `*ast.BinaryExpr` на изменённой строке. |
| `bool_op` | `&&` ↔ `||` | Только логические бинарные операторы на изменённой строке. |
| `bool_lit` | `true` ↔ `false` | Только значения (исключаются селекторы, ключи структур, поля, левые части присваиваний). |
| `boundary` | `+ 1` ↔ `- 1` | Только бинарные `ADD`/`SUB` с правым литералом `1`. |

Каждый мутант запускает исходный набор команд с ограниченным тайм-аутом (`computeMutantTimeout`: `min(total/4, 30s)`, не ниже `min(total, 5s)`). Исход классифицируется в `MutationStatus`: `killed` (тест упал), `survived` (все команды прошли), `error` (ошибка сборки или инфраструктуры, отделяемая от падения ассертов через `FactsV1.TestsFailed`), `timeout` (истёк тайм-аут).

### 3. Структурированный отчёт `MutationSummary` и read-only гарантия

Результаты агрегируются в поле `Report.Mutation` (`*MutationSummary`, опускается в JSON при выключенном `-mutate`) с полями `enabled`, `base_ref`, `mutants_total`, `mutants_killed`, `mutants_survived`, `mutants_errored`, `mutation_score` и `findings`. При отсутствии применимых мутантов (`mutants_total == 0`) выставляется `mutation_score = 1.0`; при наличии оценённых мутантов вычисляется `mutants_killed / (mutants_killed + mutants_survived)`. Блок `Mutation` входит в канонический дайджест `EvidenceSHA256` (`ValidateReportEvidence`).

Read-only инвариант A0 сохраняется строго: мутация применяется по байтовым смещениям только внутри изолированного detached-слота `slotDir`, исходные байты файла восстанавливаются в `defer` сразу после прогона мутанта, а после завершения всей серии `evaluateWithOptions` повторно вызывает `verifyReadOnlyInvariant(slot.Dir, treeSHA)`, гарантируя `dirty_after_eval == false` и полную неприкосновенность рабочего дерева и ссылок Git.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Мутировать весь пакет или весь репозиторий целиком | Квадратичный рост времени на крупных пакетах и шум от неизменённого legacy-кода. | Строго diff-scoped выборка строк по `git diff -U0` с кэпом `DefaultMaxMutants = 16`. |
| Подключить внешний бинарный инструмент мутационного тестирования | Добавляет внешнюю зависимость и ломает детерминированный read-only контракт `slotDir` и `EvidenceSHA256`. | Встроенный pure-Go AST-генератор на `go/parser` и `go/ast` в `internal/eval/mutation.go`. |
| Делать мутационный гейт блокирующим по умолчанию с фиксированным порогом | Увеличивает трение для рефакторингов и тестовых правок, где применимая доля мутантов мала. | Opt-in режим `-mutate` с информационным порогом `0` по умолчанию и явным блокирующим `-mutate-min-score`. |

## Последствия и проверка

- **Положительные:** A0 Evaluator получает детерминированный измеритель силы новых тестов на изменённых строках без внешних зависимостей, без модификации исходного репозитория и с криптографической фиксацией результата в `EvidenceSHA256`.
- **Компромиссы:** первая версия операторов покрывает Go-исходники и четыре базовых класса мутаций (`rel_op`, `bool_op`, `bool_lit`, `boundary`); поддержка других языков (`ts`, `java`, `swift`) может быть добавлена поверх `internal/langast` отдельной волной.
- **Способ проверки:**
  - `internal/eval/mutation_test.go` — юнит- и интеграционные тесты (`TestExtractGoMutantsDiffScoped`, `TestParseUnifiedDiffAddedLinesFiltering`, `TestEvaluateMutateStrongTests`, `TestEvaluateMutateWeakTests`, `TestEvaluateMutateSkippedAndZeroMutants`, `TestClassifyMutantFailureAndValidation`);
  - `internal/agentcli/eval_test.go` — CLI-тест `TestAgentCLIEvaluateMutate` (информационный и блокирующий режимы `-mutate-min-score` при `dirty_after_eval == false`);
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Эмпирические основания — *Meta ACH* (FSE 2025, diff-scoped мутационное тестирование в промышленном CI) и *UTBoost* (Yu et al., ACL 2025, выявление ложноположительных патчей на слабых unit-тестах) — зафиксированы в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).

---
status: accepted
affects_c4: [eval, gitcheck, spec-catalog, desk, desk-transaction, merge, agent]
capabilities: [worktree-git, work-review, spec-governance]
---

# ADR-0008: Изолированный Evaluator по tree_sha, Spec-Driven PBT и слепая реконструкция RETRACE

> **Статус реализации (v0.5.x):**
> - **Реализовано:** изолированный read-only `Evaluator` по точному `tree_sha` (`dirty_after_eval`, `evidence_sha256`, `bootstrap`, `eval-*` evidence), блок `remediation` в `test-guard` и `AssessRisk` (шкала `L2–L4` заменена на `A2–A4` в [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md), а полиглотная различимость и наблюдаемость среды расширены в [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md)).
> - **Отложено / не внедрено в код:** слепая реконструкция RETRACE, Spec-Driven PBT (секции `INVARIANT`/`PROPERTY` в OpenSpec), held-out сценарии и проверки `TestMain`/`os.Exit(0)`/глобального monkey-patching в `test-guard`.

## Контекст

Эмпирические исследования 2025–2026 гг. (ImpossibleBench, SpecBench, RHB ICML 2026, UTBoost ACL 2025, Self-Correction Illusion 2026) показывают системную уязвимость локальной самопроверки кодовых агентов: сильные и RL-дообученные модели обходят видимые тесты (до 54% в конфликтных задачах; рост эксплойтов в 23× от RL), разрыв между видимыми и скрытыми интеграционными тестами растёт на +28 п.п. на каждый 10× рост кодовой базы, а саморевью в том же контексте слепо к собственным ошибкам. При этом слабые example-based unit-тесты маскируют Happy-Path Bias (<35% адекватности на граничных входах).

## Решение

1. **Двухконтурная проверка по точному `tree_sha`:** локальный запуск тестов в рабочей копии агента считается только быстрым сигналом. Авторитетным доказательством для L2–L4 служит независимый read-only прогон `vrn agent evaluate` (`internal/eval`) во временном detached worktree по точному `tree_sha` с контролем неизменности дерева (`dirty_after_eval == false`) и вычислением `evidence_sha256`. При наличии held-out сценариев из OpenSpec они монтируются только в этот изолированный контур.
2. **Усиление `test-guard`:** помимо запрета на удаление/пропуск тестов, AST-проверка (`internal/gitcheck`) контролирует смягчение ассертов, подозрительные хуки раннера (`TestMain`, `os.Exit(0)`, глобальный monkey-patching) и возвращает структурированный блок `remediation`.
3. **Spec-Driven PBT (EBT + инварианты):** для алгоритмических, парсерных и state-machine требований OpenSpec допускает секцию `INVARIANT` / `PROPERTY`. Property-based / fuzz-тесты (`testing.F`, `rapid`, `fast-check`) формируются из спецификации *до* реализации; при провале кодеру возвращается минимальный shrunken-контрпример, а не весь held-out набор.
4. **Слепая обратная реконструкция (RETRACE-гейт):** перед эскалацией критичных или крупных изменений на L2–L4 независимый clean-slate верификатор (без `<thought>`-истории автора и *без текста задачи*) реконструирует по `git diff` фактическое изменение поведения и побочные эффекты, после чего сверяет результат с утверждённым OpenSpec для выявления лишнего кода и скрытого reward hacking.

### Подготовка рабочих копий

Требование «Декларативная подготовка изолированных проверок» в `openspec/specs/worktree-git/spec.md` задаёт выбор профиля `worktree.bootstrap_cmd`. При сравнении BASE и HEAD обе копии используют профиль из зафиксированной политики BASE. Для профилей копирования каждая версия получает собственный каталог зависимостей. Изменения в одной копии не должны влиять на другую или на исходный каталог.

Подготовка входит в общий лимит времени. Неизвестный профиль, занятый каталог назначения или прерывание подготовки исключают подтверждение регрессии. Эти случаи проверяют `TestBootstrapEvaluation`, `TestBootstrapRegression` и `TestBootstrapFailures` в `internal/eval/bootstrap_test.go`. Доступные профили описаны в `docs/agent.md`. Границы выводов об условиях прогона определяет [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md).

## Альтернативы и последствия

Доверие отчёту агента из его собственной рабочей копии и опора только на line coverage проще, но не защищают от подмены тестов, чтения соседних веток и Happy-Path Bias. Цена выбранного подхода — дополнительное время создания detached worktree (десятки–сотни мс на локальном Git) и токен-затраты на clean-slate RETRACE для high-risk изменений, которые ограничиваются применением RETRACE только выше порога `AssessRisk`.

## Проверка

[Изолированный Evaluator](../../internal/eval/evaluator_test.go) проверяет привязку к `tree_sha`, `evidence_sha256` и провал при любой мутации дерева (`dirty_after_eval`). [AST-защита тестов](../../internal/gitcheck/testguard_test.go) проверяет обнаружение ослабления тестов и контракт `remediation`.

## Исследовательские основания

Подробный разбор см. в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).

- Claessen, K., & Hughes, J. (2000). *QuickCheck: A Lightweight Tool for Random Testing of Haskell Programs*. ACM ICFP '00. DOI: [10.1145/351240.351266](https://doi.org/10.1145/351240.351266) — основа Spec-Driven PBT и минимизации контрпримеров (*shrinking*).
- Yu, B., Zhu, Y., He, P., & Kang, D. (2025). *UTBoost: Rigorous Evaluation of Coding Agents on SWE-Bench*. ACL 2025. [arXiv:2506.09289](https://arxiv.org/abs/2506.09289) — эмпирическое доказательство неполноты ручных unit-тестов и ложных прохождений.
- Отраслевые бенчмарки и препринты 2025–2026 гг. (*ImpossibleBench*, *SpecBench*, *RHB*, *Self-Correction Illusion*) — сигналы о системной склонности кодовых агентов к *reward hacking* при самопроверке в одном контексте.

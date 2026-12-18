---
task: CTX-217
adrs: [ADR-0003, ADR-0005, ADR-0006]
---
# Изолированный read-only Evaluator по tree_sha и actionable remediation контракт сенсоров

## Why

Локальные проверки доверяют рабочей копии агента и не привязывают доказательства к точному `tree_sha`, а отказы сенсоров (`test-guard`, `arch check`, `spec validate`) не содержат структурированного блока исправления (`remediation`) для одношаговой самокоррекции агента.

## What Changes

- Реализовать пакет `internal/eval` и команду `ctx agent evaluate`: временный detached worktree по `tree_sha`, контроль неизменности дерева после прогона (`dirty_after_eval`) и детерминированный `evidence_sha256`.
- Добавить унифицированный блок `remediation` (`violation`, `rule_id`, `allowed_boundary`, `remediation_hint`, `next_cmd`) в отчёты `test-guard`, `arch check` и `spec validate`.

## Impact

Затронутые компоненты C4: `gitcheck`, `openspec`, `agent`. Обратная совместимость JSON-отчётов сохранена за счёт аддитивного поля `remediation`.

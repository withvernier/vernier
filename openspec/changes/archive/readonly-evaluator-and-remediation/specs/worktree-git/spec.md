## ADDED Requirements

### Requirement: Изолированный read-only Evaluator по tree_sha
Система SHALL предоставлять команду `ctx agent evaluate`, которая запускает проверки в изолированном временном detached worktree для точного `tree_sha`, проверяет отсутствие модификаций дерева после прогона и возвращает JSON-отчёт с `tree_sha` и `evidence_sha256`.

#### Scenario: Успешный read-only прогон по tree_sha
- **WHEN** агент запускает `ctx agent evaluate -ref HEAD -cmd "<check>"`
- **THEN** evaluator создаёт временный detached worktree, выполняет проверку без изменения исходной рабочей копии, удаляет временный worktree и возвращает `passed: true`, `tree_sha` и `evidence_sha256`

#### Scenario: Попытка модификации дерева во время проверки
- **WHEN** команда внутри `evaluate` создаёт или изменяет файлы в временном worktree
- **THEN** evaluator помечает `dirty_after_eval: true` и возвращает `passed: false`

### Requirement: Единый контракт actionable remediation в сенсорах
Отчёты отказов сенсоров `test-guard`, `arch check` и `spec validate` SHALL включать структурированный объект `remediation` с полями `violation`, `rule_id`, `allowed_boundary`, `remediation_hint` и `next_cmd`.

#### Scenario: Нарушение в test-guard или arch check содержит инструкцию исправления
- **WHEN** `test-guard` или `arch check` находит нарушение
- **THEN** JSON-ответ содержит непустой объект `remediation` с конкретным `rule_id`, `remediation_hint` и `next_cmd`

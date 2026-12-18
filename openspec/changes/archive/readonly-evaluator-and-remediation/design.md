# Проектирование

1. **Read-Only Evaluator (`internal/eval/`)**:
   - Разрешает `ref` (commit SHA или `HEAD`) в `commit_sha` и `tree_sha` (`git rev-parse <ref>^{tree}`).
   - Создаёт временный detached worktree (`git worktree add --detach`), гарантированно удаляя его в `defer` (`git worktree remove --force`).
   - Проверяет, что после выполнения команд `git rev-parse HEAD^{tree}` и `git status --porcelain` не изменились (read-only invariant: если команда проверки модифицировала дерево, evaluator помечает `dirty_after_eval: true` и завершает проверку с `passed: false`).
   - Вычисляет детерминированный `evidence_sha256` по каноническому JSON-результату (включающему `tree_sha`, `commit_sha`, `checks`).
   - Подкоманда `ctx agent evaluate [-ref HEAD] [-dir DIR] -cmd "go test ./..." [-cmd ...]`.
2. **Actionable Remediation контракт (`internal/openspec/remediation.go`, `internal/gitcheck/testguard.go`, `internal/agentcli/catalog.go`, `internal/agentcli/test_guard.go`)**:
   - Единая структура `Remediation`: `Violation`, `RuleID`, `AllowedBoundary`, `RemediationHint`, `NextCmd`.
   - Прикрепляется к findings в `test-guard`, нарушениям `arch check` и ошибкам `spec validate`.

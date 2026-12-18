# Задачи реализации

## R1: Классификатор worktree и блокировка слияния через flock в `internal/gitcheck/`

- [ ] Создать `internal/gitcheck/worktree_ops.go` с перечислением worktree, классификатором `ClassifyStaleWorktrees` (`SafeToPrune` vs `NeedsAttention`, fail-closed защита грязных, несмерженных, заблокированных и основного worktree) и безопасным удалением `PruneSafeWorktrees`.
- [ ] Обернуть `FastForward` в `internal/gitcheck/fastforward.go` эксклюзивной файловой блокировкой `flock` в `<git-common-dir>/ctx-merge.lock` с поддержкой отмены контекста.
- [ ] Добавить тесты в `internal/gitcheck/worktree_ops_test.go` (3 worktree: смерженное чистое, грязное, несмерженное; порог `staleAfter`; `locked`) и тесты сериализации `flock` в `internal/gitcheck/fastforward_test.go`.

## R2: CLI-команда `ctx-agent worktree audit`

- [ ] Создать `cmd/ctx-agent/worktree.go` с подкомандой `worktree audit [-stale-after 72h] [-prune]` и структурированным JSON-отчётом по `SafeToPrune`, `NeedsAttention` и результатам очистки.
- [ ] Подключить подкоманду `worktree` в `cmd/ctx-agent/main.go` и обновить `usage`.
- [ ] Добавить тесты в `cmd/ctx-agent/worktree_test.go` на read-only аудит и `-prune` с 3 worktree.
- [ ] Прогнать `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...` и `ctx-agent spec validate worktree-audit-prune-and-merge-lock`.

## Утверждённые пути записи

- **R1**: `openspec/changes/worktree-audit-prune-and-merge-lock/`, `internal/gitcheck/worktree_ops.go`, `internal/gitcheck/worktree_ops_test.go`, `internal/gitcheck/fastforward.go`, `internal/gitcheck/fastforward_test.go`
- **R2**: `cmd/ctx-agent/worktree.go`, `cmd/ctx-agent/worktree_test.go`, `cmd/ctx-agent/main.go`

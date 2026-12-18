---
task: CTX-141
adrs:
  - ADR-0001
  - ADR-0003
---
# Аудит и безопасная очистка worktree и кросс-worktree блокировка слияния (flock)

## Why

При одновременной работе 5–10 агентов в отдельных Git worktree быстро накапливаются уже смерженные или заброшенные рабочие деревья, которые занимают диск, держат ветки и усложняют навигацию. При этом автоматическое удаление без строгой классификации рискует уничтожить незакоммиченные правки или несмерженные коммиты. Одновременно при параллельных локальных fast-forward слияниях в общий `.git` из разных процессов или worktree возможны гонки обновления ссылки целевой ветки.

## What Changes

- В `internal/gitcheck/worktree_ops.go` добавляются перечисление рабочих деревьев, классификатор `ClassifyStaleWorktrees` с категориями `SafeToPrune` и `NeedsAttention` и безопасное удаление только деревьев из `SafeToPrune` (никогда не удаляются основное дерево, грязные, несмерженные, заблокированные или свежие деревья).
- В `internal/gitcheck/fastforward.go` операции локального fast-forward слияния оборачиваются файловой блокировкой `flock` в `<git-common-dir>/ctx-merge.lock`, общей для всех worktree одного репозитория.
- В `cmd/ctx-agent/worktree.go` добавляется команда `ctx-agent worktree audit [-stale-after 72h] [-prune]` для отчёта по устаревшим деревьям и опциональной безопасной очистки `SafeToPrune`.

## Impact

Изменения затрагивают компоненты C4 `gitcheck` (`internal/gitcheck/worktree_ops.go`, `internal/gitcheck/fastforward.go` и их тесты) и `agent` (`cmd/ctx-agent/worktree.go`, `cmd/ctx-agent/main.go`, `cmd/ctx-agent/worktree_test.go`). Схема PostgreSQL, HTTP-маршруты `ctx-desk` и веб-интерфейс Почты не изменяются.

По умолчанию `ctx-agent worktree audit` работает в режиме только чтения; флаг `-prune` удаляет строго `SafeToPrune` и никогда не использует принудительное удаление (`--force`) для грязных или несмерженных деревьев. Проверка охватит сценарий с 3 worktree (смерженное чистое, грязное, несмерженное) и параллельные вызовы `FastForward` с сериализацией через `flock`.

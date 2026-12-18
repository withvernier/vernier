---
task: CTX-188
adrs: [ADR-0001, ADR-0006]
---
# Привязка run_check_outcome и submit -evidence к точному git write-tree SHA (in-toto)

## Why

Сейчас `run_check_outcome` и `submit -evidence` фиксируют только SHA коммита (`code_sha` / `sha`), но не фиксируют криптографический отпечаток точного дерева файлов (`git write-tree` / `commit^{tree}`). Из-за этого между прогоном Stop-gate проверок и коммитом (или при подмене дерева) возможен разрыв между фактически проверенным состоянием файлов и поданным на приёмку коммитом.

## What Changes

- Добавить в `internal/gitcheck/tree.go` функции `WorktreeTreeSHA(ctx, root)` (вычисляет `git write-tree` рабочей копии через временный `GIT_INDEX_FILE` без изменения `.git/index` пользователя) и `CommitTreeSHA(ctx, sha)` (`git rev-parse <sha>^{tree}`).
- Добавить поле `tree_sha` в `openspec.ScenarioEvidence` (`internal/openspec/evidence.go`, включается в digest доказательств), в таблицу `run_check_outcome` (`ALTER TABLE run_check_outcome ADD COLUMN IF NOT EXISTS tree_sha text NOT NULL DEFAULT ''` в `internal/desk/migrations.go`) и в `POST /api/hook/check-outcome` (`internal/desk/hook_checks.go`).
- В `internal/agentcli/hook.go` и `internal/agentcli/cmd_write.go` автоматически вычислять и передавать `tree_sha` при записи исходов проверок и при `submit -evidence`.
- В `internal/desk/work.go` (`presentResult`) и `internal/desk/evidence.go` сверять `tree_sha` доказательств и последних записей `run_check_outcome` для запуска с точным `CommitTreeSHA(c.SHA)` подаваемого коммита и отклонять подачу при расхождении.

## Impact

Затронутые компоненты C4: `gitcheck`, `spec-catalog`, `desk`, `agent`, `model`. Обратная совместимость: поле `tree_sha` опционально для старых клиентов, а при его наличии (или наличии `tree_sha` в `run_check_outcome`) действует строгая проверка совпадения дерева.

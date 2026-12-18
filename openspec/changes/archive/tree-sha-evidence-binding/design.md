# Проектирование: Привязка проверок и доказательств к точному git write-tree SHA

## Контекст

Принцип *in-toto* требует, чтобы аттестация прохождения тестов была криптографически привязана к точному дереву исходных файлов, а не только к текстовому утверждению или внешнему коммиту.

## Решения

1. **Безопасный расчёт `WorktreeTreeSHA` (`internal/gitcheck/tree.go`):**
   - Создаётся временный файл индекса (`os.CreateTemp("", "ctx-tree-index-*")`), удаляемый сразу после вызова.
   - С `GIT_INDEX_FILE=<tmp>` выполняются `git read-tree HEAD` (если `HEAD` существует), `git add -A` и `git write-tree` в `root`. Реальный `.git/index` рабочей копии не изменяется.
   - `CommitTreeSHA(ctx, sha)` вызывает `git rev-parse --verify <sha>^{tree}` и возвращает точный 40/64-символьный hex SHA дерева коммита.
2. **Хранение и передача `tree_sha`:**
   - В `internal/desk/migrations.go` выполняется идемпотентный `ALTER TABLE run_check_outcome ADD COLUMN IF NOT EXISTS tree_sha text NOT NULL DEFAULT ''` (без ломки версий goose `[1 2]`).
   - `POST /api/hook/check-outcome` принимает опциональный `tree_sha`, валидирует его по `gitSHAPattern` и сохраняет в `run_check_outcome`.
   - `openspec.ScenarioEvidence` получает опциональное поле `TreeSHA string` (участвует в `evidenceDigest` и `saveScenarioEvidence`).
3. **Сверка при `submit` (`internal/desk/work.go`):**
   - Для задачи с кодом вычисляется `commitTree, err := r.CommitTreeSHA(ctx, c.SHA)`.
   - Если в переданном `evidence` указан `tree_sha` и он не равен `commitTree`, `presentResult` отклоняет подачу с явной ошибкой.
   - Если для активного запуска (`c.Run`) в `run_check_outcome` имеются записи с непустым `tree_sha` и последний пройденный `tree_sha` отличается от `commitTree`, `presentResult` отклоняет подачу с указанием ожидаемого и фактического `tree_sha`.

## Риски и компромиссы

- Вычисление `git add -A` во временном индексе учитывает `.gitignore`, поэтому игнорируемые артефакты (`node_modules`, `.ctx-*`) не искажают `tree_sha`, совпадая с тем деревом, которое попадёт в коммит.

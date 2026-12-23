# Рецепт: Восстановление после ошибок

Быстрая таблица симптомов и команд восстановления. Сначала читай `remediation.next_cmd` в ответе CLI.

| Ошибка / симптом | Причина | Восстановление |
|---|---|---|
| `409` / `снимок устарел` | Ревизия изменилась | Перечитай `brief`/`show VRN-N`, возьми новый `rev` и повтори 1 раз |
| `tree_sha` (нет прогона) | Нет `check-outcome` для `HEAD` | Запусти `evaluate -ref HEAD -scenario "<CHECK>" -cmd "<cmd>"` в worktree (`outcome_recorded: true`) |
| `outside allowed_paths` | Файл вне `-path` части | Не обходи хук: `discover -title "..." -body "..." -path <p>` или `ask` и стоп |
| `dirty_after_eval` | `-cmd` изменил worktree | Вынеси tmp/кеш в `/tmp` или `t.TempDir()`, перекоммить и повтори `evaluate` |
| `ErrTaintBlocked` (`403`) | Запуск/линия под taint | Стоп правок; `progress VRN-N -rev "$REV" -part R1 -body "..."`, жди `endorse_run` |
| `checks_due` | Нет `-evidence` или `-check` | Прогони `evaluate -ref HEAD` по всем `-check` и пересдай с `-evidence -` |
| `test-guard` `assertions_reduced` after a split | Counts are per test name | Keep the original assertions under that test name and rerun the guard |
| Check also fails on `main` | Pre-existing failure | Confirm the same failure on the unchanged base with a targeted check. Report the SHA and failure via `progress` and `friction` and request a scope decision if blocked |
| `mergeBlocked`/`dirtyPaths` | Грязный чекаут/конфликт | Проверь `show VRN-N`, не трогай чужой `main`; в worktree: `merge-sync` (`--continue`/`--abort`) |
| `нет приёмки коммита <sha>` на `start` | На ветке есть коммит до `start` | Откати ветку на `main` (или принятую базу), вызови `vrn agent start`, затем `git cherry-pick <sha>` |
| `CheckDiff(base, HEAD)` после rebase | База `run.BaseSha` разошлась | `vrn agent stop`, `git reset --hard main`, `vrn agent start` (новый `run`), перенеси правки |
| `connection refused` к `vrn-desk` | Desk перезапустился/сменил порт | Проверь активный порт (`lsof` / повтор после старта) и перезапусти `vrn agent watch` |
| Legacy `checks_due` после `-impact` | Текст `-row` не изменился | Уточни текст `-row` с `-impact R1` (сброс версии в `stale`), пересдай `evaluate` + `submit -evidence -` |

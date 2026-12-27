# Восстановление после ошибок

Сначала читай `remediation.next_cmd` в ответе `vrn agent`.

| Симптом | Причина | Восстановление |
|---|---|---|
| `409` / устарел снимок | Сменилась ревизия | Обнови `brief`/`show -compact`, повтори 1 раз |
| `tree_sha` | Нет прогона `HEAD` | `evaluate -ref HEAD -scenario "<C>" -cmd "<cmd>"` (`outcome_recorded: true`) |
| `outside allowed_paths` | Файл вне `-path` | `vrn agent discover` или `ask` и стоп (хук не обходи) |
| `PreToolUse` shell/scope | Вне worktree, отн. путь `vrn`, `VAR=$(...)` в read-only, цепочка `git worktree add` | `vrn agent` (абс. путь), standalone `git worktree add`, в памяти; в `zsh` — `printf '%s'` |
| `coedit_conflict` | Файл изменён на диске | Перечитай файл и повтори правку |
| `hold_active=true` | Активен hold | Read-only; стоп правок, жди снятия (`wait`/`watch`) |
| `Stop-gate` блокирует | Упал `.vrn/checks.json` (`when_changed`) или `task_attention` | Почини проверку (`check_outcome`) или закрой `attention list`/`resolve` |
| `PolicyLease` / `403` | Истёк/отозван lease (45s/60s, SSE) | Сверь `next -compact` и `check-write -all`, следуй `remediation.next_cmd` |
| `TrajectoryTracker` | Цикл отказов/правок | Прерви повторы, разбери причину или `ask` |
| `dirty_after_eval` | `-cmd` изменил worktree | Пиши артефакты тестов во временный каталог теста/память, перекоммить, повтори `evaluate` |
| `ErrTaintBlocked` (`403`) | Запуск под taint | Стоп правок; `progress ...`, жди `endorse_run` |
| `checks_due` | Нет `-evidence`/`-check` | `evaluate -ref HEAD` (`.evidence`) и `submit -evidence -` |
| `assertions_reduced` | Ослаблены проверки | Верни assertions под исходным именем, повтори `test-guard` |
| Сбой на `main` | Дефект базы | Подтверди на чистой базе, сообщи SHA в `progress` и `friction` |
| `mergeBlocked`/`dirtyPaths` | Конфликт/грязная копия | Не трогай чужой `main`; в worktree: `merge-sync -target <br>` (`--continue`/`--abort`) |
| Коммит до `start`/rebase | Разошлась `run.BaseSha` | `stop` -> `git reset --hard main` -> `start` -> `cherry-pick` |
| `connection refused` | Сменился порт Desk | Проверь порт и перезапусти `vrn agent watch` |
| Legacy `checks_due` (`-impact`) | `-row` не менялся | Уточни `-row` с `-impact R1`, повтори `evaluate` + `submit -evidence -` |

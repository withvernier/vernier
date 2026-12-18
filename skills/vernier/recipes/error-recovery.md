# Рецепт: Восстановление после ошибок

Быстрая таблица симптомов и точных команд восстановления. Сначала читай `remediation.next_cmd` в ответе CLI.

| Ошибка / симптом | Причина | Точная команда восстановления |
|---|---|---|
| `409` / `снимок устарел` | Ревизия `vrn-desk` изменилась между чтением и записью | Перечитай `vrn agent brief` или `vrn agent show VRN-N`, возьми новый `rev` и повтори команду 1 раз |
| `отсутствует зафиксированный прогон проверок (tree_sha)` | Нет записи `check-outcome` для `tree_sha` текущего `HEAD` | Запусти `vrn agent evaluate -ref HEAD -scenario "<CHECK>" -cmd "<cmd>"` из привязанного worktree; проверь `"outcome_recorded": true` |
| `path outside allowed_paths` | Файл не включён в `-path` утверждённой части | Не обходи хук. Оформи находку через `vrn agent discover -title "..." -body "..." -path <p>` или запроси расширение через `vrn agent ask` и остановись |
| `dirty_after_eval` | Команда `-cmd` изменила файлы внутри worktree при `evaluate` | Перенаправь временные файлы/кеш в `/tmp` или `t.TempDir()`, перекоммить при необходимости и повтори `evaluate` |
| `ErrTaintBlocked` (`403`) | Запуск или его линия (`wave`/`handoff`) помечены taint | Немедленно останови правки; запиши причину через `vrn agent progress VRN-N -rev "$REV" -part R1 -body "..."` и жди операторского `endorse_run` |
| `checks_due` | Часть сдана без `-evidence` или не закрыты все `-check` | Прогони `vrn agent evaluate -ref HEAD -scenario "<CHECK>" -cmd "<cmd>"` по каждому недостающему пункту и пересдай с `-evidence -` |
| `mergeBlocked` / `dirtyPaths` | В целевом чекауте грязные файлы или конфликт ветки | Проверь `vrn agent show VRN-N`. Не трогай чужой `main`. Для синхронизации ветки в своём worktree используй `vrn agent merge-sync [-branch main]` (далее `--continue` или `--abort`) |

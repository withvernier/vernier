## ADDED Requirements

### Requirement: Безопасный bootstrap `git worktree add` в `PreToolUse` на ветке `main`
Обработчик `PreToolUse` SHALL сохранять fail-closed запрет на любые правки файлов, `git commit`, `git checkout` и `git push` в защищённой ветке `main` без активного запуска, но SHALL допускать создание изолированного worktree в `.worktrees/` командой `git worktree add` для новой ветки, если оно не модифицирует файлы в `main`.

#### Scenario: Создание worktree через `git worktree add` допускается, а прямая запись в `main` блокируется
- **WHEN** агент на ветке `main` без активного запуска вызывает `git worktree add -b feat/vrn-1 .worktrees/vrn-1 HEAD`
- **THEN** `PreToolUse` разрешает создание изолированного worktree в `.worktrees/`, при этом любая попытка `edit_file`, `write_file` или `git commit` в `main` по-прежнему отклоняется fail-closed

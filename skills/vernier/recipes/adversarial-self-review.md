# Рецепт: Adversarial Self-Review перед `submit`

Применяй перед `submit` для A2/A3 или диффа `> 150` строк (`ADR-0025` «Без иллюзий»: только факты по реальному диффу).

```sh
git diff --stat <base>..HEAD && git diff <base>..HEAD
```

## Линза 1. Регрессии и границы

- Пустые/нулевые входы, границы коллекций, таймауты, отмена контекста, гонки.
- Ошибки не проглатываются и не подменяют отказ успехом.
- Совместимость контрактов (CLI-флаги, JSON-поля, HTTP-коды, форматы).
- `git diff --name-only <base>..HEAD` внутри `-path` (проверено `vrn agent check-write ... -all`), без временных файлов.

## Линза 2. Честность тестов

- Тесты проверяют реальный код и инвариант, а не заглушку.
- Есть хотя бы один негативный/граничный сценарий.
- Нет ослабленных assertions или `Skip` (`vrn agent test-guard -worktree`).

## Линза 3. Контракты, `-check`, Stop-gate и форма

- Каждый `-check` закрыт прогоном `vrn agent evaluate -ref HEAD` (`.evidence`/`.scenario_evidence`, `outcome_recorded: true`), без временных файлов вне worktree.
- Чистые `vrn agent arch check -reflexion -strict`, Stop-gate `.vrn/checks.json`, закрытые `task_attention` (`vrn agent attention list`/`resolve`).
- Потолки эрозии (`<= 600` строк/файл, `<= 120`/функцию через `arch check -erosion -base <base>`); при `>= 520` строках вынеси sibling-файл.

## Итог

- В пределах `-path` исправь до коммита и перезапусти проверки; вне `-path` — `vrn agent discover`.

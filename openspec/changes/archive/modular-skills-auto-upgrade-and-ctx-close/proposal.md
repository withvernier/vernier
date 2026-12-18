---
task: VRN-229
adrs: [ADR-0006, ADR-0010]
---
# Модульные навыки ctx-next (Progressive Disclosure), 3-way автообновление в vrn setup, drift-сигнал и vrn close

## Why

1. `vrn setup` сейчас не отличает штатное обновление бинарника от локальной правки файла навыка, требуя `--force` при каждой пересборке.
2. Монолитный `skills/vernier/SKILL.md` (~4K токенов) нагружает контекст каждой сессии редкими деталями и быстро отстаёт от новых CLI-команд (`evaluate`, `doctor -garden`, `remediation`, `close_task`).
3. Операторская команда `RunOperatorClose` (`vrn close`) ещё не подключена в корневой `cmd/ctx`.

## What Changes

- Перевести `skills/embed.go` на `//go:embed all:vernier` и разбить навык на компактное ядро `skills/vernier/SKILL.md` + 4 справочника `skills/vernier/references/{openspec-and-adr,verification-and-security,git-and-worktrees,inbox-and-watch}.md`.
- Добавить 3-way manifest (`~/.vernier/setup-state.json`) в `internal/agentcli/setup.go`: автоматическое обновление неизменённых пользователем файлов без `--force` (`status: upgraded`), явный `local_conflict` при локальной правке, флаг `--diff` и синхронизацию/очистку всей папки `skills/vernier/**`.
- Добавить быструю (<2 мс) проверку дрейфа навыка в `SessionStart` (`internal/agentcli/hook.go`) и тест паритета команд `internal/agentcli/skill_parity_test.go`.
- Пробросить операторскую подкоманду `vrn close` в `cmd/vrn/main.go`.

## Impact

Затронутый компонент C4: `agent`. Обратная совместимость `vrn setup --force` и `vrn doctor` сохранена.

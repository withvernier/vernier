---
task: VRN-228
adrs: [ADR-0005, ADR-0006, ADR-0007]
---
# Обновить документацию проекта (README, CHANGELOG, docs/agent.md, docs/c4.md) к релизу v0.1.0

## Why

Документация репозитория (`README.md`, `docs/agent.md`, `docs/c4.md`) отстала от фактического состояния `main` после внедрения разделения `vrn`/`vrn agent`, 5-событийных хуков, Decision Cockpit UI, `evaluate` по `tree_sha`, `doctor -garden`, `close_task`/`vrn close`, зон контекста, режима «День» и `ADR-0008..0012`, а `CHANGELOG.md` для релиза `v0.1.0` ещё не создан.

## What Changes

- Обновить `README.md` (обзор Decision Cockpit, `vrn`/`vrn agent`, 5-event hooks, OpenSpec + 12 ADR + 11 C4 компонентов, `evaluate`, `doctor -garden`, `close_task`/`vrn close`, зоны контекста, режим «День», быстрая установка через GitHub Releases / `install.sh` и портал GitHub Pages).
- Создать `CHANGELOG.md` с релизными заметками `v0.1.0`.
- Актуализировать `docs/agent.md` и `docs/c4.md` (11 компонентов C4 включая `security`, `eval`, `ctx-compare` и 12 ADR).

## Impact

Только документация (`README.md`, `CHANGELOG.md`, `docs/agent.md`, `docs/c4.md`). Код, БД и UI не изменяются.

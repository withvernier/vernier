---
task: VRN-284
adrs: [ADR-0018]
---
# Полный жёсткий ребрендинг системы в Vernier (`vrn`)

## Why

Рабочее имя `Vernier` (`sdd-harness-next`) создаёт путаницу с внешним `CTX Hub` и не отражает продуктовую сущность системы — прецизионного локального SDD-харнесса и Decision Cockpit со скользящим столом Sliding Desk и графом реальности `RealityGraph`. В соответствии с [ADR-0018](../../../docs/adr/ADR-0018-vernier-rebrand.md) выполняется жёсткий ребрендинг без legacy-алиасов в **Vernier** (`vrn` / `vrn-desk` / `vrn-agent` / `vrn-compare`), включая префикс задач `VRN-N`, каталог данных `~/.vernier`, переменные `VRN_*`, заголовки `X-VRN-*`, Go-модуль `vernier` и репозиторий `withvernier/vernier`.

## What Changes

- **R1 (Контракт и ADR):** создать `docs/adr/ADR-0018-vernier-rebrand.md`, обновить `docs/adr/README.md` и зафиксировать спецификацию изменения `openspec/changes/rebrand-vernier/`.
- **R2 (Go-ядро, CLI, БД, хуки и OpenSpec):**
  - Переименовать `go.mod` в `module vernier` и все Go-импорты `sdd-harness-next/...` → `vernier/...`.
  - Переименовать `cmd/ctx` → `cmd/vrn`, `cmd/vrn-desk` → `cmd/vrn-desk`, `cmd/vrn-agent` → `cmd/vrn-agent`, `cmd/vrn-compare` → `cmd/vrn-compare`.
  - Перевести без legacy-алиасов `CTX_*` → `VRN_*`, `X-VRN-*` → `X-VRN-*`, `~/.vernier` → `~/.vernier` (`~/.vernier-demo`), `.vrn` → `.vrn`, хуки `"vernier"` → `"vernier"`, `~/.codex/rules/vrn.rules` → `~/.codex/rules/vrn.rules`, `skills/vernier/` → `skills/vernier/`.
  - Перейти на префикс задач `VRN-N` с SQL-миграцией `internal/desk/sql/migrations/015_rebrand_vrn_task_keys.sql` и регенерацией `sqlc` (`make sqlc`).
  - Разрешить безопасный bootstrap `git worktree add` в `PreToolUse` для штатного запуска утверждённой части из корня репозитория.
  - Обновить `openspec/architecture.yaml`, `openspec/specs/`, `openspec/config.yaml`, `openspec/README.md`, `Makefile`, `Dockerfile`, `docker-compose.yml`, `start.command`, `.gitignore`, `.github/workflows/`, `scripts/`, `experiments/` и все Go-тесты.
- **R3 (Web UI, OpenAPI/Orval и E2E):**
  - Ребрендинг `web/` и `e2e/` в **Vernier Sliding Desk**, минималистичный SVG-знак нониуса, переход на `X-VRN-*` и `VRN-N`.
  - Исправить отображение кнопки L4-слияния поверх карантинного баннера OOB `Git · main` и добавить возможность снять случайное утверждение (`claim`).
  - Перегенерировать OpenAPI 3.1 / Orval (`web/src/api/generated/`) и встроенный бандл `internal/desk/ui/`.
- **R4 (Документация, VitePress и PDF):**
  - Обновить `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `docs/`, портал `docs-site/` (`make pages`) и печатные PDF (`docs/print/` → `output/pdf/vernier-*.pdf`, `make pdfs`, `make test-pdfs`) со ссылками на `withvernier/vernier`.

## Impact

Затронуты все 11 компонентов C4 в `openspec/architecture.yaml` (`mail-ui`, `agent`, `desk`, `spec-catalog`, `security`, `ctx-compare`, `gitcheck`, `eval`, `jira`, `viking`, `model`), миграции PostgreSQL 17, CLI/хуки, веб-приложение `web/`, портал `docs-site/` и печатные PDF.

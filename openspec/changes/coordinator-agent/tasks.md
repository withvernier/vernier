# Tasks: Агент-Координатор (Chief of Staff)

## P1 · Архитектура, OpenSpec и встроенный справочник навыка (VRN-369 R1)
- [x] Добавить `docs/adr/ADR-0021-chief-coordinator-and-quarantined-intake.md` и обновить индекс `docs/adr/README.md`.
- [x] Создать пакет `openspec/changes/coordinator-agent/` (`proposal.md`, `design.md`, `tasks.md`, дельты `specs/{agent-inbox,context-sources,work-review}/spec.md`).
- [x] Синхронизировать `openspec/architecture.yaml`: выделить компонент `coordinator`, связи `desk -> coordinator` / `coordinator -> executor` и трассы.
- [x] Добавить справочник `skills/vernier/references/coordinator-chief.md`, проиндексировать в `skills/vernier/SKILL.md` и закрепить проверку в `skills/embed_test.go`.
- [x] Проверить `vrn agent spec validate`, `vrn agent spec validate coordinator-agent`, `vrn agent arch check -reflexion -strict`, `go test ./skills/... ./internal/agentcli/...`.

## P2 · Слой БД (`sqlc`) и Event Coalescer
- [ ] Добавить миграцию `internal/desk/sql/migrations/019_coordinator_chief_and_intake.sql` и запросы `internal/desk/sql/queries/coordinator_chief.sql`; сгенерировать `internal/desk/dbgen/` через `make sqlc`.
- [ ] Проверить `TestNoInlineSQLInDeskGoFiles` и миграционные тесты PostgreSQL 17.
- [ ] Реализовать `internal/coordinator/coalescer.go` (приоритеты `P0..P3`, адаптивное окно дебаунса, дедупликация, `state_digest` quiet guard и скользящий Intervention Budget) с табличными unit-тестами.

## P3 · Контур 1: Quarantined Intake Spoke (Map-Reduce, 0 тулов)
- [ ] Реализовать `internal/coordinator/intake.go` (чанкинг `<= 8 KiB`, 0-tool профиль запуска, Map-Reduce агрегация, JSON Schema валидация).
- [ ] Интегрировать предочистку и повторную проверку `internal/security.AuditText` + хранение `coordinator_intake_job` в `internal/desk/`.
- [ ] Покрыть тестами: отклонение prompt injection (`failed_validation`), запрет инструментов, наследование `confidentiality = 'private'` и неизменность `integrity = 'untrusted'`.

## P4 · Контур 2: Chief Per-Turn CLI Resume, Action Cards и Huma v2 API
- [ ] Добавить поддержку флагов `--resume` / `exec resume` и fallback-compaction в `internal/coordinator/` и `internal/desk/coordinator_chief.go`.
- [ ] Реализовать сборщик `CoordinatorTurnPacket <= 16 KiB` с фильтрацией `private` и запретом сырых недоверенных тел.
- [ ] Реализовать Huma v2 маршруты `/api/coordinator/chief/*`, `/api/coordinator/cards*`, `/api/coordinator/intake*` и SSE-события (`coordinator_turn`, `coordinator_card`, `coordinator_intake`) со строгой проверкой `IsOperator()` (`403` для `agent`/`connector`).
- [ ] Подключить маршрутизацию `POST /api/coordinator/cards/{id}/decide` (`accept`/`edit`) в Контур 3 (`MWIS` + `DeskCoordinatorSupervisor`) с проверкой свежести `expected_state_digest` (`409 Conflict`).

## P5 · Sliding Desk UI и визуальная верификация
- [ ] Добавить секцию Action Cards, статус Chief-сессии и кнопку Wake/Reset в Sliding Desk с соблюдением Risk-Proportional Disclosure (без LLM confidence %, с `foil` для `high`-риска).
- [ ] Проверить вёрстку в headless Chrome (`1440px`/`1024px`/`390px`, light/dark) и выполнить `make test-web`.

## P6 · Сквозная верификация и консолидация знаний
- [ ] Прогнать `vrn agent evaluate`, `vrn agent test-guard`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion`, `vrn agent audit`.
- [ ] После L4-слияния перенести дельты в `openspec/specs/` (`promote`) и архивировать изменение через `vrn agent spec archive coordinator-agent`.

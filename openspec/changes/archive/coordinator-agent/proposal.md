---
task: VRN-369
adrs: [ADR-0021]
---

# Трёхконтурная архитектура Агента-Координатора (Chief of Staff)

## Why

Существующий детерминированный координатор (`internal/schedule` + `internal/desk/coordinator.go` + `DeskCoordinatorSupervisor`) управляет очередью `coordinator_dispatch`, но не выполняет смысловой разбор внешних писем/инцидентов, схлопывание потоков событий и формирование структурированных развилок для оператора. Подключение одного долгоживущего LLM-агента с полными инструментами нарушает границы доверия (prompt injection из внешних `.eml`/Jira/MCP), вызывает шторм SSE-реакций, деградацию контекста и риск обхода MWIS и гейтов L1–L4.

## What Changes

- Зафиксировать [ADR-0021](../../../docs/adr/ADR-0021-chief-coordinator-and-quarantined-intake.md) и спецификацию трёхконтурной архитектуры Агента-Координатора:
  1. **Контур 1 — Quarantined Intake Spoke:** изолированный разбор недоверенных входов с `0` инструментов, Map-Reduce чанкингом (`<= 8 KiB`), схемной валидацией `IntakeBrief`, сканированием `internal/security.AuditText` и строгими метками двумерного IFC (`integrity = 'untrusted'`, `confidentiality ∈ {'public', 'private'}`).
  2. **Контур 2 — Event Coalescer + Эфемерный синтез + Chief Coordinator + Action Cards:** дебаунс и дедупликация SSE-событий с приоритетами `P0..P3` и Intervention Budget (`10–18%`), компактный `CoordinatorTurnPacket <= 16 KiB`, выполнение ходов Chief через Per-Turn CLI Resume (`cli_session_id` + compaction), Progent-границы (`X-VRN-Actor: agent`) и структурированные **Action Cards** с проверкой `state_digest` и контрастивной альтернативой (`foil`).
  3. **Контур 3 — Детерминированный MWIS + `DeskCoordinatorSupervisor`:** единственная точка исполнения диспатчей, валидирующая совместимость путей, `max_parallel`, `wave_budget`, `taint` и `FailFastBreaker`.
- Определить схему БД PostgreSQL 17 (`019_coordinator_chief_and_intake.sql`, `sqlc`) для `coordinator_session`, `coordinator_turn`, `coordinator_action_card`, `coordinator_intake_job` и новых настроек `coordinator_settings`, а также operator-only Huma v2 HTTP/SSE API (`/api/coordinator/chief/*`, `/api/coordinator/cards*`, `/api/coordinator/intake*`).
- Выделить компонент `coordinator` (`internal/coordinator`) и добавить C4-трассы в `openspec/architecture.yaml`.
- Встроить операционный справочник `skills/vernier/references/coordinator-chief.md` через `skills/embed.go`, проиндексировать его в `skills/vernier/SKILL.md` и закрепить проверку в `skills/embed_test.go`.

## Impact

- Затронутые компоненты C4: `coordinator`, `desk`, `model`, `agent`, `ui-hq`, `ui-api`, `ui-desk`, `security`, `gitcheck`, `spec-catalog`.
- На текущем этапе (`VRN-369 R1`) меняются только контрактные артефакты (ADR-0021, OpenSpec `coordinator-agent`, `openspec/architecture.yaml`) и встроенный справочник навыка (`skills/vernier/references/coordinator-chief.md`, `skills/vernier/SKILL.md`, `skills/embed_test.go`); миграция БД и рантайм-реализация вынесены в последующие этапы `tasks.md`.

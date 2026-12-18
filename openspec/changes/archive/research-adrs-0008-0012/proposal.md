---
task: VRN-223
adrs: [ADR-0005]
---
# Добавить ADR-0008..ADR-0012 по научным основам 2024–2026

## Why

По результатам анализа ~55 рецензируемых публикаций и препринтов 2024–2026 гг. (SE-агенты, SDD/OpenSpec, контекст и агентная память, HITL UX и IFC-безопасность) необходимо зафиксировать 5 целевых архитектурных решений (`ADR-0008` — `ADR-0012`) в `docs/adr/` как основу дальнейшего развития Vernier.

## What Changes

- Добавить файлы в статусе `proposed`:
  - `docs/adr/ADR-0008-isolated-eval-pbt-and-retrace.md`
  - `docs/adr/ADR-0009-spec-traceability-ambiguity-and-decay.md`
  - `docs/adr/ADR-0010-context-folding-and-bitemporal-memory.md`
  - `docs/adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md`
  - `docs/adr/ADR-0012-risk-proportional-decision-cockpit.md`
- Зарегистрировать `ADR-0008` — `ADR-0012` в `docs/adr/README.md` и проверить `vrn agent spec validate`, `vrn agent adr list` и `vrn agent arch trace ADR-0008..ADR-0012`.

## Impact

Затронутый компонент C4: `spec-catalog` (каталог знаний `docs/adr/`). Код, сервер и схема БД не изменяются.

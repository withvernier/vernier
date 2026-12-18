---
task: VRN-406
adrs: [ADR-0024]
---

# Agent DX без иллюзий, устранение Harness Tax и регулятор автономии (LOA 5–7)

## Why

Форензика 81 реального dispatch-лога, три архитектурных аудита Agent DX и рецензируемая литература (SWE-agent ACI NeurIPS 2024; Harness Tax / Squeez / TRIM 2025–2026; Bainbridge 1983; Parasuraman, Sheridan & Wickens 2000; Parasuraman & Manzey 2010; Mitchell, Ghosh & Passi arXiv:2608.23642) выявили четыре группы системных узких мест:
1. **Harness Tax (Опора A / W1):** многокилобайтные JSON-дампы `arch trace`/`erosion`/`reflexion`/`brief`/`context --tier l0`, неполный полиглотный охват `includeInErosionTree`, отсутствие `-base main` в промпте, тихий `exit-0-без-submit` без `retry cap = 2`, ложные отказы `check-write` на путях `dir/` и отсутствие APFS CoW для `web/node_modules` под `.gitignore`.
2. **Трение ACI и хуков (Опора B / W3):** отсутствие единой команды `vrn agent verify`, тесный таймаут `evaluate` без многосценарного режима и `submit --eval-cmd`, глобальный OCC `-rev` (ложные `409` между параллельными задачами), многословные отказы хуков с упоминанием запрещённого `vrn pair`, а также дефекты `StopGate` и `agy TrajectoryTracker`.
3. **Медленные тесты PG17 и «холодный» Turn-1 (Опора C / W2):** отдельный `initdb`+`pg_ctl` на каждый тест `internal/desk` с риском зомби-процессов `postgres` и 3–5 холостых ходов разведки на старте диспатча.
4. **Отсутствие градуированной автономии (Опора D / W4):** бинарный ручной approve при росте флота провоцирует *automation complacency*, тогда как неконтролируемое автослияние нарушает *Ironies of Automation*. Необходим серверный регулятор **Autonomy Dial (LOA 5–7)** с 10% выборочным аудитом и 15-секундным окном вето / Undo.

## What Changes

- Зафиксировать [ADR-0024](../../../docs/adr/ADR-0024-agent-dx-and-risk-proportional-autonomy.md) с четырьмя опорами (W1–W4), актуальными C4-компонентами (`ui-hq`, `ui-desk`, `ui-api`, `macos-shell`, без удалённого `mail-ui`) и научными основаниями, а также зарегистрировать `ADR-0024` в `docs/adr/README.md` (24 ADR).
- Определить архитектурный дизайн (`design.md`), волновой план внедрения (`tasks.md`, W0–W4) и проверяемые дельта-спецификации по возможностям `spec-governance`, `agent-inbox`, `worktree-git` и `work-review`.

## Impact

- Затронутые существующие компоненты C4: `agent`, `desk`, `coordinator`, `spec-catalog`, `gitcheck`, `eval`, `ui-hq`, `ui-desk`, `ui-api`, `macos-shell`, `model`.
- Новых C4-компонентов и новых рёбер в `openspec/architecture.yaml` не требуется.
- На этапе W0 (`VRN-406`) изменяются только документы ADR и OpenSpec (`docs/adr/ADR-0024-agent-dx-and-risk-proportional-autonomy.md`, `docs/adr/README.md`, `openspec/changes/agent-dx-and-autonomy-dial/`).

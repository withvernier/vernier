---
task: VRN-395
adrs: [ADR-0023]
---

# Crash-Only устойчивость, телеметрия `skill_sha`, честный friction и карантинный research

## Why

Три параллельных аудита кодовой базы Vernier и обзор рецензируемой литературы выявили три системных пробела:
1. При внезапном обрыве, рестарте `vrn-desk` или сне macOS отсутствуют `wal_sync_method = fsync_writethrough` и `WriteFileDurable` (`F_FULLFSYNC` + `fsync(parentDir)`), защита `postmaster.pid` от PID-recycling, единый startup reconcile в `desk.Open()` до старта HTTP/SSE (включая завершение живых PGID до освобождения `work_run`, очистку stale git locks, `coordinator_turn`/`coordinator_intake_job`/`desk_commands`), атомарный `resumed_by_dispatch_id`, монотонный watchdog, детерминированный `sessionSecret` и `projectKey`-изоляция `localStorage`.
2. Парсеры `claude_jsonl`/`agy`/`codex_jsonl` подвержены двойному подсчёту `assistant + result`, телеметрия не фиксирует `skills.SkillSHA256()`, отсутствуют объективный журнал `harness_event`, blameless-канал `vrn agent friction` со скрытой от агента сверкой и защита знаменателя `Intervention Budget` от Goodhart-инфляции.
3. Нет карантинного 2D IFC канала (CaMeL/FIDES) к научным API (arXiv/OpenAlex) с офлайн-кэшем PG17 FTS и Citation Grounding Gate, а агентам недоступны компактные полиглотные AST-команды `vrn agent code map|outline|refs|impact` поверх `internal/langast`.

## What Changes

- Зафиксировать [ADR-0023](../../../docs/adr/ADR-0023-crash-only-durability-telemetry-friction-and-research.md) с инвариантами всех трёх опор, картой SQL-миграций 021–024, анти-эрозийным разбиением sibling-файлов и научными основаниями, а также зарегистрировать ADR-0023 в `docs/adr/README.md` (23 ADR).
- Определить архитектурный дизайн (`design.md`), поэтапный план внедрения (`tasks.md`, этапы C1–C4) и проверяемые дельта-спецификации по возможностям `worktree-git`, `agent-inbox`, `context-sources` и `spec-governance`.

## Impact

- Затронутые существующие компоненты C4 (Stage 0): `desk`, `coordinator`, `agent`, `spec-catalog`, `security`, `gitcheck`, `ui-hq`, `ui-api`, `ui-desk`, `model`.
- Планируемые изменения C4 на этапах реализации: выделение `skill-catalog` (`code: [skills]`) на этапе C2 и добавление `research` (`code: [internal/research]`) + внешней системы `scholarly-apis` (`desk -> research -> security`, `research -> scholarly-apis`) на этапе C3; `vrn agent code` не добавляет новых C4-рёбер.
- На текущем этапе (`Stage 0`) изменяются только документы ADR и OpenSpec (`docs/adr/ADR-0023-...md`, `docs/adr/README.md`, `openspec/changes/crash-only-self-improving-harness/`).

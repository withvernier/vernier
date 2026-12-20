# Tasks: Crash-Only устойчивость, телеметрия `skill_sha`, честный friction и карантинный research

## Stage 0 · ADR-0023 и OpenSpec-изменение (VRN-395)
- [x] Добавить `docs/adr/ADR-0023-crash-only-durability-telemetry-friction-and-research.md` с инвариантами всех трёх опор, картой миграций 021–024, анти-эрозийным разбиением sibling-файлов и ссылками на рецензируемую литературу.
- [x] Зарегистрировать `ADR-0023` в `docs/adr/README.md` (23 ADR: 11 `accepted`, 12 `proposed`).
- [x] Создать пакет `openspec/changes/crash-only-self-improving-harness/{proposal.md,design.md,tasks.md,specs/*/spec.md}`.
- [x] Проверить `vrn agent spec validate crash-only-self-improving-harness`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion`, `vrn agent test-guard -worktree` и `vrn agent evaluate -ref HEAD`.

## C1 · Crash-Only устойчивость и 100% восстановление
- [x] Добавить миграцию `021_crash_only_reconcile_and_resume.sql` (`resumed_by_dispatch_id`, `process_started_at`, поля reconcile) и перегенерировать `sqlc` (`make sqlc`).
- [x] Реализовать `internal/desk/durable_fs*.go` (`WriteFileDurable` с `F_FULLFSYNC` + `fsync(parentDir)`), `wal_sync_method = fsync_writethrough` на `darwin` и `internal/desk/pg_pidguard*.go` (3-факторная защита `postmaster.pid`).
- [x] Реализовать `internal/desk/startup_reconcile.go` в `desk.Open()` до старта HTTP/SSE: завершение живых PGID до освобождения `work_run`, очистка stale git lock-файлов, reconcile `coordinator_dispatch`/`coordinator_turn`/`coordinator_intake_job`/`desk_commands`.
- [x] Реализовать `internal/desk/coordinator_resume.go` (атомарный CAS `resumed_by_dispatch_id` и fallback при ошибке `--resume`), монотонный `RunWatchdog`, строгий порядок `App.Close()` до `db.Close()`, детерминированный `sessionSecret`, `vrn-workspace-v2:<projectKey>` в UI и `macos/Sources/DeskLifecycleMonitor.swift`.
- [x] Прогнать краш-тесты `go test -race ./internal/desk/... ./internal/coordinator/...` и `TestNoInlineSQLInDeskGoFiles`.

## C2 · Самооптимизация харнеса без Goodhart-гейминга
- [x] Добавить миграции `022_telemetry_skill_sha_and_harness_events.sql` и `023_blameless_friction_and_improvement_cards.sql`, `sqlc`-запросы и `make sqlc`.
- [x] Реализовать `internal/coordinator/usage_accumulator.go` (дедупликация `assistant + result`, `cache_read_tokens`/`cache_creation_tokens`), `skills/checksum.go` (`SkillSHA256()`) и выделить C4-компонент `skill-catalog` в `openspec/architecture.yaml`.
- [x] Реализовать `internal/desk/harness_telemetry.go`, `internal/desk/harness_friction.go`, `cmd/vrn-agent/friction.go` (скрытие `corroboration_status` от агента, защита знаменателя `Intervention Budget`, карточка `harness_improvement` → L1-предложение).
- [x] Реализовать `internal/desk/metrics_prometheus.go` (`GET /metrics` с allowlist лейблов), когортные запросы PG17 и локальный экспорт `OTel GenAI JSONL`.
- [x] Прогнать тесты анти-Goodhart, кардинальности `/metrics`, когорт и `arch check -reflexion -strict -erosion`.

## C3 · Карантинный канал научного знания (`research`)
- [x] Добавить миграцию `024_quarantined_research_cache.sql` (`research_paper` с FTS `tsvector` + GIN, `research_query_log`, `research_citation`) и `make sqlc`.
- [x] Создать пакет `internal/research` (`client.go`, `ssrf_guard.go`, `arxiv.go`, `openalex.go`, `sanitize.go`) и зарегистрировать C4-компонент `research` + `scholarly-apis` (`desk -> research -> security`, `research -> scholarly-apis`).
- [x] Реализовать `internal/desk/research_service.go`: двухпроходную санитизацию `security.AuditText`, `abstract <= 1200`, офлайн-кэш PG17 FTS, эфемерные ходы Шефа и Citation Grounding Gate.
- [x] Прогнать security-тесты SSRF/DNS-rebinding/редиректов/XXE/DoS, санитизации и Citation Grounding Gate.

## C4 · Полиглотный глубокий анализ кода (`vrn agent code`)
- [x] Реализовать `internal/langast/{code_map,code_refs,code_impact}.go` и `cmd/vrn-agent/code.go` (`vrn agent code map|outline|refs|impact`) в составе `spec-catalog` без добавления новых C4-рёбер.
- [x] Прогнать полиглотные тесты `go test -race ./internal/langast/... ./cmd/vrn-agent/...` и проверить `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

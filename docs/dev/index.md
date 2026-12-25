# Руководство разработчика Vernier

Добро пожаловать в инженерный раздел **Vernier** — локального Spec-Driven Development (SDD) harness и Sliding Desk Decision Cockpit на Go 1.26, PostgreSQL 17, React 19 + Vite 6 + Tailwind v4 (OKLCH) и VitePress.

Этот раздел описывает устройство кодовой базы, повседневный цикл разработки, HTTP/SSE/MCP контракты и кодогенерацию Orval, 5-событийные хуки безопасности, политику проверок 3-way слияния и архитектуру веб-интерфейса.

## Полный жизненный цикл задачи в Vernier

```mermaid
sequenceDiagram
    autonumber
    participant Dev as Разработчик
    participant Desk as vrn-desk (PG17)
    participant Agent as Агент / Worktree
    participant Hook as vrn hook
    participant Git as Git / Evaluator

    Agent->>Desk: brief / next / context (X-VRN-Actor: agent)
    Desk-->>Agent: Субъектная проекция, rev и ограничения
    Agent->>Desk: plan VRN-N -path ... -change slug
    Desk-->>Dev: Письмо A2 в Почте (SSE /api/events)
    Dev->>Desk: Утвердить план (POST /api/action, approve)
    Agent->>Desk: start VRN-N -part R1 -branch feat/vrn-N
    Agent->>Hook: pre_tool (shell / write JSON)
    Hook->>Desk: POST /api/check-write (пути, taint, периметр)
    Hook-->>Agent: allow / deny (+ co-edit и gitleaks)
    Agent->>Git: vrn agent evaluate (detached tree_sha)
    Git-->>Agent: dirty_after_eval=false, evidence_sha256
    Agent->>Hook: stop (Stop-gate -> POST /api/check-outcome)
    Agent->>Desk: submit -sha HEAD -evidence (CheckDiff + test-guard)
    Dev->>Desk: Приёмка A2 и слияние A4 (POST /api/git/merge)
    Desk->>Git: Локальный fast-forward / 3-way merge-tree в main
```

## Карта инженерных руководств

| Раздел | О чём документ |
| :--- | :--- |
| **[Карта кодовой базы](codebase.md)** | Модульная раскладка пакетов Go после `ADR-0031` (`cmd/`, `internal/desk/*`, `internal/agentcli/*`, `internal/openspec/*`, `rag`, `coordinator`, `i18n`, `langast`, `research`, `schedule`, `vernieruri`, `runtimeconfig`, `projectid`, `codexrules`, `scripts/pagesgen/`, `scripts/loopmine/`), навыки `skills/vernier/`, Sliding Desk UI (`web/src/`), `macos/` (`macos-shell`) и VitePress-портал (`docs-site/`). |
| **[Локальная разработка](development.md)** | Установка PostgreSQL 17, общий тестовый кластер (`VRN_TEST_PG_SOCKET`), цели `Makefile`, запуск `vrn-desk` (`--mode=local\|remote`), тесты Go `-race`, Web UI (`tsc`, `vite build`, `bun test`, `i18n-parity.test.ts`), генерация OpenAPI/Orval, `make pages`, Chrome CDP, `vrn doctor -garden`, `arch check -reflexion -strict` и `-erosion`. |
| **[HTTP API, SSE и MCP](api-and-mcp.md)** | Все реальные маршруты `vrn-desk` (`RouteRegistry` + deny-by-default ACL в `internal/desk/routes/`, Huma v2 + Chi, OpenAPI 3.1, Orval), режимы `--mode=local\|remote` (`ADR-0050`), `GET /api/state?mode=summary`, `GET /api/actionability` (`ADR-0060`) и детальные `/api/{tasks,letters,reviews}/{id}`, `ResolvePrincipal` (`ADR-0013`), ортогональные оси автономности и `A0-A4` (`/api/coordinator/autonomy*`, `ADR-0046`, `ADR-0048`), live SSE-стрим Chief Coordinator, встроенный RAG (`/api/rag/*`, `ADR-0026`), внешние сигналы `/api/signals/*` (`ADR-0054`), импорт трасс `/api/trace/import` (`ADR-0049`), онбординг (`/api/onboarding/*`, `ADR-0030`), идемпотентность `command_id`, разделённый SSE `/api/events` и 9 инструментов Streamable HTTP MCP `/mcp` (`ADR-0055`). |
| **[Безопасность и хуки](security-and-hooks.md)** | 5-событийный JSON-протокол `vrn hook` (`agy` и `codex`), токенизатор shell, защита периметра и co-edit, AST `test-guard`, `ResolvePrincipal` и fail-closed `--mode=remote` (`ADR-0050`), ортогональные оси автономности с обязательным `A0` (`ADR-0046`), принцип *No Human Surveillance* (`ADR-0048`), `Graph Firewall` (`ADR-0013`/`ADR-0014`) и `vrn agent evaluate`. |
| **[Веб-интерфейс Sliding Desk](web-ui.md)** | React 19 + Vite 6 + Tailwind v4 OKLCH (`web/` -> `internal/desk/ui/dist/`), `dompurify`/`lowlight`/`remend`, `mode=summary` + `useHydratedSheetEntity`, 9 локалей UI с паритет-гейтом (`ADR-0028`), сохранение прокрутки листов, `EntitySheet` с 5 сворачиваемыми карточками, смена `TodayShiftOverlay` (`TodayShiftAgentHealth`, `TodayShiftFriction`, `TodayShiftWaveEconomics`, `ADR-0048`/`ADR-0056`), live-чат Chief Coordinator (`ChatLiveAgentsDock`, `ChatSessionsRail`), `GlobalSettingsDialog`, `ControlLevelSwitcher` (`ADR-0046`, оси автономности и `A0..A4`), 4-вкладочный `OnboardingDialog`, `RealityGraph` (`ADR-0014`) и карантин внешних сигналов (`ADR-0013`, `ADR-0054`). |
| **[Проверки слияния](merge-checks.md)** | Валидация слияния по задачной ревизии `updated_rev <= input.Rev` и живым Git-пинам (`internal/desk/orchestration/integration/merge_rev_check.go`), пакеты `internal/desk/merge/` и `mergepolicy/`, контракты A0-A4 (`ADR-0046`) и локальная политика команд 3-way слияния (`~/.vernier/merge-checks/<project>.json` и `VRN_MERGE_CHECKS`). |
| **[Офлайн-майнер циклов (`loopmine`)](loop-miner.md)** | Автономный CLI `go run ./scripts/loopmine` для поиска повторяющихся циклов вызовов, сбоев и отказов в логах провайдеров и `EpisodeTrace` при настройке `LoopDetector` и `Gatekeeper`. |
| **[Модель данных](../data-model.md)** | Схема PostgreSQL 17, 75 SQL-файлов миграций `goose/v3` и `extra/` (57 нумерованных: `000`..`015` + `extra/016`..`056`, включая `041_orthogonal_autonomy.sql`, `042_agent_observability_ledger_and_factsheet.sql`, `044_multi_user_git_identity_and_sessions.sql`, `049_signal_v1_and_decision_origin.sql`, `054_bound_publication_actions.sql`, `056_wave_economics_telemetry_uuid.sql`, а также служебные и probe-скрипты), ревизия `desk_meta.rev` и курсоры. |
| **[Библиотеки и зависимости](../libraries.md)** | Зафиксированные Go-, `web/` и `docs-site/` зависимости, встроенный гибридный RAG в PostgreSQL 17 + локальный BM25 fallback (`ADR-0026`) и критерии выбора библиотек. |
| **[Участие в разработке](../../CONTRIBUTING.md)** | Правила worktree, строгий write-scope с завершающим `/`, OpenSpec/ADR, синхронизация OpenAPI/Orval и гейты качества. |
| **[Политика безопасности](../../SECURITY.md)** | Модель угроз local-first и `--mode=remote`, разделение привилегий (`ADR-0006`, `ADR-0050`), `ResolvePrincipal` и карантин (`ADR-0013`), `Graph Firewall` (`ADR-0014`), зоны 2D IFC (`ADR-0011`) и Evaluator (`ADR-0008`). |

## Быстрая навигация по документации и стандартам проекта

- **Карта документации (Diataxis):** [`docs/README.md`](../README.md) · **[Руководства](../guide/)** · **[Концепции](../concepts/)** · **[Исследования](../research/)**.
- **Архитектура C4 и трассы:** [`openspec/architecture.yaml`](../../openspec/architecture.yaml) (23 компонента -- 23/23 ADR-медиированы, 4 контейнера, 115 проверяемых трасс код -> тест) и [`docs/architecture/c4.md`](../architecture/c4.md).
- **Базовые спецификации OpenSpec:** [`openspec/README.md`](../../openspec/README.md) (8 спецификаций возможностей, 178 требований, 338 сценариев, 16 проверяемых инвариантов `INV-*`).
- **Реестр архитектурных решений:** [`docs/adr/README.md`](../../docs/adr/README.md) (**60 ADR**: 56 `accepted`, 2 `proposed` (`ADR-0059..ADR-0060`), 2 `superseded` (`ADR-0029`, `ADR-0043`), `ADR-0001..ADR-0060`).
- **Справочник CLI:** [`docs/agent.md`](../agent.md) -- подробные флаги, серверная проекция, `?open=...` deep links и примеры команд `vrn` и `vrn agent`.

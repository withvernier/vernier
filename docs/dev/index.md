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
| **[Карта кодовой базы](codebase.md)** | Модульная раскладка пакетов Go (`cmd/`, `internal/` включая `rag`, `coordinator`, `i18n`, `langast`, `research`, `schedule`, `viking`, `scripts/pagesgen/`), навыки `skills/vernier/`, Sliding Desk UI (`web/src/`), `macos/` и VitePress-портал (`docs-site/`). |
| **[Локальная разработка](development.md)** | Установка PostgreSQL 17, цели `Makefile`, запуск `vrn-desk`, тесты Go `-race`, Web UI (`tsc`, `vite build`, `bun test`, `i18n-parity.test.ts`), генерация OpenAPI/Orval, `make pages`, Chrome CDP, `vrn doctor -garden`, `arch check -reflexion -strict` и `-erosion`. |
| **[HTTP API, SSE и MCP](api-and-mcp.md)** | Все реальные маршруты `vrn-desk` (Huma v2 + Chi, OpenAPI 3.1, Orval), `ResolvePrincipal` (`ADR-0013`), контур `Control Level` A0-A4 (`/api/coordinator/autonomy*`, `ADR-0029`), live SSE-стрим и отмена ходов Chief Coordinator (`/api/coordinator/chief/stream`, `/api/coordinator/chief/turns/{id}/cancel`), встроенный RAG (`/api/rag/*`, `ADR-0026`), идемпотентность `command_id`, разделённый SSE `/api/events` и 6 инструментов Streamable HTTP MCP `/mcp`. |
| **[Безопасность и хуки](security-and-hooks.md)** | 5-событийный JSON-протокол `vrn hook` (`agy` и `codex`), токенизатор shell, защита периметра и co-edit, AST `test-guard`, `ResolvePrincipal`, `Graph Firewall` (`ADR-0013`/`ADR-0014`) и `vrn agent evaluate`. |
| **[Веб-интерфейс Sliding Desk](web-ui.md)** | React 19 + Vite 6 + Tailwind v4 OKLCH (`web/` -> `internal/desk/ui/`), 9 локалей UI с паритет-гейтом (`ADR-0028`), сохранение прокрутки листов (`use-sheet-scroll.ts`) и расширенные ширины карточек (`ADR-0025`), честные коллизии (`vernier-insights/`), live-чат Chief Coordinator (`use-chief-stream.ts`), `RealityGraph` (`ADR-0014`), Dual-Lens Graph (`ADR-0015`) и карантин внешних сигналов (`ADR-0013`). |
| **[Проверки слияния](merge-checks.md)** | Валидация слияния по задачной ревизии `updated_rev <= input.Rev` и живым Git-пинам (`merge_rev_check.go`), контракты A0-A4 и локальная политика команд 3-way слияния (`~/.vernier/merge-checks/<project>.json` и `VRN_MERGE_CHECKS`). |
| **[Модель данных](../data-model.md)** | Схема PostgreSQL 17, 28 миграций `goose/v3` (`000`..`027`, включая `desk_blobs`, `context_zones`, `run_telemetry`, `desk_commands`, `message_provenance`, `claim`, `claim_evidence`, таблицы координатора, журнала и `autonomy_dial`), ревизия `desk_meta.rev` и курсоры. |
| **[Библиотеки и зависимости](../libraries.md)** | Зафиксированные Go-, `web/` и `docs-site/` зависимости, встроенный гибридный RAG в PostgreSQL 17 + локальный BM25 fallback (`ADR-0026`) и критерии выбора библиотек. |
| **[Участие в разработке](../../CONTRIBUTING.md)** | Правила worktree, строгий write-scope с завершающим `/`, OpenSpec/ADR, синхронизация OpenAPI/Orval и гейты качества. |
| **[Политика безопасности](../../SECURITY.md)** | Модель угроз local-first, разделение привилегий (`ADR-0006`), `ResolvePrincipal` и карантин (`ADR-0013`), `Graph Firewall` (`ADR-0014`), зоны 2D IFC (`ADR-0011`) и Evaluator (`ADR-0008`). |

## Быстрая навигация по документации и стандартам проекта

- **Карта документации (Diataxis):** [`docs/README.md`](../README.md) · **[Руководства](../guide/)** · **[Концепции](../concepts/)** · **[Исследования](../research/)**.
- **Архитектура C4 и трассы:** [`openspec/architecture.yaml`](../../openspec/architecture.yaml) (19 компонентов -- 19/19 ADR-медиированы, 4 контейнера, 44 проверяемые трассы код -> тест) и [`docs/architecture/c4.md`](../architecture/c4.md).
- **Базовые спецификации OpenSpec:** [`openspec/README.md`](../../openspec/README.md) (6 спецификаций возможностей, 101 требование, 205 сценариев).
- **Реестр архитектурных решений:** [`docs/adr/README.md`](../../docs/adr/README.md) (**29 ADR**: 13 принятых `ADR-0001..ADR-0007`, `ADR-0015`, `ADR-0017`, `ADR-0018`, `ADR-0020`, `ADR-0028`, `ADR-0029` и 16 предлагаемых `ADR-0008..ADR-0014`, `ADR-0016`, `ADR-0019`, `ADR-0021..ADR-0027`).
- **Справочник CLI:** [`docs/agent.md`](../agent.md) -- подробные флаги, серверная проекция, `?open=...` deep links и примеры команд `vrn` и `vrn agent`.

# Карта кодовой базы Vernier

Кодовая база организована по модульной раскладке Go (`cmd/` + `internal/`), с чёткими границами пакетов сервера Почты и CLI ([ADR-0031](../adr/ADR-0031-desk-package-boundaries.md)), дополненной генераторами (`scripts/pagesgen/`, `scripts/gen_openapi.go`), пакетом навыков (`skills/vernier/`), основным веб-интерфейсом Sliding Desk (`web/`), нативной macOS-оболочкой и упаковщиком DMG (`macos/`) и порталом документации (`docs-site/`).

Продуктовый Go-код поддерживается в рамках бюджета эрозии (`<= 600` строк на файл, `<= 120` строк на функцию, `<= 15%` clone ratio) и проверяется архитектурными тестами границ пакетов (`internal/desk/archtest/`, `internal/agentcli/archtest/`).

## Точки входа (`cmd/`)

| Бинарник / пакет | Назначение | Ключевые файлы |
| :--- | :--- | :--- |
| **`cmd/vrn`** | Единый CLI: операторские команды верхнего уровня (`setup`, `init [--git-hooks]`, `pair start\|finish\|abort`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree`, `close`), подкоманда `vrn agent` и скрытый обработчик `vrn hook` (`agy`/`codex`/`git`). | `main.go`, `desk.go` |
| **`cmd/vrn-agent`** | Переходный бинарник-алиас для непривилегированного JSON-контура `vrn agent` и интеграционные тесты рабочего цикла агента. | `main.go`, `catalog.go`, `check_write.go`, `inbox.go` |
| **`cmd/vrn-desk`** | Локальный HTTP/SSE/MCP сервер Почты, управление экземпляром PostgreSQL 17, флаги `-project`, `-repo`, `-branch`, `-port`, `-data` и `vrn-desk backup`. | `main.go` |
| **`cmd/vrn-compare`** | Read-only утилита сверки снимков и проекции приёмки без БД (`go run ./cmd/vrn-compare examples/changed.json`). | `main.go` |

## Внутренние Go-пакеты (`internal/`)

### `internal/desk` — Сервер Почты, PostgreSQL 17, API и MCP (`ADR-0031`)

Корневой пакет `internal/desk` выступает композиционным хостом (`api.go`, `api_work.go`, `api_metrics.go`, `coordinator.go`, `db.go`, `rag.go`, `route_registry.go`, `transaction.go`), а доменная логика разложена по изолированным подпакетам с проверкой импортов в `internal/desk/archtest/`:

- **HTTP-реестр, безопасность, субъекты и общие контракты:**
  - `internal/desk/routes/` — `RouteRegistry` (`registry.go`), declarative deny-by-default ACL (`acl.go`, `acl_rules.go`), общий middleware с `http.CrossOriginProtection` и `AgentAllowedActions` (`security.go`), каталог и таймауты (`catalog.go`, `deadline.go`);
  - `internal/desk/auth/` — криптографическая идентификация субъектов `ResolvePrincipal` (`principal.go`, cookie `vrn_operator_session`, Bearer-токены `operator.token`/`connector.token` по [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md));
  - `internal/desk/deskkit/` — структурированные ошибки API (`errors.go`), общие контракты, Huma-хелперы, типы ролей, ревизий и рисков (`contracts.go`, `huma.go`, `principal.go`, `revision.go`, `risk.go`, `run.go`, `stage.go`);
  - `internal/desk/locale/` — определение локали HTTP-запросов и локализация ошибок;
  - `internal/desk/events/` — SSE-брокер `tmaxmax/go-sse` с разделёнными каналами `events:operator` / `events:agent` (`broker.go`, `hub.go`).
- **Доменное ядро, проекции, политики и транзакции:**
  - `internal/desk/core/` — чистые доменные примитивы без БД: `action` (команды), `planning` (зависимости и preflight), `review` (батчи ревью), `revision` (нижняя граница ревизий и блокировки);
  - `internal/desk/projection/` — серверная проекция состояния `filterStateForAgent` (`state_projection.go`, маскирование `private`/`untrusted` с `body_redacted: true`);
  - `internal/desk/transaction/` — транзакционные операции рабочего цикла (`work.go`, `work_apply.go`, `work_plan.go`, `work_submit.go`, `work_receive.go`, `work_close.go`, `work_return_merge.go`, `decisions.go`, `critical.go`, `question.go`, `handoff.go`, `run.go`, `candidate.go`, `recheck.go`, `taint.go`, `writecheck.go`, `hook_checks.go`, `testguard.go`, `autonomy.go`, `ingest.go`, `pair.go`, `wave.go`);
  - `internal/desk/commands/` — идемпотентность `command_id` и таблица `desk_commands` (`commands.go`);
  - `internal/desk/completion/` — факты завершения задач и хранилище приёмки (`facts.go`, `store.go`);
  - `internal/desk/reviewpolicy/` и `internal/desk/riskpath/` — политики риска, preflight-связи и классификация путей.
- **Слияние, проверки дерева и диагностика:**
  - `internal/desk/merge/` — проверки слияния (`checks.go`, `api_checks.go`, `check_diagnostics.go`), кандидаты, конфликты, батчи, бюджеты, ревизии и доказательства (`candidate.go`, `batch.go`, `conflicts.go`, `policy.go`, `proof.go`, `revision.go`, `suite.go`);
  - `internal/desk/mergepolicy/` — разбор и валидация локальной политики команд слияния (`parse.go`, `timeouts_test.go`, см. [`merge-checks.md`](merge-checks.md));
  - `internal/desk/mergediag/` — диагностика и артефакты проверок слияния (`artifact.go`, `diagnostic.go`).
- **Оркестрация сценариев (`internal/desk/orchestration/`):**
  - `mail/` — `/api/revision`, `/api/state` (`mode=full|summary`, `closed_limit`, `include_sources`), детальные `/api/tasks/{id}`, `/api/letters/{id}`, `/api/reviews/{id}` (`api.go`, `state.go`, `slim.go`, `detail.go`, `unblocks.go`);
  - `search/` — маршруты `/api/find`, `/api/search`, `/api/search/universal` и runtime поиска (`routes.go`, `service.go`, `runtime.go`, `research.go`);
  - `intake/` — карантинный приём `POST /api/ingest` (`ingest.go`);
  - `integration/` — слияние (`merge.go`, `merge_batch.go`, `merge_rev_check.go`, `merge_checks.go`, `merge_background.go`, `merge_prewarm.go`), Git-наблюдатель (`gitwatch.go`, `oob_git.go`), `pair.go` и сервисы интеграции;
  - `coordination/` — маршруты и сервисы встроенного Координатора, Chief Coordinator, Control Level A0-A4 (`api_coordinator.go`, `api_coordinator_journal.go`, `autonomy.go`, `autonomy_override.go`, `coordinator_chief*.go`, `coordinator_intake.go`, `coordinator_supervisor*.go`, `coordinator_recovery.go`);
  - `branches/` — управление целевыми ветками и реестр портов проекта (`project_branch.go`, `port_registry.go`, `policy.go`, `service.go`);
  - `delivery/` — факты доставки и публикация (`completion_facts.go`, `publication.go`);
  - `reports/` — метрики и отчёты о трении (`metrics.go`, `friction.go`);
  - `runners/` — управление запуском внешних CLI-раннеров (`runner.go`).
- **Координатор, рантайм, знания, интеграции и сервисные подпакеты:**
  - `internal/desk/coord/` — состояние, журнал, промпты, потоковый SSE-стрим Chief Coordinator (`chief_stream.go`), карточки, гейты, `autonomy.go`, `dispatch.go`, `guards.go`, `worktree.go`;
  - `internal/desk/runtime/` — `/api/hook/binding` (`api_hook.go`), `/api/pair/*` (`api_pair.go`), `/api/waves/*` (`api_wave.go`), `/api/runners/*` (`api_runner.go`), менеджер процессов и worktree (`manager.go`, `process.go`, `presets.go`, `worktree.go`);
  - `internal/desk/knowledge/` — каталог OpenSpec/ADR/C4 (`catalog.go`, `document.go`), гибридный и универсальный поиск (`search.go`, `hybrid.go`, `hybrid_index.go`, `universal*.go`, `bm25.go`), утверждения (`claims*.go`, `api_claims.go`), зоны (`zones.go`, `api_zones.go`), RAG HTTP (`rag_http.go`, `rag_runtime.go`), научный поиск (`research_http.go`, `research.go`), `git_diff.go`, `git_file_preview.go`, `api_sync.go`;
  - `internal/desk/integrations/` — Streamable HTTP MCP `/mcp` (`mcp.go`, `mcp_context.go`, `mcp_tasks.go`) и PR-интеграции (`api_pr.go`, `pr_publish.go`, `pr_provider.go`, `pr_review_sync.go`);
  - `internal/desk/onboarding/` — API и сервис мастера настройки проекта (`api.go`, `service.go`, `status.go`, `repo.go`, `prepare.go`, `skills.go`, [ADR-0030](../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md));
  - `internal/desk/workspace/` — операторские действия с редактором и macOS (`api.go`, `workspace.go`, `workspace_editor.go`, `workspace_macos.go`, `workspace_preview.go`);
  - `internal/desk/artifacts/` — хранилище, очистка и HTTP-выдача вложений ревью (`http.go`, `store.go`, `pdf.go`, `scrub.go`, `validate.go`);
  - `internal/desk/observability/` — `day_summary.go`, `metrics_prometheus.go`, `metrics_optimization.go`, `metrics_compliance.go`, `otel.go`, `friction*.go`, `lifecycle.go`;
  - `internal/desk/mail/` — импорт `.eml` (`eml.go`, `import.go`);
  - `internal/desk/project/` — идентификация и каталог проекта (`identity.go`, `directory.go`).
- **БД, PostgreSQL 17, `sqlc` и тестовый кластер:**
  - `internal/desk/pgops/` — запуск и настройки PG17 (`server.go`, `pg_runtime.go`, `pg_versions.go`), мигратор `goose/v3` (`migrations.go`), резервное копирование (`backup.go`, `backup_ops.go`, `backup_schedule.go`), crash-only блокировки (`crash_locks.go`, `worktree_locks.go`);
  - `internal/desk/sql/` — 38 встроенных миграций PostgreSQL 17 (`migrations/000_create_schema.sql` .. `015_rebrand_vrn_task_keys.sql` + `migrations/extra/016_item_task_rev.sql` .. `037_control_level_a3.sql`, включая `034_control_level_and_a_gates.sql` и `037_control_level_a3.sql`), SQL-запросы (`queries/*.sql`) и встроенная схема (`schema/embed.go`);
  - `internal/desk/dbgen/` — типобезопасный код `sqlc` (`pgx/v5`, включая `crashdb/` и `metricsdb/`);
  - `internal/desk/desktest/` и `internal/desk/archtest/` — общий тестовый кластер PostgreSQL 17 (`cluster.go`, `socket.go` с `VRN_TEST_PG_SOCKET`), harness и проверки границ импортов и владения таблицами (`imports_test.go`, `ownership_test.go`);
  - `internal/desk/ui/` — каталог встраивания собранного фронтенда Sliding Desk (`//go:embed`).

### `internal/agentcli` — Клиент CLI, диагностика и диспетчер хуков (`ADR-0031`)

Корневой пакет `internal/agentcli` собирает дерево команд Kong (`cli.go`, `cli_commands.go`, `cli_catalog_cmds.go`, `cli_collab_cmds.go`, `client.go`, `check_write.go`, `cmd_write.go`, `code_cmd.go`), а реализации разделены на подпакеты с проверкой границ в `internal/agentcli/archtest/`:

- **`internal/agentcli/deskapi/`** — сгенерированный OpenAPI-клиент (`openapi.yaml`, `client.gen.go`, `requests.gen.go`);
- **`internal/agentcli/deskclient/`** — HTTP/SSE транспорт к `vrn-desk`, ревизионные гарды, проекция деталей, поиск, доказательства и изоляция проекта (`client.go`, `desk_http.go`, `state_detail.go`, `sse.go`, `rev_guard.go`, `search.go`, `evidence.go`, `recheck.go`, `unblocks.go`, `project_isolation.go`);
- **`internal/agentcli/deskcmd/`** — реализации CLI-команд чтения, записи, планирования, сдачи, `pair`, `handoff`, `consult`, `merge-sync`, `merge-checks`, `plan-check`, `friction`, `metrics`, `coordinator`, `wait`, `next`, `worktree` (`cmd_read.go`, `cmd_write*.go`, `cmd_pair.go`, `cmd_ask.go`, `cmd_discover.go`, `detail_read.go`, `check_write.go`, `merge_sync.go`, `merge_checks_cmd.go`, `coordinator_cli.go`, `operator.go`);
- **`internal/agentcli/contextpack/` и `internal/agentcli/contextdelta/`** — сборка контекстных пакетов, материалов OpenSpec/ADR/C4, веточного контекста, дрейфа, локальных URI `vernier://resources/` (с dual-accept `viking://`) и инкрементальных дельт (`context.go`, `context_git.go`, `context_drift.go`, `context_materials.go`, `branch_context.go`, `rag_cmd.go`, `research_cmd.go`, `journal_cmd.go`, `delta.go`);
- **`internal/agentcli/codecheck/`** — проверки каталога, кода, HTTP-графа, impact-анализа, `spec validate`, `eval`, `audit`, `test-guard` и трассировки запросов (`catalog.go`, `code_impact.go`, `code_http.go`, `spec_validate.go`, `eval.go`, `audit.go`, `test_guard.go`, `adr_mediation_ratchet.go`, `request_trace.go`);
- **`internal/agentcli/delivery/`** — доставка писем, курсоры и уведомления (`inbox.go`, `inbox_pages.go`, `cursor.go`, `notices.go`, `log.go`);
- **`internal/agentcli/hooks/`** — привязка `/api/hook/binding`, обработка событий `agy`/`codex`/`git` и сигналов (`hook.go`, `binding.go`, `events.go`, `events_git.go`, `signals.go`);
- **`internal/agentcli/ops/`** — операторские команды `setup`, `init` (включая `--git-hooks`), `doctor` (`-garden`, свежесть, правила), отслеживание дрейфа навыков (`setup*.go`, `init*.go`, `doctor*.go`, `garden_report.go`, `skill_drift_hint.go`);
- **`internal/agentcli/workflow/` и `internal/agentcli/freshness/`** — планирование расписания, checkout, входные данные политики хуков и проверка свежести источников (`schedule.go`, `checkout.go`, `hook_policy_input.go`, `sources.go`).

### `internal/hook` — 5-событийные хуки (`agy`/`codex`/`git`) и политика PreToolUse

- **Протокол и диспетчер:** `protocol.go` (строгий нативный protojson Antigravity `agy` для `SessionStart`/`PreInvocation`/`PreToolUse`/`PostToolUse`/`Stop`, формат `codex` и `HarnessGit` для `pre_commit`/`pre_push`), `lifecycle.go` (`session_start`, `before_turn`, `pre_tool` с подключённой политикой `EvaluatePreToolPolicy`, `post_tool`, `stop`).
- **Парсер shell и развёртка обёрток:** `shell_tokenize.go`, `shell_word.go`, `shell_redir.go`, `shell_subst.go`, `shell_unwrap.go`, `shell_unwrap_tools.go`.
- **Политики безопасности:** `policy.go` (fail-closed `EvaluatePreToolPolicy`, периметр harness `CheckHarnessPerimeterPath` включая `.git/hooks/*` и запрет `VRN_ALLOW_DIRECT_MAIN`/`VRN_HOOK_UNBOUND_MAIN`), `policy_git.go` (allowlist read-only Git), `policy_rules.go`, `policy_write.go` (извлечение целей записи).
- **Состояние сессии и гейты:** `coedit.go` (SHA-256 контроль ручных правок), `diagnostics.go` (`TrajectoryTracker`: `edit-thrashing`, `denied-loop`), `secrets.go` (чувствительные пути и `gitleaks/v8`), `stopgate.go` (`.vrn/checks.json` + OpenSpec/C4 + `openspec.CheckReflexion`). Политика 2D IFC taint вынесена в `internal/security/taint.go`.

### Остальные внутренние пакеты

| Пакет | Компонент C4 | Назначение и ключевые файлы |
| :--- | :--- | :--- |
| **`internal/security`** | `security` | Общий детектор секретов `gitleaks/v8` без утечки сырых значений (`detector.go`), 2D IFC taint-политика (`taint.go`), очистка невидимого Unicode (`StripIngressUnicode`), аудит BiDi/Tags/zero-width и prompt-injection (`audit.go`, `audit_path.go`). |
| **`internal/gitcheck`** | `gitcheck` | Работа с Git без доверия конфигу пользователя (`git.go`, `gitcmd/`, `refs.go`, `tree.go`, `scope.go`, `pinned.go`, `fingerprints.go`, `documents.go`, `patchid.go`, `pending.go`, `commits.go`), подпакеты `merge/` (`candidate.go`, `fastforward.go`, `threeway.go`, `checkout_merge.go`, `integration.go`, `batch_*.go`), `prpublish/`, `worktree/` и AST-защита тестов `testguard/` (Go, TS/JS, Python, Java, Swift). |
| **`internal/openspec`** | `spec-catalog` | Парсинг и валидация `openspec/architecture.yaml` (24 компонента, 4 контейнера, 119 трасс), 8 базовых спецификаций `openspec/specs/*/spec.md` (173 требования, 330 сценариев, 16 проверяемых инвариантов `INV-*`), 45 ADR в `docs/adr/ADR-*.md` (все `accepted`) и подпакеты `bootstrap/`, `core/` (`architecture.go`, `ctxignore.go`, `path_hints.go`, `remediation.go`), `erosion/`, `preflight/`, `reflexion/` (полиглотный AST + трассировка запросов) и `usage_specs/`. |
| **`internal/coordinator`** | `coordinator` | Трёхконтурный Chief Coordinator, опциональный ACP-транспорт (`acp/`, [ADR-0032](../adr/ADR-0032-acp-transport-and-coordinator-client.md)), планировщик, бюджеты, журнал, парсеры и потоковое извлечение шагов (`chief.go`, `chief_gate.go`, `chief_journal.go`, `chief_prompt.go`, `chief_schema.go`, `stream_extract.go`, `parsers_stream.go`, `budget.go`, `watchdog.go`). |
| **`internal/rag`** | `rag` | Встроенный гибридный RAG на PostgreSQL 17 ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)): сканер, экстракторы (включая офисные документы), чанкинг (`chunker.go`, `doc_chunker.go`), локальный `llama.cpp` runtime/эмбеддер (`embedder.go`, `http_embedder.go`, `llama_discovery.go`, `llama_runtime.go`), реранкер (`reranker.go`), RRF-поиск (`search.go`, `hybrid_rrf.go`), локальный Okapi BM25 fallback (`bm25.go`), общие типы `rag.Hit` и валидация запросов/URI `vernier://resources/` (с обратной совместимостью dual-accept `viking://`) в `search_types.go` и проверка provenance (`provenance.go`). |
| **`internal/langast`** | `spec-catalog` / `agent` | Многоязычный AST-анализ (`gotreesitter` + Go AST): `outline.go`, `symbols.go`, `codemap.go`, `impact*.go`, `http_routes.go`, `http_calls.go`, `tests.go`, `ts_workspace.go`. |
| **`internal/schedule`** | `desk` / `agent` | Расчёт совместимых непересекающихся задач, приоритетов и политик производных состояний (`schedule.go`, `pending.go`, `priority.go`, `derived_policy.go`). |
| **`internal/i18n`** | `agent` / `desk` | Встроенные Go-каталоги переводов на 9 локалей (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) в `internal/i18n/locales/*.json` ([ADR-0028](../adr/ADR-0028-i18n-and-multilingual-docs.md)). |
| **`internal/research`** | `research` | Опциональный клиент внешних научных источников (arXiv, OpenAlex) с кэшированием и проверками безопасности (`client.go`, `arxiv.go`, `openalex.go`, `citations.go`, `security.go`). |
| **`internal/eval`** | `eval` | Изолированный read-only Evaluator (`evaluator.go`): временный detached worktree по `tree_sha`, проверка `dirty_after_eval == false` и расчёт `evidence_sha256`. |
| **`internal/jira`** | `jira` | Опциональная идемпотентная публикация одного согласованного комментария в Jira при приёмке (`client.go`). |
| **`internal/acceptance`** | `ctx-compare` | Чистая модель вычисления независимой приёмки частей и критериев без БД и сети (`project.go`). |
| **`internal/ctx`** | `ctx-compare` | Чтение снимков классического CTX и трассировка сравнения (`read.go`, `compare.go`, `trace.go`, `workflow.go`). |

## Генераторы, навыки, Sliding Desk UI и Docs Site

| Каталог | Назначение | Ключевые файлы |
| :--- | :--- | :--- |
| **`scripts/`** | Экспорт OpenAPI 3.1 (`gen_openapi.go`), установочные скрипты (`install.sh`, `install.ps1`) и Go-генератор портала (`pagesgen/`, build tag `pagesgen`). | `gen_openapi.go`, `gen_pages.go`, `pagesgen/vitepress*.go`, `pagesgen/load.go` |
| **`skills/vernier/`** | Эталонный навык `SKILL.md` для агентов (`agy` и `codex`), устанавливаемый командой `vrn setup` и проверяемый тестом `internal/agentcli/skill_parity_test.go`. | `SKILL.md` |
| **`web/src/`** | Основной веб-интерфейс Sliding Desk на React 19 + TypeScript 5 + Vite 6 + Tailwind v4 (OKLCH, Warm Alabaster Light / Smoked Graphite Dark) + `@base-ui/react` + `motion` + TanStack Query + Orval OpenAPI 3.1, собираемый в `internal/desk/ui/dist/` (9 локалей UI с `i18n-parity.test.ts`, режим `GET /api/state?mode=summary` + ленивая гидратация `useHydratedSheetEntity`, сохранение прокрутки листов, live SSE-чат Chief Coordinator с `ChatLiveAgentsDock` и `ChatSessionsRail`, `GlobalSettingsDialog`, `ControlLevelSwitcher` A0-A4, 4-вкладочный `OnboardingDialog`, ленивые чанки, CSP-совместимый `public/boot-init.js`). | `app.tsx`, `app/use-macos-bridge.ts`, `app/binary-stale-banner.tsx`, `api/desk/detail.ts`, `api/desk/sse.ts`, `features/coordinator/use-chief-stream.ts`, `features/coordinator/control-level-switcher.tsx`, `features/coordinator/global-settings-dialog.tsx`, `features/coordinator/chat-live-agents-dock.tsx`, `features/coordinator/agent-chat-sessions-rail.tsx`, `features/onboarding/onboarding-dialog.tsx`, `features/desk/desk-overlay-stage.tsx`, `features/desk/sliding-desk.tsx`, `features/desk/flow/sheet-wire-routes.ts`, `features/desk/sheets/entity-sheet.tsx`, `features/desk/sheets/diff-sheet.tsx`, `features/desk/stream-sheet.tsx`, `features/desk/c4-node-sheet.tsx`, `features/desk/graph-overlay.tsx`, `features/desk/knowledge-sheet.tsx`, `lib/i18n/`, `lib/use-sheet-scroll.ts`, `lib/vernier-insights/`, `lib/reality-graph.ts`, `api/use-desk-data.ts`, `api/generated/`, `styles/globals.css` |
| **`macos/`** | Нативное приложение macOS `Vernier.app` (Swift 6 + AppKit + `WKWebView`, компонент C4 `macos-shell`, [ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)): attach/embedded запуск встроенного `vrn-desk` с переносимым PostgreSQL 17, Menu Bar Extra, App Intents / Spotlight / Share и Widget Extensions, нативные уведомления `UNUserNotificationCenter`, unified titlebar, сборка `.dmg` и быстрый `sync-app.sh`. | `macos/Sources/VernierApp.swift`, `macos/Sources/DeskProcessManager.swift`, `macos/scripts/bundle-postgres.sh`, `macos/scripts/generate-icon.swift`, `macos/scripts/extract-app-intents.sh`, `macos/build-app.sh`, `macos/build-dmg.sh`, `macos/install-app.sh`, `macos/sync-app.sh`, `macos/Info.plist` |
| **`docs-site/`** | Конфигурация VitePress 1.6 + `vitepress-plugin-mermaid` (Mermaid 11) для публикации GitHub Pages с `ignoreDeadLinks: false`. | `.vitepress/config.mts`, `package.json`, `public/logo.svg` |

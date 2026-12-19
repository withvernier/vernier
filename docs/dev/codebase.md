# Карта кодовой базы Vernier

Кодовая база организована по стандартной модульной раскладке Go (`cmd/` + `internal/`), дополненной генераторами (`scripts/pagesgen/`, `scripts/gen_openapi.go`), пакетом навыков (`skills/vernier/`), основным веб-интерфейсом Sliding Desk (`web/`), нативной macOS-оболочкой и упаковщиком DMG (`macos/`) и порталом документации (`docs-site/`).

После модульного рефакторинга продуктовый Go-код поддерживается в рамках бюджета эрозии (`<= 600` строк на файл, `<= 120` строк на функцию, `<= 15%` clone ratio).

## Точки входа (`cmd/`)

| Бинарник / пакет | Назначение | Ключевые файлы |
| :--- | :--- | :--- |
| **`cmd/vrn`** | Единый CLI: операторские команды верхнего уровня (`setup`, `init [--git-hooks]`, `pair start\|finish\|abort`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree`, `close`), подкоманда `vrn agent` и скрытый обработчик `vrn hook` (`agy`/`codex`/`git`). | `main.go`, `desk.go` |
| **`cmd/vrn-agent`** | Переходный бинарник-алиас для непривилегированного JSON-контура `vrn agent` и интеграционные тесты рабочего цикла агента. | `main.go`, `catalog.go`, `check_write.go`, `inbox.go` |
| **`cmd/vrn-desk`** | Локальный HTTP/SSE/MCP сервер Почты, управление экземпляром PostgreSQL 17, флаги `-project`, `-repo`, `-branch`, `-port`, `-data` и `vrn-desk backup`. | `main.go` |
| **`cmd/vrn-compare`** | Read-only утилита сверки снимков и проекции приёмки без БД (`go run ./cmd/vrn-compare examples/changed.json`). | `main.go` |

## Внутренние Go-пакеты (`internal/`)

### `internal/desk` — Сервер Почты, PostgreSQL 17, API и MCP

Центральный пакет локального сервера (`vrn-desk`). Встраивает собранный фронтенд (`//go:embed ui`) и схему PostgreSQL.

- **HTTP, субъекты и регистрация Huma v2 + Chi:** `http.go` (security middleware, CSP, `Host`/`Origin`/`X-VRN-Desk`, `/files/{id}/{name}`, `/api/events`, `/mcp`), `principal.go` (`ResolvePrincipal`, cookie `vrn_operator_session`, Bearer-токены `operator.token` / `connector.token`, allowlist маршрутов по [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)), `api.go` (`agentAllowedActions`, `mapAPIError`, `registerAPI`), `openapi_export.go`.
- **Происхождение, карантин и утверждения ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)):** `ingest.go` (`POST /api/ingest`, дедупликация, очистка Unicode/секретов, карантин), модульно разделённый контур утверждений (каждый файл `< 450` строк в рамках бюджета эрозии `<= 600`): `claims_state.go` (417 строк — расчёт субъектно-зависимого `claim_state` и канонического `input_digest`), `claims_store.go` (362 строки — транзакции PostgreSQL, `claim`, `claim_evidence`, идемпотентный `/draft`) и `claims_http.go` (215 строк — HTTP/Huma маршруты `/api/claims*`), а также `state_projection.go` (серверная проекция состояния и маскирование `private`/`untrusted` с `body_redacted: true` для агента).
- **Модули маршрутов API:**
  - `api_mail.go` — `/api/revision`, `/api/state`, `/api/action`, `/api/commands/{id}`, `/api/find`, `/api/search`;
  - `api_work.go` и `plan_check.go` — `/api/knowledge`, `/api/plan-diff/{id}`, `/api/plan-check/{id}`, `/api/git/{sha}`, `/api/git/merge`, `/api/git/merge-batch`, `/api/decisions/batch`, `/api/check-write`, `/api/check-outcome`;
  - `api_coordinator.go`, `api_coordinator_journal.go`, `autonomy_override.go`, `coordinator_chief_api.go`, `coordinator_chief_stream.go`, `coordinator_chief_history.go`, `coordinator_intake.go`, `api_runner.go` — маршруты Координатора, Control Level A0-A4 (`/api/coordinator/autonomy*`, `ADR-0029`), live SSE-стрим `/api/coordinator/chief/stream` и отмена хода `/api/coordinator/chief/turns/{id}/cancel`, Action Cards, карантинный приём и журнал;
  - `rag.go` — маршруты встроенного гибридного RAG на PostgreSQL 17 (`/api/rag/sources*`, `/api/rag/reindex`, `/api/rag/search`, `/api/rag/read`, `/api/rag/models/pull`, `ADR-0026`);
  - `api_hook.go` — `/api/hook/binding` (быстрая выдача активной привязки запуска `run_id`, `phase`, `session_mode`, `allowed_paths`, `tainted` и `worktree` для хуков `vrn hook` без сканирования полного `/api/state`);
  - `api_pair.go`, `pair.go`, `wave.go` — операторский fast-track `POST /api/pair/{start,finish,abort}` (с автоматической эскалацией A2/A3 и `--auto-merge` для чистого fast-forward) и монотонные волны Progent `POST /api/waves/spawn`, `GET /api/waves/{wave_id}` ([ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md));
  - `api_zones.go`, `api_metrics.go`, `api_friction.go`, `api_pr.go`, `review_artifacts.go`, `api_sync.go` — `/api/blobs*`, `/api/zones`, `/api/telemetry*`, `/api/metrics/*`, `/api/agent/friction`, `/api/coordinator/friction`, `/api/pr/*`, `/api/review-artifacts*`, `/api/day`, `/api/sync/snapshot`.
- **Обработка команд и транзакции:** `work.go`, `work_apply.go`, `work_plan.go`, `work_submit.go`, `commands.go` (таблица `desk_commands` для идемпотентности `command_id`), `decisions.go`, `critical.go`, `question.go`, `handoff.go`, `run.go`.
- **Режим «День», зоны, телеметрия и аналитика:** `day_summary.go`, `zones.go`, `sync.go`, `risk.go`, `unblocks.go`, `impact.go`, `plan_diff.go`, `evidence.go`.
- **Перепроверка входов, taint и хуки:** `recheck.go`, `recheck_eval.go`, `hook_checks.go`, `writecheck.go`, `taint.go` (fail-closed проверка IFC taint и ошибка `ErrTaintBlocked`, маппящаяся в `api.go` в HTTP `403 Forbidden` до явного подтверждения `Endorsed`), `testguard.go`, `candidate.go`.
- **Слияние, проверки дерева, Git-наблюдение, OOB Git Watcher и уведомления:** `merge.go` (lock-free по БД слияние с журналом `harness_merge_log` и сериализацией через пер-репозиторный мьютекс `repoMergeLocks`), `merge_rev_check.go` (валидация слияния по задачной ревизии `updated_rev <= input.Rev`, живым Git-пинам и короткой `FOR SHARE` перепроверке ожидающих заявок вместо хрупкого `desk_meta.rev == input.Rev`), `merge_background.go`, `merge_checks.go`, `merge_policy.go` (см. [`merge-checks.md`](merge-checks.md)), `gitwatch.go`, `oob_git.go` (внеполосный наблюдатель прямых коммитов в `main` — сигналы `Git · main` и `POST /api/oob/{id}/check-drift`), `branch_notice.go`, `sse.go` (`tmaxmax/go-sse`, разделённые каналы `events:operator` / `events:agent`), `notify.go`.
- **MCP, знания, гибридный поиск и интеграции:** `mcp.go`, `mcp_context.go`, `knowledge.go` (`knowledgeCache` с кэшированием ответа `/api/knowledge` по ключу дерева/ревизии и мультисигнальный анализ `openspec.CheckReflexionFS` напрямую поверх Git-дерева `fs.FS`), `spec.go`, `search.go`, `hybrid_search.go`, `import.go`, `import_eml.go`, `publication.go`, `integrations.go`.
- **БД, `sqlc` и резервное копирование:** `db.go`, `migrations.go` (`goose/v3`, 28 встроенных миграций `internal/desk/sql/migrations/000..027`), `sqlc.yaml`, `internal/desk/sql/queries/*.sql` -> `make sqlc` -> `internal/desk/dbgen/` (`pgx/v5`), AST-страж `sql_hygiene_test.go` (`TestNoInlineSQLInDeskGoFiles`, запрещающий сырой inline SQL в `internal/desk/*.go`), `tables.sql`, `extensions.sql`, `state.sql`, `seed.go`, `backup.go`, `backup_ops.go`.

### `internal/agentcli` — Клиент CLI, диагностика и диспетчер хуков

Реализует дерево команд `vrn agent` на базе Kong и операторские утилиты (`setup`, `init`, `doctor`, `close`):

- **Дерево CLI и HTTP-клиент:** `cli.go`, `main.go`, `client.go`, `client_types.go`, `operator.go`, `compat_exports.go`.
- **Команды чтения и записи:** `cmd_read.go`, `cmd_write.go`, `cmd_write_plan.go`, `cmd_write_submit.go`, `cmd_pair.go` (операторский `vrn pair start|finish|abort` и агентский `vrn agent wave spawn|status`), `next.go`, `critical.go`, `evidence.go`, `unblocks.go`.
- **Контекст, курсор и доставка событий:** `context.go`, `context_git.go`, `context_changes.go`, `context_drift.go`, `context_materials.go`, `cursor.go`, `inbox.go`, `wait.go`, `events.go`, `sse.go`.
- **Планирование, передача и Git-операции:** `schedule.go`, `schedule_pending.go`, `check_write.go`, `checkout.go`, `recheck.go`, `handoff.go`, `merge_sync.go`, `worktree.go`.
- **Каталог, проверки и безопасность:** `catalog.go` (`spec`, `adr`, `arch`), `test_guard.go`, `eval.go`, `audit.go`.
- **Настройка, инициализация и диагностика:** `setup.go`, `setup_state.go`, `setup_targets.go`, `init.go`, `init_hooks.go` (нативный Antigravity `.agents/hooks.json` `"vernier"`, `.codex/hooks.json` и идемпотентный установщик `vrn init --git-hooks` для `.git/hooks/{pre-commit,pre-push}` + цель `make dogfood`), `doctor.go`, `doctor_env.go`, `doctor_rules.go`, `doctor_garden.go`.
- **Интеграция хуков:** `hook.go`, `hook_events.go` (привязка `/api/hook/binding`, `EvaluatePreToolPolicy`, fail-closed защита несвязанной ветки `main` и Git-хуки `pre_commit`/`pre_push`), `hook_signals.go`.

### `internal/hook` — 5-событийные хуки (`agy`/`codex`/`git`) и политика PreToolUse

- **Протокол и диспетчер:** `protocol.go` (строгий нативный protojson Antigravity `agy` для `SessionStart`/`PreInvocation`/`PreToolUse`/`PostToolUse`/`Stop`, формат `codex` и `HarnessGit` для `pre_commit`/`pre_push`), `lifecycle.go` (`session_start`, `before_turn`, `pre_tool` с подключённой политикой `EvaluatePreToolPolicy`, `post_tool`, `stop`).
- **Парсер shell и развёртка обёрток:** `shell_tokenize.go`, `shell_word.go`, `shell_redir.go`, `shell_subst.go`, `shell_unwrap.go`, `shell_unwrap_tools.go`.
- **Политики безопасности:** `policy.go` (fail-closed `EvaluatePreToolPolicy`, периметр harness `CheckHarnessPerimeterPath` включая `.git/hooks/*` и запрет `VRN_ALLOW_DIRECT_MAIN`/`VRN_HOOK_UNBOUND_MAIN`), `policy_git.go` (allowlist read-only Git), `policy_rules.go`, `policy_write.go` (извлечение целей записи).
- **Состояние сессии и гейты:** `coedit.go` (SHA-256 контроль ручных правок), `diagnostics.go` (`TrajectoryTracker`: `edit-thrashing`, `denied-loop`), `secrets.go` (чувствительные пути и `gitleaks/v8`), `stopgate.go` (`.vrn/checks.json` + OpenSpec/C4 + `openspec.CheckReflexion`). Политика 2D IFC taint вынесена в `internal/security/taint.go`.

### Остальные внутренние пакеты

| Пакет | Компонент C4 | Назначение и ключевые файлы |
| :--- | :--- | :--- |
| **`internal/security`** | `security` | Общий детектор секретов `gitleaks/v8` без утечки сырых значений (`detector.go`), 2D IFC taint-политика (`taint.go`), очистка невидимого Unicode (`StripIngressUnicode`), аудит BiDi/Tags/zero-width и prompt-injection (`audit.go`, `audit_path.go`). |
| **`internal/gitcheck`** | `gitcheck` | Работа с Git без доверия конфигу пользователя (`git.go`, `refs.go`, `tree.go`, `scope.go`, `pinned.go`, `fingerprints.go`, `documents.go`, `divergence.go`, `patchid.go`, `pending.go`, `candidate.go`, `commits.go` с `WalkFirstParentCommits`), слияние (`fastforward.go`, `merge_threeway.go`, `checkout_merge.go`, `integration.go`), worktree (`worktree.go`, `worktree_ops.go`) и AST-защита тестов (`testguard.go`, `testguard_ast.go`, `testguard_rules.go`, `testguard_treesitter.go`, `testguard_ts_helpers.go`). |
| **`internal/openspec`** | `spec-catalog` | Парсинг и валидация `openspec/architecture.yaml` (19 компонентов, 44 трассы), `openspec/specs/*/spec.md`, `openspec/changes/*`, 29 ADR в `docs/adr/ADR-*.md` и аудит ADR-медиации (`catalog.go`, `bundle.go`, `library.go` включая `Checklist.ADRs`/`Capabilities`, `architecture.go`, `requirements.go`, `diff.go`, `drift.go`, `drift_compare.go`, `materials*.go`, `evidence.go`, `refresh.go`, `reflexion.go` с `CheckReflexionFS`, `reflexion_signals.go`, `erosion.go`, `ctxignore.go`, `remediation.go`). |
| **`internal/coordinator`** | `coordinator` | Трёхконтурный Chief Coordinator, планировщик, бюджеты, журнал, парсеры и потоковое извлечение шагов (`chief.go`, `chief_gate.go`, `chief_journal.go`, `chief_prompt.go`, `chief_schema.go`, `stream_extract.go`, `parsers_stream.go`, `budget.go`, `watchdog.go`). |
| **`internal/rag`** | `rag` | Встроенный гибридный RAG на PostgreSQL 17 ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)): сканер, экстракторы (включая офисные документы), чанкинг, локальный `llama.cpp` runtime/эмбеддер, реранкер и поиск (`scanner.go`, `extract.go`, `extract_office.go`, `chunker.go`, `embedder.go`, `llama_discovery.go`, `llama_runtime.go`, `reranker.go`, `search.go`). |
| **`internal/viking`** | `viking` | Текущая роль на Этапе 1 [ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md) (без внешнего OpenViking SDK и CTX Hub): общие типы поиска (`Hit`, `SearchResult`), строгая валидация запросов и `viking://resources/` URI (`viking.go`), локальный Okapi BM25 fallback (`bm25.go`), чанкинг (`chunker.go`), вспомогательный эмбеддер/гибридное слияние (`embedder.go`, `hybrid.go`) и проверка provenance (`provenance.go`). |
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
| **`web/src/`** | Основной веб-интерфейс Sliding Desk на React 19 + TypeScript 5 + Vite 6 + Tailwind v4 (OKLCH, Warm Alabaster Light / Smoked Graphite Dark) + `@base-ui/react` + `motion` + TanStack Query + Orval OpenAPI 3.1, собираемый в `internal/desk/ui/` (9 локалей UI с `i18n-parity.test.ts`, сохранение прокрутки листов, расширенные ширины карточек, live SSE-чат Chief Coordinator, `Control Level` A0-A4, 5 безрамочных оверлеев, ленивые чанки, CSP-совместимый `public/boot-init.js`). | `app.tsx`, `app/use-macos-bridge.ts`, `app/binary-stale-banner.tsx`, `features/coordinator/use-chief-stream.ts`, `features/coordinator/control-level-switcher.tsx`, `features/coordinator/gate-decision-card.tsx`, `features/coordinator/autonomy-dial-card.tsx`, `features/desk/desk-overlay-stage.tsx`, `features/desk/sliding-desk.tsx`, `features/desk/sliding/desk-sheets.ts`, `features/desk/sliding/desk-task-footer.tsx`, `features/desk/stream-sheet.tsx`, `features/desk/c4-node-sheet.tsx`, `features/desk/graph-overlay.tsx`, `features/desk/knowledge-sheet.tsx`, `lib/i18n/`, `lib/use-sheet-scroll.ts`, `lib/vernier-insights/`, `lib/reality-graph.ts`, `api/use-desk-data.ts`, `api/generated/`, `styles/globals.css` |
| **`macos/`** | Нативное приложение macOS `Vernier.app` (Swift 6 + AppKit + `WKWebView`, компонент C4 `mail-ui`, [ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)): attach/embedded запуск встроенного `vrn-desk` с переносимым PostgreSQL 17, Menu Bar Extra, нативные уведомления `UNUserNotificationCenter`, unified titlebar, сборка `.dmg` и быстрый `sync-app.sh`. | `Sources/VernierApp.swift`, `Sources/DeskProcessManager.swift`, `scripts/bundle-postgres.sh`, `scripts/generate-icon.swift`, `build-app.sh`, `build-dmg.sh`, `install-app.sh`, `sync-app.sh`, `Info.plist` |
| **`docs-site/`** | Конфигурация VitePress 1.6 + `vitepress-plugin-mermaid` (Mermaid 11) для публикации GitHub Pages с `ignoreDeadLinks: false`. | `.vitepress/config.mts`, `package.json`, `public/logo.svg` |

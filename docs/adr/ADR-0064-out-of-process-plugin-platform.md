---
status: proposed
affects_c4: [desk, desk-orchestration, desk-transaction, knowledge, rag, research, jira, security, agent, ui-hq, ui-desk, macos-shell, plugin-api, plugins-host]
capabilities: [context-sources, desk-workbench, work-review, spec-governance, worktree-git, coordinator-waves]
---

# ADR-0064: Изолированная out-of-process плагинная платформа Vernier

> Развивает и уточняет продуктовую границу [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md); опирается на [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md), [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0039](ADR-0039-cache-aware-context-prefix.md), [ADR-0044](ADR-0044-openspec-invariants-and-holdout-checks.md), [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md), [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0051](ADR-0051-external-postgresql-and-headless-server-deployment.md), [ADR-0052](ADR-0052-git-account-identity-binding-and-scoped-prpublish.md), [ADR-0054](ADR-0054-external-signals-shared-context-and-pluggable-memory.md), [ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md) и [ADR-0059](ADR-0059-library-adoption-and-complexity-reduction.md).

## Контекст

[ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md) зафиксировали жёсткий запрет на разрастание ядра `vrn-desk` в универсальный «комбайн». Одновременно реальная эксплуатация Vernier показала, что часть востребованных инженерных возможностей — академический поиск (`arXiv` / `OpenAlex` в `vrn agent research`), публикация одобренных комментариев и приём сигналов из `Jira`, извлечение текста из `PDF`/`Office`/веб-страниц, импорт трасс внешних IDE и локальные эмбеддинги — создаёт архитектурное напряжение именно из-за того, что их парсеры, сетевые клиенты и тяжёлые зависимости вшиты в единый процесс `vrn-desk` / `vrn` и в корневой `go.mod`:

1. **Расширенная поверхность атаки внутри доверенного процесса.** Парсинг недоверенных ZIP/OOXML/PDF/HTML/XML-документов (`excelize/v2`, `dslipak/pdf`, `go-readability/v2`, `html-to-markdown/v2`, парсеры `arXiv`), вызов внешних утилит (`pdftotext`, `docling`, `uvx`) и работа с токенами внешних трекеров (`VRN_JIRA_TOKEN`) происходят в одном адресном пространстве с пулом соединений PostgreSQL 17, операторскими токенами и транзакционным ядром решений.
2. **Раздувание корневого `go.mod` и дистрибутива.** В корневом модуле накопились тяжёлые нецелевые деревья: `excelize/v2` с пятью транзитивными модулями, `dslipak/pdf`, парсеры HTML/веб-страниц, `cenkalti/backoff/v5`, а в CLI `vrn` — `ncruces/go-sqlite3` и целый WebAssembly-рантайм `tetratelabs/wazero` исключительно для импорта трасс внешних IDE. Автономная сборка `Vernier.app` дополнительно требует `BUNDLE_LLAMA=1` и 267 строк Mach-O релоцирования (`macos/scripts/bundle-llama.sh`), что сохраняло противоречие между [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md).
3. **Необходимость расширений без размывания инвариантов ядра.** Командам нужны детерминированные A0-сенсоры (Semgrep, SQL-совместимость, визуальные регрессии), уведомления (Telegram, Slack, webhook) и деплой-сигналы (ArgoCD/Flux), но без превращения Vernier в экосистему произвольного JavaScript в браузере или неконтролируемых плагинов, способных обойти `A0`, 2D IFC, `StablePrefixSHA` (`INV-002`) и `No Human Surveillance` ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).

При этом аудит кодовой базы показывает, что большая часть инфраструктурного фундамента уже реализована и покрыта тестами в Vernier:
- ограниченный по размеру фрейма NDJSON JSON-RPC 2.0 транспорт (`internal/coordinator/acp/transport.go`, `github.com/sourcegraph/jsonrpc2`);
- управление process group (`Setpgid: true`, `SIGTERM -> 3s -> SIGKILL`, `stderrTail` 64 KiB) в `internal/coordinator/acp/proc_unix.go` и строгий allowlist переменных окружения в `internal/desk/runtime/env.go`;
- ленивый запуск с `inFlight` refcount и generation-tagged `idleTimer` в `internal/rag/llama_runtime.go`, а также lid-sleep-safe `RunWatchdog` и circuit breaker (`gobreaker/v2`) в `internal/coordinator/watchdog.go`;
- AEAD-шифрование секретов с каноническим AAD (`internal/gitcheck/prpublish/aead.go`), 2D IFC / `StripIngressUnicode` / `AuditText` / `Redact` (`internal/security/{audit,detector,taint}.go`, `internal/rag/provenance.go`), `Signal v1` и `MCPBoundActionStore` (`internal/desk/knowledge/signal_v1_http.go`, `internal/desk/signal_pipeline.go`, `internal/desk/integrations/mcp_bound_actions.go`);
- зарезервированная граница операторского ACL (`internal/desk/routes/acl.go`) и поддержка рёбер `via: runtime` в проверке C4 Reflexion (`internal/openspec/reflexion/reflexion_report.go`), которая механически запрещает статические Go-импорты между хостом и плагинами.

Необходимо зафиксировать каноническую архитектуру **изолированной out-of-process плагинной платформы Vernier**, которая сохраняет 100% востребованной функциональности, очищает `vrn-desk` и корневой `go.mod`, и структурно защищает все инварианты ядра.

## Решение

### 1. Граница Core vs Out-of-Process Plugins vs Non-Goals (лакмусовый тест из 5 критериев)

Принадлежность любой возможности к ядру, out-of-process плагину или *Explicit Non-Goals* определяется детерминированным лакмусовым тестом из 5 критериев:

1. **Корень доверия и инварианты принятия решений.** Всё, что выступает источником истины для `A0-as-Oracle`, 2D IFC (`private = project-human-only`), AuthN/RBAC, `PolicyLease`, транзакционной машины состояний задач/публикаций, `StablePrefixSHA` (`INV-002`) и `tree_sha`, обязано оставаться в Core.
2. **Горячий путь по задержке.** Операции, исполняемые на каждый инструмент агента (O(1) `git hash-object` ~2–5 мс) или внутри жёсткого бюджета рендера (`FactSheet` <= `1500ms`), не переносятся через IPC и остаются в Core.
3. **Недоверенный парсинг и внешние протоколы.** Любые парсеры сложных бинарных/разметочных форматов (PDF, OOXML, HTML, XML), клиенты внешних API/трекеров/каталогов и обёртки над внешними CLI-утилитами обязаны работать в изолированном процессе плагина за серверным шлюзом санитаризации Core.
4. **Бюджет зависимостей (`ADR-0059`).** Тяжёлые транзитивные деревья, WASM-рантаймы и платформенно-специфичные релоцируемые бинарники запрещены в корневом `go.mod` и бинарниках `vrn` / `vrn-desk`; они изолируются в отдельных модулях `plugins/<id>/go.mod`.
5. **Соответствие миссии и запрет «комбайна».** Функции, противоречащие тишине интерфейса, приватному суверенитету или отсутствию слежки за человеком, запрещены полностью — в том числе в виде плагинов.

| Слой | Состав и ответственность | Жёсткие ограничения |
| --- | --- | --- |
| **Invariant Core (`vrn-desk`, `vrn`, PG17)** | SDD-каталог (`OpenSpec`/`ADR`/`C4`/`INV`), транзакционное ядро задач и ревью, `A0` (`Evaluator`, `test-guard`, `-mutate`, `holdout`/`ProtectedPaths`), `gitcheck` (`WorktreeTreeSHA`, `SnapshotBackend`, 3-way `merge`/`Bisect`, будущий in-core `jj`), 2D IFC / `AuditText` / `CheckNoSecrets` / `SecretCipher` (AEAD), `PolicyLease`, PG17 FTS/BM25/HNSW, `Signal v1` ledger, `MCPBoundActionStore`, `research_*_cache` + Citation Grounding Gate, `jira_comment` 2-фазная машина состояний, `internal/desk/artifacts/pdf.go` (хранение/отдача `desk_pdf`), `HTTPEmbedder`, `ACP + Gatekeeper`, `prpublish` (GitHub/GitLab/Gitea) и хост-супервизор `internal/plugins`. | Нулевые зависимости на парсеры Office/PDF/HTML, WASM SQLite, трекер-SDK и веса LLM; все решения, секреты и санитаризация остаются на сервере. |
| **Out-of-Process Plugins (`ADR-0064`)** | Официальный bundle Core-3 (`vrn-plugin-office`, `vrn-plugin-research`, `vrn-plugin-jira`), тяжёлые хвосты (`vrn-plugin-trace-import`, `vrn-plugin-embed-llama`, `vrn-plugin-maildir`), стратегические слоты Phase 2–3 (`sensor`, `embedder`/`reranker`, `notify`, `forge.deployment`, `memory`). | Исключительно отдельные процессы по `vernier.plugin.rpc/v1` за OS-песочницей, SHA-256 и `tool_schema_sha256` pinning, без статических Go-импортов (`via: runtime`) и без plugin JS/iframe в UI. |
| **Explicit Non-Goals (запрещено и в Core, и в плагинах)** | Встроенный UI-редактор кода / IDE / LSP в `DiffSheet`, произвольный исполняемый JS / `<iframe>` / кастомные React-бандлы плагинов в браузере, диктофон и CoreAudio, общекомандный мессенджер вне артефактов кода, слежка и поведенческие метрики людей ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)), вшивание весов LLM/GGUF в Go-бинарник `vrn-desk` или в Git, фиктивный Windows CI. | Не подлежит добавлению ни в ядро, ни в официальную плагинную поверхность. |

### 2. Канонический протокол `vernier.plugin.rpc/v1`, `FileRef`, `fd:3` AEAD и `Manifest v1`

Каноническим транспортом между хостом `internal/plugins` и воркером плагина устанавливается **JSON-RPC 2.0 поверх NDJSON (`\n`) через `stdin`/`stdout`**, полностью совместимый по примитивам с ACP-транспортом (`internal/coordinator/acp/transport.go`, `github.com/sourcegraph/jsonrpc2`) и MCP stdio:

- **Стриминговая дисциплина и фрейминг:**
  - `stdin`/`stdout` несут строго однострочные UTF-8 JSON-RPC 2.0 сообщения (`DefaultMaxFrameBytes = 4 MiB`, верхний предел `16 MiB`, защита `ErrFrameTooLarge`). Любой не-JSON байт в `stdout` немедленно завершает воркер с ошибкой `ErrProtocol`.
  - `stderr` используется исключительно для диагностики, буферизуется в 64 KiB `stderrTail` и перед записью в журнал проходит через `security.Redact` и literal-scrubber активных значений секретов.
- **Базовые системные RPC:**
  1. `vernier/initialize` *(Host -> Plugin)*: передаёт `protocol_version: "vernier.plugin.rpc/v1"`, `plugin_id`, `project_id`, провалидированный `config`, `scratch_dir`, `secrets_mode: "fd3"|"none"` и ресурсные лимиты; возвращает `capabilities_supported`, `tool_schemas`, `ready: true`. Хост самостоятельно вычисляет канонический SHA-256 от `tool_schemas` и сверяет его с закреплённым `plugin_trust_pin`.
  2. `vernier/health` *(Host -> Plugin)*: возвращает `{status: "ok"|"degraded"|"unhealthy", inflight, rss_bytes?, detail?}`.
  3. `vernier/shutdown` *(Host -> Plugin)*: мягкое завершение перед закрытием `stdin` и сигналом `SIGTERM` по `-pgid`.
  4. `vernier/cancel` *(Host -> Plugin notification)*: отмена конкретного `request_id`; при игнорировании дольше `2s` воркер принудительно завершается.
  5. `vernier/progress` и `vernier/log` *(Plugin -> Host notifications)*: сбрасывают heartbeat `RunWatchdog`, проходят редактирование секретов до логирования и не имеют права писать в стабильный префикс контекста агента.
- **Staged I/O через `FileRef` (0% base64-раздувания и нулевой доступ к рабочему дереву):**
  - Входные бинарные файлы размером > `64 KiB` (например, крупные PDF/XLSX/DOCX) читаются ядром строго внутри `os.OpenRoot` (`ReadFileSafe`), копируются с правами `0400` в `<scratch_dir>/in/<req_id>.bin` и передаются в RPC как `FileRef{Path, SHA256, SizeBytes, MimeType, ReadOnly: true}`. Плагин парсинга никогда не получает доступа к корню репозитория или каталогу данных Desk.
  - Выходные результаты > `256 KiB` (извлечённый Markdown, батч эмбеддингов) пишутся плагином в `<scratch_dir>/out/<req_id>.out`. Хост проверяет `os.Lstat` (исключая symlink-escape), читает через `io.LimitReader(f, max_response_bytes+1)`, сверяет `SHA256`, прогоняет текст через `StripIngressUnicode` + `AuditText` + `CheckNoSecrets` и удаляет staging-файлы после обработки.
- **AEAD-секреты через `fd:3` (`ADR-0052`):**
  - Обобщённые `SecretCipher` (AES-256-GCM с ротацией `VRN_MASTER_KEY`) и `EncodeCanonicalAAD` поднимаются из `internal/gitcheck/prpublish/aead.go` в `internal/security/aead.go`, а `prpublish/aead.go` остаётся тонким адаптером без дублирования криптографии.
  - Секреты плагинов хранятся в таблице PostgreSQL 17 `plugin_encrypted_secret` с каноническим AAD `v1|scope=plugin|project=<project_id>|plugin=<plugin_id>|field=<key>`, криптографически запрещающим перенос шифртекста между проектами, плагинами и полями.
  - Передача секретов воркеру происходит **исключительно через `cmd.ExtraFiles` (`fd:3` one-shot pipe)** при старте процесса (и `vernier/secrets.update` по `stdin` при горячей ротации в `daemon`-режиме) — **никогда** через `argv`, временные файлы на диске или переменные окружения.
- **`Manifest v1` (`manifest.json` + `--manifest`) и закрепление хешей (Pinning):**
  - Каждый плагин поставляет `manifest.json` (чистый JSON, чтобы `pkg/pluginapi` оставался 100% Go stdlib с нулём внешних зависимостей) и обязан возвращать идентичный манифест по флагу `--manifest`. Декларация в репозитории `<repo>/.vernier/plugins.yaml` парсится в YAML со строгим `KnownFields(true)` аналогично `.vernier/policy.yaml`.
  - Обязательные поля `Manifest v1`: `api_version: "vernier.plugin/v1"`, `id` (`^[a-z0-9][a-z0-9._-]{1,63}$`), `version` (строгий semver), `capabilities` (подмножество `{office, research, signal, action, sensor, embedder, reranker, notify, forge, memory}`), `entrypoint` (относительный путь без `..`) + таблица `sha256` по `(os/arch)`, `lifecycle`, `config_schema` (строгий поднабор JSON Schema v1: `string`, `boolean`, `integer`, `enum`, `secret`, `array<string>`, `group`, `help`; лимит 32 поля; серверная валидация через `google/jsonschema-go`), `permissions` (`network: none | loopback | allowlist_https` + `allowed_hosts`, `fs_read: none | passed_files | worktree_ro`, `fs_write: none | scratch_only`, `prompt_surface: none | dynamic_tail_only`) и `integrity.tool_schema_sha256` (обязателен для `action`/tool-плагинов по [ADR-0054](ADR-0054-external-signals-shared-context-and-pluggable-memory.md)/[ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)).
  - **Pinning против rug-pull и untrusted repo:** `<repo>/.vernier/plugins.yaml` лишь декларирует требуемый плагин и ожидаемый `sha256`; автозапуск бинарников из репозитория запрещён — плагин переходит в `pending_operator_approval` до явного подтверждения оператором (`vrn plugin trust` или кнопка «Одобрить» в UI). Перед каждым `exec` хост открывает бинарник `O_RDONLY`, сверяет `os.SameFile` и `SHA-256` с `plugin_trust_pin`, а после `vernier/initialize` проверяет канонический `tool_schema_sha256`. Любое несовпадение немедленно переводит плагин в fail-closed состояние `paused_drift` с записью в неизменяемый `security_audit_log`.

### 3. Жизненный цикл процессов (`oneshot`/`pooled` vs `daemon`) и политика деградации

Чтобы плагинная платформа не раздувала потребление RAM и не оставляла зависших процессов, хост `internal/plugins` поддерживает два канонических режима исполнения (переиспользуя примитивы `internal/rag/llama_runtime.go`, `internal/coordinator/acp/proc_unix.go` и `internal/coordinator/watchdog.go`):

1. **`oneshot` / `pooled` с idle TTL (`office`, `research`, `sensor`, `notify`):**
   - Процесс запускается лениво по первому запросу; в простое потребление памяти составляет **0 MB RAM**.
   - Конкурентность ограничивается `semaphore.Weighted` (`max_concurrency` от `1` до `16`), а `inFlight` refcount и generation-tagged `idle_ttl` (по умолчанию `60s`) гарантированно выгружают простаивающий воркер без гонок.
   - Порог `max_rss_mb` обеспечивает мягкую перезагрузку воркера при `inFlight == 0`.
2. **`daemon` с watchdog и circuit breaker (`jira` signal watcher, `embedder` для `vrn-plugin-embed-llama`):**
   - Поддерживается долгоживущий воркер под контролем lid-sleep/NTP-safe `RunWatchdog`, периодического `vernier/health` (раз в `15s`), exponential backoff с jitter и `FailFastBreaker` (`gobreaker/v2`: переход в `degraded_open` после 5 сбоев за 2 минуты на `60s`, затем half-open probe).
3. **Гарантированная остановка process group:** каждый воркер запускается с `Setpgid: true`; завершение всегда идёт по схеме `vernier/shutdown` -> закрытие `stdin` -> `SIGTERM` по `-pgid` -> `shutdown_grace` (`3s`) -> `SIGKILL` по `-pgid`, с контролем отсутствия утечек горутин через `goleak`.
4. **Чёткая семантика отказов по слотам:**
   - **Fail-open:** `office`, `research`, `embedder`, `memory` (офлайн PG17 FTS/BM25, кэш исследований и текстовые форматы продолжают работать штатно).
   - **Fail-closed:** `signal`, `action`, `sensor` с `enforcement: blocking` (ошибка, дрейф пина или тайм-аут дают `paused_drift` / `unknown` / блокировку `A0`, никогда не превращаясь в ложный «зелёный» результат).

### 4. Модель безопасности и 6 нерушимых инвариантов Vernier

Ни один плагин не способен ослабить контур безопасности ядра благодаря шести ортогональным барьерам:

1. **Zero-Trust Env Allowlist.** `cmd.Env` формируется с нуля по строгому allowlist (`PATH`, `LANG`, `LC_ALL`, `TZ`, `NO_COLOR`, `HOME=<scratch>`, `TMPDIR=<scratch>`, `VRN_PLUGIN_ID`, `VRN_SECRETS_FD=3`). В окружение плагина физически не попадают `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN`, `VRN_MASTER_KEY`, `DATABASE_URL`, `PGPASSWORD`, `SSH_AUTH_SOCK`, `AWS_*`, `ANTHROPIC_*`, `OPENAI_*` и `GH_TOKEN`.
2. **AEAD-секреты через `fd:3` (`ADR-0052`).** Фронтенд и HTTP API никогда не получают plaintext-секреты (только `{configured: bool, updated_at}`); запись идёт через write-only эндпоинт, передача воркеру — только через `fd:3`, а вывод логов проходит literal-scrubber.
3. **Pinning бинарника и схем инструментов.** Отсутствие автозапуска из репозитория, проверка `O_RDONLY` + `os.SameFile` + `SHA-256` перед `exec` и сверка `tool_schema_sha256` при `initialize` исключают подмену бинарника и rug-pull описаний инструментов.
4. **OS-уровневая песочница (defense-in-depth):**
   - **macOS:** динамически генерируемый Seatbelt-профиль (`/usr/bin/sandbox-exec -f <scratch>/sandbox.sb`) с `(deny default)`, чтением только системных библиотек (`/System`, `/usr/lib`), каталога плагина и (только при `fs_read: worktree_ro`) read-only рабочего дерева, записью строго в `<scratch_dir>`, явным `(deny file-read*)` на `~/.ssh`, `~/.aws`, `~/.gnupg`, `$DATA_DIR/*.token`, `~/.vernier/runtime.yaml` и `(deny network*)` для `office` и офлайн-`sensor`.
   - **Linux / Docker:** `PR_SET_NO_NEW_PRIVS` + `RLIMIT_*` + pure-Go Landlock LSM (ядро >= 5.13, без привилегий `root`).
   - При недоступности механизмов ОС-песочницы статус плагина честно отображает `sandbox_mode: "rlimit_only"`, а опция `plugins.require_os_sandbox: true` переводит запуск в строгий fail-closed.
5. **2D IFC (`private = project-human-only`), `StablePrefixSHA` (`INV-002`) и `A0-as-Oracle`:**
   - На входе в любой плагин `ReadClearance{AllowPrivate: false}` отрезает приватные hunk-заметки, командное ревью и приватный `SharedContext`.
   - На выходе весь текст принудительно маркируется `integrity = untrusted_external` и проходит серверные `StripIngressUnicode`, `AuditText` и `CheckNoSecrets`.
   - Поле `prompt_surface` допускает максимум `dynamic_tail_only` — плагины структурно не могут изменять ранги `0..4` в `internal/agentcli/contextpack/prefix_cache.go` (`INV-002`, [ADR-0039](ADR-0039-cache-aware-context-prefix.md)).
   - Плагины слота `sensor` вызываются строго **после** Core `eval.Evaluate` (пакет `internal/eval` не импортирует `internal/plugins`), обеспечивая монотонное усиление: `A0_final = CoreA0 && AllBlockingSensorsPassed`.
6. **Operator-Only периметр `/api/plugins/*`.** Префиксы `/api/plugins` и `/api/plugins/` вносятся в `operatorOnlyExact` / `operatorOnlyPrefixes` (`internal/desk/routes/acl.go`, `checkReservedBoundary` паникует при старте при любой попытке ослабить ACL). Агенты и коннекторы получают `403` на управление плагинами и взаимодействуют лишь с высокоуровневыми контрактами ядра (`vrn agent research`, `vrn agent rag`, MCP).

### 5. Вынесение Core-3, тяжёлые хвосты и zero-downtime миграция

#### 5.1 Core-3 (Phase 1)

| Официальный плагин | Выносится в `plugins/<id>/` (отдельный `go.mod`) | Остаётся в Vernier Core (100% сохранение контрактов) |
| --- | --- | --- |
| **`vrn-plugin-office`** (`extract.document`) | Парсинг `XLSX` (`extract_office*.go`, `excelize/v2` + 5 транзитивных модулей), `DOCX` (с 32 MiB zip-bomb guard), будущий `PPTX`, `PDF` (`dslipak/pdf`, `PDFToTextConverter`/`Docling`/`MarkItDown`/`PDFConverterChain`), а также веб-извлечение (`ingest_web.go`, `go-readability/v2` + `html-to-markdown/v2`). | **`internal/desk/artifacts/pdf.go`** (81 LOC, 0 зависимостей — это хранение и отдача артефактов `desk_pdf` по `GET /files/{id}/{name}`, **не** парсер PDF!); `ReadFileSafe` (`os.OpenRoot`), текстовые форматы (`.md/.yaml/.json/.sql/.csv`), chunker/BM25/HNSW, `AuditText`/`Redact` и узкий интерфейс `rag.BinaryExtractor`. |
| **`vrn-plugin-research`** (`research.search`, `research.fetch`) | `arxiv.go`, `openalex.go`, сетевой клиент, SSRF allowlist (`export.arxiv.org`, `api.openalex.org`), проверка DNS-rebinding IP, no-redirect, XXE guard, лимит 2 MiB и polite rate-limiter. | PG17 таблицы `research_paper_cache` и `research_query_cache` + sqlc-запросы, офлайн PG17 FTS, `/api/agent/research/*`, CLI `vrn agent research`, **Citation Grounding Gate** (`ExtractCitations` / `CheckCitations`), серверный `SanitizePaper` + 2D IFC и интерфейс `research.Provider`. |
| **`vrn-plugin-jira`** (`signal` + `action.jira.*`) | `internal/jira/client.go` (REST v2 PAT + будущий Cloud v3, `httptrace` pre-write-only retry, `backoff/v5`, no-redirect, лимиты 16/32/128 KiB) и входящий Jira-поллер/вебхук -> `Signal v1` с защитой `IsEcho`. | Таблица `jira_comment` и транзакционная 2-фазная машина состояний (`draft -> unknown -> sent`, запись `SpecFactUnknown` **до** сетевого вызова, `CanAutoRetry = false` при `unknown`, `CheckRunTaint(..., ActionPublish)`), `Signal v1` ledger, `SignalPipeline`, `MCPBoundActionStore` (`human_direct`), CLI `vrn agent submit -issue -jira-body` и интерфейс `CommentPublisher`. |

#### 5.2 Тяжёлые хвосты (Phase 1.5–2)

- **`vrn-plugin-trace-import`:** выносит `cmd/vrn/trace_import_{cursor,codex,opencode,sqlite}.go` и полностью удаляет из CLI `vrn` зависимости `github.com/ncruces/go-sqlite3`, `ncruces/go-sqlite3-wasm` и WebAssembly-рантайм `tetratelabs/wazero`.
- **`vrn-plugin-embed-llama`:** daemon-плагин (слот `embedder`/`reranker`) с собственным idle TTL и загрузкой GGUF. Удаляет ~1,000+ LOC из `internal/rag/llama_*.go`, `LlamaReranker`, `rag_runtime.go` и **полностью заменяет `BUNDLE_LLAMA=1` и `macos/scripts/bundle-llama.sh`** (267 LOC Mach-O `otool`/`install_name_tool`), окончательно снимая противоречие между [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md). Удалённые OpenAI/Ollama-эндпоинты остаются в компактном `HTTPEmbedder` ядра.
- **`vrn-plugin-maildir`:** выносит импорт `.eml` (`internal/desk/mail/{eml,import}.go`) в изолированный плагин `signal`/`ingest`.

#### 5.3 Zero-Downtime 4-шаговый план перехода

1. **Этап 0 (Фундамент):** общий `internal/security/aead.go`, leaf-модуль `pkg/pluginapi` (0 внешних зависимостей) и хост-супервизор `internal/plugins` + PG17-миграции (`plugin_trust_pin`, `plugin_encrypted_secret`, `plugin_config`).
2. **Этап 1 (Интерфейсные швы):** выделение чистых интерфейсов `research.Provider`, `rag.BinaryExtractor` и `CommentPublisher` в Core без изменения поведения.
3. **Этап 2 (Официальные плагины + Parity-тесты):** сборка `plugins/{office,research,jira}` и прогон существующих unit- и adversarial-тестов (`challenge_r4_office_test.go`, `challenge_r5_clients_test.go`, `internal/jira/client_test.go`, `delivery/features_test.go`, `coordination/research_test.go`) против обоих адаптеров (in-process и RPC).
4. **Этап 3 (Cutover и очистка `go.mod`):** переключение default на out-of-process bundle, удаление in-process дубликатов, `go mod tidy` и добавление в `openspec/architecture.yaml` контейнера `plugin-workers` с рёбрами `via: runtime` (механическая защита в `arch check -reflexion -strict`).

### 6. Приоритизация стратегических слотов (Phase 2–3) и явные исключения

Чтобы избежать раздувания протокола в День 1, стратегические слоты вводятся строго по приоритету ROI и сохранности инвариантов:

| Фаза | Приоритет | Слот | Архитектурный контракт |
| --- | --- | --- | --- |
| **Phase 2** | **#1** | **`sensor`** (`sensor.v1`) | Детерминированный A0-верификатор по read-only `tree_sha` (Semgrep, SQL backward-compat guard, Playwright visual regression, бюджеты бандла/производительности). Монотонное усиление (`CoreA0 && AllBlockingSensorsPassed`), кэш в PG17 по `(tree_sha, base_sha, plugin_sha256, config_sha256)` для `mode: "diff"`, поддержка `holdout` / `ProtectedPaths` из `.vernier/policy.yaml`. Исполняется в `evaluate`/`merge`; в `FactSheet` (бюджет `1500ms`) попадают предрассчитанные результаты, а диагностики рендерятся inline в `DiffSheet`. |
| **Phase 2** | **#2** | **`embedder`** (+ `reranker`) | `vrn-plugin-embed-llama` заменяет `BUNDLE_LLAMA=1` и `macos/scripts/bundle-llama.sh`, освобождая ядро от локальной оркестрации `llama-server` при сохранении лёгкого `HTTPEmbedder` для внешних API. |
| **Phase 2** | **#3** | **`notify`** (`notify.v1`) | Один метод `notify.send` (Telegram, Slack, Webhook, ntfy, PagerDuty) для событий `decision.blocked`, `schedule.deadlock_scc`, `budget.alert`, `shift.summary`. До вызова плагина Core жёстко применяет: (1) 2D IFC **hard drop** на `private` (даже без счётчиков), (2) `coordinator.InterventionBudget` (`P0` bypass, cooldown, digest), (3) строгую схему по [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md) — запрет `operator_id` и любых метрик скорости/усталости человека. |
| **Phase 3** | **#4** | **`forge.deployment`** | Лёгкий подписанный профиль `Signal v1` / webhook для ArgoCD/Flux/CI -> ось `deployment` ([ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)) с серверной проверкой `FromGitMerge == false`. Встроенные GitHub/GitLab/Gitea в `prpublish` остаются в Core (0 зависимостей, zero-config); `forge.pr` выносится только при появлении реального спроса на Azure DevOps/Gerrit. |
| **Phase 3** | **#5** | **`memory`** (`memory.index`) | Реализован (`VRN-1353`): интеграция Hindsight вынесена в автономный out-of-process плагин `vrn-plugin-hindsight` (`plugins/hindsight/`) поверх capability `memory.index` (`pkg/pluginapi`: JSON-RPC методы `memory/rank`, `memory/retain`, `memory/invalidate`) и адаптера `PluginMemoryProvider` поверх `LocalPG17Provider` в `internal/desk/knowledge/`. Инварианты [ADR-0054](ADR-0054-external-signals-shared-context-and-pluggable-memory.md) сохраняются в ядре: `public`-only фильтрация, ранжирование строго по каноническому SHA-256 `document_id`, `750ms` fail-open деградация к локальному порядку, `Invalidate` и передача `api_key` исключительно по каналу секретов. |

**Почему два слота сознательно исключены из плагинного IPC:**
- **`runner` стандартизуется на ACP (`ADR-0032`, `ADR-0042`):** `internal/coordinator/runner_acp.go` и `~/.vernier/runners.yaml` уже обеспечивают `Gatekeeper`, `LoopDetector`, `EpisodeTrace` и валидацию read-only MCP. Новые CLI-агенты подключаются через тонкие ACP-адаптеры (`vrn-acp-*`) без создания второго проприетарного runner-протокола.
- **`vcs` (`jj`) остаётся in-core за `gitcheck.SnapshotBackend` ([ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)):** Уровень 1 (`git hash-object`) вызывается на каждую запись файла (~2–5 мс), `FactSheet` ограничен `1500ms`, а `tree_sha` — корень доверия `A0`. Поскольку colocated `jj` использует стандартное Git-хранилище объектов, компактный in-core `JJSnapshotBackend` за интерфейсом `SnapshotBackend` даёт 0 мс IPC-налога и не размывает границу `A0`.

### 7. Декларативный UI, операторский CLI, монорепо и упаковка

1. **Декларативный UI (`GlobalSettingsDialog -> Плагины`, Quiet Precision):**
   - В `GlobalSettingsDialog` добавляется вкладка `Плагины` (видна локально и для `can_admin` в `--mode=remote`).
   - **Ноль plugin JS, ноль `<iframe>`, ноль кастомного React на плагин:** универсальный `PluginSchemaForm` рендерит строго разрешённый поднабор `config_schema` стандартными компонентами дизайн-системы Vernier.
   - Секреты в UI отображаются в состоянии покоя как `•••••• (обновлён <дата>)` с действиями `Заменить` и `Удалить` через write-only `PUT /api/plugins/{id}/secrets/{key}`; `PATCH .../config` никогда не затирает неизменённые секреты.
   - **Тихий День-1 (Progressive Disclosure):** `office` и `research` включены в официальный bundle по умолчанию (0 MB RAM в простое) и работают прозрачно; `jira`, `notify`, `forge` находятся в свёрнутой секции «Доступные интеграции» без навязчивых баннеров. Все результаты плагинов отображаются исключительно в существующих поверхностях (`StreamSheet`, `DiffSheet`/`FactSheet`, `TerritoryOverlay`, `EntitySheet`).
2. **Операторский CLI (`vrn plugin ...`):**
   - Регистрируется в группе операторских команд `cmd/vrn/main.go` (строго вне `vrn agent` и вне авто-одобряемых `codexrules`): `list`, `status`, `inspect`, `enable|disable`, `trust`, `config` (отклоняет поля `type: "secret"`), `secret <id> set <key> [--stdin]` (TTY без эха или stdin, никогда аргументом CLI) / `delete` / `list`, `test`, `install <path|https-url> --sha256 <hex>` (`--sha256` обязателен, fail-closed, ставится выключенным), `remove`, `doctor [--fix]` (также интегрирован в `vrn doctor` для проверки пинов, прав и очистки orphan-процессов `vrn-plugin-*`).
3. **Структура монорепо и сборка (`Makefile`):**
   - `pkg/pluginapi` (отдельный leaf `go.mod`, 0 внешних зависимостей) и `plugins/<id>/go.mod` живут в монорепо с независимыми модулями. Файл `go.work` **не коммитится** (в `.gitignore`, опциональный `make go-work`), что гарантирует изоляцию корневого `go.mod` и совместимость с `-mod=readonly`.
   - Цели `Makefile`: `build-core`, `build-plugins`, `build-all`, `test-plugins`, переменная `BUNDLE_PLUGINS ?= 1` для `macos-app` / `macos-sync`.
4. **Упаковка macOS `Vernier.app` (критическое правило APFS / `codesign`):**
   - **Запрещено** размещать плагины в `Vernier.app/Contents/Plugins/`: на case-insensitive APFS этот путь конфликтует с зарезервированной Apple директорией `Contents/PlugIns` (для `.appex`), ломает `codesign --verify --deep --strict` и очищается скриптом `macos/sync-app.sh` (`rm -rf "$CONTENTS/PlugIns"`).
   - **Каноническое размещение:** Mach-O бинарники плагинов упаковываются в **`Vernier.app/Contents/Helpers/plugins/<id>/vrn-plugin-<id>`** (автоматически подписываются существующим `sign_macho_tree_bottom_up "$HELPERS"` в `macos/build-app.sh`), а метаданные `manifest.json` и `SHA256SUMS` — в **`Vernier.app/Contents/Resources/plugins/<id>/`**.
5. **Упаковка `--mode=remote` (Docker):**
   - В `Dockerfile.remote` официальный bundle собирается в `/usr/local/lib/vernier/plugins` (`root:root`, read-only для UID `10001`). Пользовательские плагины подключаются только через read-only bind mount (`/etc/vernier/plugins:ro`) с флагом `-plugins-pins-file` при дефолтном `-plugins-allow-custom=false` (fail-closed, без скачивания бинарников в рантайме).

## Альтернативы и последствия

| Вариант | Причина отклонения | Выбранный подход |
| --- | --- | --- |
| Стандартный Go `plugin` (`.so`) | Общее адресное пространство с `vrn-desk` (падение парсера валит сервер), не выгружается из памяти, жёсткая привязка к идентичной версии Go и флагам сборки, только Go. | Out-of-process воркеры по NDJSON JSON-RPC 2.0 через `stdio` с изоляцией процессов и полиглотностью. |
| HashiCorp `go-plugin` (gRPC / protobuf) | Втягивает тяжёлое дерево gRPC, protobuf, yamux и HCL в корневой `go.mod` (нарушает [ADR-0059](ADR-0059-library-adoption-and-complexity-reduction.md)) и требует кодогенерации proto даже для простых плагинов. | `pkg/pluginapi` на 100% Go stdlib + переиспользование `sourcegraph/jsonrpc2`, уже присутствующего в `go.mod` для ACP. |
| Wasm / Extism как основной транспорт | Требует встраивания Wasm-рантайма в `vrn-desk` и не подходит для нативных сетевых клиентов, внешних CLI (`pdftotext`/`docling`) и локального инференса (`embed-llama`). | Нативные процессы + OS-песочница (Seatbelt / Landlock); Wasm допустим лишь как будущий опциональный backend для pure-compute сенсоров. |
| Unix Domain Sockets (UDS) вместо `stdio` | Ограничение длины пути `SUN_LEN = 104` байт на macOS, риск висячих `.sock`-файлов при аварийной остановке и усложнение песочницы. | Канонический `stdio` + `FileRef` в `<scratch_dir>` + `fd:3` для секретов (единая модель с ACP и MCP stdio). |
| Кастомный UI плагинов (JS / `<iframe>`) | Расширяет XSS-поверхность, разрушает эстетику Quiet Precision ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)) и усложняет CSP/удалённый режим. | Декларативная `config_schema` в `GlobalSettingsDialog -> Плагины` и рендер данных исключительно в штатных листах Vernier. |
| Кастомный плагинный IPC для `runner` и `vcs` (`jj`) | Дублирует стандартный `ACP + Gatekeeper` для раннеров; вынос `vcs` добавляет IPC-налог на O(1) горячий путь записи и размывает корень доверия `A0` (`tree_sha`). | Стандартизация раннеров на ACP (`vrn-acp-*`) и сохранение `SnapshotBackend` (`git` + будущий `jj`) в Core. |

**Последствия:**
- **Положительные:** корневой `go.mod` освобождается от 12+ тяжёлых модулей уже на Phase 1 (и от `wazero`/SQLite WASM и `BUNDLE_LLAMA=1` на Phase 1.5–2); парсинг недоверенных документов и сетевые токены трекеров физически изолируются от памяти `vrn-desk` и PG17; появляется строгий, безопасный и полиглотный механизм расширений (`sensor`, `embedder`, `notify`, `forge.deployment`) без нарушения ни одного из пяти инвариантов [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md).
- **Компромиссы:** добавляется хост-супервизор `internal/plugins`, многомодульная сборка `plugins/*` в `Makefile`/`Vernier.app`/`Dockerfile.remote` и обязательный цикл pinning (`SHA-256` + `tool_schema_sha256`), что компенсируется переиспользованием готовых примитивов ACP/AEAD/Watchdog и поэтапной zero-downtime миграцией с parity-тестами.

## Проверка

- **Структура каталога ADR и спецификаций:** `vrn agent spec validate`, `vrn agent adr show ADR-0064`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion` и `go test ./scripts/...` (включая генерацию портала с тегом `pagesgen`).
- **Контракты и изоляция хоста (по мере реализации этапов):**
  - нулевые внешние зависимости `pkg/pluginapi` и отсутствие статических импортов `internal/plugins -> plugins/*` (`arch check -reflexion -strict` с рёбрами `via: runtime`);
  - unit- и `-race`/`goleak`-тесты супервизора (`oneshot`/`pooled` idle TTL, `daemon` watchdog/circuit-breaker, `Setpgid` teardown, `FileRef` no-symlink escape, `ErrProtocol`, `ErrFrameTooLarge`);
  - security-тесты Zero-Trust env allowlist, AEAD `fd:3` с проверкой AAD-привязки, SHA-256 / `tool_schema_sha256` pinning (`paused_drift` + `security_audit_log`), OS-песочницы Seatbelt/Landlock, ACL `403` для агентов на `/api/plugins/*` (`internal/desk/routes/acl_test.go`), 2D IFC (`private` hard drop) и неизменности `StablePrefixSHA` (`INV-002`);
  - 100% parity-прохождение существующих тестов `office`, `research` и `jira` через out-of-process адаптеры, очистка корневого `go.mod` и прохождение `codesign --verify --deep --strict` для `Vernier.app/Contents/Helpers/plugins/`.

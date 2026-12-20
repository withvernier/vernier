# Design: Crash-Only устойчивость, телеметрия `skill_sha`, честный friction и карантинный research

## 1. Архитектура трёх опор и границы C4

```mermaid
flowchart LR
  subgraph P1["Опора 1: Crash-Only (Этап C1)"]
    OPEN["desk.Open()"] --> PID["pg_pidguard\n(proc_pidpath + epoch + sock)"]
    OPEN --> DFS["WriteFileDurable\n(F_FULLFSYNC + parentDir)"]
    OPEN --> REC["startup_reconcile\n(PGID kill -> git locks -> DB)"]
    SESS["sessionSecret\nHMAC(operatorToken)"] --> UI["vrn-workspace-v2:<projectKey>"]
    MAC["DeskLifecycleMonitor.swift\n(terminationHandler + didWake + SMAppService)"] --> OPEN
  end

  subgraph P2["Опора 2: Самооптимизация без Goodhart (Этап C2)"]
    ACC["UsageAccumulator\n(claude/agy/codex)"] --> TEL["run_telemetry + harness_event\n(skill_sha, profile_id)"]
    SK["skill-catalog (C2)\nskills.SkillSHA256()"] --> TEL
    FRIC["vrn agent friction\n(blameless)"] --> CORR["Серверная сверка\n(статус скрыт от агента)"]
    TEL --> CORR
    CORR --> CARD["Card: harness_improvement\n-> L1 proposal оператора"]
    TEL --> MET["GET /metrics (allowlist)\n+ PG17 когорты + OTel JSONL"]
  end

  subgraph P3["Опора 3: Карантинный research и code AST (Этапы C3–C4)"]
    DESK["desk"] --> RES["research (C3)\nallowlist + SSRF/XXE/DoS"]
    RES --> SEC["security.AuditText\n(2-pass, abstract <= 1200)"]
    RES --> API["scholarly-apis\n(arXiv + OpenAlex)"]
    RES --> FTS["PG17 FTS cache\n+ Citation Grounding Gate"]
    CLI["agent CLI"] --> AST["spec-catalog / internal/langast\nvrn agent code map|outline|refs|impact"]
  end
```

### Границы C4 по этапам
- **Stage 0 (VRN-395):** `openspec/architecture.yaml` не меняется; ADR-0023 ссылается только на существующие C4-компоненты (`desk`, `coordinator`, `agent`, `spec-catalog`, `security`, `gitcheck`, `mail-ui`, `model`).
- **Этап C2:** пакет `skills` выделяется в листовой C4-компонент `skill-catalog` (`code: [skills]`), на который ссылаются `agent`, `desk` и `coordinator` без циклов.
- **Этап C3:** добавляются C4-компонент `research` (`code: [internal/research]`, контейнер `server`) и внешняя система `scholarly-apis` с рёбрами `desk -> research`, `research -> security`, `research -> scholarly-apis`. Ни `agent`, ни `coordinator` не обращаются к `scholarly-apis` напрямую.
- **Этап C4:** `vrn agent code map|outline|refs|impact` использует уже существующее ребро `agent -> spec-catalog` (`internal/langast`) без добавления новых C4-рёбер.

## 2. Инварианты Опоры 1 (Crash-Only и 100% восстановление)

1. **`postmaster.pid` и APFS durability:**
   - Stale `postmaster.pid` удаляется только при одновременном выполнении 3 проверок: несовпадение `proc_pidpath`/`/proc/<pid>/exe` с `postgres` (или отсутствие PID), несовпадение `start epoch` (строка 3 `postmaster.pid`, допуск `±2s`), отсутствие отвечающего Unix-сокета `.s.PGSQL.<port>`.
   - На `darwin` в `postgresql.conf` принудительно поддерживается `wal_sync_method = fsync_writethrough`.
   - `WriteFileDurable` пишет во временный файл в том же каталоге → `F_FULLFSYNC`/`fsync` → `os.Rename` → `fsync(parentDir)`.
2. **Детерминированный порядок `desk.Open()` и `App.Close()`:**
   - В `desk.Open()` до старта HTTP/SSE выполняются: (1) завершение живых PGID прошлого поколения (`SIGTERM` → `3s` → `SIGKILL` с проверкой `process_started_at`); (2) очистка stale `.git/*.lock` и `.git/worktrees/*/index.lock` при отсутствии живого процесса `git`; (3) reconcile `coordinator_dispatch`, `work_run`, `coordinator_turn`, `coordinator_intake_job`, `desk_commands`.
   - В `serve()` и `App.Close()` порядок строго обратный: остановка HTTP-сервера → остановка `WatchGit`, `maildir`, `chief`, `coalescer`, `intake`, `merges`, `runners`, SSE-брокера → `a.db.Close()` → `pg_ctl -m fast stop` → `a.lock.Close()`.
3. **Атомарный resume, fallback и монотонный watchdog:**
   - `resumeDispatch` резервирует исходную запись через CAS `UPDATE coordinator_dispatch SET resumed_by_dispatch_id = $new WHERE id = $prev AND resumed_by_dispatch_id IS NULL`.
   - Ошибка `--resume` воркера инициирует fallback в свежую CLI-сессию в том же worktree с git-контекстом и записью `session_resume_fallback` в `harness_event`.
   - `RunWatchdog` хранит монотонное смещение от `startedAt` (`time.Since`), исключая влияние NTP и сна macOS.
4. **Сессии, UI и macOS:**
   - `sessionSecret = HMAC-SHA256(operatorToken, "vernier-session-secret-v1")`.
   - `localStorage` в UI изолируется по `projectKey` (`vrn-workspace-v2:<projectKey>:*`).
   - `DeskLifecycleMonitor.swift` реализует `terminationHandler` (exponential backoff), `NSWorkspace.didWakeNotification` и `SMAppService`.

## 3. Инварианты Опоры 2 (Телеметрия, `skill_sha` и анти-Goodhart)

1. **`UsageAccumulator` (`claude_jsonl`, `agy`, `codex_jsonl`):** при наличии валидного финального `result.usage` оно используется как authoritative итог без сложения с промежуточными `assistant.usage`; при обрыве до `result` суммируются уникальные шаги; раздельно учитываются `cache_read_tokens` и `cache_creation_tokens`.
2. **`skills.SkillSHA256()`:** детерминированный SHA-256 по отсортированным файлам `embed.FS`, записывается в `run_telemetry` и `harness_event`.
3. **Двойная доказательная база и информационный барьер:**
   - `harness_event` — append-only, пишет только сервер/хуки.
   - `vrn agent friction` — добровольный blameless-канал (`harness_friction`), сервер присваивает `corroborated` / `uncorroborated` / `contradicted`, но **никогда не раскрывает статус агенту**.
   - Знаменатель `Intervention Budget` (`10–18%`, по умолчанию `15%`) учитывает только содержательные завершённые циклы `(task_id, part_key, plan_version)` / валидные диспатчи, исключая холостые/отклонённые запуски.
   - Карточка `harness_improvement` всегда содержит `foil` (риск раздувания `SKILL.md`) и создаёт только L1-предложение оператора.
4. **Наблюдаемость:** `GET /metrics` допускает только allowlist низкокардинальных лейблов (`component`, `event_kind`, `status`, `profile_id`, `outcome`); когортная аналитика строится в PG17 через `sqlc`; локальный экспорт трасс использует формат `OTel GenAI JSONL`.

## 4. Инварианты Опоры 3 (Карантинный `research` и полиглотный `vrn agent code`)

1. **Сетевой периметр `internal/research`:** allowlist `export.arxiv.org` и `api.openalex.org` (HTTPS `443`), `net.Dialer.Control` с запретом loopback/RFC1918/link-local/ULA/multicast (SSRF и DNS-rebinding), запрет HTTP-редиректов, `encoding/xml` со `Strict = true` и пустым `Entity` (XXE), `io.LimitReader <= 2 MiB`, token-bucket rate limiter и `per-page <= 25` для OpenAlex.
2. **2D IFC карантин (CaMeL/FIDES):** `integrity = 'untrusted'`, `confidentiality = 'public'`, двухпроходная санитизация `security.AuditText` (при записи в PG17 и при сборке контекста), `abstract <= 1200` рун, PG17 FTS (`search_tsv` + GIN), эфемерные ходы Шефа без инструментов записи и без доступа к `zone = 'private'`, **Citation Grounding Gate** по таблице `research_paper`.
3. **`vrn agent code map|outline|refs|impact`:** работает поверх `internal/langast` для всех 10 языков без внешних LSP и без новых C4-рёбер.

## 5. Карта миграций 021–024 и анти-эрозийное разбиение sibling-файлов

- **Миграции (`internal/desk/sql/migrations/` + `make sqlc`, 0 inline SQL в `internal/desk/*.go`):**
  - `021_crash_only_reconcile_and_resume.sql` (`resumed_by_dispatch_id`, `process_started_at`, флаги `interrupted_by_restart` для turn/intake).
  - `022_telemetry_skill_sha_and_harness_events.sql` (расширение `run_telemetry` + `harness_event`).
  - `023_blameless_friction_and_improvement_cards.sql` (`harness_friction` + `coordinator_action_card.kind = 'harness_improvement'`).
  - `024_quarantined_research_cache.sql` (`research_paper` с `search_tsv` + GIN, `research_query_log`, `research_citation`).
- **Анти-эрозийные sibling-файлы (`<= 600` строк/файл, `<= 120` строк/функция):**
  - C1: `internal/desk/durable_fs*.go`, `internal/desk/pg_pidguard*.go`, `internal/desk/startup_reconcile.go`, `internal/desk/coordinator_resume.go`, `macos/Sources/DeskLifecycleMonitor.swift`.
  - C2: `internal/coordinator/usage_accumulator.go`, `skills/checksum.go`, `internal/desk/harness_telemetry.go`, `internal/desk/harness_friction.go`, `internal/desk/metrics_prometheus.go`, `cmd/vrn-agent/friction.go`.
  - C3–C4: `internal/research/{client,ssrf_guard,arxiv,openalex,sanitize}.go`, `internal/desk/research_service.go`, `internal/langast/{code_map,code_refs,code_impact}.go`, `cmd/vrn-agent/code.go`.

---
status: accepted
affects_c4: [desk, coordinator, agent, spec-catalog, security, gitcheck, ui-hq, ui-api, ui-desk, model, research]
capabilities: [worktree-git, work-review, agent-inbox, context-sources, spec-governance]
---

# ADR-0023: Crash-Only устойчивость, телеметрия `skill_sha`, честный friction и карантинный канал научного знания

> **Примечание этапа Stage 0:** в YAML frontmatter указаны только существующие C4-компоненты из `openspec/architecture.yaml`. Новые C4-компоненты `skill-catalog` (`code: [skills]`) и `research` (`code: [internal/research]`), а также внешняя система `scholarly-apis` вводятся в `openspec/architecture.yaml` на соответствующих этапах реализации (C2 и C3), сохраняя строгую валидность каталога на каждом шаге.

## В трёх правилах (объяснение за 60 секунд)

1. **Crash-Only устойчивость без ручного ремонта.** Любой внезапный обрыв (`SIGKILL`, перезагрузка macOS, сон/пробуждение, сбой PostgreSQL) переводит систему в консистентное состояние единым путём `desk.Open()` до старта HTTP/SSE: верифицированный `postmaster.pid`, `wal_sync_method = fsync_writethrough` и `WriteFileDurable` (`F_FULLFSYNC` + `fsync(parentDir)`), завершение живых PGID до освобождения `work_run`, очистка stale git lock-файлов, атомарный `resumed_by_dispatch_id`, монотонный watchdog, детерминированный `sessionSecret` и `projectKey`-изоляция `localStorage`.
2. **Самооптимизация харнеса без Goodhart-гейминга.** Телеметрия устраняет двойной подсчёт `assistant + result` через `UsageAccumulator`, привязывает каждый запуск к детерминированному `skills.SkillSHA256()` и разделяет доказательную базу на объективный журнал `harness_event` и добровольный blameless-канал `vrn agent friction`. Статус перекрёстной сверки (`corroborated`/`uncorroborated`/`contradicted`) скрыт от агента, знаменатель `Intervention Budget` защищён от инфляции, а предложения улучшений выходят только через карточку `harness_improvement` → L1-предложение оператора.
3. **Карантинное научное знание и полиглотный AST-анализ кода.** Доступ к arXiv и OpenAlex изолирован в будущем C4-компоненте `research` (`desk -> research -> security`, `research -> scholarly-apis`) с защитой от SSRF/DNS-rebinding/редиректов/XXE/DoS, двухпроходной санитизацией `security.AuditText`, `abstract <= 1200`, офлайн-кэшем PG17 FTS, эфемерными ходами Шефа и Citation Grounding Gate. Глубокий анализ кода `vrn agent code map|outline|refs|impact` строится на `internal/langast` внутри `spec-catalog` без новых C4-рёбер.

## Контекст

Три параллельных аудита кодовой базы Vernier (устойчивость и жизненный цикл, телеметрия и самооптимизация харнеса, внешние источники знаний и анализ кода) совместно с обзором рецензируемой литературы выявили системные разрывы в трёх взаимосвязанных областях:

### 1. Хрупкость при сбоях, рестартах и сне macOS
- **Риск потери данных и ложной диагностики PostgreSQL (`internal/desk/db.go`):** при инициализации `postgresql.conf` на macOS/APFS не задаётся `wal_sync_method = fsync_writethrough` (стандартный `fsync` на darwin не сбрасывает кэш контроллера диска); критичные файлы (`postgresql.conf`, `desk.v1`, `operator.token`, `connector.token`, манифесты бэкапов в `internal/desk/pgops/backup.go`, мигратор `macos/Sources/LegacyDataMigrator.swift`) записываются через `os.WriteFile` без `F_FULLFSYNC` и `fsync` родительского каталога. При аварийной остановке `pg_ctl` упирается в stale `postmaster.pid`, а слепое удаление PID-файла опасно из-за PID-recycling.
- **Фрагментированное восстановление после сбоя (`internal/desk/db.go`, `coordinator.go`, `coordinator_supervisor_cleanup.go`):** `reconcileOrphanedDispatches` запускается лениво через `Handler()`, а не в `desk.Open()` до старта HTTP/SSE; `work_run` освобождается без гарантированного завершения живого PGID прошлого поколения; не очищаются stale `.git/*.lock` и `.git/worktrees/*/index.lock`; не восстанавливаются зависшие `coordinator_turn` (`running`), `coordinator_intake_job` (`mapping`/`reducing`) и `desk_commands`.
- **Гонки возобновления и часы watchdog (`coordinator_supervisor_cleanup.go`, `internal/coordinator/watchdog.go`):** повторный `resumeDispatch` не защищён атомарным полем `resumed_by_dispatch_id`; ошибка `--resume` на протухшей CLI-сессии воркера обрывает диспатч вместо fallback в чистую сессию; `RunWatchdog` опирается на `time.Now().UTC().UnixNano()` (wall-clock), уязвимый к скачкам NTP и выходу macOS из сна.
- **Порядок остановки, сброс cookie и оболочка macOS (`cmd/vrn-desk/main.go`, `internal/desk/auth/principal.go`, `web/src/`, `macos/Sources/`):** при остановке необходимо строго завершать HTTP, фоновые циклы и координатор до `a.db.Close()` и `pg_ctl stop`; `sessionSecret` генерируется заново через `rand.Read` при каждом старте, вызывая `403 Forbidden` в открытом браузере/WebView после рестарта; часть ключей `localStorage` (`vrn-hidden-claims-v1`, `trails`) не изолирована по `projectKey`; в `DeskProcessManager.swift` (уже 597 строк) отсутствуют `terminationHandler` с backoff-восстановлением, реакция на `NSWorkspace.didWakeNotification` и интеграция `SMAppService`.

### 2. Слепые зоны телеметрии и риск Goodhart-гейминга
- **Двойной подсчёт токенов (`internal/coordinator/parsers.go`):** `claudeJSONLParser` извлекает `Usage` и на промежуточных событиях `assistant`, и на финальном `result`, в котором провайдеры отдают кумулятивный итог. Наивное суммирование завышает стоимость и расход контекста в разы; кроме того, не учитываются `cache_read_tokens` и `cache_creation_tokens`.
- **Отсутствие версионирования инструкций (`skills/embed.go`):** `run_telemetry` (миграция 004) не хранит отпечаток встроенных инструкций (`skill_sha`) и `profile_id`. Как показало исследование ETH Zurich (*Evaluating AGENTS.md*, 2026) и работы IEEE SCAM / ICSE JAWs, бесконтрольное расширение инструкций увеличивает расход токенов более чем на 20% без роста успешности. Без `skill_sha` невозможно проводить честный когортный анализ правок `SKILL.md`.
- **Отсутствие объективного журнала харнеса и честного канала обратной связи:** отказы `PreToolUse`, `check-write`, `test-guard`, `reflexion`, `erosion` и `taint` не агрегируются в единой таблице `harness_event`; у агента нет безопасного канала сообщить о трении в инструкциях, а если бы оценка полезности отчётов была видна агенту, возник бы риск Goodhart-гейминга (накрутка жалоб или размывание знаменателя `Intervention Budget`).

### 3. Отсутствие карантинного канала научного знания и дорогой обход кода
- **Нет безопасного доступа к рецензируемой литературе:** при подготовке ADR и архитектурных решений отсутствует верифицируемый офлайн-кэшируемый канал к arXiv/OpenAlex с 2D IFC карантином (CaMeL/FIDES) и проверкой существования цитат (Citation Grounding Gate).
- **Дорогая навигация агентов по коду:** пакет `internal/langast` (ADR-0022) уже даёт pure-Go AST для 10 языков, но агентам недоступны компактные CLI-проекции (`map`, `outline`, `refs`, `impact`), из-за чего тратятся лишние токены на слепое чтение крупных файлов.

Решение развивает [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md), [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md), [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md) и [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md).

## Рассмотренные варианты

| Область | Альтернатива | Решение |
| :--- | :--- | :--- |
| **Crash recovery** | Ручной `vrn doctor --repair` + удаление `postmaster.pid` по факту ошибки `pg_ctl` | Отклонено: опасно из-за PID-recycling, не лечит сиротские PGID, stale git locks и `coordinator_turn`; противоречит Crash-Only (Candea & Fox, 2003). **Выбрано:** единый startup reconcile в `desk.Open()` + 3-факторная проверка `postmaster.pid` + `WriteFileDurable`. |
| **Сессионный ключ** | Хранить `sessionSecret` в отдельном файле рядом с `operator.token` | Отклонено: лишний секретный артефакт и риск рассинхронизации при ротации токена. **Выбрано:** детерминированный `HMAC-SHA256(operatorToken, "vernier-session-secret-v1")`. |
| **Самоулучшение навыка** | Автоматическая правка `SKILL.md` агентом по самооценке или наградной шкале, видимой агенту | Отклонено: прямое нарушение периметра harness и классический закон Гудхарта (агент начнёт подгонять отчёты и раздувать инструкции). **Выбрано:** скрытая от агента сверка `harness_friction` × `harness_event` + карточка `harness_improvement` → L1-предложение оператора + когорты по `skill_sha`. |
| **Внешние научные статьи** | Разрешить воркерам или Шефу произвольный `curl`/web-fetch к любым URL | Отклонено: прямой вектор SSRF, indirect prompt injection и эксфильтрации приватной зоны. **Выбрано:** выделенный C4-компонент `research` (`export.arxiv.org` + `api.openalex.org`), 2D IFC карантин, двухпроходная санитизация и Citation Grounding Gate. |
| **Навигация по коду** | Внешние LSP-серверы (`gopls`, `jdtls`, `tsserver`) | Отклонено: тяжёлые внешние зависимости и медленный cold-start. **Выбрано:** `vrn agent code map|outline|refs|impact` поверх `internal/langast` в `spec-catalog` без новых C4-рёбер. |

## Решение

### Опора 1: Crash-Only устойчивость и 100% восстановление

1. **Защита `postmaster.pid` от PID-recycling (`internal/desk/pg_pidguard*.go`):**
   - Перед удалением stale `postmaster.pid` проверяются три независимых условия: (а) процесс с этим PID отсутствует либо его исполняемый путь (`proc_pidpath` на macOS / `/proc/<pid>/exe` на Linux) не соответствует бинарнику `postgres`; (б) время старта процесса ОС не совпадает с `start epoch` (строка 3 файла `postmaster.pid`, допуск `±2s`); (в) в `unix_socket_directories` нет отвечающего Unix-сокета `.s.PGSQL.<port>`.
   - Если хотя бы одно условие указывает на живой `postgres` нашего поколения, удаление запрещено (`fail-closed`). Только при доказанно мёртвом/переиспользованном PID stale `postmaster.pid` удаляется атомарно перед `pg_ctl start`.
2. **Долговечность хранения на APFS и POSIX (`internal/desk/durable_fs*.go`, `db.go`, `backup.go`, `principal.go`):**
   - При генерации/синхронизации `postgresql.conf` на `runtime.GOOS == "darwin"` обязательно выставляется `wal_sync_method = fsync_writethrough` (вызывает `F_FULLFSYNC` на APFS).
   - Все критичные файлы (`postgresql.conf`, `desk.v1`, `operator.token`, `connector.token`, конфиги координатора, манифесты бэкапов и состояние `LegacyDataMigrator`) записываются через единый `WriteFileDurable(path, data, perm)`: создание временного файла в том же каталоге (`0600`) → запись → `fcntl(F_FULLFSYNC)` на darwin / `fsync` на Unix → `Close` → `os.Rename` → `fsync` дескриптора родительского каталога (`parentDir`).
3. **Единый startup reconcile в `desk.Open()` до старта HTTP/SSE (`internal/desk/orchestration/coordination/coordinator_recovery.go`, `internal/desk/pgops/worktree_locks.go`):**
   - Выполняется синхронно в `desk.Open()`/`OpenProject()` сразу после `connectAndInitializeDB` и **до** открытия HTTP-слушателя, SSE-брокера и запуска цикла координатора:
     1. **Завершение живых PGID прошлого поколения** по сохранённым `coordinator_dispatch.pgid` (`SIGTERM` → grace period `3s` → `SIGKILL` с предварительной проверкой `process_started_at` против PID-recycling) — **строго до** освобождения `work_run` и снятия блокировок путей.
     2. **Очистка stale Git lock-файлов** (`.git/index.lock`, `.git/HEAD.lock`, `.git/packed-refs.lock`, `.git/worktrees/*/index.lock`, `.git/worktrees/*/HEAD.lock`) в репозитории и worktree только при отсутствии активного процесса `git` в этом каталоге.
     3. **Reconcile всех таблиц состояния:** `coordinator_dispatch` (`queued`/`running`/`stalled` → `stopped` + `interrupted_by_restart = true`), освобождение связанных `work_run`, `coordinator_turn` (`running` → `failed`), `coordinator_intake_job` (`mapping`/`reducing` → `failed`), незавершённые резервы и команды `desk_commands` → безопасный терминальный статус.
4. **Атомарный resume, fallback сессии, монотонный watchdog и порядок остановки:**
   - В `coordinator_dispatch` добавляется колонка `resumed_by_dispatch_id` (миграция 021); `resumeDispatch` выполняет атомарный CAS (`UPDATE ... SET resumed_by_dispatch_id = $new WHERE id = $prev AND resumed_by_dispatch_id IS NULL`), исключая гонку двойного возобновления.
   - Если внешний CLI возвращает ошибку на `--resume` (протухшая/удалённая сессия провайдера), супервизор переводит попытку на **fallback в свежую сессию** в том же worktree с передачей git-статуса и краткой сводки предыдущей попытки, записывая событие `session_resume_fallback` в `harness_event`.
   - `RunWatchdog` (`internal/coordinator/watchdog.go`) переводится на монотонный отсчёт времени (вычисление elapsed через `time.Since(w.startedAt)` и хранение монотонного смещения последней активности в наносекундах от `startedAt` вместо `UnixNano()`), что исключает ложные срабатывания при коррекции NTP и пробуждении macOS.
   - Порядок остановки (`cmd/vrn-desk/main.go`, `internal/desk/db.go`): сначала останавливаются HTTP-сервер, `WatchGit`, `maildir`, Шеф-координатор, Event Coalescer, intake-воркеры, `merges`, `runners` и SSE-брокер, и **только после завершения всех горутин** вызываются `a.db.Close()` и `pg_ctl -m fast stop`.
5. **Бесшовный операторский опыт (`principal.go`, `web/src/`, `macos/Sources/`):**
   - `sessionSecret` вычисляется детерминированно как `HMAC-SHA256(operatorToken, "vernier-session-secret-v1")` — cookie оператора переживают рестарт `vrn-desk` без `403`, но мгновенно инвалидируются при ротации `operator.token`.
   - Все рабочие ключи `localStorage` в Sliding Desk UI мигрируются в `projectKey`-изолированное пространство `vrn-workspace-v2:<projectKey>:*` (с однократной безопасной миграцией legacy-ключей без смешения проектов и демо).
   - В `macos/Sources/DeskLifecycleMonitor.swift` (sibling-файл к `DeskProcessManager.swift`) реализуются: `terminationHandler` с ограниченным exponential backoff авто-перезапуском `vrn-desk`, наблюдатель `NSWorkspace.didWakeNotification` (health-check и мягкий реконнект WebView/SSE после сна macOS) и опциональная регистрация автозапуска через `SMAppService`.

### Опора 2: Самооптимизирующийся харнес без Goodhart-гейминга

1. **`UsageAccumulator` и точный учёт токенов (`internal/coordinator/usage.go`):**
   - Единый stateful-аккумулятор для парсеров `claude_jsonl`, `agy` и `codex_jsonl` разделяет инкрементальные события (`assistant` / `turn.completed`) и финальный кумулятивный итог (`result`).
   - Инвариант отсутствия двойного счёта: если поток завершился событием `result` с валидным `usage`, итоговые метрики берутся из authoritative `result` (а не складываются с суммой `assistant`); при аварийном обрыве до `result` используется сумма уникальных `message_id`/шагов. Дополнительно извлекаются `cache_read_tokens` и `cache_creation_tokens`.
2. **Детерминированный `skills.SkillSHA256()` и выделение `skill-catalog`:**
   - В `skills/checksum.go` добавляется `SkillSHA256() string` — SHA-256 по отсортированному списку `(relPath + "\x00" + content)` всех файлов `skills.FS` (вычисляется через `sync.Once`).
   - На этапе реализации C2 пакет `skills` выделяется из `agent` в отдельный листовой C4-компонент `skill-catalog` (`code: [skills]`), на который без циклов ссылаются `agent`, `desk` и `coordinator`.
3. **Двойная доказательная база и анти-Goodhart инварианты (`harness_event` + `vrn agent friction`):**
   - **Объективный канал (`harness_event`, миграция 022):** append-only таблица событий харнеса (`pretool_deny`, `write_check_reject`, `test_guard_fail`, `reflexion_fail`, `erosion_fail`, `eval_fail`, `taint_triggered`, `session_resume_fallback`, `dispatch_stalled`, `merge_conflict`, `card_decision`), заполняемая исключительно сервером/хуками с привязкой к `(run_id, task_key, profile_id, skill_sha)`. Агент не имеет прав записи или редактирования в `harness_event`.
   - **Субъективный blameless-канал (`vrn agent friction`, миграция 023):** добровольная команда `vrn agent friction -category ... -summary ... [-details ...] [-suggested-fix ...]`, фиксирующая затруднения агента в `harness_friction` без каких-либо штрафов или влияния на приёмку задачи.
   - **Скрытая серверная перекрёстная сверка (corroboration):** сервер автоматически сопоставляет запись `harness_friction` с `harness_event` того же `run_id` / временного окна и выставляет внутренний статус:
     - `corroborated` — подтверждено одним или несколькими объективными событиями (сохраняются `corroborated_event_ids`);
     - `uncorroborated` — объективных событий не найдено (пониженный вес в кластеризации);
     - `contradicted` — прямо противоречит фактической телеметрии (исключается из автоматических предложений, помечается для аудита оператора).
   - **Анти-Goodhart правило (информационный барьер):** HTTP-ответ на `POST /api/agent/friction` и любые агентские эндпоинты **никогда** не возвращают `corroboration_status`, `corroborated_event_ids` или вес записи — агент получает только `{id, recorded: true}`.
   - **Защита `Intervention Budget` (`10–18%`, по умолчанию `15%`) от инфляции знаменателя:** доля вмешательств оператора считается как `operator_interventions / substantive_work_units`, где знаменатель включает только уникальные содержательные завершённые циклы `(task_id, part_key, plan_version)` с непустым валидированным результатом либо завершённые диспатчи с реальной работой; холостые ходы, отклонённые/пустые прогоны и повторные ретраи не увеличивают знаменатель.
   - **Контур улучшений через человека (L1):** Шеф-координатор при обнаружении устойчивого кластера (`harness_event` + `corroborated` friction на конкретном `skill_sha`) может создать карточку `kind = 'harness_improvement'` (миграция 023) с обязательным контрпримером (`foil`: риск раздувания `SKILL.md` по ETH *Evaluating AGENTS.md*). Одобрение оператором создаёт обычное L1-предложение; прямая мутация навыков/хуков остаётся строго запрещена (`403`).
4. **Наблюдаемость (Prometheus + PG17 когорты + OTel GenAI JSONL):**
   - `GET /metrics` (`internal/desk/observability/metrics_prometheus.go`): текстовый формат Prometheus на loopback с жёстким **allowlist лейблов** (`component`, `event_kind`, `status`, `profile_id`, `outcome`). Высококардинальные поля (`task_id`, `run_id`, `worktree`, `path`, `branch`, `skill_sha`, `holder`) запрещены на уровне конструктора метрик и проверяются юнит-тестом.
   - Когортная аналитика в PG17 (`sqlc`-запросы): сравнение `skill_sha × profile_id` по `first_pass_rate`, медиане `tokens_in`/`tokens_out`/`cache_read_tokens`, `rework_count` и плотности `harness_event`.
   - Опциональный локальный экспорт в формате OpenTelemetry GenAI Semantic Conventions (`OTel GenAI JSONL`, локальный ротируемый файл без внешней сети по умолчанию).

### Опора 3: Карантинный канал научного знания и глубокий анализ кода

1. **Выделенный C4-компонент `research` (этап реализации C3) и 2D IFC карантин (CaMeL / FIDES):**
   - Архитектура связей C4 на этапе C3: `desk -> research -> security`, `research -> scholarly-apis` (внешняя система arXiv / OpenAlex). Компоненты `agent`, `coordinator` и дочерние CLI-воркеры не имеют прямого сетевого доступа к научным API.
   - **Жёсткий сетевой периметр (`internal/research/security.go`, `client.go`):**
     - Доменный allowlist: исключительно `https://export.arxiv.org` (Atom API) и `https://api.openalex.org` (REST JSON API) на порту `443`.
     - Защита от SSRF и DNS-rebinding: собственный `net.Dialer.Control` проверяет итоговый подключённый IP перед открытием сокета и отклоняет loopback (`127.0.0.0/8`, `::1`), link-local (`169.254.0.0/16`, `fe80::/10`), RFC1918 (`10/8`, `172.16/12`, `192.168/16`), ULA (`fc00::/7`), multicast и unspecified адреса.
     - Запрет HTTP-редиректов (`CheckRedirect` отклоняет любые перенаправления, исключая обход allowlist через open redirect).
     - Защита от XXE / XML-бомб (`internal/research/arxiv.go`): `encoding/xml` со `Strict = true`, пустой таблицей `Entity`, `io.LimitReader(body, 2<<20)` и таймаутом `15s`.
     - Защита от OpenAlex DoS / rate-limit (`internal/research/openalex.go`): локальный token-bucket (`<= 2 req/s`), `per-page <= 25`, `io.LimitReader(body, 2<<20)`, polite `User-Agent` и circuit breaker.
   - **Двухпроходная санитизация и 2D IFC метки (`internal/research/security.go`):**
     - Каждая запись из `scholarly-apis` принудительно получает метки `integrity = 'untrusted'`, `confidentiality = 'public'`.
     - **Проход 1 (на входе в кэш):** `security.AuditText` проверяет `title`, `abstract`, `venue`, `authors` на скрытый Unicode (bidi/zero-width), паттерны prompt-injection и утечки секретов; опасные фрагменты нейтрализуются/вырезаются, находки пишутся в `audit_findings`, а `abstract` жёстко ограничивается длиной `<= 1200` рун.
     - **Проход 2 (при выдаче в контекст):** повторный прогон `security.AuditText` при сборке пакета для эфемерного хода Шефа (защита от деградации правил детектора между кешированием и чтением).
   - **PG17 FTS offline-кэш (`research_paper`, миграция 024):**
     - Хранение структурированных метаданных с `search_tsv tsvector` + GIN-индексом и `expires_at` позволяет выполнять мгновенный полнотекстовый поиск офлайн без сетевых вызовов.
   - **Эфемерные ходы Шефа и Citation Grounding Gate (`internal/desk/knowledge/research_http.go`):**
     - Запрос к `research` и синтез научной справки выполняются в отдельном эфемерном ходе Шефа без инструментов записи и без доступа к `zone = 'private'` (инвариант конфиденциальности: приватный контекст никогда не покидает локальный контур в виде поисковых запросов к arXiv/OpenAlex).
     - **Citation Grounding Gate:** любая ссылка на научную публикацию в карточках Шефа или исследовательских справках обязана ссылаться на существующую запись в `research_paper` по каноническому идентификатору (`source + external_id` или `doi`) и фиксироваться в `research_citation`; неподтверждённые/галлюцинированные ссылки отклоняются гейтом.
2. **Полиглотный глубокий анализ кода `vrn agent code` (`internal/langast/`, `internal/agentcli/code_cmd.go`):**
   - Реализуется внутри уже существующего C4-компонента `spec-catalog` (`code: [internal/openspec, internal/langast]`), используя уже объявленное ребро `agent -> spec-catalog` — **без добавления новых C4-рёбер**.
   - Четыре read-only подкоманды для всех языков `internal/langast` (Go, TS/TSX/JS/JSX, Java 21, Kotlin, Swift, Python, Rust):
     - `vrn agent code map [path]` — компактная карта модулей, C4-компонентов и публичных символов с бюджетом вывода;
     - `vrn agent code outline <file>` — AST-оглавление типов, методов, функций и диапазонов строк;
     - `vrn agent code refs <symbol>` — поиск объявлений и ссылок по AST-токенам без ложных совпадений в комментариях/строках;
     - `vrn agent code impact [paths|ref]` — транзитивное влияние изменений на символы, C4-компоненты и связанные тесты.

### Карта миграций SQL 021–024 (`sqlc`, без inline SQL)

Все изменения схемы выполняются строго декларативно в `internal/desk/sql/migrations/` с запросами в `internal/desk/sql/queries/` и кодогенерацией `make sqlc` (`internal/desk/dbgen/`), сохраняя зелёным AST-страж `TestNoInlineSQLInDeskGoFiles`.

| Миграция | Опора / Этап | Ключевые объекты схемы и инварианты |
| :--- | :--- | :--- |
| **`021_crash_only_reconcile_and_resume.sql`** | Опора 1 (C1) | `coordinator_dispatch`: `resumed_by_dispatch_id bigint REFERENCES coordinator_dispatch(id)`, `process_started_at timestamptz`, частичный уникальный индекс `WHERE resumed_by_dispatch_id IS NOT NULL`; `coordinator_turn` и `coordinator_intake_job`: `interrupted_by_restart boolean NOT NULL DEFAULT false` + индексы для быстрого startup reconcile. |
| **`022_telemetry_skill_sha_and_harness_events.sql`** | Опора 2 (C2) | Расширение `run_telemetry`: `skill_sha`, `profile_id`, `cache_read_tokens`, `cache_creation_tokens`, `first_pass_ok`, `rework_count` + индекс `(skill_sha, profile_id, created_at DESC)`. Новая append-only таблица `harness_event` (`occurred_at`, `project_key`, `task_key`, `part_key`, `run_id`, `dispatch_id`, `profile_id`, `skill_sha`, `component`, `event_kind`, `outcome`, `severity`, `payload jsonb`). |
| **`023_blameless_friction_and_improvement_cards.sql`** | Опора 2 (C2) | Новая таблица `harness_friction` (`task_key`, `part_key`, `run_id`, `holder`, `profile_id`, `skill_sha`, `category`, `summary`, `details`, `suggested_fix`, `corroboration_status CHECK IN ('pending','corroborated','uncorroborated','contradicted')`, `corroborated_event_ids jsonb`, `corroboration_note`). Расширение `CHECK` в `coordinator_action_card.kind` значением `'harness_improvement'`. |
| **`024_quarantined_research_cache.sql`** | Опора 3 (C3) | Новые таблицы `research_paper` (`source IN ('arxiv','openalex')`, `external_id`, `doi`, `title`, `authors jsonb`, `year`, `venue`, `abstract CHECK (char_length(abstract) <= 1200)`, `url`, `cited_by_count`, `integrity CHECK (integrity = 'untrusted')`, `confidentiality CHECK (confidentiality = 'public')`, `audit_findings jsonb`, `search_tsv tsvector` + GIN-индекс, `fetched_at`, `expires_at`, `UNIQUE (source, external_id)`), `research_query_log` и `research_citation`. |

### Анти-эрозийное разбиение sibling-файлов (`<= 600` строк/файл, `<= 120` строк/функция)

Чтобы не нарушать бюджет эрозии `vrn agent arch check -erosion` (в частности, `macos/Sources/DeskProcessManager.swift` уже насчитывает 597 строк, `internal/coordinator/parsers.go` — 530 строк, `internal/desk/coord/supervisor_cleanup.go` — 465 строк), новая логика выносится в изолированные sibling-файлы:

- **Опора 1 (C1):** `internal/desk/pgops/fsutil_durable.go`, `internal/desk/pgops/pg_runtime.go`, `internal/desk/orchestration/coordination/coordinator_recovery.go`, `internal/desk/pgops/worktree_locks.go`, `internal/desk/coord/supervisor_resume.go`, `macos/Sources/DeskLifecycleMonitor.swift`.
- **Опора 2 (C2):** `internal/coordinator/usage.go`, `skills/checksum.go`, `internal/desk/orchestration/coordination/coordinator_telemetry.go`, `internal/desk/observability/friction_reports.go`, `internal/desk/observability/metrics_prometheus.go`, `internal/agentcli/friction_cmd.go`.
- **Опора 3 (C3–C4):** `internal/research/{client,security,arxiv,openalex,citations}.go`, `internal/desk/knowledge/research_http.go`, `internal/langast/{code_map,code_refs,code_impact}.go`, `internal/agentcli/code_cmd.go`.

### Поэтапное внедрение

1. **Stage 0 (VRN-395):** фиксация `ADR-0023`, регистрация в `docs/adr/README.md` (23 ADR) и архивный пакет `openspec/changes/archive/crash-only-self-improving-harness/`.
2. **Этап C1 (Crash-Only):** миграция 021, `pg_pidguard`, `wal_sync_method = fsync_writethrough`, `WriteFileDurable`, единый `startup_reconcile` в `desk.Open()`, атомарный resume + fallback, монотонный watchdog, порядок `App.Close()`, детерминированный `sessionSecret`, `vrn-workspace-v2` и `DeskLifecycleMonitor.swift`.
3. **Этап C2 (Телеметрия и анти-Goodhart):** миграции 022–023, `UsageAccumulator`, `skills.SkillSHA256()` + C4-компонент `skill-catalog`, `harness_event`, `vrn agent friction` со скрытой сверкой, защита `Intervention Budget`, карточка `harness_improvement`, `GET /metrics`, PG17 когорты и OTel GenAI JSONL.
4. **Этап C3 (Карантинный research):** миграция 024, новый C4-компонент `research` + внешняя система `scholarly-apis`, SSRF/DNS-rebinding/redirect/XXE/DoS защита, двухпроходная санитизация `security.AuditText`, PG17 FTS кэш, эфемерные ходы Шефа и Citation Grounding Gate.
5. **Этап C4 (Полиглотный `vrn agent code`):** `code map|outline|refs|impact` поверх `internal/langast` в `spec-catalog` и замер эффекта на `tokens_in` в когортах `skill_sha`.

## Последствия

- **Положительные:**
  - `vrn-desk` и `Vernier.app` выдерживают внезапные сбои, перезагрузки и сон macOS без потери данных, зависших `work_run`, зомби-процессов и лавины `403`.
  - Харнес получает достоверную экономику токенов и доказуемую обратную связь по версиям `SKILL.md` без риска Goodhart-гейминга и раздувания промптов.
  - Архитектурные решения и Шеф-координатор получают проверяемый офлайн-кэшируемый доступ к научным статьям без ослабления 2D IFC периметра, а агенты — быструю полиглотную AST-навигацию без новых C4-рёбер.
- **Компромиссы и риски:**
  - `wal_sync_method = fsync_writethrough` и `F_FULLFSYNC` на APFS увеличивают латентность отдельных записей на несколько миллисекунд; при локальной нагрузке Vernier (единицы транзакций в секунду) это пренебрежимо мало по сравнению с ценой порчи локальной БД.
  - Строгое скрытие `corroboration_status` от агента означает, что агент не получает мгновенной обратной связи по своему отчёту `friction`; это сознательный компромисс для устранения оптимизации под метрику.
  - Выделение `skill-catalog` и `research` требует обновления `openspec/architecture.yaml` и `traces:` на этапах C2 и C3 с сохранением `arch check -reflexion -strict` зелёным.

## Проверка

1. **Stage 0:** `vrn agent spec validate crash-only-self-improving-harness`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion`, `vrn agent test-guard -worktree`.
2. **Этап C1:** краш-тесты `desk.Open()` с имитацией stale `postmaster.pid` (мёртвый PID vs живой не-postgres PID vs живой postgres), сиротских PGID, stale `.git/index.lock`, конкурентного `resumeDispatch`, скачка часов в `RunWatchdog` и сохранения cookie после рестарта.
3. **Этап C2:** тесты `UsageAccumulator` на отсутствие двойного счёта `assistant + result`, стабильность `skills.SkillSHA256()`, скрытие `corroboration_status` в HTTP-ответе агенту, инвариант знаменателя `Intervention Budget`, allowlist лейблов `GET /metrics` и `TestNoInlineSQLInDeskGoFiles`.
4. **Этап C3–C4:** тесты SSRF/DNS-rebinding/редиректов/XXE/rate-limit в `internal/research`, двухпроходной санитизации `security.AuditText`, `abstract <= 1200`, Citation Grounding Gate (отклонение галлюцинированного DOI/arXiv ID) и полиглотных прогонов `vrn agent code map|outline|refs|impact`.

## Исследовательские основания

- **Candea, G., & Fox, A. (2003).** *Crash-Only Software.* Proceedings of the 9th Workshop on Hot Topics in Operating Systems (HotOS IX), USENIX, pp. 67–72. (Единый путь аварийного и штатного восстановления, изоляция состояния и быстрый рестарт.)
- **Pillai, T. S., Chidambaram, V., Alagappan, R., Al-Kiswany, S., Arpaci-Dusseau, A. C., & Arpaci-Dusseau, R. H. (2014).** *All File Systems Are Not Created Equal: On the Complexity of Crafting Crash-Consistent Applications.* 11th USENIX Symposium on Operating Systems Design and Implementation (OSDI '14), pp. 433–448. (Протокол долговечной атомарной записи `WriteFileDurable` и `F_FULLFSYNC` на macOS/APFS.)
- **Gloaguen, T., Mündler, N., Mueller, M. N., Raychev, V., & Vechev, M. (2026).** *Evaluating AGENTS.md: Are Repository-Level Context Files Helpful for Coding Agents?* ETH Zurich, arXiv:2602.11988. (Эмпирика роста стоимости на >20% от избыточных инструкций и необходимость минимальных, когортно проверяемых правил по `skill_sha`.)
- **dos Santos, H. V. F., et al. (2025/2026).** *Configuration Smells in AGENTS.md Files: Common Mistakes in Configuring Coding Agents.* IEEE International Conference on Source Code Analysis and Manipulation (SCAM). (Таксономия антипаттернов *Context Bloat*, *Lint Leakage*, *Skill Leakage*.)
- **Lulla, J. L., et al. (2026).** *On the Impact of AGENTS.md Files on the Efficiency of AI Coding Agents.* ICSE Journal Ahead Workshop (JAWs). (Измерение влияния инструкций на латентность и потребление токенов.)
- **Chen, M., Wang, J., Liu, Z., Wang, Y., & Wang, Q. (2026).** *From Failed Trajectories to Reliable LLM Agents: Diagnosing and Repairing Harness Flaws (HarnessFix).* arXiv:2606.06324; а также **AgentDebug** (arXiv:2509.25370). (Атрибуция сбоев к конкретным слоям харнеса через объективные трассы, а не только субъективный текст модели.)
- **Agrawal, L. A., et al. (2025/2026).** *GEPA: Reflective Prompt Evolution Can Outperform Reinforcement Learning* (ICLR Oral) и пайплайн **gskill** (*Learning Repository-Specific Skills for Coding Agents*). (Рефлексивная эволюция компактных навыков по траекториям исполнения с проверкой на задачах вместо скалярного RL.)
- **Debenedetti, E., Shumailov, I., Carlini, N., Tramèr, F., et al. (2025).** *Defeating Prompt Injections by Design (CaMeL).* arXiv:2503.18813. (Структурное разделение потока управления и недоверенных данных, карантинные ходы без привилегированных инструментов.)
- **Microsoft Research (2025).** *Securing AI Agents with Information-Flow Control (FIDES).* (Детерминированный двумерный контроль потоков информации `integrity × confidentiality`.)
- **Goodhart, C. A. E. (1975); Strathern, M. (1997).** *When a measure becomes a target, it ceases to be a good measure.* (Обоснование информационного барьера для `corroboration_status` и защиты знаменателя `Intervention Budget`.)

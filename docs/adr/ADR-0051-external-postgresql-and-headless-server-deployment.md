---
status: accepted
affects_c4: [desk, desk-orchestration, desk-shared, eval, merge, rag, security, model]
capabilities: [worktree-git, desk-workbench, context-sources, agent-inbox]
---

# ADR-0051: Внешний PostgreSQL 17 (`DATABASE_URL`) и серверное headless-развёртывание

> Обновляет [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md) и [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md), дополняет [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md).

## Контекст

Локальная архитектура `vrn-desk` опирается на предположения, несовместимые с контейнерным и headless-развёртыванием на сервере:

1. **Приватный PostgreSQL 17 через Unix-сокет:** `internal/desk/db.go` и `internal/desk/pgops/server.go` запускают локальный `postgres` с `-A trust`, `max_connections=14`, `defaultDBMaxConns=5`, файловой блокировкой `desk.lock` (`flock`) и встроенным `BackupScheduler`.
2. **Жёсткие проверки `$HOME`, прав ФС и loopback:** `internal/desk/db.go`, `internal/runtimeconfig/config.go` и `internal/gitcheck/prpublish/hosts.go` требуют `0700`/`0600` и совпадение UID через `os.Lstat`, что ломается в Kubernetes/Docker при `fsGroup` и symlink-монтировании Secret/ConfigMap. В `cmd/vrn-desk/main.go` и `internal/desk/routes/security.go` флаг `-public-host` отвергает адреса вне `127.0.0.1|localhost`, `Origin` сравнивается строго с `http://`, отсутствуют `TrustedProxies` и разбор `X-Forwarded-*`, а `RequireMergeSameOrigin` опирается на браузерный `Sec-Fetch-Site: same-origin`.
3. **WAN-таймауты на длинных операциях:** жёсткие `ReadTimeout: 15s` и `WriteTimeout: 25s` (`cmd/vrn-desk/main.go`) обрывают загрузки `/api/backup/verify` и `/restore` (`internal/desk/backup_api.go`), переиндексацию `POST /api/rag/reindex` (`internal/desk/knowledge/rag_http.go`), публикацию `POST /api/pr/publish` (`GitRemoteTimeout=60s` в `internal/runtimeconfig/config.go`), `prepare-project` и `dry-run`.
4. **Особенности Linux, `/tmp` и отсутствие GC worktree:** 4 персистентных слота `Evaluator` (`internal/eval/slot_pool.go`) и временные копии `node_modules` (`internal/eval/bootstrap.go`) размещаются в `/tmp` (на Linux часто `tmpfs` в RAM), а на ext4 без reflink падают в общий mutable symlink `node_modules`. Очистка локов и процессов (`internal/desk/pgops/worktree_locks.go`, `internal/desk/runtime/worktree.go`) использует `lsof`/`ps lstart`, отсутствующие в minimal Linux-образах, а заброшенные `.worktrees/*` и ветки `coord/*`/`runner/*` не имеют фонового сборщика мусора (`internal/desk/merge/cleanup.go`).
5. **Глобальная `active_branch` и привязка `project_id` к пути на диске:** переключение ветки меняет глобальную `active_branch` и вызывает `git switch` на общем `repo.Path` (`internal/desk/sql/migrations/extra/032_project_branches.sql`, `internal/desk/orchestration/branches/project_branch.go`, `internal/desk/project/branch_git.go`); идентификатор репозитория `repo.Key = sha256(abs_path)` (`internal/gitcheck/git.go`) ломается при переносе каталога; схема БД рассчитана на 1 проект (`internal/desk/sql/migrations/013_create_desk_project.sql`), а брокер SSE (`internal/desk/events/broker.go`), кэш подтверждений (`internal/desk/merge/proof.go`) и `repoMergeLocks` — на 1 процесс.

## Решение

### 1. Поддержка внешнего PostgreSQL 17 через `DATABASE_URL`

- Вводится параметр конфигурации `--database-url` / `DATABASE_URL` (PostgreSQL 17+, сохраняя 100% единую схему `sqlc`, `goose`, `pg_trgm`, триггеры и встроенный гибридный PG17 RAG из [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md)):
  - В режиме `remote` требуется `DATABASE_URL` с обязательным TLS (`sslmode=verify-full` по умолчанию; явный `sslmode=require` допускается только с предупреждением при старте, открытый `disable` отклоняется fail-closed).
  - Размер пула соединений становится настраиваемым (`VRN_DB_MAX_CONNS`, `VRN_DB_MIN_CONNS`, таймауты жизненного цикла соединений) вместо локального потолка `5`.
  - При заданном `DATABASE_URL` отключаются автозапуск `pgops`, локальный файловый `desk.lock` и встроенный `BackupScheduler` (резервное копирование и PITR делегируются внешнему/managed PostgreSQL 17).
- В режиме `local` без `DATABASE_URL` полностью сохраняется 5-уровневый резолвер PG17 из [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md), `pg_pidguard` и `WriteFileDurable` из [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md).

### 2. 12-factor конфигурация, HTTPS, `TrustedProxies` и WAN-таймауты

- **12-factor конфиг:** все параметры запуска `vrn-desk` задаются через переменные среды и/или `--config` без обязательной записи в `$HOME`. В контейнерном/headless-режиме проверки прав файлов допускают `fsGroup`-совместимые права и symlink-монтирования Secret/ConfigMap при сохранении запрета world-writable (`o+w`).
- **HTTPS и обратный прокси:** вводятся `--public-url https://...` (`VRN_PUBLIC_URL`), `--trusted-proxies` (`VRN_TRUSTED_PROXIES`, список доверенных CIDR) и dual-stack `tcp` listener. Заголовки `X-Forwarded-Proto`, `X-Forwarded-Host` и `X-Forwarded-For` принимаются строго от доверенных прокси; проверка `Origin` и `Host` поддерживает `https://` и внешний домен. Для защиты мутаций слияния и действий в `remote` используется проверка CSRF/origin + аутентифицированная сессия/токен вместо одного лишь `Sec-Fetch-Site: same-origin`.
- **WAN-таймауты:** для загрузок и длинных операций (`backup/verify`, `backup/restore`, `rag/reindex`, `pr/publish`, `prepare-project`, `dry-run`) применяются адресные дедлайны через `http.ResponseController` (`SetReadDeadline`/`SetWriteDeadline`) либо перевод тяжёлых операций (`reindex`, `pr/publish`) в асинхронные фоновые задания с отслеживанием статуса по SSE и `GET /api/commands/{id}`.

### 3. Дисковый `VRN_TMPDIR` для eval-слотов, Linux-портабельность и GC worktree/веток

- **Дисковый `VRN_TMPDIR`:** слоты `Evaluator` (`internal/eval/slot_pool.go`) и временные рабочие деревья размещаются в каталоге `VRN_TMPDIR` (выделенный дисковый volume, а не RAM-backed `/tmp`). Для серверных узлов Linux рекомендуются файловые системы с поддержкой reflink (`XFS`/`Btrfs`); на файловых системах без reflink (например, `ext4`) небезопасный общий mutable symlink `node_modules` в `internal/eval/bootstrap.go` заменяется изолированной копией или read-only кэшем слота.
- **Minimal Linux без `lsof`/`ps lstart`:** проверка владения процессами и блокировками (`internal/desk/pgops/worktree_locks.go`, `internal/desk/runtime/worktree.go`) переводится на нативное чтение `/proc/<pid>` (start-time и exe) на Linux либо серверные lease-записи в PostgreSQL без вызова внешних утилит `lsof` и `ps`.
- **Фоновый GC worktree и веток:** добавляется периодический сборщик мусора (с безопасным grace-окном), который удаляет заброшенные каталоги `.worktrees/*` и осиротевшие технические ветки `coord/*`/`runner/*`, не привязанные к активным `work_run` и незавершённым `coordinator_dispatch` в PostgreSQL.
- **Стабильный `project_id` и ветки в команде:** идентификатор проекта отвязывается от абсолютного пути на диске (`sha256(abs_path)` в `internal/gitcheck/git.go`) в пользу стабильного UUID/slug проекта. В `remote` отключается глобальный `sync_checkout` (`git switch` на общем `repo.Path`): целевая ветка по умолчанию меняется только ролью `admin`, а выбор рабочей ветки в UI и задачах становится персональным фильтром / полем `target_branch` задачи.

### 4. Эволюция топологии: Топология A (v1) -> Топология C1 + PG `LISTEN/NOTIFY` (v2)

```mermaid
flowchart LR
  subgraph V1["Этап 1: Топология A (v1)"]
    P1["Reverse Proxy /p/<slug>/"] --> D1["1 инстанс vrn-desk на проект"]
    D1 --> PG1["Внешний PG17 (TLS)"]
    D1 --> G1["Git Repo + Sandbox (eval / агенты)"]
  end
  subgraph V2["Этап 2: Топология C1 + HA (v2)"]
    P2["Reverse Proxy / Ingress"] --> D2["Реплики Control Plane vrn-desk"]
    D2 <--> PG2["PG17 + LISTEN/NOTIFY + Advisory Locks"]
    D2 --> M2["Bare/Mirror Git Store"]
    EX2["Execution Nodes / Локальные ноутбуки"] -. "push refs/vernier/runs/<id>" .-> M2
  end
```

- **Топология A (v1 — первый этап):** 1 активный инстанс/контейнер `vrn-desk --mode=remote` на проект (singleton pod) за общим HTTPS reverse-proxy (`/p/<slug>/`), подключённый к внешнему PostgreSQL 17 и владеющий репозиторием, eval-слотами и изолированными sandbox-раннерами. Выбор 1 инстанса на проект снимает необходимость сквозного multi-tenant переписывания всей схемы БД на старте, даёт жёсткую изоляцию ресурсов/отказов между проектами и на 100% сохраняет независимую верификацию A0–A4.
- **Топология C1 и HA (v2 — второй этап):** Control Plane (`vrn-desk` + PG17 + bare/mirror Git store) отделяется от Execution Nodes и локальных ноутбуков разработчиков (работающих через push-on-submit `refs/vernier/runs/<id>` и Policy Lease по [ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)). Для запуска нескольких реплик `vrn-desk` in-memory/локальные механизмы (`EventBroker`, `repoMergeLocks`, `integrationProofCache`, startup reconcile) заменяются на PostgreSQL `LISTEN/NOTIFY` для SSE, PG advisory locks и lease-based recovery.
- **Явный отказ от Топологии B** (сервер только с PG без Git-объектов): сервер теряет возможность независимо проверять `tree_sha`, `CheckDiff`, `test-guard`, `FactSheet`, `Evaluator` и бесконтактный 3-way merge, что разрушает фундамент A0–A4 ([ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0044](ADR-0044-openspec-invariants-and-holdout-checks.md)).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Топология B: удалённый сервер только с PostgreSQL, Git только на ноутбуках | Разрушает независимую серверную верификацию A0–A4, лишает веб-клиент диффов, графа и слияния при выключенном ноутбуке. | Поэтапная эволюция Топология A (v1) -> Топология C1 (v2) с авторитетным Git на сервере. |
| Multi-tenant БД для многих проектов в одном процессе `vrn-desk` в v1 | Требует сквозного `project_id` во всех таблицах, индексах, проекциях и кэшах до первого запуска, резко повышая риск утечек между проектами и сроки внедрения. | 1 контейнер/инстанс на проект за общим `/p/<slug>/` в v1; multi-replica через PG `LISTEN/NOTIFY` и advisory locks в v2. |
| Внешний брокер (Redis/NATS) для SSE и блокировок в v2 | Добавляет лишний операционный компонент при наличии уже обязательного PostgreSQL 17. | Встроенные возможности PostgreSQL 17 (`LISTEN/NOTIFY`, advisory locks, lease-таблицы). |

## Последствия и проверка

- **Положительные:**
  - `vrn-desk` разворачивается в Docker/Kubernetes как стандартный 12-factor сервис поверх managed PostgreSQL 17 с TLS.
  - Исключается исчерпание RAM в `/tmp` (`tmpfs`) слотами `Evaluator` и бесконтрольный рост `.worktrees/*` и веток на сервере.
  - Полностью сохраняется zero-config локальный запуск ([ADR-0019](ADR-0019-zero-config-postgres-and-demo.md)) и crash-only durability ([ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md)) в режиме `local`.
- **Компромиссы:**
  - В v1 (Топология A) горизонтальное масштабирование одного проекта ограничено одной активной репликой `vrn-desk` (при этом разные проекты масштабируются независимо); переход к multi-replica открывается в v2 после внедрения PG `LISTEN/NOTIFY` и lease-based recovery.
- **Способ проверки:**
  - Интеграционные тесты подключения к внешнему PostgreSQL 17 по `DATABASE_URL` с TLS, проверка отключения `pgops`/`desk.lock` и настраиваемого пула соединений.
  - Тесты `TrustedProxies`, `X-Forwarded-Proto/Host/For`, `https://` Origin и WAN-дедлайнов длинных операций (`cmd/vrn-desk/main_test.go`, `internal/desk/routes/`).
  - Тесты `VRN_TMPDIR` для `internal/eval/slot_pool.go`, Linux `/proc` диагностики и фонового GC заброшенных worktree/веток.
  - `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.

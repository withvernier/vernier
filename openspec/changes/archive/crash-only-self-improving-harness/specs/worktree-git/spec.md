# worktree-git Delta Specification (crash-only-self-improving-harness)

## ADDED Requirements

### Requirement: Защита postmaster.pid от PID-recycling и долговечная запись файлов на APFS и POSIX

Компонент `desk` SHALL проверять три независимых признака перед удалением stale `postmaster.pid` (`proc_pidpath`/`/proc/<pid>/exe`, совпадение `start epoch` с допуском `±2s` и отсутствие отвечающего Unix-сокета `.s.PGSQL.<port>`), выставлять `wal_sync_method = fsync_writethrough` в `postgresql.conf` на `darwin` и записывать критичные файлы (`postgresql.conf`, `desk.v1`, `operator.token`, `connector.token`, конфиги координатора, манифесты бэкапов и состояние мигратора) через `WriteFileDurable` (`F_FULLFSYNC`/`fsync` временного файла, `os.Rename` и `fsync` родительского каталога).

#### Scenario: Безопасное удаление stale postmaster.pid при переиспользованном PID не-postgres процесса

- **WHEN** `desk.Open()` обнаруживает `postmaster.pid` с PID, который занят посторонним процессом ОС (путь исполняемого файла не `postgres` и `start epoch` не совпадает), а Unix-сокет `.s.PGSQL.<port>` не отвечает
- **THEN** `pg_pidguard` удаляет stale `postmaster.pid` и успешно запускает локальный PostgreSQL 17 с `wal_sync_method = fsync_writethrough` на `darwin`

#### Scenario: Fail-closed отказ при обнаружении живого процесса postgres того же поколения

- **WHEN** `postmaster.pid` указывает на живой процесс `postgres` с совпадающим `start epoch` либо отвечающий Unix-сокет `.s.PGSQL.<port>`
- **THEN** `desk.Open()` MUST не удалять `postmaster.pid` и завершать запуск с явной ошибкой занятого каталога данных

### Requirement: Единый startup reconcile в desk.Open() до старта HTTP/SSE и строгий порядок App.Close()

Компонент `desk` SHALL выполнять единый синхронный startup reconcile внутри `desk.Open()` до приёма HTTP/SSE соединений: сначала завершать живые PGID прошлого поколения (`SIGTERM` → `3s` → `SIGKILL` с проверкой `process_started_at`) до освобождения `work_run`, затем очищать stale `.git/*.lock` и `.git/worktrees/*/index.lock` при отсутствии живого процесса `git`, затем переводить зависшие записи `coordinator_dispatch`, `coordinator_turn`, `coordinator_intake_job` и `desk_commands` в терминальный статус. При остановке `serve()` и `App.Close()` MUST завершать HTTP-сервер, фоновые наблюдатели, координатор, раннеры и SSE-брокер строго до вызова `a.db.Close()` и `pg_ctl stop`.

#### Scenario: Завершение сиротского PGID и очистка stale index.lock до освобождения work_run

- **WHEN** после `SIGKILL` процесса `vrn-desk` в БД остаются активные `coordinator_dispatch` с живым дочерним PGID, незакрытый `work_run`, `coordinator_turn` в статусе `running` и stale `.git/worktrees/coord-vrn-1/index.lock`
- **THEN** `desk.Open()` сначала завершает дочерний PGID прошлого поколения, затем удаляет stale `index.lock`, освобождает `work_run`, переводит `coordinator_dispatch` и `coordinator_turn` в статус с `interrupted_by_restart = true` и только после этого открывает HTTP/SSE

#### Scenario: Завершение фоновых горутин до закрытия пула БД при SIGTERM

- **WHEN** `vrn-desk` получает `SIGTERM` при активных SSE-подписчиках, `WatchGit` и работающем воркере координатора
- **THEN** сервер завершает HTTP-запросы, `WatchGit`, координатор, раннеры и SSE-брокер до закрытия `a.db` и остановки PostgreSQL, не допуская ошибок записи в закрытый пул

### Requirement: Бесшовность операторских cookie, изоляция localStorage по projectKey и восстановление macOS-оболочки

Компонент `desk` SHALL вычислять `sessionSecret` детерминированно как `HMAC-SHA256(operatorToken, "vernier-session-secret-v1")`, компонент `mail-ui` SHALL изолировать рабочие ключи `localStorage` в пространстве `vrn-workspace-v2:<projectKey>:*`, а нативная оболочка macOS (`DeskLifecycleMonitor.swift`) SHALL отслеживать падение управляемого `vrn-desk` через `terminationHandler` с ограниченным exponential backoff, реагировать на `NSWorkspace.didWakeNotification` и поддерживать опциональный автозапуск через `SMAppService`.

#### Scenario: Сохранение валидности cookie оператора после рестарта vrn-desk и сброс при ротации токена

- **WHEN** `vrn-desk` перезапускается с тем же файлом `operator.token` и браузер отправляет ранее выданную операторскую cookie
- **THEN** сервер принимает cookie без `403 Forbidden`, а при изменении `operator.token` на диске старая cookie немедленно отклоняется со статусом `403`

#### Scenario: Изоляция состояния UI между двумя проектами и восстановление после сна macOS

- **WHEN** пользователь переключается между двумя разными `projectKey` либо выводит macOS из сна при открытом `Vernier.app`
- **THEN** `vrn-workspace-v2:<projectKey>:*` не смешивает черновики и скрытые утверждения разных проектов, а `DeskLifecycleMonitor` проверяет здоровье `vrn-desk` и переподключает WebView/SSE

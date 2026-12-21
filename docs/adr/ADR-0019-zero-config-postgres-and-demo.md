---
status: accepted
affects_c4: [agent, desk, desk-shared, model]
capabilities: [agent-inbox, mail, work-review]
---

# ADR-0019: Zero-config запуск `vrn demo` / `vrn-desk` с 5-уровневым резолвером PostgreSQL 17

## В трёх правилах (объяснение за 60 секунд)

1. **Никакой подмены движка БД.** Учебный и рабочий режимы Vernier продолжают использовать настоящий PostgreSQL 17 (`sqlc`, `goose`, `pg_trgm`, `jsonb`, триггеры неизменяемости и представления `state.sql`), поэтому поведение `vrn demo` полностью совпадает с рабочим `vrn desk start -project`.
2. **5-уровневый резолвер с приоритетом бандла на macOS и штатного `PATH`.** `vrn-desk` ищет `initdb`/`pg_ctl` по порядку: `VRN_PG_BIN` (`env`) → встроенный бандл `Contents/Helpers/postgres/bin` на macOS при `mode=auto` (`bundle`) → штатный `PATH` (`pg_config --bindir` или `initdb`+`pg_ctl`) → известные локальные каталоги установок PG17 (Homebrew, Postgres.app, PGDG) и кэш `~/.vernier/runtime/` → автоматическая загрузка портативного PostgreSQL 17 с проверкой зашитой контрольной суммы SHA-256 и атомарной распаковкой под `flock`.
3. **Запуск в одну команду и строгий opt-out.** Операторская команда `vrn demo` (запрещённая под `vrn agent`) поднимает учебный Sliding Desk на порту `8792` с каталогом `~/.vernier-demo` и флагами `--open`, `--reset`, `--pg-mode`. Штатный режим PostgreSQL 17 в `PATH` не затронут и принудительно закрепляется через `--pg-mode system` / `VRN_PG_MODE=system`.

## Контекст

До этого решения первый запуск `vrn-desk` требовал, чтобы в `PATH` уже находился `pg_config` из PostgreSQL 17 ([getting-started.md](../guide/getting-started.md)). На практике это создавало два барьера внедрения:

1. **Keg-only и системные пути вне `PATH`:** в macOS (`brew install postgresql@17` → `/opt/homebrew/opt/postgresql@17/bin`), Postgres.app и Ubuntu/Debian (`/usr/lib/postgresql/17/bin`) утилиты PostgreSQL 17 часто уже установлены, но не добавлены в `PATH`.
2. **Чистая машина на старте:** разработчик, который хочет оценить Sliding Desk и цикл L1–L4 за минуту, вынужден вручную устанавливать и настраивать пакет PostgreSQL 17 ещё до первого открытия интерфейса.

При этом отказ от PostgreSQL 17 в учебном режиме сломал бы 100% паритет схемы (`internal/desk/sql/migrations/*.sql`, `sqlc`, `pg_trgm`, триггеры `reject_edit()`, `LATERAL`-представления).

## Рассмотренные варианты

| Вариант | Суть | Решение |
| :--- | :--- | :--- |
| **Только системный `pg_config` в `PATH`** | Оставить текущее поведение | Отклонено: высокий порог входа на чистой машине и частые сбои с keg-only Homebrew/PGDG. |
| **Отдельный встроенный движок (SQLite / in-memory)** | Эмулировать схему в учебном режиме | Отклонено: потеря паритета с `sqlc`, триггерами, `jsonb`, `pg_trgm` и двойная стоимость сопровождения. |
| **Обязательный Docker для `vrn demo`** | Делегировать демо-запуск в `docker compose` | Отклонено: требует установленного и запущенного Docker Desktop; остаётся опциональным путём ([docker.md](../docker.md)). |
| **5-уровневый резолвер PG17 + кэш портативного PG17 + `vrn demo`** | Сохранить штатный PG17 и добавить бандл/автопоиск + верифицированный портативный PG17 | **Выбрано:** полный SQL-паритет, `CGO_ENABLED=0`, запуск одной командой `vrn demo` за секунды, нулевое влияние на штатный режим PG17. |

## Решение

### 1. Порядок разрешения PostgreSQL 17 (`internal/desk/pgops/pg_runtime.go`)

```mermaid
flowchart LR
  Start["vrn demo / vrn-desk"] --> T1["1. VRN_PG_BIN"]
  T1 -->|задан и валиден| Ready["initdb / pg_ctl\n(Unix-сокет 0700)"]
  T1 -->|не задан| TB["2. Bundle (macOS mode=auto)\nContents/Helpers/postgres/bin"]
  TB -->|найден| Ready
  TB -->|не найден| T2["3. PATH\n(pg_config или initdb+pg_ctl)"]
  T2 -->|найден| Ready
  T2 -->|не найден и mode=system| Fail["Ошибка: требуется PG17 в PATH"]
  T2 -->|mode=auto| T3["4. Локальные пути PG17\n+ кэш ~/.vernier/runtime/"]
  T3 -->|найден| Ready
  T3 -->|не найден и разрешена загрузка| T4["5. Портативный PG17 17.12.0\nSHA-256 + safe tar + flock"]
  T4 --> Ready
```

- **Уровень 1 (`env`):** переменная `VRN_PG_BIN`. Если указана, но не содержит исполняемых `initdb` и `pg_ctl`, запуск завершается немедленной ошибкой (fail-fast).
- **Уровень 2 (`bundle`):** на macOS при `mode=auto` проверяется встроенный бандл `Contents/Helpers/postgres/bin` относительно исполняемого файла `.app` (до поиска в `PATH`).
- **Уровень 3 (`path`):** штатный поиск `pg_config --bindir` в `PATH`, а при его отсутствии (например, без `libpq-dev`) — прямой поиск пары `initdb` + `pg_ctl` в `PATH`. Штатный режим PostgreSQL 17 имеет приоритет перед локальным автопоиском и кэшем.
- **Уровень 4 (`local` и `cache`):**
  - macOS: `/opt/homebrew/opt/postgresql@17/bin`, `/usr/local/opt/postgresql@17/bin`, `/Applications/Postgres.app/Contents/Versions/17/bin` и общие пути Homebrew/Postgres.app;
  - Linux: `/usr/lib/postgresql/17/bin`, `/usr/pgsql-17/bin` (только PG17, без fallback на PG16);
  - кэш портативного рантайма: `$VRN_PG_CACHE_DIR` (по умолчанию `~/.vernier/runtime/pg-17.12.0-<platform>/bin`).
- **Уровень 5 (`managed`):** если в учебном режиме (или при `--pg-mode managed` / `VRN_PG_AUTO_DOWNLOAD=1`, если не задан `VRN_PG_NO_DOWNLOAD=1`) локальный PG17 не найден, `vrn-desk` под эксклюзивным `flock` загружает портативный артефакт PostgreSQL `17.12.0` (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`), сверяет его **зашитый SHA-256** до распаковки, безопасно распаковывает `.txz` (с запретом path traversal и внешних symlink) во временный каталог с правами `0700` и атомарно переименовывает его в кэш. Для закрытых контуров поддерживается зеркало `VRN_PG_MIRROR_URL`.

### 2. Режимы `--pg-mode` / `VRN_PG_MODE`

| Режим | Поведение |
| :--- | :--- |
| `auto` (по умолчанию) | Уровни 1 (`env`) → 2 (`bundle` на macOS) → 3 (`PATH`) → 4 (локальные пути и кэш) → 5 (авто-bootstrap портативного PG17 в учебном режиме или при `VRN_PG_AUTO_DOWNLOAD=1`). |
| `system` | Только `VRN_PG_BIN` и `PATH`. Бандл, локальный автопоиск и загрузка полностью отключены. |
| `managed` | Пропускает системный `PATH` и использует кэш/портативный PG17 (удобно для воспроизводимого демо и изоляции от системной версии). |

### 3. Операторская команда `vrn demo`

- Команда верхнего уровня `vrn demo` добавлена в `cmd/vrn` (`--port` по умолчанию `8792`, `--data` по умолчанию `~/.vernier-demo`, `--pg-mode auto|system|managed`, `--ui-dir`, `--open`, `--reset`).
- Граница ролей ([ADR-0006](ADR-0006-hooks-and-cli-split.md)) сохранена строго: `demo` зарегистрирована в `operatorOnlyCommands` (`internal/agentcli/cmd_demo.go`) и отклоняется в `vrn agent demo` / `vrn-agent demo`.
- Флаг `--reset` отказывается очищать любой каталог без маркера `desk.v1` и при занятом порте, предотвращая случайное удаление посторонних файлов.

## Последствия

- **Положительные:**
  - Новый пользователь запускает учебный Sliding Desk одной командой `vrn demo` даже без `pg_ctl` в `PATH` и без ручной настройки переменных среды.
  - Повторные запуски переиспользуют локальный кэш `~/.vernier/runtime/` за доли секунды.
  - Сборка остаётся полностью pure-Go (`CGO_ENABLED=0`), а SQL-слой — единым для демо и продакшена.
- **Компромиссы и риски:**
  - Первая загрузка портативного PG17 на полностью чистой машине без локального PG17 требует доступа к `repo1.maven.org` (или `VRN_PG_MIRROR_URL`) и ~25 МБ трафика; при отсутствии сети возвращается диагностика с инструкцией по `VRN_PG_BIN` / установке PG17 / Docker.
  - Обновление минорной версии портативного PG17 требует явного обновления таблицы `pinnedPGPortableArtifacts` и контрольных сумм SHA-256.

## Проверка

1. `go test -race -count=1 ./internal/desk/pgops ./internal/desk/orchestration/coordination -run 'TestPG|TestSyncPostgresSocketDir|TestNoInlineSQLInDeskGoFiles'` — проверяет все 5 уровней резолвера, проверку SHA-256, защиту от zip-slip, переиспользование кэша, запуск `desk.Open` с очищенным `PATH` (без `pg_ctl`/`pg_config`) и строгий `VRN_PG_MODE=system`.
2. `go test -race -count=1 ./cmd/vrn/... ./cmd/vrn-desk/...` — проверяет `vrn demo`, `--reset`, `--open`, `--pg-mode`, справку и запрет `vrn agent demo`.
3. `vrn agent arch check -reflexion -strict` и `make pages` — подтверждают отсутствие нарушений C4-границ и битых ссылок в документации.

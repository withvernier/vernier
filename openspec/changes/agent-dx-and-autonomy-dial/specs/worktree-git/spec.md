# worktree-git Delta Specification (agent-dx-and-autonomy-dial)

## ADDED Requirements

### Requirement: Поддержка префиксов каталогов dir/ в vrn agent check-write

Компоненты `desk` и `agent` SHALL корректно валидировать пути каталогов с завершающим `/` в `vrn agent check-write` относительно префиксов `AllowedPaths` без ложных отказов.

#### Scenario: Валидация каталога с завершающим слэшем в AllowedPaths
- **WHEN** план разрешает префикс `openspec/changes/agent-dx-and-autonomy-dial/` и агент вызывает `vrn agent check-write -path openspec/changes/agent-dx-and-autonomy-dial/`
- **THEN** сервер возвращает `ok: true` без ошибки недопустимого пути

### Requirement: APFS CoW для web/node_modules в worktree под .gitignore

Компоненты `desk` и `gitcheck` SHALL на macOS/APFS клонировать `web/node_modules` в создаваемый worktree с помощью copy-on-write (`clonefile`/`cp -cR`) при наличии базового каталога и гарантировать через `.gitignore`, что клонированные зависимости не попадают в `git status` и diff-проверки.

#### Scenario: Создание worktree с мгновенным CoW-клоном web/node_modules
- **WHEN** супервизор создаёт новый worktree на файловой системе APFS при существующем `web/node_modules` в основном дереве
- **THEN** `web/node_modules` становится доступен в worktree через CoW без полного копирования байтов, а `git status --porcelain` остаётся пустым

### Requirement: Общий foreground PG17 TestMain и TEMPLATE DB для тестов internal/desk

Компонент `desk` SHALL запускать единый foreground-экземпляр PostgreSQL 17 в `TestMain` с однократной инициализацией шаблонной БД (`TEMPLATE DB`), выделять каждому тесту изолированную БД через `CREATE DATABASE ... TEMPLATE ...` и гарантировать `0` оставшихся зомби-процессов `postgres` после завершения прогона.

#### Scenario: Быстрый изолированный прогон тестов internal/desk без зомби-процессов
- **WHEN** выполняется `go test -race ./internal/desk/...`
- **THEN** тесты клонируют схему из `TEMPLATE DB` с ускорением в 12–20× относительно `initdb` на каждый тест, а по завершении процесса `go test` не остаётся ни одного дочернего процесса `postgres`

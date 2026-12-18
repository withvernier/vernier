# Задачи реализации

## R1: Модуль IFC Taint Tracking (`internal/hook/` и `work_run` в `internal/desk/`)

- [ ] Создать `internal/hook/taint.go` и `internal/hook/taint_test.go` с моделью уровней доверия, классификацией read-only vs side-effect и fail-closed политикой проверки taint.
- [ ] Добавить колонки taint (`tainted`, `taint_source`, `tainted_at`, `taint_endorsed_at`, `taint_endorsed_by`) в `work_run` через `internal/desk/extensions.sql`.
- [ ] Реализовать `internal/desk/taint.go`, подключить команды пометки taint и явного подтверждения `Endorsed` в `internal/desk/work.go` и fail-closed блокировку записи в `internal/desk/writecheck.go`.
- [ ] Покрыть сценарии taint / read-only / блокировки записи / `Endorsed` тестами в `internal/desk/taint_test.go`.

## R2: `.ctxignore` и `erosion_fitness` в `ctx-agent arch check -erosion`

- [ ] Создать `internal/openspec/ctxignore.go` для парсинга и сопоставления правил `.ctxignore`.
- [ ] Создать `internal/openspec/erosion.go` с проверкой длины функций, размера файлов и clone ratio с учётом `.ctxignore` и покрыть тестами в `internal/openspec/erosion_test.go`.
- [ ] Добавить подкоманду `ctx-agent arch check [-erosion]` в `cmd/ctx-agent/catalog.go`, обновить `cmd/ctx-agent/main.go` и добавить тесты в `cmd/ctx-agent/catalog_test.go`.

## R3: Резервное копирование PostgreSQL `ctx-desk backup create|verify|restore|prune`

- [ ] Создать `internal/desk/backup.go` с `SanitizeDSN`, `BackupCreate` (`pg_dump` + SHA-256 манифест + `schema_version`), `BackupVerify`, `BackupRestore` (включая `--dry-run`) и `BackupPrune`.
- [ ] Подключить подкоманду `backup create|verify|restore|prune` в `cmd/ctx-desk/main.go`.
- [ ] Добавить тесты в `internal/desk/backup_test.go` и `cmd/ctx-desk/backup_test.go` на локальном PostgreSQL 17 (create, verify, порча SHA-256, несовместимая `schema_version`, restore `--dry-run`, prune, санитизация DSN).
- [ ] Прогнать `go test -race ./internal/hook/... ./internal/openspec/... ./internal/desk/... ./cmd/ctx-agent/... ./cmd/ctx-desk/...` и `ctx-agent spec validate ifc-taint-erosion-and-pg-backup`.

## Утверждённые пути записи

- **R1**: `openspec/changes/ifc-taint-erosion-and-pg-backup/`, `internal/hook/taint.go`, `internal/hook/taint_test.go`, `internal/desk/extensions.sql`, `internal/desk/taint.go`, `internal/desk/taint_test.go`, `internal/desk/writecheck.go`, `internal/desk/work.go`
- **R2**: `internal/openspec/ctxignore.go`, `internal/openspec/erosion.go`, `internal/openspec/erosion_test.go`, `cmd/ctx-agent/catalog.go`, `cmd/ctx-agent/catalog_test.go`, `cmd/ctx-agent/main.go`
- **R3**: `internal/desk/backup.go`, `internal/desk/backup_test.go`, `cmd/ctx-desk/main.go`, `cmd/ctx-desk/backup_test.go`

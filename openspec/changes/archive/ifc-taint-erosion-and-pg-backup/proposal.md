---
task: CTX-137
adrs:
  - ADR-0001
  - ADR-0003
  - ADR-0005
---
# Защита от prompt injection (IFC Taint), erosion-бюджеты с .ctxignore и бэкап PostgreSQL

## Why

При работе CTX Next с внешними источниками (импортированные письма `.eml`, результаты внешнего поиска) возникает риск indirect prompt injection: агент может прочитать недоверенный контент и попытаться выполнить мутирующую запись без участия человека. Кроме того, по мере роста кодовой базы отсутствуют автоматические erosion-бюджеты (контроль длины функций, размера файлов и доли дублирования кода с учётом `.ctxignore`), а локальная база PostgreSQL 17 с историей решений, планов и приёмок не имеет штатного инструмента резервного копирования, проверки целостности и восстановления.

## What Changes

- Добавляется модуль **IFC Taint Tracking** (`internal/hook/` + расширение `work_run` в PostgreSQL и `internal/desk/`): пометка активной сессии/запуска при чтении источника уровня `untrusted_external` и fail-closed блокировка side-effect операций (включая `check-write` и мутирующие команды) до явного подтверждения человека (`Endorsed`), при сохранении доступа к read-only операциям.
- Добавляются поддержка **`.ctxignore`** и проверка **`erosion_fitness`** (лимиты длины функций, размера файлов и clone ratio) в `internal/openspec/` и новой команде `ctx-agent arch check -erosion`.
- Добавляется подкоманда **`ctx-desk backup create|verify|restore|prune`** (`internal/desk/backup.go` и `cmd/ctx-desk/main.go`) на базе `pg_dump` / `psql` с SHA-256 манифестом, проверкой версии миграций (`schema_version`) и строгой санитизацией DSN (исключение паролей и учётных данных из логов, ошибок и манифестов).

## Impact

Изменения затрагивают компоненты C4 `desk` (`internal/desk/taint.go`, `internal/desk/writecheck.go`, `internal/desk/work.go`, `internal/desk/backup.go`, `cmd/ctx-desk/main.go`), `model` (`internal/desk/extensions.sql` — обратно совместимые колонки taint в `work_run`), новый компактный пакет `internal/hook/` (логика IFC Taint Policy), `spec-catalog` (`internal/openspec/ctxignore.go`, `internal/openspec/erosion.go`) и `agent` (`cmd/ctx-agent/catalog.go`, `cmd/ctx-agent/main.go`). Веб-интерфейс Почты и `gitcheck` не требуют ломающих изменений.

Проверка охватит блокировку записи в tainted-сессии с сохранением read-only до явного `Endorsed`, срабатывание `ctx-agent arch check -erosion` с учётом `.ctxignore`, а также полный цикл `backup create` + `verify` + `restore --dry-run` + `prune` на тестовом локальном PostgreSQL 17.

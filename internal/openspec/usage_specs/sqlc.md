---
dependency: sqlc
version: v1
components: [desk, desk-orchestration, desk-transaction, model, knowledge, merge, coord, desk-shared]
summary: Декларативный типобезопасный SQL-слой PostgreSQL через sqlc без inline SQL в Go-коде
---
# sqlc Usage Spec

## Правила использования
- Описывайте все схемы и запросы строго в `internal/desk/sql/migrations/*.sql` и `internal/desk/sql/queries/*.sql` с явными аннотациями `-- name: QueryName :one|:many|:exec`.
- Генерируйте Go-код командой `make sqlc` (`sqlc.yaml` → `internal/desk/dbgen/`) и никогда не редактируйте файлы `internal/desk/dbgen/` вручную.
- Используйте типизированные методы `dbgen.New(tx)` поверх транзакции `pgx.Tx`; передавайте параметры явно через сгенерированные `*Params` структуры.
- Поддерживайте зелёным AST-страж `TestNoInlineSQLInDeskGoFiles` — никаких строковых SQL/DDL-литералов в продакшен `internal/desk/*.go`.

## Частые ошибки
- Не добавляйте raw SQL (`SELECT ...`, `INSERT ...`, `UPDATE ...`) в `internal/desk/*.go`, даже для «одноразовых» запросов.
- Не забывайте прогнать `make sqlc` после любой правки `queries/*.sql` или `migrations/*.sql`.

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
- Поддерживайте зелёным AST-страж `TestNoInlineSQLInDeskGoFiles` и `vrn agent arch check -reflexion -strict` — никаких строковых SQL/DDL-литералов в продакшен `internal/desk/**/*.go`.

## Правила планирования
- При добавлении или изменении SQL в `internal/desk/**` план обязан включать `internal/desk/sql/queries/*.sql`, `sqlc.yaml` и `internal/desk/dbgen/` (а при изменении схемы — также `internal/desk/sql/migrations/*.sql`) с последовательной передачей владения между частями `R1..Rk` (`-depends`), без параллельного редактирования `sqlc.yaml` и `internal/desk/dbgen/`.

## Частые ошибки
- Не добавляйте raw SQL (`SELECT ...`, `INSERT ...`, `UPDATE ...`) в `internal/desk/**/*.go`, даже для «одноразовых» запросов.
- Не забывайте включать `internal/desk/sql/queries/*.sql`, `sqlc.yaml` и `internal/desk/dbgen/` в `-path` плана с последовательной передачей владения и прогонять `make sqlc` после любой правки `queries/*.sql` или `migrations/*.sql`.

# Архитектура: зоны контекста, content-addressed blobs, телеметрия, режим «День» и Team Hub snapshot

## Границы C4

- **Компонент `model` (`internal/desk/migrations.go`)**: аддитивные идемпотентные таблицы `ctx_next.desk_blobs`, `ctx_next.context_zones` и `ctx_next.run_telemetry` с сохранением совместимости версий goose `[1, 2]`.
- **Компонент `desk` (`internal/desk/zones.go`, `internal/desk/api.go`)**:
  - `POST /api/blobs`, `GET /api/blobs/{sha256}` — content-addressed хранение по SHA-256 с дедупликацией (`deduplicated: true`) и проверкой целостности при чтении;
  - `POST /api/zones`, `GET /api/zones` — хранение записей в зонах `confirmed`, `private`, `derived` (с проверкой секретов для `confirmed`);
  - `POST /api/telemetry`, `GET /api/telemetry` — учёт и агрегация телеметрии запусков (`tokens_in`, `tokens_out`, `duration_ms`, `cost_usd`);
  - `GET /api/day` — суточная сводка режима «День» (приоритеты L3/L2/L1, активные запуски с телеметрией, подтверждённые слияния `git_proof`, счётчики зон и blobs);
  - `GET /api/sync/snapshot` — детерминированный снимок Local-First → Team Hub с `snapshot_sha256`, строго включающий только зону `confirmed` и связанные с ней `blobs`, полностью исключая `private` и `derived`.
- **Компонент `mail-ui` (`web/src/day-view.tsx`, `web/test/day-view.test.tsx`)**: React-компонент режима «День» и unit-тесты.

## Инварианты безопасности

1. Записи зон `private` и `derived` (и их вложения) никогда не попадают в `GET /api/sync/snapshot` и не влияют на `snapshot_sha256`.
2. Все новые таблицы и маршруты аддитивны и не ломают существующие API и миграции.

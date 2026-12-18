---
task: CTX-184
adrs: [ADR-0002, ADR-0005]
---
# Зоны контекста (confirmed/private/derived), blobs(sha256), телеметрия запусков, режим «День» и фундамент Team Hub

## Why

По мере роста числа параллельных запусков и документов системе нужен чёткий фундамент следующего этапа: разделение данных на зоны контекста (`confirmed` / `private` / `derived`) с жёсткой изоляцией `private` при экспорте в Team Hub, дедупликация вложений через content-addressed `blobs(sha256)`, учёт ресурсной телеметрии запусков (`tokens`, `duration_ms`, `cost`), сводка режима «День» и детерминированный снимок синхронизации Local-First → Team Hub.

## What Changes

- Добавить идемпотентные таблицы `ctx_next.desk_blobs` (content-addressed хранилище по SHA-256), `ctx_next.context_zones` (`confirmed` / `private` / `derived`) и `ctx_next.run_telemetry` (телеметрия запусков) в `internal/desk/migrations.go` (сохраняя совместимость версий goose).
- Реализовать сервисный слой и HTTP-эндпоинты в `internal/desk/zones.go` и `internal/desk/api.go`:
  - `POST /api/blobs` и `GET /api/blobs/{sha256}` (дедупликация и верификация SHA-256);
  - `POST /api/telemetry` и `GET /api/telemetry` (запись и чтение телеметрии по `run_id` / `task_id`);
  - `GET /api/day` (сводка режима «День»: приоритеты L1–L3, активные запуски с телеметрией, закрытые слияния и сводка по зонам контекста);
  - `GET /api/sync/snapshot` (фундамент Local-First + Team Hub: детерминированный снимок с SHA-256, включающий ТОЛЬКО зону `confirmed` и строго исключающий `private` и `derived`).
- Добавить компонент режима «День» `web/src/day-view.tsx` и unit-тесты `web/test/day-view.test.tsx`, а также Go-тесты `internal/desk/zones_test.go`.

## Impact

Затронутые компоненты C4: `desk`, `model`, `mail-ui`. Обратная совместимость: все таблицы и эндпоинты аддитивны, существующие маршруты и данные не изменяются.

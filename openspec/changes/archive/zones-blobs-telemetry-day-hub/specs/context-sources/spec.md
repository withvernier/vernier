## ADDED Requirements

### Requirement: Зоны контекста, content-addressed blobs, телеметрия запусков и снимок Team Hub

Система SHALL хранить вложения в content-addressed таблице `desk_blobs(sha256)`, разделять контекстные записи на зоны `confirmed` / `private` / `derived`, учитывать ресурсную телеметрию запусков и отдавать суточную сводку `GET /api/day` и снимок `GET /api/sync/snapshot`, содержащий исключительно зону `confirmed`.

#### Scenario: Снимок Team Hub строго исключает зону private

- **WHEN** в системе сохранены записи в зонах `confirmed`, `private` и `derived` и вызывается `GET /api/sync/snapshot`
- **THEN** снимок содержит только записи зоны `confirmed` и валидный `snapshot_sha256`, а данные зон `private` и `derived` отсутствуют

#### Scenario: Дедупликация blob по SHA-256 и агрегация телеметрии в режиме «День»

- **WHEN** один и тот же бинарный объект отправляется в `POST /api/blobs` дважды и для запуска записана телеметрия
- **THEN** второй запрос возвращает тот же `sha256` с `deduplicated: true`, а `GET /api/day` возвращает агрегированные метрики телеметрии и приоритеты L1–L3

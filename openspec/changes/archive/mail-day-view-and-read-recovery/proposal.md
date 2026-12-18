---
task: CTX-215
adrs: [ADR-0002]
---
# Смонтировать DayView («День») и внедрить Bounded Read Recovery в Почте

## Why

Компонент `DayView` (`GET /api/day`) написан, но не смонтирован в навигации Почты, а сетевой слой `web/src/model.ts` не восстанавливается после кратковременных 502/503/504 и не разделяет `readError` и `writeError`.

## What Changes

- Смонтировать вкладку «День» (`#day`) в верхней навигации Почты (`web/src/inbox.tsx`, `web/src/sections.tsx`) с загрузкой `GET /api/day`, обновлением по ревизии и переходами по приоритетам.
- Внедрить Bounded Read Recovery в `web/src/model.ts`: до 2 повторов (`200ms`, `400ms`) строго для `GET` при сетевых ошибках и `502`/`503`/`504`, `AbortSignal`, `stableObjectIdentity` и раздельные каналы `readError` / `writeError`.

## Impact

Затронутый компонент C4: `mail-ui`. Бэкенд и схема БД не изменяются.

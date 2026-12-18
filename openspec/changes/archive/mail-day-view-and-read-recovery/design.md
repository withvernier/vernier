# Проектирование

1. **Монтирование `DayView` (`web/src/inbox.tsx`, `web/src/sections.tsx`, `web/src/day-view.tsx`)**:
   - Добавить вкладку «День» (`#day`) в шапку Почты.
   - Загружать `GET /api/day` через устойчивый read-клиент, обновлять при смене ревизии SSE, поддерживать переходы `onSelectURL` на задачи/ревью/слияния.
2. **Bounded Read Recovery (`web/src/model.ts`, `web/src/inbox-query.ts`, `web/src/inbox.tsx`)**:
   - Добавить `fetchJSONWithRecovery` строго для `GET`: максимум 2 повтора с задержками `200ms` и `400ms` только при сетевой ошибке или HTTP `502`/`503`/`504`, с поддержкой `AbortSignal`.
   - Никогда не ретраить `POST`/`PUT`/`PATCH`/`DELETE`.
   - Добавить `stableObjectIdentity` для сохранения стабильных ссылок на неизменившиеся поддеревья.
   - Разделить `readError` и `writeError`: успешный фоновый `GET`/SSE очищает только `readError`, но никогда не стирает `writeError` до явного закрытия или нового действия пользователя.

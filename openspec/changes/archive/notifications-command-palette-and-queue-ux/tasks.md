# План реализации и проверки

## Разрешённые пути записи

- Часть R1 (`desk` + `mail-ui` — опциональные Desktop-уведомления ОС и opt-in браузерный Push L1–L3 с `BroadcastChannel`): `openspec/changes/notifications-command-palette-and-queue-ux/`, `internal/desk/notify.go`, `internal/desk/notify_test.go`, `internal/desk/http.go`, `internal/desk/db.go`, `cmd/ctx-desk/main.go`, `web/src/notifications.ts`, `web/test/notifications.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R2 (`mail-ui` — умный `⌘K` с действиями и OpenViking, `<CopyChip>`, блоки кода с шапкой/подсветкой и детектор пересечений `write-paths`): `web/src/command-palette.tsx`, `web/src/copy-chip.tsx`, `web/src/code-highlight.ts`, `web/src/markdown.tsx`, `web/src/write-paths.tsx`, `web/src/merge-mail.tsx`, `web/src/review-set.tsx`, `web/test/command-palette.test.tsx`, `web/test/copy-chip.test.tsx`, `web/test/write-paths.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R3 (`mail-ui` — индикатор «Ждёт N ч», фильтры очереди, прогресс-бар групп, черновики в `sessionStorage`, «Цитировать», 3-режимная тема с anti-FOUC и интеграция UI): `web/src/queue-ux.ts`, `web/src/theme.ts`, `web/src/inbox.tsx`, `web/src/sections.tsx`, `web/src/sidebar.tsx`, `web/src/letter-list.tsx`, `web/src/conversation.tsx`, `web/src/thread.tsx`, `web/src/mail-search.tsx`, `web/src/style.css`, `web/src/knowledge.css`, `web/src/plan-diff.css`, `web/test/queue-ux.test.tsx`, `internal/desk/ui/`

## Реализация

### R1 — Desktop-уведомления ОС из `ctx-desk` и браузерный Push L1–L3 с `BroadcastChannel`
- [ ] Создать `internal/desk/notify.go`: интерфейс `Notifier`, детектор новых L1–L3 событий, исключение текста `private`-писем, дедупликацию и асинхронный платформенный адаптер (`osascript` / `notify-send`) без shell-инъекций.
- [ ] Подключить опциональный `Notifier` в `internal/desk/db.go`, `internal/desk/http.go` и `cmd/ctx-desk/main.go` (флаг `-notify` / `CTX_NEXT_NOTIFY`, выключен по умолчанию); добавить unit-тесты в `internal/desk/notify_test.go`.
- [ ] Создать `web/src/notifications.ts`: opt-in состояние колокольчика, `diffPendingNotifications` для L1–L3 и межукладочную дедупликацию через `BroadcastChannel` + `localStorage`; добавить тесты в `web/test/notifications.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R2 — Умный `⌘K` с OpenViking, `<CopyChip>`, блоки кода с подсветкой и пересечения `write-paths`
- [ ] Создать `web/src/command-palette.tsx`: палитру `⌘K` (`Ctrl+K`) с группой «Действия» («Следующий запрос», смена темы, обновление, разделы), локальным поиском с `<mark>` и debounced живым поиском OpenViking через `POST /api/search` с `AbortController`.
- [ ] Создать `web/src/copy-chip.tsx` и `web/src/code-highlight.ts`, обновить `web/src/markdown.tsx` (шапка блока кода с языком, кнопкой копирования и безопасной подсветкой синтаксиса), `web/src/merge-mail.tsx` и `web/src/review-set.tsx` (применение `<CopyChip>` для SHA/веток/ключей).
- [ ] Обновить `web/src/write-paths.tsx`: перевести пути на `<CopyChip>`, добавить чистые функции `pathsOverlap` и `detectWritePathOverlaps` и визуальную подсветку конфликтующих путей.
- [ ] Добавить тесты `web/test/command-palette.test.tsx`, `web/test/copy-chip.test.tsx`, `web/test/write-paths.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R3 — Эргономика очереди, черновики в `sessionStorage`, «Цитировать», 3-режимная тема с anti-FOUC и сборка UI
- [ ] Создать `web/src/queue-ux.ts` («Ждёт N ч», фильтры `L1–L3` и `Планы/Приёмка/Слияния`, прогресс-бар групп задач, хранилище черновиков в `sessionStorage` с изоляцией по проекту, `formatQuote`) и `web/src/theme.ts` (3-режимная тема `light`/`dark`/`system`).
- [ ] Добавить `internal/desk/ui/theme-init.js` и подключить его в `internal/desk/ui/index.html` для CSP-совместимого anti-FOUC.
- [ ] Интегрировать в `web/src/inbox.tsx`, `web/src/sections.tsx`, `web/src/sidebar.tsx`, `web/src/letter-list.tsx`, `web/src/conversation.tsx`, `web/src/thread.tsx` и `web/src/mail-search.tsx`: колокольчик уведомлений, `⌘K`, фильтры очереди, «Ждёт N ч», прогресс-бар групп, персистирование черновиков в `sessionStorage`, кнопку «Цитировать» (`> …`), переключатель темы и предупреждение о пересечении `write-paths` до утверждения.
- [ ] Добавить полные тёмные токены и стили в `web/src/style.css`, `web/src/knowledge.css`, `web/src/plan-diff.css`, написать тесты в `web/test/queue-ux.test.tsx` и пересобрать `internal/desk/ui/`.

## Проверка

- [ ] `go test ./internal/desk/... ./cmd/ctx-desk/...`.
- [ ] `bun test` в `web/` (`notifications.test.tsx`, `command-palette.test.tsx`, `copy-chip.test.tsx`, `write-paths.test.tsx`, `queue-ux.test.tsx` и все существующие тесты).
- [ ] `bun run build` в `web/` и визуальная проверка в браузере: черновик переживает reload, цитирование вставляет `> …`, `CopyChip` копирует SHA/путь, `⌘K` показывает действия и хиты OpenViking, пересекающиеся `write-paths` подсвечиваются до утверждения, 3-режимная тема работает без FOUC.
- [ ] Валидация спецификации: `ctx-agent spec validate notifications-command-palette-and-queue-ux`.

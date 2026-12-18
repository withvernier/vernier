# План реализации и проверки

## Разрешённые пути записи

- Часть R1 (`model` и `desk`): `internal/desk/extensions.sql`, `internal/desk/state.sql`, `internal/desk/work.go`, `internal/desk/question.go`, `internal/desk/http.go`, `internal/desk/unblocks.go`, `internal/desk/unblocks_test.go`, `openspec/changes/highlight-unblocking-decisions/`
- Часть R2 (`agent`): `cmd/ctx-agent/main.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/unblocks.go`, `cmd/ctx-agent/brief_unblocks_test.go`, `openspec/changes/highlight-unblocking-decisions/`
- Часть R3 (`mail-ui`): `web/src/model.ts`, `web/src/unblocks.ts`, `web/src/unblocks.tsx`, `web/src/inbox.tsx`, `web/src/sections.tsx`, `web/src/reader.tsx`, `web/src/decisions.tsx`, `web/src/style.css`, `web/test/unblocks.test.tsx`, `internal/desk/ui/`, `openspec/changes/highlight-unblocking-decisions/`

## Реализация

### R1 — Хранение явных связей и расчёт разблокировок в Desk
- [x] Добавить неизменяемую таблицу `question_impact` с триггером `reject_edit()` в `internal/desk/extensions.sql`.
- [x] Обновить `internal/desk/work.go`, `internal/desk/question.go` и `internal/desk/state.sql`: прием и валидация `Impacts` в команде `ask`, выгрузка `impacts` в снимке состояния.
- [x] Создать `internal/desk/unblocks.go` и подключить расчёт `unblocks` в `GET /api/state` (`internal/desk/http.go`): учитывать только явно связанные рабочие задачи, у которых решение снимает последнее препятствие (исключая задачи с дополнительной блокировкой и приёмку, оставляющую задачу в `merge_due`), поддерживать последствия по вариантам ответа.
- [x] Добавить тесты в `internal/desk/unblocks_test.go`.

### R2 — Приоритет и причины разблокировки в `ctx-agent brief` и `ask`
- [x] Добавить поддержку явной привязки ожидающих задач и вариантов в `ctx-agent ask` (`cmd/ctx-agent/main.go`).
- [x] Обновить `cmd/ctx-agent/client.go` и добавить `cmd/ctx-agent/unblocks.go`: вывести в `brief` упорядоченный список `decisions` со счётчиками («Ждут 2 задачи»), ссылками на задачи, причинами и разбивкой по вариантам ответа, сохраняя совместимость существующих полей `brief`.
- [x] Добавить тесты в `cmd/ctx-agent/brief_unblocks_test.go`.

### R3 — Подсказки разблокировки во входящих Почты и обновление очереди без автоперехода
- [x] Добавить типы в `web/src/model.ts` и вспомогательные модули `web/src/unblocks.ts`, `web/src/unblocks.tsx`.
- [x] Обновить `web/src/inbox.tsx`, `web/src/sections.tsx`, `web/src/reader.tsx`, `web/src/decisions.tsx` и `web/src/style.css`: сортировка входящих по числу разблокируемых задач, отображение подписи «Ждут 2 задачи» и раскрываемого списка со ссылками и причинами (а также последствий по вариантам ответа), обновление очереди после выбора без автоматического перехода к следующему решению и сохранение режима только чтения при открытии письма.
- [x] Добавить тесты в `web/test/unblocks.test.tsx` и пересобрать `internal/desk/ui/`.

## Проверка

- [x] `go test ./internal/desk/... ./cmd/ctx-agent/...`:
  - уточнение, позволяющее продолжить две явно связанные задачи, идёт первым со счётчиком 2 и двумя ссылками, а приёмка третьей задачи с кодом (переход в `merge_due`) даёт счётчик 0;
  - задача с дополнительной блокировкой не увеличивает счётчик;
  - вариантозависимые последствия возвращаются по вариантам;
  - `GET /api/state` и `brief` не меняют состояние.
- [x] Тесты фронтенда (`bun test` и `npm run build` в `web/`):
  - во входящих первым видно уточнение с подписью «Ждут 2 задачи» и двумя ссылками в раскрываемом списке причин;
  - вариантозависимые последствия отображаются по вариантам;
  - после выбора ответа очередь обновляется, но автоматического перехода к другому решению нет;
  - простое открытие письма не вызывает подтверждения или мутаций.
- [x] Валидация спецификации: `ctx-agent spec validate highlight-unblocking-decisions`.

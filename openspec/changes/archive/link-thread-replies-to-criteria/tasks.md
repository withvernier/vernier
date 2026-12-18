# План реализации и проверки

## Разрешённые пути записи

- Часть R1 (`model` и `desk`): `internal/desk/`, `openspec/changes/link-thread-replies-to-criteria/`
- Часть R2 (`agent`): `cmd/ctx-agent/`, `openspec/changes/link-thread-replies-to-criteria/`
- Часть R3 (`mail-ui`): `web/src/`, `web/test/`, `internal/desk/ui/`, `openspec/changes/link-thread-replies-to-criteria/`

## Реализация

### R1 — Хранение привязки, наследование и расчёт актуальности в Desk (`internal/desk/`)
- [x] Добавить неизменяемую таблицу `letter_criterion` с внешними ключами и триггером `reject_edit()` в `internal/desk/extensions.sql`.
- [x] Обновить `internal/desk/work.go` и `internal/desk/question.go`: привязывать `ask`/`receive` к указанной части и текущей версии критерия плана, наследовать привязку для ответов в `receiveID` (включая импорт `.eml`), отклонять конфликтную часть при ответе и не изменять статус утверждения плана.
- [x] Обновить `internal/desk/state.sql`: возвращать объект `criterion` (`part`, `plan`, `plan_request`, `version`, `current_version`, `current_plan`, `status`: `current` | `changed`) для привязанных писем и `null` для старых писем без связи.

### R2 — Поддержка в `ctx-agent` (`cmd/ctx-agent/`)
- [x] Добавить необязательный флаг `-part` в `ctx-agent ask` и `ctx-agent progress` (`cmd/ctx-agent/main.go`).
- [x] Добавить разбор `criterion` в `cmd/ctx-agent/client.go` и вывод редакции, статуса (`current`, `changed`, `unknown`) и ссылки на исходный план (`plan_url`) в `cmd/ctx-agent/context_changes.go` и `cmd/ctx-agent/next.go` (`thread`) без раскрытия личных писем.

### R3 — Отображение в Почте (`web/src/`, `web/test/`, `internal/desk/ui/`)
- [x] Расширить тип `Letter` в `web/src/model.ts`.
- [x] Отображать в `web/src/letter-list.tsx`, `web/src/thread.tsx` и `web/src/inbox.tsx` (со стилями в `web/src/style.css`) редакцию критерия, отметку об изменённом критерии, кнопку перехода к исходному плану и явную отметку «Версия критерия неизвестна» для старых писем задачи без связи.
- [x] Пересобрать встроенный UI (`internal/desk/ui/`).

## Проверка

- [x] Тесты PostgreSQL в `internal/desk/`: привязка вопроса к R1 (CSV) и R2 (Excel), наследование связи ответами (включая многоуровневые), изменение только R2 в плане v2 переводит ответы R2 в `changed` и сохраняет `current` для R1; старые письма без привязки не получают вымышленную версию; сохраняется приватность и отсутствие автоматического утверждения требований.
- [x] Тесты CLI в `cmd/ctx-agent/`: `ask -part`, `context`, `context --since` и `thread` показывают редакцию, статус `changed`/`current`/`unknown` и `plan_url` без утечки личных сообщений.
- [x] Тесты UI в `web/test/`: рендер отметки об изменённом критерии под старым ответом Excel, сохранение применимости ответа CSV, переход к исходному плану, явная отметка неизвестной версии для старых писем и сохранение фильтрации личных писем.
- [x] Выполнить `go test ./internal/desk/... ./cmd/ctx-agent/...`, тесты фронтенда в `web/` и `ctx-agent spec validate link-thread-replies-to-criteria`.

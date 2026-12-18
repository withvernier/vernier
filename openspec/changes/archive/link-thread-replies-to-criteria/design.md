# Границы C4 и привязка переписки к версии критерия

## Компоненты C4 и влияние

- **`model` и `desk` (`internal/desk`)**:
  - В `internal/desk/extensions.sql` добавляется неизменяемая таблица `letter_criterion` (`CREATE TABLE IF NOT EXISTS` и триггер `reject_edit()`), совместимая с существующей базой `schema_version = 1`:
    - `letter_id` (PK -> `letter`), `task_id`, `plan_rev`, `part`, `code`, `criterion_rev`, `plan_request_id` (FK -> `review_request`).
    - Составные внешние ключи `(letter_id, task_id) -> message_task`, `(task_id, plan_rev, part, code) -> part_criterion` и `(task_id, code, criterion_rev) -> criterion` гарантируют ссылочную целостность на уровне PostgreSQL.
  - В `internal/desk/work.go` и `internal/desk/question.go`:
    - При создании нового вопроса (`ask`) или сообщения (`receive` без родителя) с указанным `c.Part` сервер находит действующий план задачи (`current_plan`), проверяет наличие части `c.Part` в `part_criterion` и сохраняет запись в `letter_criterion` в той же транзакции.
    - При записи ответа (`c.ID != 0` в `receiveID`, включая ответы из Почты, `ctx-agent progress -reply` и импорт `.eml`) сервер копирует запись `letter_criterion` родительского письма, если она есть. Попытка указать противоречащую часть для ответа с уже привязанным родителем отклоняется. Если у родителя нет достоверной связи, ответ также остаётся без записи (неизвестная версия не подделывается).
    - Ни `receive`, ни `answer` не создают записей в `decision`, `plan` или `criterion`: новая реплика никогда не утверждает требования автоматически.
  - В `internal/desk/state.sql` к каждому письму `letters[]` добавляется вычисляемый объект `criterion` (когда есть запись в `letter_criterion`): `part`, `plan`, `plan_request`, `version` (`criterion_rev`), `current_version` (из `part_criterion` текущего плана), `current_plan`, `status` (`"current"` при совпадении `criterion_rev` с текущей версией критерия части, `"changed"` при расхождении). Когда привязки нет, поле отсутствует (`null`), что трактуется для писем задачи как явно неизвестная версия.
- **`agent` (`cmd/ctx-agent`)**:
  - `main.go`: добавляет необязательный флаг `-part R<N>` для команд `ask` и `progress` (при создании нового сообщения без `-reply`), передавая `part` в Desk.
  - `client.go`: разбирает поле `criterion` в структуре `letter`.
  - `context_changes.go` и `next.go` (`thread`): для каждого доступного письма задачи выводит блок `criterion`:
    - при наличии связи — `part`, `plan`, `version`, `current_version`, `status` (`current` / `changed`) и `plan_url` (`#review-<plan_request>`);
    - при отсутствии связи у письма задачи — `{"status": "unknown"}`.
  - Отпечаток писем в `contextChanges` (`--since`) включает `criterion`, поэтому переход ответа из `current` в `changed` после плана v2 сразу отражается в дельте.
  - Личные письма (`private = true`) по-прежнему полностью исключаются из `context`, `thread` и `show`, а ссылка на скрытого родителя не раскрывается.
- **`mail-ui` (`web/src`, `web/test`, `internal/desk/ui`)**:
  - `web/src/model.ts`: расширяет тип `Letter` полем `criterion`.
  - `web/src/letter-list.tsx`, `web/src/thread.tsx`, `web/src/inbox.tsx`, `web/src/style.css`:
    - Под письмами и ответами задачи выводит компактную метку редакции критерия:
      - при `criterion.status === "current"`: часть, версия плана и критерия (`R1 · план v1 · критерий v1`) и кнопка/ссылка перехода к исходному плану (`choose("review-" + plan_request)`);
      - при `criterion.status === "changed"`: явная отметка об изменённом критерии (с указанием исходной и текущей версии, например `Критерий R2 изменён: ответ к v1, сейчас v2`) и переход к исходному плану;
      - для писем задачи без `criterion`: явная пометка «Версия критерия неизвестна».
    - Личные письма и фильтрация видимости в треде задачи сохраняются без изменений.
    - После правок UI пересобираются встроенные файлы `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.
- **Незатронутые компоненты**: `spec-catalog`, `gitcheck`, `viking`, `jira` не меняются.

## Инварианты

- Изменение только части R2 (Excel) в плане v2 увеличивает `criterion.revision` только для R2; R1 (CSV) сохраняет `revision = 1`, поэтому ответы по R1 автоматически остаются `current`, а ответы по R2 становятся `changed`.
- Старые письма без записи в `letter_criterion` никогда не привязываются задним числом и всегда явно помечаются как письма с неизвестной версией.
- Новая реплика в треде сохраняет исходные права доступа (включая наследование `private`) и не утверждает требования автоматически.

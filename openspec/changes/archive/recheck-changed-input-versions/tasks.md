# Задачи

## Реализация

### R1 — Модель данных и логика Desk для версионированных проверок входов
Утверждённые пути записи:
- `openspec/changes/recheck-changed-input-versions/`
- `internal/desk/extensions.sql`
- `internal/desk/state.sql`
- `internal/desk/work.go`
- `internal/desk/decisions.go`
- `internal/desk/recheck.go`
- `internal/desk/recheck_test.go`

- [x] Добавить в `internal/desk/extensions.sql` таблицы заявленных входных зависимостей, версионированных проверок (`input_check` с уникальностью по набору версий) и неизменяемых исходов (`input_check_outcome`), а также обновить `internal/desk/state.sql`.
- [x] Реализовать в `internal/desk/recheck.go`, `work.go` и `decisions.go` сохранение заявленных зависимостей, идемпотентное открытие ровно одной проверки при изменении обязательного входа, фиксацию исхода для точной пары версий, удержание общей задачи открытой до прохождения проверки и сохранение истории и независимой приёмки CSV.

### R2 — Команды и сводки `ctx-agent` для заявленных зависимостей и перепроверки
Утверждённые пути записи:
- `openspec/changes/recheck-changed-input-versions/`
- `cmd/ctx-agent/client.go`
- `cmd/ctx-agent/next.go`
- `cmd/ctx-agent/main.go`
- `cmd/ctx-agent/recheck.go`
- `cmd/ctx-agent/recheck_test.go`

- [x] Поддержать в `ctx-agent` передачу заявленных зависимостей при `plan`, фиксацию исхода проверки для конкретного набора версий и вывод в `brief`, `next` и `show` требуемой перепроверки со ссылками на оба входа.

### R3 — Отображение перепроверки и ссылок на оба входа в Почте
Утверждённые пути записи:
- `openspec/changes/recheck-changed-input-versions/`
- `web/src/model.ts`
- `web/src/detail.tsx`
- `web/src/inbox.tsx`
- `web/src/recheck-card.tsx`
- `web/src/style.css`
- `web/test/recheck.test.tsx`
- `internal/desk/ui/app.js`
- `internal/desk/ui/style.css`

- [x] Добавить в Почте компонент `recheck-card.tsx` и интеграцию в `detail.tsx` и `inbox.tsx`, показывая пару версий для перепроверки, ссылки на оба входа, историю прежних подтверждений и статус общей задачи, и пересобрать бандл `internal/desk/ui/`.

## Проверка

- [x] Интеграционные тесты `internal/desk/recheck_test.go`: принятие CSV v1 и Excel v1 + прохождение проверки; замена Excel v1 на v2 открывает ровно одну проверку пары (CSV v1, Excel v2); повторное событие не создаёт дубликат; общая задача остаётся открытой до прохождения проверки; CSV v1 сохраняет приёмку; история (CSV v1, Excel v1) сохранена; непривязанный отчёт выполняется и закрывается независимо.
- [x] Тесты CLI `cmd/ctx-agent/recheck_test.go`: `next`/`show`/`brief` показывают пару для перепроверки и ссылки на оба входа.
- [x] Тесты Web `web/test/recheck.test.tsx`: отображение перепроверки, ссылок на оба входа и истории без изменения вида непривязанных задач.
- [x] Прогнать `go test ./internal/desk/... ./cmd/ctx-agent/...`, `bun test` (в `web/`) и `ctx-agent spec validate recheck-changed-input-versions`.

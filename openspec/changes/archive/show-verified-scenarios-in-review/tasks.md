# Задачи

## Реализация

### R1 — Разбор сценариев OpenSpec и неизменяемое хранение доказательств в Desk
Утверждённые пути записи:
- `openspec/changes/show-verified-scenarios-in-review/`
- `internal/openspec/evidence.go`
- `internal/openspec/evidence_test.go`
- `internal/desk/extensions.sql`
- `internal/desk/state.sql`
- `internal/desk/work.go`
- `internal/desk/evidence.go`
- `internal/desk/evidence_test.go`

- [x] Реализовать в `internal/openspec/evidence.go` извлечение сценариев и версий требований из закреплённого снимка OpenSpec с отделением ссылок C4 и расчётом сводки по обязательным проверкам плана.
- [x] Добавить в `internal/desk/extensions.sql`, `state.sql`, `work.go` и `evidence.go` неизменяемое хранение доказательств у каждой предъявленной версии (`review_request`) со статусами `passed`, `failed`, `skipped`, `missing`, привязкой к выполненному тесту, версии требования, SHA кода и отчёту запуска, не изменяя исходный текст плана.

### R2 — Передача и просмотр доказательств сценариев в `ctx-agent`
Утверждённые пути записи:
- `openspec/changes/show-verified-scenarios-in-review/`
- `cmd/ctx-agent/client.go`
- `cmd/ctx-agent/events.go`
- `cmd/ctx-agent/main.go`
- `cmd/ctx-agent/evidence.go`
- `cmd/ctx-agent/evidence_test.go`

- [x] Поддержать в `ctx-agent` указание обязательных проверок в `plan`, передачу доказательств сценариев при `submit` и отображение в `review` сводки проверенных сценариев, всех четырёх статусов, отдельной ссылки C4 и основания запуска.

### R3 — Отображение проверенных сценариев и оснований в письме приёмки Почты
Утверждённые пути записи:
- `openspec/changes/show-verified-scenarios-in-review/`
- `web/src/model.ts`
- `web/src/inbox.tsx`
- `web/src/review-set.tsx`
- `web/src/detail.tsx`
- `web/src/scenario-evidence.tsx`
- `web/src/style.css`
- `web/test/scenario-evidence.test.tsx`
- `internal/desk/ui/app.js`
- `internal/desk/ui/style.css`

- [x] Добавить компонент `scenario-evidence.tsx` и встроить его в письмо результата (`inbox.tsx`), набор приёмки (`review-set.tsx`) и историю (`detail.tsx`), показав «Проверен N из M», различие четырёх статусов, отдельную ссылку на тест из C4 и раскрываемое основание, и пересобрать бандл `internal/desk/ui/`.

## Проверка

- [x] Юнит-тесты `internal/openspec/evidence_test.go`: извлечение сценариев и версий требований, отделение ссылки C4 от результата запуска, различение `passed`/`failed`/`skipped`/`missing`, учёт только обязательных проверок плана.
- [x] Интеграционные тесты `internal/desk/evidence_test.go`: сохранение доказательств у предъявленной версии без изменения текста плана; при новом SHA прежние доказательства остаются в истории; только обязательные проверки плана влияют на готовность.
- [x] Тесты CLI `cmd/ctx-agent/evidence_test.go`: передача доказательств и вывод `review` со сводкой и основаниями.
- [x] Тесты Web `web/test/scenario-evidence.test.tsx`: при зелёной сборке тест CSV выполнен, Excel пропущен — видно «Проверен 1 из 2», различимы 4 статуса, ссылка C4 показана отдельно от результата запуска, можно открыть основание, при новом SHA история прежнего запуска сохранена.
- [x] Прогнать `go test ./internal/openspec/... ./internal/desk/... ./cmd/ctx-agent/...`, `bun test` (в `web/`) и `ctx-agent spec validate show-verified-scenarios-in-review`.

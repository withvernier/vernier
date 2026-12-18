# План реализации и проверки

## Реализация

- [ ] **R1 (`internal/desk/extensions.sql`, `internal/desk/state.sql`, `internal/desk/run.go`, `internal/desk/writecheck.go`, `internal/desk/work.go`, `internal/desk/http.go`, `internal/desk/handoff.go`, `internal/desk/handoff_test.go`, `internal/desk/writecheck_test.go`)**: Добавить в модель и Desk хранение владельца запуска и предложений передачи, проверку полномочий и занятости прав, атомарный отзыв старого и регистрацию нового `work_run` в одной транзакции, отклонение передачи без побочных эффектов и отказ `check-write` / `submit` для отозванного запуска.
- [ ] **R2 (`cmd/ctx-agent/main.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/next.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/checkout.go`, `cmd/ctx-agent/handoff.go`, `cmd/ctx-agent/handoff_test.go`, `openspec/changes/consult-vs-handoff-run/`)**: Реализовать в CLI команды консультации (публичное обсуждение без права записи) и передачи запуска (показ получателя, части, плана, рабочей копии, незавершённых изменений и блокировок без личных писем; принятие и отказ), обновить проекции `next` и `context`.

## Проверка

- [ ] Проверить консультацию: после консультации исходный запуск остаётся единственным владельцем, консультант не получает запуск и право записи, личные письма и скрытые родители отсутствуют в выдаче.
- [ ] Проверить успешную передачу: в сводке видны получатель, часть, план, рабочая копия, незавершённые изменения и блокировки (без личных писем); после принятия одной операцией старый запуск отзывается и регистрируется новый; прежний запуск получает отказ от `check-write` и `submit`, новый проходит проверку в тех же границах плана.
- [ ] Проверить отказы и инварианты: при отказе получателя, несовпадении полномочий, активной блокировке L3 или занятости прав/рабочей копии другим исполнителем исходный запуск и состояние задачи не меняются; передача не расширяет пути плана и полномочия L0-L4.
- [ ] Запустить `go test ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate consult-vs-handoff-run`.

## Утверждённые пути записи

- **R1**: `internal/desk/extensions.sql`, `internal/desk/state.sql`, `internal/desk/run.go`, `internal/desk/writecheck.go`, `internal/desk/work.go`, `internal/desk/http.go`, `internal/desk/handoff.go`, `internal/desk/handoff_test.go`, `internal/desk/writecheck_test.go`
- **R2**: `cmd/ctx-agent/main.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/next.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/checkout.go`, `cmd/ctx-agent/handoff.go`, `cmd/ctx-agent/handoff_test.go`, `openspec/changes/consult-vs-handoff-run/`

# Задачи

## Реализация

### R1 — Протоколы `agy`/`codex`, трекер co-edit, Stop-gate и оркестратор 5 событий в `internal/hook/`
Утверждённые пути записи:
- `openspec/changes/hook-lifecycle-stop-gate/`
- `internal/hook/coedit.go`
- `internal/hook/coedit_test.go`
- `internal/hook/lifecycle.go`
- `internal/hook/lifecycle_test.go`
- `internal/hook/protocol.go`
- `internal/hook/protocol_test.go`
- `internal/hook/stopgate.go`
- `internal/hook/stopgate_test.go`

- [ ] Реализовать в `internal/hook/protocol.go` разбор и сериализацию всех 5 событий (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) строго для `agy` (`injectSteps`, `decision: continue`) и `codex` (`additionalContext`, exit code 2).
- [ ] Реализовать в `internal/hook/coedit.go` атомарный трекер SHA-256 записей агента (`RecordWrites` в `post_tool`, `DetectConflicts` в `before_turn` и перед следующей записью).
- [ ] Реализовать в `internal/hook/stopgate.go` исполнение проверок из `.ctx/checks.json` и архитектурной проверки (`arch check` / валидация OpenSpec C4) с таймаутами и fail-closed отчётом.
- [ ] Реализовать в `internal/hook/lifecycle.go` оркестратор 5 событий, связывающий сигналы новых решений, `co-edit`, `pre_tool`, `post_tool` и `stop`-gate с отправкой `check_outcome`.
- [ ] Покрыть протоколы, co-edit, Stop-gate и оркестратор контрактными и юнит-тестами (`protocol_test.go`, `coedit_test.go`, `stopgate_test.go`, `lifecycle_test.go`).

### R2 — Авторитетная запись `check_outcome` от Stop-gate в `internal/desk/`
Утверждённые пути записи:
- `internal/desk/extensions.sql`
- `internal/desk/hook_checks.go`
- `internal/desk/hook_checks_test.go`
- `internal/desk/http.go`
- `internal/desk/state.sql`

- [ ] Добавить в `internal/desk/extensions.sql` и `state.sql` append-only таблицу `run_check_outcome` с триггером `immutable` и вывод последних результатов проверок в снимке состояния.
- [ ] Реализовать в `internal/desk/hook_checks.go` и подключить в `http.go` эндпоинт `POST /api/check-outcome`, проверяющий активный запуск и записывающий авторитетные результаты `Stop`-gate в `run_check_outcome` и `check_attempt`/`check_outcome`.
- [ ] Добавить интеграционные тесты PostgreSQL в `internal/desk/hook_checks_test.go`.

### R3 — Подкоманда `ctx-agent hook` для `agy` и `codex`
Утверждённые пути записи:
- `cmd/ctx-agent/hook.go`
- `cmd/ctx-agent/hook_test.go`
- `cmd/ctx-agent/main.go`

- [ ] Реализовать подкоманду `ctx-agent hook -harness agy|codex -event session_start|before_turn|pre_tool|post_tool|stop` в `cmd/ctx-agent/hook.go` и подключить в `main.go` с соблюдением кодов выхода протоколов.
- [ ] Добавить сквозные тесты CLI в `cmd/ctx-agent/hook_test.go` для обоих протоколов (`agy` и `codex`), `before_turn` с новыми решениями и co-edit, и `stop`-gate с записью failed `check_outcome`.

## Проверка

- [ ] Прогнать `go test -race ./internal/hook/... ./internal/desk/... ./cmd/ctx-agent/...`.
- [ ] Проверить `ctx-agent spec validate hook-lifecycle-stop-gate`.

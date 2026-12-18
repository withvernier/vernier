# Задачи

## Реализация

### R1 — Точные пересечения путей в gitcheck и повторная проверка при старте в desk
Утверждённые пути записи:
- `openspec/changes/schedule-compatible-parts/`
- `internal/gitcheck/scope.go`
- `internal/gitcheck/scope_test.go`
- `internal/desk/work.go`
- `internal/desk/state.sql`
- `internal/desk/run.go`
- `internal/desk/run_test.go`

- [x] Добавить в `internal/gitcheck/scope.go` вычисление конкретных пересекающихся путей между областями.
- [x] Поддержать в `internal/desk/work.go`, `state.sql` и `run.go` учёт заявленных зависимостей частей, вывод конкретного пересекающегося пути и владельца при отказе `start`, а также повторную транзакционную проверку прав без учёта свободных каталогов без активного запуска.

### R2 — Совместимый набор и причины ожидания в `ctx-agent brief`
Утверждённые пути записи:
- `openspec/changes/schedule-compatible-parts/`
- `cmd/ctx-agent/client.go`
- `cmd/ctx-agent/main.go`
- `cmd/ctx-agent/schedule.go`
- `cmd/ctx-agent/schedule_test.go`

- [x] Реализовать в `cmd/ctx-agent/schedule.go` и подключить в `brief` (`client.go`, `main.go`) расчёт совместимого набора частей и структурированных причин ожидания (общий файл и владелец, зависимости, занятый исполнитель только по активному запуску, блокировки L3 и готовность закреплённых файлов OpenSpec до старта R1).
- [x] Гарантировать отсутствие побочных эффектов при вызове `brief` (не запускается работа и не изменяется ревизия).

## Проверка

- [x] Юнит-тесты `internal/gitcheck/scope_test.go`: точные пересечения файлов, каталогов и алиасов регистра/нормализации.
- [x] Интеграционные тесты `internal/desk/run_test.go`: сервер повторно проверяет права при старте (конфликт пути с файлом и владельцем, освобождение пути, зависимости, каталог без активного запуска не занимает исполнителя).
- [x] Тесты CLI `cmd/ctx-agent/schedule_test.go`: у A и B общий файл, C независима — в `brief` доступны A и C, у B указаны файл и владелец; после освобождения пути очередь пересчитывается; ограничение внесения OpenSpec только в R2 видно до старта R1; свободный каталог без запуска не занимает исполнителя; `brief` не запускает работу.
- [x] Прогнать `go test ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate schedule-compatible-parts`.

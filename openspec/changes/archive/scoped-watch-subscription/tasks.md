# Задачи реализации и проверки

## Реализация

- [x] Добавить флаги области подписки (`-project`, `-task`, `-run`) в `watch`, `inbox` и `ack` (`cmd/ctx-agent/inbox.go`, `cmd/ctx-agent/main.go`) с валидацией сочетания аргументов и проверкой соответствия `s.Project`.
- [x] Реализовать раздельные ключи локальной позиции чтения для адресной подписки (`cmd/ctx-agent/inbox.go`, `cmd/ctx-agent/cursor.go`) с сохранением обратной совместимости общего почтового ящика.
- [x] Добавить фильтрацию уведомлений по задаче и минимальный формат сигнала (только идентификаторы, статус, `url`, `cursor`, статус актуальности запуска) в `cmd/ctx-agent/events.go` и `cmd/ctx-agent/inbox.go`.
- [x] Реализовать проверку актуальности запуска (`t.Runs`, соответствие текущему утверждённому плану) так, чтобы завершённый, остановленный или заменённый запуск не получал права продолжать работу.
- [x] Описать схему взаимодействия внешнего harness (`watch` -> проверка запуска -> `context` -> `ack`) в `skills/ctx-next/SKILL.md`, `docs/agent.md` и `README.md`.

## Проверка

- [x] Добавить тесты в `cmd/ctx-agent/inbox_test.go`: остановка и перезапуск исполнителя Excel (ответ доступен до явного `ack`), независимость позиций чтения Excel, CSV и общего почтового ящика, отсутствие утечки текстов и личных писем в уведомление и файл позиции, повторная доставка с тем же курсором без двойного запуска, отказ продолжения для завершённого и заменённого запуска, несовпадение проекта.
- [x] Выполнить `go test -race ./cmd/ctx-agent` и `./bin/ctx-agent spec validate scoped-watch-subscription`.

## Разрешённые пути записи

- `openspec/changes/scoped-watch-subscription/`
- `cmd/ctx-agent/inbox.go`
- `cmd/ctx-agent/events.go`
- `cmd/ctx-agent/cursor.go`
- `cmd/ctx-agent/inbox_test.go`
- `cmd/ctx-agent/main.go`
- `skills/ctx-next/SKILL.md`
- `docs/agent.md`
- `README.md`

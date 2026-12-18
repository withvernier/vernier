# Задачи реализации и проверки

## Реализация

- [x] Добавить взаимоисключающий флаг `--reply-to ID` в `cmd/ctx-agent/wait.go` и обновить строку `usage` в `cmd/ctx-agent/main.go`.
- [x] Реализовать поиск прямых доступных ответов в текущем снимке с последующим ожиданием новых ответов, фильтрацией служебных событий (`CTX Next`, `critical`, `options`), собственных реплик (`Агент`) и личных писем.
- [x] Сохранить без изменений поведение `wait -letter` (предложения, вопросы L1 с вариантами, запросы L3) и `wait -request`.
- [x] Обновить документацию и инструкции для агента в `docs/agent.md` и `skills/ctx-next/SKILL.md`.

## Проверка

- [x] Добавить тесты в `cmd/ctx-agent/wait_test.go`: два вопроса про CSV и Excel в одном треде (ответ про CSV не завершает ожидание Excel), обнаружение ответа после перезапуска до запуска команды, пропуск служебных событий, собственных реплик и личных ответов, сохранение `wait -letter`, неизменность позиции `inbox` и отсутствие автоподтверждений.
- [x] Выполнить `go test -race ./cmd/ctx-agent` и `./bin/ctx-agent spec validate wait-reply-to-letter`.

## Разрешённые пути записи

- `openspec/changes/wait-reply-to-letter/`
- `cmd/ctx-agent/wait.go`
- `cmd/ctx-agent/wait_test.go`
- `cmd/ctx-agent/main.go`
- `skills/ctx-next/SKILL.md`
- `docs/agent.md`

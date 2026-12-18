# Задачи реализации и проверки

## Реализация

- [x] Реализовать безопасный сбор отпечатков файлов в разрешённых путях рабочего дерева в `internal/gitcheck/fingerprints.go` с соблюдением границ `exactScope`, защитой от символических ссылок, `.git` и выхода за корень.
- [x] Интегрировать сбор отпечатков файлов активного запуска в `cmd/ctx-agent/context.go` и `cmd/ctx-agent/context_git.go` с выводом списка изменившихся путей и рекомендации перечитать файлы перед записью (без атрибуции автора по хешу).
- [x] Обновить формат stateless-курсора и сравнение в `cmd/ctx-agent/context_changes.go`: включить `rev` Почты и компактные отпечатки путей без содержимого файлов; возвращать `mode: "full"` с причиной при откате ревизии, чужом или повреждённом курсоре; не затрагивать каталог `inbox`.
- [x] Обновить описание `context --since`, повторных правок и отката ревизии в `skills/ctx-next/SKILL.md` и `README.md`.

## Проверка

- [x] Добавить модульные тесты в `internal/gitcheck/fingerprints_test.go` (файлы, каталоги, повторные правки, удаления, границы путей, символические ссылки и вложенный `.git`).
- [x] Добавить тесты в `cmd/ctx-agent/context_test.go`: две последовательные правки одного файла без коммита (обе появляются в сводках с изменившимся путём и рекомендацией перечитать файл, третье чтение без изменений пустое), отсутствие содержимого файлов в курсоре, возврат ревизии со 166 на 160 (`mode: "full"` с причиной), неизменность позиции `inbox`.
- [x] Выполнить `go test -race ./internal/gitcheck ./cmd/ctx-agent` и `./bin/ctx-agent spec validate context-file-fingerprints`.

## Разрешённые пути записи

- `openspec/changes/context-file-fingerprints/`
- `internal/gitcheck/fingerprints.go`
- `internal/gitcheck/fingerprints_test.go`
- `cmd/ctx-agent/context.go`
- `cmd/ctx-agent/context_changes.go`
- `cmd/ctx-agent/context_git.go`
- `cmd/ctx-agent/context_test.go`
- `skills/ctx-next/SKILL.md`
- `README.md`

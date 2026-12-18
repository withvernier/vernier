# План реализации и проверки

## Реализация

- [x] **R1 (`internal/viking/`, `internal/gitcheck/`)**: Добавить в `internal/viking/` диагностический результат поиска (`scope`, `backend`, `mode`: `semantic` / `text_fallback` / `undisclosed`, причина ограничения, разделение `ErrBadQuery` и `ErrUnavailable`, разбор ответа CTX Hub без сокрытия резервного или нераскрытого способа); добавить в `internal/gitcheck/` read-only разрешение точных ссылок на ADR и файлы по целевому коммиту Git.
- [x] **R2 (`internal/desk/http.go`, `internal/desk/search.go`, `internal/desk/search_test.go`, `internal/desk/run_test.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/next.go`, `cmd/ctx-agent/next_test.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/context_test.go`, `openspec/changes/search-diagnostics-and-git-refs/`)**: Разделить в Desk и `ctx-agent` (`search`, `context --search`) отсутствие совпадений, ошибку запроса, отсутствие настройки и недоступность индекса; возвращать область, способ поиска, причину ограничения и точные ссылки на ADR и файлы, разрешённые по Git.

## Проверка

- [x] Сравнить в тестах все сценарии: успешный векторный поиск, пустой ответ (`no_matches`), резервный текстовый поиск (`text_fallback`), ответ CTX Hub без раскрытия способа (`undisclosed`), некорректный запрос (`bad_query`), отсутствие настройки (`unconfigured`) и отключённый/недоступный индекс (`index_unavailable`).
- [x] Проверить разрешение ссылок по Git: совпадения, указывающие на существующие ADR и файлы репозитория, получают проверенные путь, номер ADR, ветку и SHA; отсутствующие файлы не выдаются за подтверждённые.
- [x] Проверить инварианты: в поисковый запрос не попадают тексты переписки, утверждённая версия плана и закреплённые источники сохраняются неизменными при любом исходе поиска, `context` без `--search` не обращается к индексу.
- [x] Запустить `go test ./internal/viking/... ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate search-diagnostics-and-git-refs`.

## Утверждённые пути записи

- **R1**: `internal/viking/`, `internal/gitcheck/`
- **R2**: `internal/desk/http.go`, `internal/desk/search.go`, `internal/desk/search_test.go`, `internal/desk/run_test.go`, `cmd/ctx-agent/client.go`, `cmd/ctx-agent/next.go`, `cmd/ctx-agent/next_test.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/context_test.go`, `openspec/changes/search-diagnostics-and-git-refs/`

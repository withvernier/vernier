# Задачи реализации

## R1: Рефакторинг CLI `ctx-agent` на декларативный парсер Kong

- [ ] Подключить `github.com/alecthomas/kong v1.17.0` в `go.mod` и `go.sum`.
- [ ] Создать декларативную структуру команд Kong в `cmd/ctx-agent/cli.go` с нормализатором однодефисных Go-флагов (`-port`, `-rev`, `-row`, `-path` и т.д.), поддержкой префикса `ctx agent`, справки `-h`/`--help` и без вызова `os.Exit` внутри `run()`.
- [ ] Разбить монолитный `cmd/ctx-agent/main.go` на `cmd/ctx-agent/cmd_read.go` и `cmd/ctx-agent/cmd_write.go`, сохранив упорядоченную группировку `-row`/`-path`/`-source`/`-depends`/`-input`/`-check` в `plan`, JSON-вывод и коды возврата `hookExitError`.
- [ ] Добавить тесты совместимости в `cmd/ctx-agent/cli_test.go` и прогнать `go test -race ./cmd/ctx-agent/...`.

## R2: Бесконтактный 3-way merge (`git merge-tree`), свёртка разошедшихся веток, `request_sync` и `ctx-agent merge-sync`

- [ ] Расширить `Integration` и `Repository.Integrations` в `internal/gitcheck/integration.go`: предпроверка разошедшихся веток через read-only `git merge-tree --write-tree`, выставление `mergeMode` (`fast_forward` / `three_way`), сворачивание промежуточных принятых коммитов в одну карточку и точный список `conflicts`.
- [ ] Реализовать бесконтактное 3-way слияние в `internal/gitcheck/merge_threeway.go` (`git merge-tree --write-tree` + `git commit-tree` с двумя родителями + `git update-ref --stdin --no-deref` под `<git-common-dir>/ctx-merge.lock`) и подключить его в `internal/desk/merge.go` и `internal/desk/integrations.go` с проверкой L0-доказательства `git_proof`.
- [ ] Добавить действие `request_sync` (одиночное и пакетное) в `internal/desk/sync.go` и `internal/desk/work.go` с генерацией письма задачи со списком конфликтующих файлов и рекомендацией `ctx-agent merge-sync`.
- [ ] Реализовать CLI-команду `ctx-agent merge-sync [--continue|--abort] [--target BRANCH] [--dir PATH]` в `cmd/ctx-agent/merge_sync.go` с проверкой маркеров конфликта перед коммитом и зарегистрировать её в `cmd/ctx-agent/cli.go`.
- [ ] Добавить тесты в `internal/gitcheck/integration_test.go`, `internal/gitcheck/merge_threeway_test.go`, `internal/desk/merge_test.go`, `internal/desk/sync_test.go`, `cmd/ctx-agent/merge_sync_test.go` и прогнать `go test -race ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...`.

## R3: Mail UI для 3-way merge, списка конфликтов и кнопок «Отправить агенту» / «Отправить все»

- [ ] Добавить поля `mergeMode` и `conflicts` в `web/src/model.ts` и вспомогательные функции для заблокированных карточек в `web/src/merge.ts`.
- [ ] Обновить `web/src/merge-mail.tsx`: отображение 3-way режима в диалоге подтверждения, структурированный список конфликтующих файлов и кнопку «Отправить агенту».
- [ ] Подключить одиночный и пакетный (`«Отправить все»`) вызовы `request_sync` в `web/src/inbox.tsx` и оформить стили в `web/src/style.css`.
- [ ] Добавить тесты в `web/test/merge-mail.test.tsx` и `web/test/merge.test.ts`, прогнать `bun test` и пересобрать UI (`bun run build` -> `internal/desk/ui/app.js`, `internal/desk/ui/style.css`).
- [ ] Прогнать `ctx-agent spec validate kong-cli-and-contactless-three-way-merge` и `go test -race ./...`.

## Утверждённые пути записи

- **R1**: `openspec/changes/kong-cli-and-contactless-three-way-merge/`, `go.mod`, `go.sum`, `cmd/ctx-agent/main.go`, `cmd/ctx-agent/cli.go`, `cmd/ctx-agent/cmd_read.go`, `cmd/ctx-agent/cmd_write.go`, `cmd/ctx-agent/main_test.go`, `cmd/ctx-agent/cli_test.go`
- **R2**: `internal/gitcheck/integration.go`, `internal/gitcheck/integration_test.go`, `internal/gitcheck/fastforward.go`, `internal/gitcheck/fastforward_test.go`, `internal/gitcheck/merge_threeway.go`, `internal/gitcheck/merge_threeway_test.go`, `internal/desk/integrations.go`, `internal/desk/merge.go`, `internal/desk/merge_test.go`, `internal/desk/work.go`, `internal/desk/sync.go`, `internal/desk/sync_test.go`, `cmd/ctx-agent/cli.go`, `cmd/ctx-agent/merge_sync.go`, `cmd/ctx-agent/merge_sync_test.go`
- **R3**: `web/src/model.ts`, `web/src/merge.ts`, `web/src/merge-mail.tsx`, `web/src/inbox.tsx`, `web/src/style.css`, `web/test/merge-mail.test.tsx`, `web/test/merge.test.ts`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`

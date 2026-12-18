# План реализации и проверки

## Реализация

- [x] **R1 (`internal/gitcheck/`)**: Добавить read-only проверку расхождения целевой и рабочей ветки в `internal/gitcheck/` (вычисление статуса `synced` / `non_fast_forward` / `conflict` / `unverified`, проверенных SHA, общего предка и списка конфликтующих путей без изменения Git).
- [x] **R2 (`cmd/ctx-agent/context_git.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/context_test.go`, `openspec/changes/warn-branch-divergence/`)**: Подключить проверку активных запусков в `contextGit`, вывести в `ctx-agent context` ветки, проверенные SHA, тип расхождения и предупреждение о необходимости синхронизации до приёмки.

## Проверка

- [x] Проверить в `internal/gitcheck/`: две ветки от одного коммита, вливание первой в целевую ветку; при правках разных файлов возвращается `non_fast_forward` без конфликта, при правке одних строк — `conflict` со списком путей; после синхронизации второй ветки статус становится `synced`.
- [x] Проверить неизменность репозитория: до и после read-only проверки `HEAD`, ссылки веток, индекс, незакоммиченные файлы и объекты Git не меняются, rebase и merge не выполняются.
- [x] Проверить в `cmd/ctx-agent/context_test.go`: `ctx-agent context` и `context --since` показывают предупреждение до приёмки второй ветки, убирают предупреждение после синхронизации, отображают проверенные SHA и ветки, а ранее принятый SHA не переносится на новый коммит автоматически.
- [x] Запустить `go test ./internal/gitcheck/... ./cmd/ctx-agent/...` и `ctx-agent spec validate warn-branch-divergence`.

## Утверждённые пути записи

- **R1**: `internal/gitcheck/`
- **R2**: `cmd/ctx-agent/context_git.go`, `cmd/ctx-agent/context.go`, `cmd/ctx-agent/context_test.go`, `openspec/changes/warn-branch-divergence/`

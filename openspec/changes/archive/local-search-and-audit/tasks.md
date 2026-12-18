# Задачи

- [x] Реализовать сканер скрытого Unicode, prompt-injection и секретов в `internal/security/audit.go` и unit-тесты `internal/security/audit_test.go`.
- [x] Добавить CLI-команду `ctx-agent audit` (`internal/agentcli/audit.go`, `internal/agentcli/cli.go`) и тесты `cmd/ctx-agent/audit_test.go`.
- [x] Расширить автономный локальный поиск (`internal/desk/search.go`, поле `issues`, индексация `openspec/changes`, `docs`, `README.md`) и аудит `.eml` при импорте (`internal/desk/import.go`), покрыть тестами `internal/desk/search_test.go` и `internal/desk/import_test.go`.
- [x] Прогнать `go test ./internal/security/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate`.

# Задачи

- [x] Реализовать `WorktreeTreeSHA` и `CommitTreeSHA` в `internal/gitcheck/tree.go` и unit-тесты `internal/gitcheck/tree_test.go`.
- [x] Добавить `TreeSHA` в `openspec.ScenarioEvidence` (`internal/openspec/evidence.go`, `evidence_test.go`) и CLI-обработку (`internal/agentcli/evidence.go`, `hook.go`, `cmd_write.go`).
- [x] Добавить колонку `tree_sha` в `run_check_outcome` (`internal/desk/migrations.go`), запись `tree_sha` в `internal/desk/hook_checks.go` и строгую сверку с `CommitTreeSHA` при `submit` в `internal/desk/work.go` и `internal/desk/evidence.go`.
- [x] Добавить тесты `internal/desk/hook_checks_test.go`, `internal/desk/evidence_test.go` и `cmd/ctx-agent/evidence_test.go` на совпадение и расхождение `tree_sha`.
- [x] Прогнать `go test ./internal/gitcheck/... ./internal/openspec/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate`.

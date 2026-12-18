# Задачи

- [x] Реализовать классификатор риска `AssessRisk` в `internal/desk/risk.go` и unit-тесты `internal/desk/risk_test.go`.
- [x] Добавить поддержку `ContractSHA` и `ShouldCutoffRecheck` (Early Cutoff) в `internal/desk/recheck.go` и тесты в `internal/desk/recheck_test.go`.
- [x] Реализовать `TrajectoryTracker` (`edit-thrashing`, `denied-loop`) в `internal/hook/diagnostics.go` (`diagnostics_test.go`) и подключить в `internal/hook/lifecycle.go` (`lifecycle_test.go`).
- [x] Прогнать `go test -race ./internal/desk/... ./internal/hook/...` и `ctx-agent spec validate`.

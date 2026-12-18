# Задачи реализации VRN-267

1. Добавить `internal/agentcli/help.go` с целевыми справками и проверкой `-h`/`--help` (exit 0) для всех passthrough-команд `vrn agent`, а также для passthrough-команд `vrn` (`desk`, `backup`, `worktree`, `init`, `doctor`).
2. Добавить `"close": true` в `operatorOnlyCommands` (`internal/agentcli/main.go`).
3. Реализовать `VRN_PORT` по умолчанию для `--port` в `cmd/vrn/main.go` и `internal/agentcli/cli.go`, флаг `--pretty` в `internal/agentcli/cli.go` и подсказки Левенштейна (`<= 2`) при опечатках в `vrn` и `vrn agent`.
4. Исправить и расширить `RunOperatorStatus` в `internal/agentcli/operator.go` (`source → target` + `mergeMode`, задачи, активные запуски, очередь расписания, решения, слияния, сохранение `--json`).
5. Расширить `mailSectionURL` в `cmd/vrn/desk.go` (`mail`, `day`/`activity`, `VRN-N`/`task-N`, `review-N`, `msg-N`).
6. Добавить `cmd/vrn/version.go` (`vrn version [--json]`, `--version`/`-V`), `cmd/vrn/completion.go` (`vrn completion bash|zsh|fish`) и прокинуть `LDFLAGS` версии/коммита/времени сборки в `Makefile`.
7. Покрыть все сценарии юнит- и интеграционными тестами в `cmd/vrn/main_test.go`, `internal/agentcli/operator_test.go` и `internal/agentcli/cli_ergonomics_test.go`, прогнать `go vet`, `go test -race`, `spec validate`, `arch check`, `audit`, `test-guard` и `evaluate`.

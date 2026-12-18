# Задачи реализации VRN-302 (R1)

- [x] Добавить типы и функцию `EvaluateRegression`, `ComputeRegressionEvidenceSHA256`, `FormatScenarioReport` в `internal/eval/regression.go`, разбор `go test -json` в `internal/eval/regression_parse.go`, а перенос тестов и проверку read-only инварианта в `internal/eval/regression_overlay.go`.
- [x] Покрыть `internal/eval/regression_test.go` и `internal/eval/regression_cases_test.go` подтверждением на фикстуре (новый и существующий тест/подтест), всеми негативными исходами (отсутствие, пропуск, ошибка сборки, таймаут, два успешных прогона, падение на результате, мутация дерева), отменой и сохранением исходного репозитория и ссылок.
- [x] Подключить флаги `-base`, `-pkg`, `-test`, `-scenario` в `internal/agentcli/eval.go` с сохранением совместимости `-cmd` и обновить справку `internal/agentcli/help.go`.
- [x] Добавить CLI-тесты регрессионного режима и совместимости `scenario_evidence` с `submit -evidence` в `internal/agentcli/eval_test.go`.
- [x] Описать применение регрессионного режима CLI в `docs/agent.md` и оформить изменение OpenSpec `openspec/changes/regression-evidence/`.
- [x] Выполнить проверки `go test -race`, `spec validate`, `evaluate`, `test-guard`, `arch check -reflexion -strict`, `arch check -erosion`, `audit`.

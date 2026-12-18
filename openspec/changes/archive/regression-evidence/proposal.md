---
task: VRN-302
adrs: [ADR-0008]
---
# Двухверсионная регрессионная проверка именованного Go-теста в evaluate

## Why

Зелёный набор тестов на исправленном коммите не доказывает, что конкретный регрессионный тест действительно воспроизводил исходный дефект до исправления. Тест может отсутствовать, пропускаться через `t.Skip`, падать на сборке или проходить на обеих версиях, маскируя непроверенное исправление.

## What Changes

- Добавить в пакет `internal/eval` добровольный режим `EvaluateRegression` для изолированного прогона одного именованного Go-теста (`-pkg`, `-test`) на двух деревьях Git (`-base` и `-ref`/`HEAD`), включая перенос новых/обновлённых `*_test.go` и `testdata/` из `head` на временный detached worktree `base`.
- Ввести структурированный отчёт `RegressionReport` с точными версиями `base` и `head` (`commit_sha`, `tree_sha`), идентификатором проверки `test_id`, отпечатком теста `test_sha256`, исходами обоих прогонов (`assertion_failed`, `passed`, `test_not_found`, `test_skipped`, `build_failed`, `timeout`, `panic`, `setup_failed`), различимым вердиктом `verdict`/`failure_reason`, `evidence_sha256` и строкой `scenario_report`.
- Подключить добровольный режим в `vrn agent evaluate` (`-base`, `-pkg`, `-test`, `-scenario`) с формированием блока `scenario_evidence` для штатного `vrn agent submit -evidence` при полном сохранении обратной совместимости обычного `-cmd` режима.
- Обновить справку CLI (`internal/agentcli/help.go`) и документацию (`docs/agent.md`).

## Impact

- Компонент C4 `eval` (`internal/eval/`): добавление регрессионного evaluator без новых внутренних зависимостей (связь остаётся `eval -> repository`).
- Компонент C4 `agent` (`internal/agentcli/eval.go`, `internal/agentcli/eval_test.go`, `internal/agentcli/help.go`, `docs/agent.md`): расширение команды `vrn agent evaluate` и совместимая привязка к `openspec.ScenarioEvidence`.
- Обратная совместимость: обычный `vrn agent evaluate -cmd ...` и схема `submit -evidence` не меняются.

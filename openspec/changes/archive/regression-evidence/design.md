# Архитектурный дизайн: двухверсионная регрессионная проверка в evaluate

## Границы компонентов C4

- `eval` (`internal/eval`): остаётся изолированной библиотекой без импортов других пакетов `internal/*`; взаимодействует только с локальным Git (`repository`) и `go test`.
- `agent` (`internal/agentcli`): разбирает добровольные флаги `-base`, `-pkg`, `-test`, `-scenario` команды `vrn agent evaluate`, вызывает `eval.EvaluateRegression` и при заданном `-scenario` формирует `openspec.ScenarioEvidence` для передачи в `vrn agent submit -evidence`.

## Изоляция и перенос теста на базу

1. Обе ссылки (`base`, `head`) проверяются и резолвятся в `commit_sha` и `tree_sha` без изменения исходного репозитория.
2. Создаются два временных detached worktree (`ctx-eval-head-*`, `ctx-eval-base-*`) с обязательной очисткой в `defer` (с независимым таймаутом `context.Background()`), гарантирующей отсутствие остаточных worktree и неизменность рабочей копии и ссылок при отмене `ctx` и ошибках.
3. Из пакета `pkg` в `head` собираются регулярные файлы `*_test.go` и `testdata/` (символические ссылки отклоняются), вычисляется детерминированный отпечаток `test_sha256` по `(package, test, sorted [{path, sha256}])`.
4. Тестовые файлы пакета синхронизируются на `base` worktree (`test_overlay_applied`), не затрагивая продакшен-код `base`. Read-only инвариант на `head` проверяет пустой `git status` и `HEAD^{tree}`, а на `base` — неизменность `HEAD^{tree}`, отсутствие любых сторонних изменений и побайтовое совпадение SHA-256 перенесённых файлов.

## Классификация исходов и доказательность

На каждом дереве выполняется `go test -json -count=1 -v -run <anchored> <pkg>` в отдельной группе процессов (`Setpgid: true`) для немедленного завершения дочерних процессов при таймауте или отмене.

Доказательство исправления (`passed: true`, `verdict: "confirmed"`) выдаётся **только** если:
- на обоих деревьях не нарушен read-only инвариант (`dirty_after_eval == false`);
- `head_run.outcome == "passed"` (целевой тест реально выполнен и пройден);
- `base_run.outcome == "assertion_failed"` (целевой тест реально выполнен и завершился ошибкой утверждения).

Любой иной исход (`test_not_found`, `test_skipped`, `build_failed`, `timeout`, `both_passed`, `head_failed`, `panic`, `setup_failed`, `dirty_after_eval`) возвращает `passed: false`, различимый `verdict` и `failure_reason`.

## Привязка к сценарию и совместимость

- Отчёт включает детерминированный `evidence_sha256` и краткую строку `scenario_report` (до 3900 символов) со всеми идентификаторами версий и отпечатком теста.
- При флаге `-scenario` CLI добавляет объект `scenario_evidence` формата `openspec.ScenarioEvidence`, совместимый с `vrn agent submit -evidence` без изменения схемы сдачи.
- При отсутствии флагов регрессионного режима выполняется прежний `eval.Evaluate` без изменений контракта.

## ADDED Requirements

### Requirement: Двухверсионная регрессионная проверка именованного Go-теста

Команда `vrn agent evaluate` и пакет `internal/eval` SHALL поддерживать добровольный регрессионный режим сравнения одного именованного Go-теста на двух деревьях Git (`base` и `head`) во временных изолированных detached worktree с переносом тестовых файлов пакета из `head` на `base`, фиксацией обеих версий (`commit_sha`, `tree_sha`), идентификатора и отпечатка теста (`test_sha256`), исходов обоих прогонов, различимой причины сбоя и отчёта для привязки к `ScenarioEvidence`, сохраняя полную обратную совместимость обычного режима `-cmd`.

#### Scenario: На фикстуре новая проверка воспроизводит ожидаемую ошибку утверждения на базе и проходит на исправлении. Отчёт содержит обе версии и идентификатор проверки.

- **WHEN** для локального Go-репозитория запускается регрессионный `evaluate` с новым тестом, добавленным в исправляющем коммите `head`, против дефектной базы `base`
- **THEN** evaluator изолированно выполняет одинаковый тест на обоих деревьях, фиксирует `assertion_failed` на `base` и `passed` на `head`, возвращает `passed: true`, `verdict: "confirmed"`, обе версии (`commit_sha`, `tree_sha`), `test_id`, детерминированные `test_sha256` и `evidence_sha256` и совместимый с `submit -evidence` отчёт сценария
- Test: `internal/eval/regression_test.go#TestEvaluateRegressionNewTestConfirmsFix`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateRegressionConfirmedAndScenarioEvidence`

#### Scenario: Отсутствие теста, пропуск, ошибка сборки, таймаут, два успешных прогона и падение на результате не дают доказательства исправления.

- **WHEN** в регрессионном режиме целевой тест отсутствует, вызывает `t.Skip`, завершается ошибкой сборки, превышает таймаут, проходит на обеих версиях, падает на `head` или модифицирует дерево
- **THEN** evaluator возвращает `passed: false`, различимый `verdict` и `failure_reason`, не подтверждая исправление
- Test: `internal/eval/regression_cases_test.go#TestEvaluateRegressionRejectsNonProofOutcomes`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateRegressionFailuresAndValidation`

#### Scenario: После отмены и ошибки исходная рабочая копия и ссылки неизменны. Обычный evaluate сохраняет совместимость.

- **WHEN** регрессионная проверка отменяется по контексту или завершается ошибкой валидации/ссылки при грязной исходной рабочей копии, а также при вызове обычного `vrn agent evaluate -cmd`
- **THEN** временные worktree полностью удаляются, исходная рабочая копия, индекс и все ссылки Git остаются неизменными, а обычный `evaluate -cmd` сохраняет прежний контракт
- Test: `internal/eval/regression_test.go#TestEvaluateRegressionCancelAndErrorPreserveRepoAndRefs`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateReadOnlySuccess`

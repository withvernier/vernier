## ADDED Requirements

### Requirement: Проверка регрессии по именованному тесту

Evaluator SHALL сравнивать один тест из HEAD на BASE и HEAD в изолированных деревьях с поддержкой Go, Bun и JUnit XML.

#### Scenario: Проверка регрессии по именованному тесту

- **WHEN** один и тот же тест падает из-за нарушения утверждения на BASE и проходит на HEAD
- **THEN** статус confirmed доступен только при чистых деревьях и точном совпадении теста. Два успеха дают both_passed, пропуск или ошибка подготовки не подтверждают исправление
- Test: `internal/eval/regression_runner_test.go#TestRegressionBun`

## ADDED Requirements

### Requirement: Сохранение проверок решений PreToolUse

Тесты политики PreToolUse SHALL сохранять исходные имена и порядок подтестов, команды, фазы, рабочие каталоги, разрешённые пути и проверять как Allowed, так и Rule для каждого примера.

#### Scenario: Порядок и решения для spec и review

- **WHEN** запускаются 48 команд в каждой из фаз spec и review
- **THEN** все 96 подтестов сохраняют порядок и проверяют разрешение чтения, запрет записи и запрет чтения секретов по исходным правилам
- Test: `internal/hook/policy_test.go#TestEvaluatePreToolPolicySpecAndReview`

#### Scenario: Границы записи в implement

- **WHEN** запускаются 23 примера implement с исходными каталогами и разрешёнными путями
- **THEN** сохраняются исходные решения, включая отказы для защищённых путей и выхода за разрешённую область
- Test: `internal/hook/policy_test.go#TestEvaluatePreToolPolicyImplementContractPathsAndScope`

## ADDED Requirements

### Requirement: Пятисобытийный жизненный цикл хуков agy и codex

Клиент `ctx-agent hook` и пакет `internal/hook/` SHALL поддерживать 5 событий жизненного цикла (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) строго для harness `agy` и `codex`, формируя протокольный ответ `agy` (`injectSteps`, `decision: "allow"|"deny"|"continue"`) и `codex` (`additionalContext`, код возврата `0` или `2`), а в `before_turn` подставлять краткий сигнал о новых решениях без раскрытия личных писем.

#### Scenario: Контрактный ответ agy с injectSteps и decision continue

- **WHEN** `ctx-agent hook -harness agy` вызывается на `before_turn` при наличии нового решения разработчика и на `stop` при падении обязательной проверки
- **THEN** на `before_turn` возвращается JSON с полем `injectSteps` и кратким сигналом о решении (без содержимого личных писем), а на `stop` возвращается JSON с `decision: "continue"` и списком упавших проверок

#### Scenario: Контрактный ответ codex с additionalContext и кодом возврата 2

- **WHEN** `ctx-agent hook -harness codex` вызывается на `before_turn` при наличии нового решения и на `stop` при падении обязательной проверки
- **THEN** на `before_turn` возвращается JSON с `additionalContext` и кодом возврата `0`, а на `stop` возвращается код возврата `2` с описанием упавших проверок, блокируя завершение хода

#### Scenario: Отклонение неподдерживаемого harness

- **WHEN** команде `ctx-agent hook` передаётся значение `-harness`, отличное от `agy` и `codex`
- **THEN** клиент завершается с ошибкой до запуска проверок и без изменения состояния

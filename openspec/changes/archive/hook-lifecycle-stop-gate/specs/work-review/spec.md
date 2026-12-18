## ADDED Requirements

### Requirement: Авторитетный Stop-gate с записью check_outcome в Desk

Обработчик события `stop` SHALL самостоятельно запускать проектные проверки из `.ctx/checks.json` и архитектурную проверку (`arch check` / проверку C4 OpenSpec), отправлять авторитетные результаты в `ctx-desk` (`POST /api/check-outcome`) с неизменяемым сохранением `check_outcome` и блокировать завершение хода при падении любой обязательной проверки или некорректной конфигурации проверок.

#### Scenario: Падение локальной проверки фиксирует failed check_outcome и блокирует остановку

- **WHEN** при вызове `ctx-agent hook -event stop` одна из обязательных проверок в `.ctx/checks.json` или `arch check` завершается с ненулевым кодом возврата
- **THEN** Stop-gate записывает failed `check_outcome` в `ctx-desk` для активного запуска и блокирует завершение хода (`decision: "continue"` в `agy`, код возврата `2` в `codex`)

#### Scenario: Успешное прохождение всех проверок фиксирует passed check_outcome и разрешает остановку

- **WHEN** все обязательные проверки из `.ctx/checks.json` и `arch check` завершаются с кодом `0`
- **THEN** Stop-gate записывает passed `check_outcome` в `ctx-desk` и разрешает завершение хода (`decision: "allow"` в `agy`, код возврата `0` в `codex`)

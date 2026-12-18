# agent-inbox Delta Specification

## ADDED Requirements

### Requirement: Встроенная справка и подсказки опечаток CLI

Команды `vrn` и `vrn agent` SHALL возвращать адресную справку с кодом выхода 0 при передаче `-h` или `--help`, включая все passthrough-подкоманды. При вводе неизвестной команды с расстоянием Левенштейна не более 2 клиент SHALL предлагать ближайшую публичную команду. Команда `vrn agent close` (и `vrn-agent close`) SHALL отвергаться с явным сообщением о доступности только оператору.

#### Scenario: Справка для passthrough-команд vrn agent и ctx

- **WHEN** пользователь или агент запускает любую passthrough-команду с `-h` или `--help` (например `vrn agent wait --help`, `vrn agent plan -h`, `vrn desk --help`, `vrn backup -h`)
- **THEN** CLI выводит целевую справку этой команды и завершается без ошибки
- Test: `internal/agentcli/cli_ergonomics_test.go#TestAgentPassthroughHelpExitsZero`

#### Scenario: Подсказка при опечатке и отказ для vrn agent close

- **WHEN** передана опечатка в команде (например `vrn agent breif` или `ctx statu`) либо операторская команда `vrn agent close`
- **THEN** при опечатке ошибка содержит подсказку ближайшей команды, а для `vrn agent close` возвращается явный отказ с указанием `vrn close`
- Test: `internal/agentcli/cli_ergonomics_test.go#TestAgentTypoSuggestionAndCloseBoundary`

### Requirement: Обзор состояния, навигация, диагностика версии, автодополнение, VRN_PORT и --pretty

Клиент `vrn` SHALL поддерживать:
- `vrn status` с отображением открытых задач, активных запусков, расписания, решений и слияний в формате `source → target` с режимом слияния (при сохранении `--json`);
- `vrn open` для разделов `inbox`, `tasks`, `proposals`, `knowledge`, `threads`, `mail`, `day`, `activity` и сущностей `VRN-N`, `review-N`, `msg-N`;
- `vrn version [--json]` и `--version`, `vrn completion bash|zsh|fish`;
- `VRN_PORT` как значение порта по умолчанию для `vrn` и `vrn agent` (с приоритетом явного `--port`);
- флаг `--pretty` в `vrn agent` для форматированного JSON при сохранении компактного JSON по умолчанию.

#### Scenario: Обогащённый вывод vrn status без nil-полей

- **WHEN** в состоянии присутствуют открытые задачи, активные запуски, решения и слияния с полями `source`, `target`, `mergeMode`
- **THEN** `vrn status` печатает реальные ветки `source → target`, режим слияния, активные запуски и задачи без `<nil>`, а `vrn status --json` возвращает исходный JSON-объект сводки
- Test: `internal/agentcli/operator_test.go#TestRunOperatorStatusHumanAndJSON`

#### Scenario: Расширенный vrn open, version, completion, VRN_PORT и --pretty

- **WHEN** выполняются `vrn open VRN-267 --print`, `vrn open review-42 --print`, `vrn open msg-15 --print`, `vrn open activity --print`, `vrn version --json`, `vrn completion zsh`, вызов с `VRN_PORT` и `vrn agent --pretty brief`
- **THEN** формируются корректные URL Почты (`#task-267`, `#review-42`, `#msg-15`, `#tasks/activity`), структурированная версия сборки, рабочий скрипт автодополнения, используется `VRN_PORT` при отсутствии `--port`, а `--pretty` выдаёт многострочный JSON с отступами
- Test: `cmd/vrn/main_test.go#TestCtxErgonomicsOpenVersionCompletionAndEnvPort`

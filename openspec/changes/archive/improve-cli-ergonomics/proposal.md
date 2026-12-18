---
task: VRN-267
adrs: [ADR-0006]
---
# Улучшить эргономику CLI ctx и vrn agent

Операторский CLI `vrn` и агентский CLI `vrn agent` (`vrn-agent`) SHALL обеспечивать предсказуемую встроенную справку, корректный обзор состояния, удобную навигацию по сущностям Почты, диагностику сборки, автодополнение оболочек и единые границы доступа.

## Контекст и проблема

1. Passthrough-команды в `vrn agent` (`wait`, `plan`, `inbox`, `watch`, `ack`, `doctor`, `worktree`, `spec`, `adr`, `arch`, `context`, `check`, `check-write`, `test-guard`, `evaluate`, `audit`, `consult`, `handoff`) и в `vrn` (`desk`, `backup`, `worktree`, `init`, `doctor`) передают `-h`/`--help` во внутренние парсеры флагов, которые возвращают ошибку вместо справки с кодом выхода 0.
2. `vrn status` обращается к несуществующим полям (`res["proposals"]`, `m["branch"]`), печатая `<nil>` в блоке слияний и скрывая открытые задачи, активные запуски и очередь расписания.
3. `vrn open` ограничивается 5 разделами (`inbox`, `tasks`, `proposals`, `knowledge`, `threads`) и не поддерживает `mail`, `day`/`activity`, а также прямые ссылки на задачи `VRN-N`, ревью `review-N` и письма `msg-N`.
4. Отсутствуют `vrn version` (`--version`), `vrn completion bash|zsh|fish`, переменная окружения `VRN_PORT` по умолчанию для `--port`, флаг `--pretty` для читаемого JSON в `vrn agent` и подсказки при опечатках в имени команды.
5. `operatorOnlyCommands` в `internal/agentcli/main.go` не содержит `"close": true`, из-за чего `vrn agent close` не выдаёт явный отказ границы доступа со ссылкой на `vrn close`.

## Границы

- Изменения ограничены компонентом C4 `agent` (`cmd/ctx`, `internal/agentcli`) и `Makefile`.
- Новых зависимостей Go и изменений в `internal/desk`, `web/` или схеме БД не требуется.
- Сохраняется обратная совместимость компактного JSON по умолчанию в `vrn agent` и строгий запрет операторских команд внутри `vrn agent` / `vrn-agent`.

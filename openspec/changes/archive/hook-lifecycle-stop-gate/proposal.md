---
task: CTX-143
adrs:
  - ADR-0001
  - ADR-0003
  - ADR-0004
---
# Расширить жизненный цикл хуков agy и codex до 5 событий с Stop-gate и co-edit

## Why

На текущей ветке `main` (`6a89fd6`) команда `ctx-agent` не имеет подкоманды `hook` и пакета `internal/hook/` для перехвата жизненного цикла внешних harness (`agy` и `codex`). Даже при наличии базового перехвата только `pre_tool` остаются три критических пробела: запись `check_outcome` зависит от самоотчёта LLM, новые входящие решения разработчика не подмешиваются в контекст агента автоматически перед следующим ходом, а ручные правки человека в рабочей копии не обнаруживаются до перезаписи файла агентом.

Нужен единый пятисобытийный жизненный цикл хуков (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) строго для двух поддерживаемых harness (`agy` и `codex`) с отслеживанием совместного редактирования (co-edit по SHA-256) и авторитетным `Stop`-gate, который сам запускает проектные проверки и фиксирует `check_outcome` в `ctx-desk`.

## What Changes

- В `internal/hook/` создаются модули протоколов и жизненного цикла для `agy` и `codex` (не пересекающиеся с файлами токенизатора и политики `PreToolUse`):
  - `protocol.go`: разбор входных событий и сериализация протокольных ответов для `agy` (`injectSteps`, `decision: "allow"|"deny"|"continue"`) и `codex` (`additionalContext`, `continue`, код возврата `0` или `2` при блокировке) на 5 событиях: `session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`;
  - `coedit.go`: локальный трекер `CoEditTracker`, который в `post_tool` сохраняет SHA-256 файлов, записанных агентом, а в `before_turn` и перед следующей записью сравнивает актуальный SHA-256 на диске с последним записанным агентом и формирует предупреждение о ручной правке человека;
  - `stopgate.go`: исполнитель проверок `Stop`-gate, читающий `.ctx/checks.json` и запускающий проектные команды с таймаутами плюс архитектурную проверку (`arch check` / проверка манифеста C4 OpenSpec), формирующий отчёт `StopGateReport` и блокирующий остановку при падении любой обязательной проверки или некорректной конфигурации (fail-closed);
  - `lifecycle.go`: диспетчер 5 событий, объединяющий в `before_turn` краткий сигнал о новых решениях из `ctx-desk` (без раскрытия личных писем, `ADR-0004`) и предупреждения `co-edit`, вызывающий `PreToolFunc` на `pre_tool`, обновляющий отпечатки на `post_tool` и записывающий авторитетный `check_outcome` в `ctx-desk` на `stop`.
- В `internal/desk/` (`hook_checks.go`, `http.go`, `extensions.sql`, `state.sql`) добавляется неизменяемая таблица `run_check_outcome` и HTTP-эндпоинт `POST /api/check-outcome`, принимающий авторитетные результаты `Stop`-gate для активного запуска и отражающий их в `check_attempt`/`check_outcome` и снимке `state.sql`.
- В `cmd/ctx-agent/` (`hook.go`, `main.go`) добавляется команда `ctx-agent hook -harness agy|codex -event session_start|before_turn|pre_tool|post_tool|stop`, читающая событие из `stdin`, выполняющая обработчик и возвращающая ответ и код выхода согласно протоколу выбранного harness.

## Impact

В C4 затронуты компоненты `agent` (`cmd/ctx-agent/hook.go`, `cmd/ctx-agent/main.go`, `internal/hook/protocol.go`, `coedit.go`, `stopgate.go`, `lifecycle.go`), `desk` (`internal/desk/hook_checks.go`, `internal/desk/http.go`) и `model` (`internal/desk/extensions.sql`, `internal/desk/state.sql`) по возможностям `agent-inbox`, `worktree-git` и `work-review`. Базовая схема `experiments/data-model/schema.sql`, пользовательский курсор `ack` и правила L0–L4 сохраняются без изменений.

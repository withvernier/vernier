# Дизайн улучшений эргономики CLI

## 1. Встроенная справка `-h`/`--help` (exit 0)

- В `internal/agentcli/help.go` добавляется таблица целевых справок на русском языке для всех passthrough-команд `vrn agent` (`plan`, `inbox`, `watch`, `ack`, `doctor`, `worktree`, `spec`, `adr`, `arch`, `context`, `check`, `check-write`, `test-guard`, `evaluate`, `audit`, `consult`, `handoff`, `wait`) и вспомогательная функция `wantsHelp(args []string) bool`, проверяющая `-h` / `--help` до `--`.
- В `cmd/vrn/main.go` и `cmd/vrn/desk.go` аналогичная проверка для passthrough-команд оператора (`init`, `doctor`, `desk`, `backup`, `worktree`) выводит целевую справку в `out` и возвращает `nil` (код выхода 0).

## 2. Информативный `vrn status`

- В `internal/agentcli/operator.go` `RunOperatorStatus` сохраняет `--json` без изменений формата `brief`.
- В текстовом режиме отображаются:
  - Заголовок `Vernier  http://127.0.0.1:<port>/#inbox  (rev <N>)` и `Проект: <name>`.
  - Открытые задачи (`res["tasks"]`) с состоянием и ссылкой `#task-<N>`.
  - Активные запуски (`schedule.active`), готовые части (`schedule.compatible`) и ожидающие части (`schedule.waiting` с причиной).
  - Открытые решения (`res["decisions"]`) с типом (`kind`), объектом (`task` или `key`), заголовком и URL.
  - Очередь слияний (`res["merges"]`): вместо `m["branch"]` используется `source → target` (или `target`, если `source` отсутствует), режим слияния (`mergeMode`), список задач и URL.

## 3. Расширенный `vrn open`

- В `cmd/vrn/desk.go` `mailSectionURL` принимает:
  - разделы: `inbox`, `tasks`, `proposals`, `knowledge`, `threads`, `mail`;
  - активность/день: `day` -> `#day`, `activity` и `tasks/activity` -> `#tasks/activity`;
  - прямые ссылки на сущности: `VRN-N` / `task-N` -> `#task-N`, `review-N` -> `#review-N`, `msg-N` -> `#msg-N` (регистронезависимо для `VRN-` / `task-` / `review-` / `msg-`).

## 4. `version`, `completion`, `VRN_PORT`, `--pretty`, опечатки и граница `close`

- **Версия (`cmd/vrn/version.go`, `Makefile`):** `vrn version [--json]` и глобальный флаг `vrn --version` / `-V` возвращают `version`, `commit`, `build_time`, `go_version`, `os`, `arch` из `ldflags` с автоматическим fallback на `runtime/debug.ReadBuildInfo()`.
- **Автодополнение (`cmd/vrn/completion.go`):** `vrn completion <bash|zsh|fish>` генерирует скрипт автодополнения для корневых команд `vrn`, подкоманд `open`/`desk`/`backup`/`worktree`/`completion` и всех команд `vrn agent`.
- **`VRN_PORT`:** тег `env:"VRN_PORT"` на `Port` в `cmd/vrn/main.go` и `internal/agentcli/cli.go`. При явном `--port` флаг имеет приоритет над `VRN_PORT`; `AgentCmd.Run` всегда прокидывает итоговый `env.port` (если не передан внутренний `-port` и не запрошена справка).
- **`--pretty`:** булев флаг `--pretty` (`-pretty`) в `internal/agentcli/cli.go` (добавлен в `legacyBoolFlags`). По умолчанию JSON остаётся компактным; при `--pretty` JSON форматируется с отступом 2 пробела, включая вывод `test-guard`, `evaluate` и `audit`.
- **Подсказки при опечатках:** при ошибке разбора неизвестной команды в `vrn` и `vrn agent` вычисляется расстояние Левенштейна по списку публичных команд; если минимум `<= 2`, к ошибке добавляется подсказка `; возможно, вы имели в виду "<cmd>"?`.
- **Граница безопасности `close`:** в `operatorOnlyCommands` (`internal/agentcli/main.go`) добавляется `"close": true`, чтобы `vrn agent close` и `vrn-agent close` выдавали стандартный отказ `"команда \"close\" доступна только оператору; используйте \"vrn close\""`.

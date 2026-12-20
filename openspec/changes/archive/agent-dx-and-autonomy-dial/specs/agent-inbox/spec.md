# agent-inbox Delta Specification (agent-dx-and-autonomy-dial)

## ADDED Requirements

### Requirement: Защита от exit-0-без-submit и жёсткий retry cap = 2

Компоненты `desk` и `coordinator` SHALL проверять наличие валидного `submit` для активного `run_id` при завершении воркера с кодом выхода `0`, классифицировать отсутствие сдачи как `exited_without_submit` и ограничивать автоматические повторные запуски значением `retry cap = 2` на цикл `(task_id, part_key, plan_version)`.

#### Scenario: Воркер завершается с кодом 0 без вызова submit
- **WHEN** дочерний процесс воркера завершается с `exit code 0`, но в БД нет записи `submit` для его `run_id`
- **THEN** супервизор фиксирует `exited_without_submit` и выполняет не более 2 автоматических повторов, после чего эскалирует задачу оператору

### Requirement: Pre-computed Turn-1 Dispatch Prompt с бюджетом 600/120

Компоненты `coordinator` и `desk` SHALL формировать предвычисленный Turn-1 Dispatch Prompt, содержащий критерий, `AllowedPaths`, `RequiredChecks`, `-base main` и компактную выжимку затронутого контекста, соблюдая анти-эрозийный бюджет `<= 600` строк на файл и `<= 120` строк на функцию.

#### Scenario: Старт воркера с предвычисленным контекстом первого хода
- **WHEN** супервизор запускает воркер по утверждённому плану задачи
- **THEN** Turn-1 промпт содержит точные пути, команды проверки и `-base main`, позволяя воркеру перейти к реализации без серии разведочных вызовов

### Requirement: Единая проверка vrn agent verify, многосценарный evaluate (5m) + submit --eval-cmd и task-scoped OCC -rev

Компоненты `agent`, `eval` и `desk` SHALL предоставлять команду `vrn agent verify`, многосценарный `vrn agent evaluate` с таймаутом `5m`, атомарный `vrn agent submit --eval-cmd` и task-scoped оптимистическую блокировку по `task_rev`.

#### Scenario: Параллельный submit двух независимых задач без ложного 409
- **WHEN** два воркера параллельно вызывают `vrn agent submit --eval-cmd` для разных задач `VRN-A` и `VRN-B`
- **THEN** обновление `VRN-A` не инвалидирует `task_rev` задачи `VRN-B`, обе задачи оцениваются по `tree_sha` в пределах 5-минутного таймаута и сдаются без ложного `409 Conflict`

### Requirement: Однострочные отказы хуков без vrn pair, исправленный StopGate и agy TrajectoryTracker

Компоненты `agent` (`internal/hook`) и `coordinator` SHALL форматировать отказы хуков в одну строку без упоминания операторской команды `vrn pair`, корректно определять завершённость сдачи в `StopGate` и детерминированно фиксировать шаги инструментов в `agy TrajectoryTracker`.

#### Scenario: Отказ PreToolUse не содержит запрещённого vrn pair
- **WHEN** хук `PreToolUse` отклоняет запись агента вне `AllowedPaths`
- **THEN** сообщение об отказе занимает ровно одну строку, указывает допустимый способ действия и не содержит упоминания `vrn pair`

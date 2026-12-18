# Архитектура пятисобытийного жизненного цикла хуков `agy` и `codex` с Stop-gate и co-edit

## Контекст кодовой базы

На базовой ветке `main` (`6a89fd6`) отсутствуют `internal/hook/` и `cmd/ctx-agent/hook.go`. Данное изменение создаёт протокольный слой, трекер совместного редактирования, исполнитель `Stop`-gate, оркестратор 5 событий, эндпоинт авторитетной записи `check_outcome` в `ctx-desk` и подкоманду `ctx-agent hook`. Поддерживаются строго два harness: `agy` и `codex`.

Имена файлов в `internal/hook/` (`protocol.go`, `coedit.go`, `stopgate.go`, `lifecycle.go`) и экспортируемых типов не пересекаются с модулями токенизатора и политики `PreToolUse` (`shell_tokenize.go`, `secrets.go`, `policy.go`), а интеграция с политикой `PreToolUse` идёт через функциональный интерфейс `PreToolFunc`.

## Границы компонентов и архитектура Go

### 1. Протокольные адаптеры `agy` и `codex` (`internal/hook/protocol.go`)

- **Поддерживаемые типы**:
  - `Harness`: `HarnessAgy = "agy"`, `HarnessCodex = "codex"`. Любое другое значение отклоняется с ошибкой.
  - `EventKind`:
    - `EventSessionStart = "session_start"`
    - `EventBeforeTurn = "before_turn"`
    - `EventPreTool = "pre_tool"`
    - `EventPostTool = "post_tool"`
    - `EventStop = "stop"`
  - `HookEvent`: `Harness`, `Event`, `SessionID`, `WorkDir`, `ToolName`, `Command`, `FilePaths []string`, `ToolSucceeded bool`, `StopHookActive bool`.
  - `LifecycleResult`: `Allowed bool`, `BlockStop bool`, `Reason string`, `InjectContext []string`, `CoEdits []CoEditConflict`, `StopReport *StopGateReport`.
  - `FormattedOutput`: `ExitCode int`, `Stdout []byte`, `Stderr string`.
- **Контракт `agy`**:
  - Вход: JSON со стандартными полями (`sessionId`/`session_id`, `cwd`/`workDir`, `toolName`/`tool`, `toolInput`: `{command, path, paths, target_file}`, `stopHookActive`).
  - Выход (`ExitCode: 0`, JSON в `stdout`):
    - `session_start`, `before_turn`, `post_tool`: `{"decision":"allow"}` и при непустом `InjectContext` поле `"injectSteps":["..."]`;
    - `pre_tool`: при разрешении `{"decision":"allow"}`, при запрете `{"decision":"deny","reason":"..."}`;
    - `stop`: при прохождении Stop-gate `{"decision":"allow"}`; при падении Stop-gate `{"decision":"continue","reason":"...","injectSteps":["..."]}` (заставляет `agy` продолжить сессию и исправить упавшие проверки).
- **Контракт `codex`**:
  - Вход: JSON со стандартными полями (`session_id`, `cwd`, `tool_name`, `tool_input`, `stop_hook_active`).
  - Выход:
    - `session_start`, `before_turn`, `post_tool`: `ExitCode: 0`, JSON `{"continue":true,"hookSpecificOutput":{"hookEventName":"...","additionalContext":"..."}}` (поле `additionalContext` заполняется при наличии новых решений или предупреждений `co-edit`);
    - `pre_tool`: при разрешении `ExitCode: 0`, `{"continue":true}`; при запрете `ExitCode: 2`, JSON `{"decision":"block","reason":"..."}` и причина в `Stderr`;
    - `stop`: при прохождении Stop-gate `ExitCode: 0`, `{"continue":true}`; при падении Stop-gate `ExitCode: 2`, JSON `{"decision":"block","reason":"...","hookSpecificOutput":{"hookEventName":"Stop","additionalContext":"..."}}` и краткое описание упавших проверок в `Stderr`.

### 2. Отслеживание совместного редактирования (`internal/hook/coedit.go`)

- **Назначение**: обнаружить ручные правки человека в рабочей копии между действиями агента, чтобы агент не затёр их следующей записью.
- **Хранение состояния**:
  - `CoEditTracker` хранит JSON-снимок в каталоге состояния вне рабочего дерева Git (по умолчанию `$XDG_STATE_HOME/ctx-agent/coedit/<project-hash>-<session-or-run>.json` либо явный `StateFile` в конфигурации/тестах).
  - Каждая запись `TrackedFile` содержит нормализованный относительный путь (`RelPath`), `SHA256` (64 hex-символа), `Size`, `UpdatedAt`.
  - Сохранение выполняется атомарно (запись во временный файл в том же каталоге + `os.Rename`, права `0600`).
- **Операции**:
  - `RecordWrites(workRoot string, paths []string) error`: вызывается в `post_tool` после успешной записи/редактирования файла агентом; проверяет, что каждый путь находится внутри `workRoot` без символических ссылок, вычисляет текущий SHA-256 и обновляет снимок (если файл был удалён агентом, удаляет его из трекера).
  - `DetectConflicts(workRoot string) ([]CoEditConflict, error)`: вызывается в `before_turn` (и для целевых файлов в `pre_tool`); для каждого отслеживаемого файла вычисляет актуальный SHA-256 на диске:
    - если файл изменён (SHA-256 не совпадает с `ExpectedSHA256`) или удалён вручную (`Deleted = true`), добавляет `CoEditConflict{Path, ExpectedSHA256, ActualSHA256, Deleted}`;
    - если SHA-256 совпадает — конфликт не создаётся.
  - `FormatConflicts(conflicts []CoEditConflict) string`: формирует краткое и точное предупреждение на русском языке со списком изменённых человеком файлов и указанием перечитать их перед следующей записью.

### 3. Авторитетный Stop-gate (`internal/hook/stopgate.go`)

- **Конфигурация `.ctx/checks.json`**:
  - Формат:
    ```json
    {
      "checks": [
        {"id": "unit", "argv": ["go", "test", "./..."], "timeout_sec": 120, "required": true}
      ]
    }
    ```
  - Строгая валидация: `id` matches `^[a-z0-9][a-z0-9._-]*$`, уникален; `argv` непустой (исполняется напрямую через `exec.CommandContext(ctx, argv[0], argv[1:]...)` без `sh -c`, исключая shell-инъекции); опциональный `dir` строго внутри `workRoot`; `timeout_sec` по умолчанию 120 (максимум 600).
  - Если `.ctx/checks.json` существует, но повреждён или не проходит валидацию — fail-closed отказ (`config_invalid`).
- **Обязательная проверка архитектуры (`arch check`)**:
  - В дополнение к проверкам из `.ctx/checks.json` Stop-gate всегда включает проверку `arch_check`: вызывает внедрённую `ArchCheckFunc` (в `cmd/ctx-agent/hook.go` запускает проверку каталога и C4 OpenSpec через `openspec.Load(workRoot)` и, если в текущем бинарнике доступна команда `arch check`, проверяет межкомпонентные импорты C3).
  - Также поддерживается опциональный вызов локального `test-guard` при его наличии в `.ctx/checks.json`.
- **Выполнение и отчёт (`RunStopGate(ctx, cfg) StopGateReport`)**:
  - Запускает каждую проверку с её контекстом таймаута, захватывает `ExitCode`, `DurationMS`, обрезанный вывод `OutputExcerpt` (до 4 КиБ, без NUL-байтов) и вычисляет `EvidenceRef` (`sha256:<hex>`).
  - Вычисляет общий флаг `Passed`: `true` тогда и только тогда, когда все проверки с `Required == true` (включая `arch_check`) завершились успешно (`ExitCode == 0`).
  - Не доверяет никаким текстовым заверениям LLM — источником истины является код возврата и вывод запущенных процессов.

### 4. Диспетчер жизненного цикла (`internal/hook/lifecycle.go`)

- `LifecycleConfig` принимает зависимости через интерфейсы (удобно для контрактных и юнит-тестов без сетевых вызовов):
  - `WorkDir`, `Task`, `RunID`, `Part`, `Plan`, `Repo`, `Branch`, `HeadSHA`
  - `CoEdit *CoEditTracker`
  - `InboxSignalFunc func(ctx) ([]string, error)` — запрашивает у Desk краткий сигнал о новых решениях/ответах (вид объекта, ID, статус, ссылка; строго без личных писем и без сброса пользовательского `ack`, по `ADR-0004`)
  - `PreToolFunc func(ctx, HookEvent) (LifecycleResult, error)` — проверяет политику/границы записи (`check-write` + `EvaluatePreToolPolicy`)
  - `StopGateConfig` и `ReportCheckOutcomeFunc func(ctx, StopGateReport) error` — отправляет результаты проверок в `ctx-desk` (`POST /api/check-outcome`)
- **Поведение по событиям**:
  1. `session_start`: запрашивает стартовую сводку активного запуска/решений (если Desk доступен) и возвращает компактный контекст сессии.
  2. `before_turn`: собирает сигналы о новых входящих решениях (через `InboxSignalFunc`) и проверяет `CoEdit.DetectConflicts(WorkDir)`; если есть хотя бы один сигнал или конфликт `co-edit`, помещает их в `InjectContext` (в `agy` -> `injectSteps`, в `codex` -> `additionalContext`).
  3. `pre_tool`: если операция изменяет файлы, дополнительно проверяет, не имеют ли целевые файлы несинхронизированных `co-edit` правок человека (предупреждение/блокировка до перечитывания), и вызывает `PreToolFunc`.
  4. `post_tool`: для успешных операций записи/редактирования вызывает `CoEdit.RecordWrites(WorkDir, ev.FilePaths)`.
  5. `stop`: выполняет `RunStopGate`, обязательно отправляет `StopGateReport` в `ctx-desk` через `ReportCheckOutcomeFunc` (фиксируя авторитетные `passed`/`failed` `check_outcome`); если `!report.Passed` или запись обязательного `check_outcome` в Desk при активном запуске завершилась ошибкой, выставляет `BlockStop = true` с перечнем упавших проверок.

### 5. Авторитетная запись `check_outcome` в `ctx-desk` (`internal/desk/hook_checks.go`, `http.go`, `extensions.sql`, `state.sql`)

- **Схема (`extensions.sql`)**:
  - Append-only таблица `run_check_outcome` (с триггером `immutable`):
    - `id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY`
    - `run_id bigint NOT NULL REFERENCES work_run(id)`
    - `task_id uuid NOT NULL REFERENCES task(id)`
    - `plan_rev integer NOT NULL`
    - `part text NOT NULL`
    - `check_key text NOT NULL CHECK (btrim(check_key) <> '')`
    - `source text NOT NULL DEFAULT 'stop_gate'`
    - `code_sha text NOT NULL`
    - `passed boolean NOT NULL`
    - `exit_code integer NOT NULL DEFAULT 0`
    - `duration_ms integer NOT NULL DEFAULT 0`
    - `evidence_ref text NOT NULL CHECK (btrim(evidence_ref) <> '')`
    - `output_excerpt text NOT NULL DEFAULT ''`
    - `observed_at timestamptz NOT NULL DEFAULT clock_timestamp()`
  - Индекс `run_check_outcome_by_run ON run_check_outcome(run_id, check_key, id DESC)`.
- **Эндпоинт `POST /api/check-outcome` (`hook_checks.go`, `http.go`)**:
  - Защищён теми же локальными заголовками, что и остальные `/api/*` (`X-CTX-Desk: 1`, `Origin`, локальный `Host`, лимит тела 128 КиБ).
  - Проверяет активный `work_run` (`activeRun`: `task`, `run`, `part`, `plan`, `repo`, `root`, `branch`, `sha`), как и `POST /api/check-write`.
  - В транзакции записывает каждый элемент `checks` в `run_check_outcome`; если для `(task_id, plan_rev, part)` уже существует открытый `review_request`, дополнительно записывает `check_attempt` + `check_outcome` в базовой схеме.
  - Обновляет `state.sql`, чтобы в состоянии активного запуска/части возвращались последние авторитетные результаты `stop_gate` (`check_outcomes`).

### 6. CLI-команда `ctx-agent hook` (`cmd/ctx-agent/hook.go`, `cmd/ctx-agent/main.go`)

- Синтаксис:
  `ctx-agent hook -harness agy|codex -event session_start|before_turn|pre_tool|post_tool|stop [-dir PATH] [-task CTX-N] [-run ID] [-part R1]`
- Автоматически определяет активный запуск (из явных флагов или сопоставления `WorkDir`/ветки с `work_run` из Desk), читает событие из `stdin`, вызывает `hook.ParseInput` -> `hook.HandleEvent` -> `hook.FormatOutput`, пишет `Stdout` (и при наличии `Stderr`) и завершается с `FormattedOutput.ExitCode`.
- Поддерживаются строго `-harness agy` и `-harness codex`.

## Краевые случаи

- **Неподдерживаемый harness или событие**: немедленная ошибка до запуска любых команд или записи состояния.
- **Отсутствие `.ctx/checks.json`**: не считается ошибкой; `Stop`-gate всё равно запускает обязательную проверку `arch_check` и фиксирует её `check_outcome`.
- **Повреждённый `.ctx/checks.json` или команда с выходом по таймауту**: fail-closed `Passed = false`, запись failed `check_outcome` и блокировка остановки.
- **Ручная правка файла человеком сразу после записи агента**: `post_tool` записал SHA-A, человек сохранил SHA-B, `before_turn` обнаруживает расхождение `SHA-A != SHA-B` и вставляет предупреждение в `injectSteps` (`agy`) / `additionalContext` (`codex`) ДО следующего вызова инструмента записи.
- **Ручное удаление файла человеком**: `os.Lstat` -> `ErrNotExist` фиксируется как `CoEditConflict{Deleted: true}` и также предупреждает агента.
- **Личные письма в `before_turn`**: фильтрация исключает личные сообщения (`ADR-0004`), в `InjectContext` попадают только вид события, ID, статус и ссылка.
- **Desk временно недоступен**: в `before_turn` локальная проверка `co-edit` всё равно работает и выдаёт предупреждение; в `stop` при падении локальной проверки остановка всё равно блокируется, а при активном запуске невозможность записать обязательный `check_outcome` также отражается в ответе.

## План проверки

1. Контрактные тесты протоколов (`internal/hook/protocol_test.go`):
   - `agy`: все 5 событий, `injectSteps` на `before_turn`, `decision: "deny"` на `pre_tool`, `decision: "continue"` + `injectSteps` при падении `stop`-gate;
   - `codex`: все 5 событий, `additionalContext` на `before_turn`, exit code `2` при блокировке `pre_tool` и падении `stop`-gate, exit code `0` при успехе;
   - отказ для любого неизвестного harness.
2. Тесты совместного редактирования (`internal/hook/coedit_test.go`):
   - `post_tool` -> неизменённый файл -> нет предупреждения;
   - `post_tool` -> ручная правка человеком на диске -> `before_turn` предупреждает о файле до следующей записи;
   - `post_tool` -> ручное удаление файла -> предупреждение с флагом удаления;
   - защита от симлинков и выхода за пределы `workRoot`.
3. Тесты `Stop`-gate и оркестратора (`internal/hook/stopgate_test.go`, `internal/hook/lifecycle_test.go`):
   - успешные и падающие проверки из `.ctx/checks.json`, таймаут, битый `.ctx/checks.json`, падение `arch_check`;
   - подтверждение, что при падении проверки вызывается запись failed `check_outcome` и возвращается блокировка остановки.
4. Интеграционные тесты Desk (`internal/desk/hook_checks_test.go`):
   - `POST /api/check-outcome` сохраняет неизменяемые записи `run_check_outcome` (и `check_outcome` при наличии `review_request`), отклоняет чужой/устаревший запуск или несовпадающий SHA, отражает failed/passed результаты в `/api/state`.
5. CLI-тесты (`cmd/ctx-agent/hook_test.go`): сквозной прогон `ctx-agent hook -harness agy|codex -event before_turn|post_tool|stop` против тестового Desk.
6. Финальный прогон: `go test -race ./internal/hook/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate hook-lifecycle-stop-gate`.

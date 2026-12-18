# Архитектура AST Test-Weakening Guard

## Границы компонентов C4

### 1. `gitcheck` (`internal/gitcheck/testguard.go`)

Компактный анализатор на чистом `go/ast`, `go/parser`, `go/token` без внешних зависимостей:

- **Типы данных**:
  - `TestWeakeningKind`:
    - `TestDeleted = "test_deleted"`
    - `TestSkipped = "test_skipped"`
    - `AssertionsReduced = "assertions_reduced"`
  - `TestWeakeningFinding`: `Kind TestWeakeningKind`, `File string`, `Function string`, `Line int`, `BeforeCount int`, `AfterCount int`, `Message string`.
  - `TestWeakeningReport`: `BaseSHA string`, `HeadSHA string`, `FilesChecked []string`, `Findings []TestWeakeningFinding`, `Digest string`, `Passed bool`.
  - `Digest`: SHA-256 от канонического отсортированного JSON-представления `(file, function, kind, before_count, after_count)` — детерминированный идентификатор конкретного набора нарушений для привязки L3-решения.
- **Функция `AnalyzeTestPair(file string, beforeSrc, afterSrc []byte) ([]TestWeakeningFinding, error)`**:
  - Если `afterSrc` непустой и содержит синтаксическую ошибку Go — возвращает ошибку (fail-closed, чтобы битый файл теста не скрывал нарушения).
  - Выделяет верхнеуровневые функции `Test*` (стандартная сигнатура Go: префикс `Test`, первый символ после `Test` не строчная буква, без ресивера, один параметр `*testing.T` с учётом алиаса импорта `testing`, без возвращаемых значений).
  - **Подсчёт проверок в теле `Test*`** (рекурсивный обход AST, включая замыкания `t.Run(...)` и внутренние функции с параметром `*testing.T`/`testing.TB`):
    - вызовы методов параметра `t` (и его теневых параметров в `t.Run`): `Fatal`, `Fatalf`, `FailNow`, `Fail`, `Error`, `Errorf`;
    - вызовы `assert.*` и `require.*` (любые селекторы на идентификаторе `assert` или `require`);
    - разрешение локальных helper-функций того же файла на 1 уровень глубины: если в файле определена функция `func checkX(t *testing.T, ...)` (или `testing.TB`), содержащая `K > 0` проверок, то вызов `checkX(...)` внутри `Test*` прибавляет `K` проверок (с защитой от рекурсии). Это исключает ложные срабатывания при вынесении повторяющихся ассертов в helper или табличном рефакторинге.
  - **Подсчёт пропусков (`Skip`)**:
    - фиксирует все вызовы `t.Skip`, `t.Skipf`, `t.SkipNow` внутри `Test*` (включая подтесты `t.Run`) вместе с точными номерами строк через `fset.Position(call.Pos()).Line`.
  - **Правила детекции**:
    1. `test_deleted`: для каждой `Test*` из `before`, отсутствующей в `after` (включая полное удаление файла `*_test.go`), создаётся finding с `Line` объявления в `before` и `BeforeCount`/`AfterCount = 0`.
    2. `test_skipped`: если у `Test*` из `after` число вызовов `Skip*` строго больше, чем было у той же `Test*` в `before` (или это новая `Test*`, сразу содержащая `Skip*`), создаётся finding с точной строкой первого нового вызова `Skip*` в `after`. Уже существовавшие до запуска `t.Skip` без добавления новых пропусков не вызывают ложного срабатывания.
    3. `assertions_reduced`: если `Test*` присутствует в обоих снимках, `beforeCount > 0` и выполняется `afterCount == 0 || afterCount*2 <= beforeCount`, создаётся finding со строкой объявления `Test*` в `after` и точными `BeforeCount` и `AfterCount`.
  - Сортировка `Findings` по `(File, Line, Function, Kind)` для стабильного вывода и воспроизводимого `Digest`.
- **Интеграция с Git**:
  - `Repository.CheckTestWeakening(ctx, base, head string) (TestWeakeningReport, error)`:
    - Проверяет коммиты `base` и `head` через `CheckCommit`.
    - Вызывает `git diff --raw --no-renames -z --no-ext-diff --no-textconv --no-relative --no-color --ignore-submodules=none base head --` (тот же безопасный вызов, что в `CheckDiff`).
    - Для каждого пути с суффиксом `_test.go` читает `before` (`git show base:<path>`, если файл не добавлен `A`) и `after` (`git show head:<path>`, если файл не удалён `D`), затем вызывает `AnalyzeTestPair`.
  - `Repository.CheckWorktreeTestWeakening(ctx, base, worktreeRoot string) (TestWeakeningReport, error)`:
    - Предназначен для `Stop`-хука до коммита: получает список изменённых/удалённых/неотслеживаемых `*_test.go` относительно `base` (через `git diff --raw --no-renames -z base --` + проверка файлов рабочей копии внутри `worktreeRoot` с запретом симлинков и выхода за границы корня) и сравнивает `base:<path>` с текущим файлом на диске.

### 2. `model` и `desk` (`internal/desk/extensions.sql`, `state.sql`, `testguard.go`, `work.go`)

- **Хранение факта проверки (`extensions.sql`)**:
  - Новая append-only таблица `test_guard_outcome` (с триггером `immutable`):
    - `id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY`
    - `task_id uuid NOT NULL REFERENCES task(id)`
    - `plan_rev integer NOT NULL`
    - `part text NOT NULL`
    - `run_id bigint REFERENCES work_run(id)`
    - `request_id bigint REFERENCES review_request(id)`
    - `code_sha text NOT NULL`
    - `findings_digest text NOT NULL`
    - `passed boolean NOT NULL`
    - `waived_by_letter bigint REFERENCES critical_request(letter_id)`
    - `findings jsonb NOT NULL DEFAULT '[]'::jsonb`
    - `evidence_ref text NOT NULL`
    - `observed_at timestamptz NOT NULL DEFAULT clock_timestamp()`
  - При создании `review_request` (успешный `submit` или `submit` с подтверждённым L3) результат также записывается в базовые таблицы `check_attempt` + `check_outcome` с `check_key = 'test_weakening_guard'`.
  - При отклонении `submit` из-за ослабления тестов важно не потерять запись failed `check_outcome` из-за отката транзакции `App.change`: `testguard.go` фиксирует запись в `test_guard_outcome` (и при наличии `current_plan.request_id` — в `check_attempt`/`check_outcome` с `check_key = 'test_weakening_guard'`) в отдельной короткой транзакции до возврата ошибки `problem(...)`, при этом `work_run` остаётся открытым, а `review_request` для части не создаётся.
- **Привязка к L3-решению человека (`internal/desk/testguard.go`)**:
  - При `len(report.Findings) > 0` Desk ищет утверждённую запись `critical_gate` со `status = 'approved'` для `(task_id, plan_rev, part)`, в тексте `change_text` которой присутствует точный маркер `test-guard:<report.Digest>` (где `<report.Digest>` — 64-символьный SHA-256 текущего набора нарушений).
  - Такой подход переиспользует существующий механизм L3 (`ADR-0002`: полномочия владельца и рецензента, обязательный `ConfirmL3: true`, проверка `PageSHA256`), не ломая существующие контракты и исключая повторное использование старого L3-разрешения при появлении нового ослабления тестов!
  - Если подходящего утверждённого L3 нет: `submit` отклоняется с подробным сообщением на русском языке, перечисляющим каждый `file:line Function (kind)` и точный маркер `test-guard:<digest>` для оформления L3 при обоснованном изменении тестов.
- **Отражение в состоянии (`state.sql`)**:
  - Для каждой части/активного запуска в `state.sql` возвращается последняя запись `test_guard` (`passed`, `code_sha`, `findings_digest`, `findings`, `waived_by_letter`, `observed_at`), чтобы CLI и Почта видели срабатывание guard и список ослабленных функций.

### 3. `agent` (`cmd/ctx-agent/test_guard.go`, `cmd/ctx-agent/main.go`)

- Подкоманда `ctx-agent test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]`:
  - По умолчанию при `-worktree` сравнивает `-base` (или `HEAD`) с текущими файлами рабочей копии (`CheckWorktreeTestWeakening`); при `-base` + `-head` сравнивает коммиты (`CheckTestWeakening`).
  - Печатает JSON-отчёт `{passed, base, head, digest, files_checked, findings}` в `stdout`.
  - При `passed == false` завершается с ненулевым кодом возврата, что позволяет использовать её как локально, так и непосредственно из `Stop`-хука.

## Краевые случаи

- **Удаление целого `*_test.go`**: все `Test*`-функции из `before` попадают в `test_deleted` с их строками и именами; если файл содержал только вспомогательный код без `Test*` — ложного срабатывания нет.
- **Добавление новых тестов**: новые `Test*` без `t.Skip*` всегда проходят чисто; новая `Test*` с немедленным `t.Skip` помечается как `test_skipped`.
- **Рефакторинг тестов**:
  - переписывание на табличный тест (`for _, tc := range cases { t.Run(...) }`) с сохранением проверок или вынесение проверок в локальный helper `assertResult(t, ...)` не вызывает ложного срабатывания;
  - незначительное сокращение проверок (например, с 5 до 3) не считается нарушением, тогда как сокращение в 2+ раза (например, с 4 до 2 или с 2 до 1) или обнуление (с 1 до 0) гарантированно блокируется.
- **Переименование файла или функции**: поскольку `CheckDiff` и `CheckTestWeakening` используют `--no-renames`, удаление `TestOld` фиксируется как `test_deleted` и требует либо сохранения имени, либо явного L3-подтверждения человека.
- **Изменение `before` с `BeforeCount == 0`**: если исходный тест вообще не имел распознаваемых ассертов, `assertions_reduced` не даёт ложного срабатывания (но `test_deleted` и `test_skipped` всё равно действуют).
- **Синтаксически некорректный `*_test.go` в `HEAD`/worktree**: fail-closed отказ с указанием файла и ошибки парсера.

## План проверки

1. Юнит-тесты `internal/gitcheck/testguard_test.go`:
   - `test_deleted` (удаление одной функции и удаление всего файла `*_test.go`);
   - `test_skipped` (добавление `t.Skip`, `t.Skipf`, `t.SkipNow` на верхнем уровне и внутри `t.Run`; неизменённый прежний `t.Skip` не даёт ложного срабатывания);
   - `assertions_reduced` (сокращение с 4 до 2, с 3 до 1, обнуление с 1 до 0; сокращение с 5 до 3 и рефакторинг с локальным helper — без ложных срабатываний);
   - добавление новых тестов без `t.Skip` — без ложных срабатываний;
   - интеграция с реальным временным Git-репозиторием для `CheckTestWeakening` и `CheckWorktreeTestWeakening`.
2. Интеграционные тесты PostgreSQL `internal/desk/testguard_test.go`:
   - `submit` с удалённым тестом / `t.Skip` / обнулением проверок отклоняется с указанием файла, функции и строки, запуск остаётся открытым, а failed `check_outcome` и `test_guard_outcome` сохраняются в БД;
   - оформление и подтверждение L3 (`critical` + `decide_critical` с `ConfirmL3: true` и `test-guard:<digest>`) разблокирует `submit` именно для этого `digest`;
   - изменение ослабленных тестов после прежнего L3 (новый `digest`) снова блокирует `submit`.
3. CLI-тесты `cmd/ctx-agent/test_guard_test.go`: запуск `ctx-agent test-guard` на коммитах и в режиме `-worktree` с проверкой JSON и кода возврата.
4. Финальный прогон: `go test -race ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...` и `ctx-agent spec validate ast-test-weakening-guard`.

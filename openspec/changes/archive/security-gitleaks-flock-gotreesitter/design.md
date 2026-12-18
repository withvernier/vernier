# Архитектурный дизайн: gitleaks/v8, gofrs/flock + renameio/v2 и gotreesitter AST

## 1. Зависимости и версии

Все библиотеки берутся из кеша модулей Go без CGO:

- `github.com/zricethezav/gitleaks/v8 v8.30.1`
- `github.com/gofrs/flock v0.13.2`
- `github.com/google/renameio/v2 v2.0.2`
- `github.com/odvcencio/gotreesitter v0.59.0`

---

## 2. Единый детектор секретов (`internal/security/`)

### Архитектура пакета

Создаётся пакет `internal/security/` (`detector.go`, `detector_test.go`):

```go
package security

type Finding struct {
    RuleID      string `json:"rule_id"`
    Description string `json:"description,omitempty"`
    StartLine   int    `json:"start_line,omitempty"`
    Redacted    string `json:"redacted,omitempty"` // маскированный префикс без исходного секрета
}

func ScanString(ctx context.Context, text string) ([]Finding, error)
func HasSecrets(ctx context.Context, text string) (bool, []Finding, error)
func Redact(ctx context.Context, text string) (string, []Finding, error)
```

Ключевые детали реализации:
- **Однократная инициализация**: `detect.NewDetectorDefaultConfig()` компилирует Aho-Corasick prefilter и набор встроенных правил один раз через `sync.Once`. Ошибка инициализации кешируется и переводит детектор в режим fail-closed (возвращается ошибка, секреты не пропускаются молча).
- **Потокобезопасность**: вызов `detector.DetectContext(ctx, detect.Fragment{Raw: text})` не изменяет срез `d.findings` и использует только атомарный счётчик и read-only таблицы правил/prefilter, поэтому безопасен для параллельных вызовов в `ctx-desk` под `go test -race`.
- **Защита от утечки в диагностике**: `Finding` и тексты ошибок никогда не содержат сырого значения `report.Finding.Secret` или `report.Finding.Match` — только `RuleID`, номер строки и безопасную маску (`[REDACTED:<rule_id>]`). Уровень логирования `zerolog` внутри `gitleaks` приглушается на этапе инициализации, чтобы исключить побочный вывод в stdout/stderr.
- **Граничные случаи**:
  - Пустой или состоящий из пробелов вход возвращает `nil, nil` без сканирования.
  - Контекст проверяется до и во время `DetectContext`; при отмене возвращается `ctx.Err()`.
  - Обычный текст и слово `"secret"` в тестовых фикстурах не совпадают с правилами `gitleaks/v8` (нет ложных срабатываний на существующих тестах `ctx-desk` и `ctx-agent`).
  - `Redact` заменяет найденные непустые секреты (сортируя уникальные подстроки по убыванию длины) на `[REDACTED:<rule_id>]`.

### Интеграция в `internal/desk/`

1. **Поиск (`internal/desk/search.go`)**:
   - В `searchContext(ctx, query)`: до обращения к OpenViking / локальному BM25 выполняется `security.HasSecrets(ctx, query)`. При обнаружении секрета возвращается `StatusBadQuery` (`400 Bad Request`) с безопасным сообщением (`"Запрос содержит возможный секрет (<rule_id>) и отклонён."`) без повторения запроса.
   - В `finalizeSearchResponse`: тела найденных фрагментов (`hits[i].Body`) прогоняются через `security.Redact`; при срабатывании секреты маскируются до выдачи клиенту.
2. **MCP (`internal/desk/mcp.go`)**:
   - В `mcpSearchContext`: проверка `args.Query` через `security.HasSecrets` (при срабатывании возвращается `mcpToolError(..., "secret_detected")` или `-32602` без утечки значения).
   - В `mcpProposeNote`: проверка `title` и `body` через `security.HasSecrets` до сохранения в PostgreSQL; при обнаружении возвращается `mcpToolError("Текст предложения содержит возможный секрет и отклонён", "secret_detected")`.
3. **Заметки и переписка (`internal/desk/work.go`, `internal/desk/question.go`, `internal/desk/seed.go`)**:
   - В `work.receiveID` (письма, ответы, предложения), `work.ask` (уточнения), `work.note` (заметки): проверяются заголовок и тело сообщения (и варианты ответа в `ask`) через `security.HasSecrets`. При обнаружении возвращается `problem("Текст содержит возможный секрет (<rule_id>). Удалите секрет перед отправкой.")`.

### Интеграция в `internal/hook/` (`PreToolUse`)

1. **`internal/hook/protocol.go`**:
   - В `HookEvent` добавляется поле `ToolPayload string` (или `Content string`), куда `ParseInput` извлекает текстовое содержимое аргументов инструмента (`content`, `new_string`, `replacement`, `patch`, `code`, `text`, `body`) для инструментов записи/редактирования и `command` для оболочки.
2. **`internal/hook/secrets.go`, `policy.go`, `lifecycle.go`**:
   - Сохраняется вся существующая проверка путей и glob-масок (`CheckSensitivePath`).
   - Добавляется функция `CheckContentSecrets(ctx, text) (ContentSecretMatch, bool, error)` поверх `internal/security`.
   - В `EvaluateShellPolicy` (проверка shell-команд) и `handlePreTool` (проверка `ev.Command` и `ev.ToolPayload` для write/edit-инструментов) при обнаружении секрета возвращается отказ (`Allowed: false`) с указанием `RuleID`, не раскрывая самого секрета. При ошибке инициализации детектора применяется fail-closed отказ.

---

## 3. Блокировки `gofrs/flock` и атомарная запись `renameio/v2`

### Кросс-worktree merge-lock (`internal/gitcheck/fastforward.go`)

- Удаляется прямой импорт `syscall` и ручной цикл `syscall.Flock(..., LOCK_EX|LOCK_NB)` с проверкой `syscall.EWOULDBLOCK`/`EAGAIN`.
- В `acquireMergeLock(ctx)`:
  - Разрешается путь `<git-common-dir>/ctx-merge.lock` через `r.MergeLockPath(ctx)`.
  - Создаётся `fl := flock.New(lockPath)` (с `flock.SetPermissions(0o600)`).
  - Вызывается `locked, err := fl.TryLockContext(ctx, 20*time.Millisecond)`.
  - Если `err != nil || !locked`: возвращается ошибка с обёрткой `ctx.Err()` при отмене/таймауте.
  - Возвращаемая функция `unlock` вызывает `_ = fl.Unlock()`.
- Корректно работает на macOS и Linux, не оставляет зависших дескрипторов при отмене контекста.

### Курсоры чтения (`cmd/ctx-agent/cursor.go`)

- В `updatePosition(scope, update)`:
  - `syscall.Flock` заменяется на `fl := flock.New(path + ".lock")`, `fl.Lock()` + `defer fl.Unlock()` (без прямого `syscall`).
- В `(p position) save(path string)`:
  - Данные сериализуются в `[]byte` (`json.Marshal` + `\n`).
  - Ручная связка `os.CreateTemp` / `Sync` / `Close` / `os.Rename` заменяется на `renameio.WriteFile(path, data, 0o600)`.

### Генерация конфигов и правил (`cmd/ctx-agent/init.go`, `cmd/ctx-agent/setup.go`)

- `atomicWriteFile(path string, data []byte, perm os.FileMode)` в `cmd/ctx-agent/init.go` (используемая в `init.go` и `setup.go`) переводится на:
  1. `os.MkdirAll(filepath.Dir(path), 0o755)`
  2. `renameio.WriteFile(path, data, perm)`
- Сохраняются права доступа `perm`, fsync временного файла, автоматическая уборка временного файла при сбое и атомарная замена целевого файла в той же файловой системе.

---

## 4. Мультиязычный AST Test-Weakening Guard (`gotreesitter`)

### Поддерживаемые языки и файлы

В `internal/gitcheck/testguard.go` проверка расширения файла выносится в `classifyTestFile(path string) testLang`:

- `langGo`: `*_test.go` — существующий анализатор `go/ast` без регрессий.
- `langTS`: `*.test.ts`, `*.spec.ts` -> `grammars.TypescriptLanguage()`.
- `langTSX`: `*.test.tsx`, `*.spec.tsx` -> `grammars.TsxLanguage()`.
- `langJS`: `*.test.js`, `*.spec.js`, `*.test.jsx`, `*.spec.jsx`, `*.test.mjs`, `*.spec.mjs`, `*.test.cjs`, `*.spec.cjs` -> `grammars.JavascriptLanguage()`.
- `langPython`: базовое имя `test_*.py` или `*_test.py` -> `grammars.PythonLanguage()`.

Оба метода (`CheckTestWeakening` для диапазона коммитов и `CheckWorktreeTestWeakening` для рабочего дерева + untracked файлов) используют `classifyTestFile(path) != langNone`.

### Парсинг и анализ через `gotreesitter` (`internal/gitcheck/testguard_treesitter.go`)

- Для каждого языка `*gotreesitter.Language` загружается один раз (`sync.Once`), а `*gotreesitter.Parser` создаётся на вызов (или пулируется через `sync.Pool`), обеспечивая безопасность под `-race`.
- Проверка ошибок парсинга: если `tree == nil || tree.RootNode() == nil || tree.RootNode().HasError()` — возвращается ошибка (fail-closed: синтаксически битый тест нельзя «протащить» как чистый).
- **Игнорирование строк и комментариев**: обход идёт строго по синтаксическим узлам (`call_expression`, `function_definition`, `decorated_definition`, `assert_statement`, `member_expression`/`attribute`), пропуская `comment`, `string`, `template_string`, `string_fragment` и прочие литеральные узлы. Поэтому упоминания `expect(`, `test.skip(`, `assert ` или `pytest.skip(` внутри строк и комментариев никогда не считаются тестами, пропусками или проверками.

#### Правила TypeScript / TSX / JavaScript
- **Тестовые блоки**: вызовы `test(name, fn)` / `it(name, fn)` (а также `test.only`/`it.only`, `test.each(...)`/`it.each(...)` — опционально, с квалификацией вложенных `describe(name, ...)` -> `describeName > testName`). Если имена дублируются в одном файле, добавляется порядковый суффикс для детерминированного сопоставления.
- **Пропуски (`test_skipped`)**:
  - Замена `test(...)`/`it(...)` на `test.skip(...)`, `it.skip(...)`, `xit(...)`, `xtest(...)`, `test.todo(...)`, `it.todo(...)`.
  - Оборачивание существующего теста в `describe.skip(...)` или `xdescribe(...)` (помечает все вложенные тесты как пропущенные).
  - Вызов `t.skip()` / `ctx.skip()` / `this.skip()` внутри тела теста.
- **Подсчёт утверждений (`assertions_reduced`)**:
  - `expect(...)` (включая цепочки `expect(x).toBe(...)`, `expect(x).not.toContain(...)` — считается сам вызов `expect(...)` или терминальный матчер, согласованно между `before` и `after`).
  - `assert(...)`, `assert.equal(...)`, `assert.strictEqual(...)`, `assert.deepStrictEqual(...)`, `assert.ok(...)`, `assert.throws(...)`, `assert.rejects(...)`, `assert.match(...)` и другие методы `assert.*`.

#### Правила Python
- **Тестовые функции**: `function_definition` с именем `test_*` на верхнем уровне или внутри `class Test*` (квалифицированное имя `ClassName.test_name`), включая `async def test_*`.
- **Пропуски (`test_skipped`)**:
  - Декораторы на функции или содержащем классе: `@pytest.mark.skip`, `@pytest.mark.skipif(...)`, `@unittest.skip(...)`, `@unittest.skipIf(...)`, `@unittest.skipUnless(...)`, `@skip(...)`.
  - Вызовы в теле теста: `pytest.skip(...)`, `self.skipTest(...)`, `unittest.SkipTest(...)` (в `raise`).
- **Подсчёт утверждений (`assertions_reduced`)**:
  - Узлы `assert_statement` (`assert expr`).
  - Вызовы `self.assert*` (`assertEqual`, `assertTrue`, `assertRaises`, и т.д.).
  - Вызовы `pytest.raises(...)`, `pytest.warns(...)`, `pytest.fail(...)`.

### Сопоставление `before` и `after`

Используется та же модель `testFuncSummary` и те же три вида нарушений (`test_deleted`, `test_skipped`, `assertions_reduced`), сортировка `sortTestWeakeningFindings` и SHA-256 `ComputeTestWeakeningDigest`, что гарантирует полную совместимость с L3 waiver-механизмом (`test-guard:<digest>`) в `internal/desk/testguard.go` и CLI `ctx-agent test-guard`.

---

## 5. План верификации

1. **R1 (`internal/security/`, `internal/desk/`, `internal/hook/`)**:
   - `go test -race ./internal/security/... ./internal/hook/... ./internal/desk/...`
   - Проверить обнаружение реальных паттернов секретов (GitHub PAT `ghp_...`, AWS Access Key `AKIA...`, PEM private key), отсутствие сырых секретов в ошибках/ответах, отсутствие ложных срабатываний на обычном тексте и существующих фикстурах.
2. **R2 (`gofrs/flock` + `renameio/v2`)**:
   - `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...`
   - Проверить конкурентную сериализацию `FastForward`, отмену контекста при занятом `<git-common-dir>/ctx-merge.lock`, атомарную запись и конкурентные обновления в `cursor_test.go`, `setup_test.go`, `init_test.go`.
3. **R3 (`gotreesitter` AST Test-Weakening Guard)**:
   - `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...`
   - Проверить кейсы для Go, TS/TSX, JS и Python: удаление теста, добавление `.skip`/`@pytest.mark.skip`/`pytest.skip`, уменьшение числа `expect`/`assert`, отсутствие ложных срабатываний на `expect(...)`/`assert`/`skip` внутри строковых литералов и комментариев, fail-closed при синтаксической ошибке.
4. **Общая валидация**:
   - `ctx-agent spec validate security-gitleaks-flock-gotreesitter`
   - `go test -race ./...`

# Архитектурный дизайн: Kong CLI, бесконтактный 3-way merge, merge-sync и Почта

## 1. Зависимости и версии

- `github.com/alecthomas/kong v1.17.0` (кеширована локально, без CGO).

---

## 2. R1: Декларативный рефакторинг CLI на Kong (`cmd/ctx-agent/`)

### Структура файлов

Монолитный `cmd/ctx-agent/main.go` (627 строк) разделяется на:
- `cmd/ctx-agent/main.go`: точка входа `main()`, обработка `signal.NotifyContext`, `hookExitError`, компактная функция `run(ctx, args, in, out)` для in-process вызовов из тестов.
- `cmd/ctx-agent/cli.go`: корневая структура `CLI` с глобальным флагом `Port int` (`default:"8791"`) и тегами Kong `cmd:""` для всех подкоманд (`inbox`, `watch`, `ack`, `review`, `brief`, `init`, `setup`, `doctor`, `worktree`, `spec`, `adr`, `arch`, `context`, `next`, `show`, `thread`, `search`, `proposal`, `ask`, `critical`, `progress`, `plan`, `check`, `start`, `check-write`, `test-guard`, `stop`, `submit`, `consult`, `handoff`, `wait`, `hook`, и в R2 — `merge-sync`), а также контекст выполнения `cliContext{ctx, in, out, client}`.
- `cmd/ctx-agent/cmd_read.go`: обработчики read-only команд (`brief`, `show`, `next`, `thread`, `review`, `search`).
- `cmd/ctx-agent/cmd_write.go`: обработчики write-команд (`proposal`, `progress`, `ask`, `critical`, `plan`, `start`, `stop`, `submit`) и валидация `stdin`/`-body -`/`-evidence -`.

### Критические инварианты обратной совместимости

1. **Префикс `ctx agent`**: сохраняется обработка `args[0] == "agent"` и проверка `filepath.Base(os.Args[0]) == "ctx"` до передачи аргументов в Kong.
2. **Нормализация однодефисных Go-флагов**:
   - Существующие скрипты и тесты вызывают `ctx-agent -port 8791 wait -letter 22 -timeout 50ms`, `plan CTX-102 -rev 12 -row "..." -path "..."`, `worktree audit -stale-after 72h -prune`, `hook -harness agy -event pre_tool`.
   - По умолчанию Kong трактует `-port` как цепочку коротких флагов `-p -o -r -t`.
   - Перед вызовом `parser.Parse(...)` применяется детерминированный нормализатор `normalizeLegacyFlags(args []string) []string`:
     - Преобразует токены вида `-<name>` и `-<name>=<val>` (где `<name>` имеет длину `>= 2` и начинается с латинской буквы, например `-port`, `-rev`, `-stale-after`, `-jira-body`, `-reply-to`, `-max-func-lines`) в `--<name>` / `--<name>=<val>`.
     - НЕ трогает `-` (значение stdin для `-body -` / `-evidence -`), `-h`, `--help`, отрицательные числа (например `-1`), и останавливает преобразование после `--`.
     - Если предыдущий токен — флаг, принимающий значение (например `-body`, `-title`, `-text`, `-reason`), и текущий токен является его значением (например `-body -foo`), учитывается контекст значения, чтобы не искажать пользовательские строки.
3. **Упорядоченная группировка флагов `plan`**:
   - В `plan CTX-N -rev N -row A -path p1 -source 1 -depends R1 -input CTX-1:R1 -check S1 -row B -path p2` позиция `-path`/`-source`/`-depends`/`-input`/`-check` относительно предшествующего `-row` определяет, к какому критерию они относятся (`-path` до первого `-row` обязан возвращать ошибку!).
   - Для `PlanCmd` используется `kong.Passthrough` (или упорядоченный `BeforeApply`/кастомный сканер токенов внутри `PlanCmd.Run`), сохраняющий точный порядок парсинга `-row` и привязанных к нему флагов.
4. **Без `os.Exit` внутри `run()`**:
   - Парсер создаётся с `kong.Exit(func(int) {})` и `kong.Writers(out, io.Discard)`, чтобы все unit-тесты, вызывающие `run(ctx, args, in, out)`, получали обычную `error` (или текст `usage` на `-h`/`--help`), а `main()` централизованно транслировал `hookExitError` в точный код выхода.
5. **Сохранение JSON-контракта**:
   - Если команда возвращает одновременно `result != nil` и `err != nil` (например `test-guard` или `check-write`), JSON по-прежнему печатается в `out` до возврата ошибки.

---

## 3. R2: Бесконтактное 3-way слияние, сворачивание веток, `request_sync` и `merge-sync`

### 3.1. Расширение `internal/gitcheck/integration.go`

В `Integration` добавляются поля:
```go
type Integration struct {
    // ... существующие поля ...
    MergeMode string   `json:"mergeMode,omitempty"` // "fast_forward" | "three_way"
    Conflicts []string `json:"conflicts,omitempty"` // отсортированный список конфликтующих путей
}
```

Логика `Repository.Integrations(ctx, pending, blocked)` при обработке каждого `sha`:
1. После получения `commits := strings.Fields(rev-list --topo-order --max-count=4097 sha ^head --)`:
   - Как для fast-forward, так и для разошедшейся ветки (`!r.Contains(ctx, head, sha)`), сначала проверяется **каждый** коммит `id` в `commits`:
     - если `blocked[id] != ""` — добавляется предупреждение `blocked[id]`;
     - если `pending[id] == nil` — добавляется предупреждение `"В ветке есть коммит без подтверждённой приёмки ..."`.
   - Если все входящие коммиты приняты и не заблокированы:
     - `entry.Commits = commits` устанавливается **всегда** (и для fast-forward, и для разошедшейся ветки!), благодаря чему последующий цикл дедупликации по `covered[id]` сворачивает все промежуточные принятые коммиты разошедшейся ветки в **одну** карточку (вместе со всеми связанными задачами `entry.Tasks`).
     - Если `r.Contains(ctx, head, sha)`:
       - `entry.MergeMode = "fast_forward"`.
     - Иначе (целевая ветка ушла вперёд):
       - Вызывается read-only предпроверка `r.mergeTreeReadOnly(ctx, head, sha)` (уже реализованная в `internal/gitcheck/divergence.go` с одноразовым `GIT_OBJECT_DIRECTORY` + `alternates` и отключёнными merge drivers / filters!).
       - Если статус `DivergenceNonFastForward` (чистое 3-way слияние без конфликтов):
         - `entry.MergeMode = "three_way"`.
         - Предупреждения не добавляются -> в `internal/desk/integrations.go` карточка получает `CanMerge = true` (если `CheckTarget(ctx) == nil`).
       - Если статус `DivergenceConflict`:
         - `entry.Conflicts = conflicts` (отсортированный непустой список путей).
         - Добавляется предупреждение с перечнем/счётчиком конфликтов и рекомендацией `ctx-agent merge-sync`.
         - `CanMerge` остаётся `false`, а `entry.Commits = commits` сохраняет свёртку промежуточных коммитов!
       - Если `merge-tree` вернул ошибку (например, несвязанные истории без общего `merge-base` или таймаут):
         - fail-closed предупреждение `"История целевой ветки разошлась с принятой версией. Требуется сверка."`, `CanMerge = false`.

### 3.2. Бесконтактный 3-way merge (`internal/gitcheck/merge_threeway.go`)

Добавляется метод `(r Repository) Integrate(ctx context.Context, plan Integration) error` (и `(r Repository) MergeThreeWay(ctx context.Context, plan Integration) error`), сохраняя существующий `FastForward(ctx, plan)` для обратной совместимости:

1. Захватывается кросс-worktree блокировка `unlock, err := r.acquireMergeLock(ctx)` (`<git-common-dir>/ctx-merge.lock`), `defer unlock()`.
2. Внутри блокировки заново проверяются:
   - `r.checkTips(ctx, plan)` (`refs/heads/<target> == plan.TargetHead`, `refs/heads/<source> == plan.SHA`, прямые ссылки без symref, целевая ветка не открыта ни в одном worktree!).
   - `--is-shallow-repository == false`.
   - `rev-list --topo-order --max-count=4097 plan.SHA ^plan.TargetHead --` в точности равен `plan.Commits`.
3. Если `r.Contains(ctx, plan.TargetHead, plan.SHA)`:
   - Выполняется `r.updateTarget(ctx, plan)` (быстрый fast-forward без нового коммита).
4. Иначе (если `plan.MergeMode == "three_way"`):
   - Выполняется `git merge-tree --write-tree --name-only --no-messages -z <targetHead> <sourceSHA>` в реальном object store (с `-c core.hooksPath=/dev/null`, `-c core.fsmonitor=false`, и отключением `merge.*.driver` / `filter.*` через `-c key=`, чтобы исключить выполнение произвольного кода из конфига репозитория!).
   - Если `merge-tree` возвращает ненулевой код (конфликт или ошибка) — немедленный fail-closed возврат ошибки без изменения веток.
   - Извлекается `treeOID` (40-символьный hex до первого `\x00`).
   - Создаётся merge-коммит с ДВУМЯ родителями:
     `git commit-tree <treeOID> -p <targetHead> -p <sourceSHA> -m "CTX: merge <source> into <target>"`
     (если `user.name`/`user.email` не заданы в окружении, передаются детерминированные `-c user.name=CTX Desk -c user.email=ctx-desk@local`).
   - Атомарно обновляется `refs/heads/<target>` с проверкой `refs/heads/<source>`:
     `git update-ref --stdin --no-deref -m "CTX: 3-way merge <source>"`
     ```
     start
     verify refs/heads/<source> <sourceSHA>
     update refs/heads/<target> <mergeSHA> <targetHead>
     prepare
     ```
     Затем повторный `r.checkTips(ctx, plan)` (если изменилось — `abort`), затем `commit`.
   - Рабочее дерево и индекс ни одного checkout не затрагиваются.
   - Поскольку `<sourceSHA>` — второй родитель `<mergeSHA>`, для **каждого** принятого коммита в `plan.Commits` выполняется `git merge-base --is-ancestor <sha> refs/heads/<target>`, поэтому `observeGit` автоматически записывает L0-подтверждения в `git_proof`!

В `internal/desk/merge.go`:
- `mergeReviewed` вызывает `repo.Integrate(ctx, plan)` (поддерживая и `fast_forward`, и `three_way`).
- Ответ `POST /api/git/merge` сохраняет поля `{"merged": true, "verified": verified}` и дополнительно включает `"mode": plan.MergeMode` (обратно совместимо).

### 3.3. Действие `request_sync` в `internal/desk/` (`sync.go`, `work.go`)

В `Command` добавляются поля:
```go
Source      string        `json:"source,omitempty"`
Target      string        `json:"target,omitempty"`
Conflicts   []string      `json:"conflicts,omitempty"`
Tasks       []string      `json:"tasks,omitempty"`
SyncItems   []SyncRequest `json:"sync_items,omitempty"`
```
где `SyncRequest` описывает один заблокированный элемент слияния (`Source`, `Target`, `SHA`, `Conflicts`, `Tasks`).

`Action: "request_sync"` в `work.apply`:
- Поддерживает как одиночный вызов (одна карточка с кнопкой «Отправить агенту»), так и пакетный вызов через `SyncItems` (кнопка «Отправить все» в одной `rev`-транзакции).
- Для каждой указанной задачи (`CTX-N` или UUID):
  - Проверяет, что задача существует, относится к текущему проекту и находится в состоянии `merge_due`.
  - Валидирует `Source`, `Target` и пути в `Conflicts` (ограничение размера, отсутствие NUL-байтов).
  - Создаёт не-приватное письмо задачи (`sender = 'Вы'`, `status = 'linked'`, `private = false`, привязка в `message_task`) с темой `Синхронизация ветки <source> с <target>` и структурированным телом:
    - ветка-источник, целевая ветка, принятый SHA;
    - нумерованный/маркированный список конфликтующих файлов (если `len(conflicts) > 0`);
    - команда для агента: `ctx-agent merge-sync` (и после разрешения конфликтов `git add ... && ctx-agent merge-sync --continue`).
- Возвращает `actionResult` с количеством/ID созданных писем и увеличивает `desk_meta.rev` (и уведомляет `notifier`).

### 3.4. CLI-команда `ctx-agent merge-sync` (`cmd/ctx-agent/merge_sync.go`)

Сигнатура в Kong:
```
ctx-agent merge-sync [--continue | --abort] [--target BRANCH] [--dir PATH]
```

Поведение:
1. Определяет корень Git worktree (`git rev-parse --show-toplevel`) и текущую ветку (`git symbolic-ref --short HEAD`). Отклоняет detached HEAD и запрещает запускать `merge-sync` на самой целевой ветке.
2. Проверяет взаимоисключимость `--continue` и `--abort`.
3. **Обычный режим** (без флагов):
   - Определяет целевую ветку: `--target`, либо из активного запуска/задачи в `ctx-desk` (если доступен), либо `main`.
   - Проверяет отсутствие незавершённого merge (`git rev-parse -q --verify MERGE_HEAD`) и чистоту рабочего дерева (`git status --porcelain`).
   - Выполняет `git merge --no-edit <target>`.
   - При успехе (exit 0): возвращает JSON `{"status":"synced","branch":"...","target":"...","head":"<newSHA>"}`.
   - При конфликте (exit 1 и `MERGE_HEAD` существует): собирает `git diff --name-only --diff-filter=U` и возвращает JSON `{"status":"conflict","branch":"...","target":"...","conflicts":[...],"next":"Разрешите конфликты, выполните git add и ctx-agent merge-sync --continue"}` с ненулевой ошибкой.
4. **Режим `--continue`**:
   - Проверяет, что `MERGE_HEAD` существует.
   - Проверяет, что unmerged файлов не осталось (`git diff --name-only --diff-filter=U` пуст).
   - Сканирует все изменённые/индексированные текстовые файлы (пропуская бинарные файлы по NUL-байту в первых 8 КиБ) на остаточные маркеры конфликта в начале строки (`<<<<<<<`, `=======`, `>>>>>>>`, а также diff3 `|||||||`). При обнаружении маркеров отказывается коммитить и возвращает JSON `{"status":"conflict_markers","marker_files":["path:line",...]}` с ошибкой!
   - Выполняет `git commit --no-edit` и возвращает JSON `{"status":"synced","branch":"...","target":"...","head":"<newSHA>"}`.
5. **Режим `--abort`**:
   - Проверяет наличие `MERGE_HEAD`, выполняет `git merge --abort` и возвращает JSON `{"status":"aborted","branch":"...","head":"<headSHA>"}`.

---

## 4. R3: Обновление Mail UI (`web/src/`, `web/test/`, `internal/desk/ui/`)

1. **`web/src/model.ts`**:
   - В `Integration` добавляются `mergeMode?: "fast_forward" | "three_way"` и `conflicts?: string[]`.
2. **`web/src/merge.ts`**:
   - Экспортируется предикат `needsSync(g: MergeGroup): boolean` (не смержено, `!canMerge`, и есть `conflicts?.length` или предупреждение о расхождении истории) и вспомогательная функция `syncableMergeGroups(groups: MergeGroup[]): MergeGroup[]`.
   - `mergeTitle` сохраняет корректный заголовок для объединённых конфликтных карточек.
3. **`web/src/merge-mail.tsx`**:
   - Для `plan.mergeMode === "three_way"` в тексте карточки и диалоге подтверждения явно указывается бесконтактное 3-way слияние (создаётся merge-коммит с двумя родителями, рабочий checkout и индекс не изменяются).
   - При наличии `plan.conflicts?.length` рендерится блок `<ul className="git-conflicts">` с каждым конфликтующим файлом в `<code>` и подсказкой `ctx-agent merge-sync`.
   - Добавляется опциональный проп `onRequestSync?: () => void`: для заблокированных разошедшихся карточек показывается кнопка **«Отправить агенту»** (`disabled={busy}`).
4. **`web/src/inbox.tsx` и `web/src/style.css`**:
   - В `inbox.tsx` реализуются обработчики `requestSync(group)` и `requestSyncAll(groups)`, отправляющие `POST /api/action` с `action: "request_sync"`, `rev: state.data.rev` и актуальными полями карточек.
   - Когда в почте есть 2 и более заблокированных разошедшихся Git-карточек (или в панели очереди Git-слияний), отображается кнопка **«Отправить все»**, отправляющая пакетный `request_sync` за один клик.
   - Пересобираются `internal/desk/ui/app.js` и `internal/desk/ui/style.css` через `bun run build` в каталоге `web/`.

---

## 5. План верификации

1. **R1 (Kong CLI)**:
   - `go test -race ./cmd/ctx-agent/...`
   - Проверить все существующие тесты (`main_test.go`, `workflow_test.go`, `hook_test.go`, `inbox_test.go`, `worktree_test.go`, `catalog_test.go`, `test_guard_test.go`) + новые тесты `cli_test.go` на однодефисные/двухдефисные флаги, `ctx agent`, `-h`, упорядоченные `-row`/`-path`, коды возврата.
2. **R2 (3-way merge + `request_sync` + `merge-sync`)**:
   - `go test -race ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...`
   - Тесты на: чистый бесконтактный 3-way merge с проверкой двух родителей и L0 `git_proof`; конфликтный 3-way merge со свёрткой промежуточных коммитов и точным списком `conflicts`; отказ при грязном/открытом target worktree и при гонке под `flock`; `request_sync` (одиночный и batch) и доставку письма в inbox агента; `ctx-agent merge-sync` (чистое слияние, конфликт, отказ `--continue` при остаточных маркерах `<<<<<<<`, успешный `--continue` после очистки, `--abort`).
3. **R3 (Mail UI)**:
   - В `web/`: `bun test` и `bun run build` (проверить обновление `internal/desk/ui/app.js` и `internal/desk/ui/style.css`).
   - В корне: `go test -race ./internal/desk/...` и `ctx-agent spec validate kong-cli-and-contactless-three-way-merge`.

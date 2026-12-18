---
task: CTX-151
adrs:
  - ADR-0001
  - ADR-0003
  - ADR-0004
  - ADR-0005
---
# Единый детектор секретов gitleaks/v8, блокировки gofrs/flock + renameio/v2 и мультиязычный AST Test-Weakening Guard

## Why

Три критических защитных контура харнесса опираются либо на неполные самописные механизмы, либо покрывают только часть стека:

1. **Защита от утечки секретов**: `internal/hook/secrets.go` проверяет только имена файлов и glob-шаблоны (`.env`, `*.pem`, `id_rsa`), но не сканирует реальные значения секретов (API-ключи, токены, приватные ключи) в аргументах PreToolUse, поисковых запросах `ctx-desk`, заметках, письмах и MCP-вызовах (`sdd_propose_note`, `sdd_search_context`).
2. **Блокировки и атомарная запись файлов**: кросс-worktree блокировка слияния в `internal/gitcheck/fastforward.go` и блокировка курсора чтения в `cmd/ctx-agent/cursor.go` используют низкоуровневый `syscall.Flock` с самописным циклом опроса, а запись курсоров (`cursor.go`) и конфигов (`init.go`/`setup.go`) вручную реализует `os.CreateTemp` + `os.Rename` без стандартизированной атомарной замены.
3. **Контроль ослабления тестов**: `internal/gitcheck/testguard.go` разбирает через `go/ast` только файлы `*_test.go`, оставляя без AST-защиты фронтенд-тесты на TypeScript/TSX/JavaScript (`web/test/*.test.tsx`, `*.test.ts`, `*.spec.*`) и тесты на Python (`test_*.py`, `*_test.py`).

Замена самописных эвристик проверенными библиотеками (`gitleaks/v8`, `gofrs/flock`, `google/renameio/v2`, `odvcencio/gotreesitter`) закрывает все три пробела без внешних runtime-зависимостей и CGO.

## What Changes

- **Единый детектор секретов (`internal/security/`)**:
  - Подключается `github.com/zricethezav/gitleaks/v8 v8.30.1`.
  - Создаётся пакет `internal/security/` с переиспользуемым детектором (однократная инициализация правил через `sync.Once`, потокобезопасное сканирование `ScanString` / `HasSecrets` / `Redact`, без вывода и логирования сырых секретов).
  - Детектор интегрируется в `internal/desk/` (поиск `search.go`, MCP `mcp.go`, заметки `seed.go`, переписка и уточнения `work.go`, `question.go`) и в `internal/hook/` (`PreToolUse`: команды оболочки и содержимое записываемых данных поверх существующей проверки путей/glob).
- **Блокировки и атомарные файлы (`gofrs/flock` + `renameio/v2`)**:
  - Подключаются `github.com/gofrs/flock v0.13.2` и `github.com/google/renameio/v2 v2.0.2`.
  - `internal/gitcheck/fastforward.go` переводит `<git-common-dir>/ctx-merge.lock` на `gofrs/flock` (`TryLockContext`) с корректной обработкой отмены контекста на macOS/Linux.
  - `cmd/ctx-agent/cursor.go` переводит блокировку позиции чтения на `gofrs/flock`, а сохранение курсора — на `renameio/v2`.
  - `cmd/ctx-agent/init.go` и `cmd/ctx-agent/setup.go` переводят `atomicWriteFile` на `renameio/v2`.
- **Мультиязычный AST Test-Weakening Guard (`gotreesitter`)**:
  - Подключается `github.com/odvcencio/gotreesitter v0.59.0`.
  - `internal/gitcheck/testguard.go` (и `testguard_treesitter.go`) расширяется AST-анализом TypeScript/TSX/JavaScript (`test`/`it`, `*.skip`/`xit`/`xtest`/`*.todo`, `expect`/`assert`) и Python (`def test_*`, `@pytest.mark.skip*`/`@unittest.skip*`/`pytest.skip`/`self.skipTest`, `assert`/`self.assert*`/`pytest.raises`) с игнорированием комментариев и строковых литералов, сохраняя `go/ast` для Go.

## Impact

Изменения затрагивают компоненты C4 `gitcheck`, `desk`, `agent`, новый внутренний пакет `internal/security/` и `internal/hook/`, а также `go.mod` / `go.sum`. Схема PostgreSQL, веб-интерфейс Почты и формат существующих CLI-команд не изменяются.

Поведение полностью обратно совместимо для обычных текстов и корректных тестов: правила `gitleaks/v8` срабатывают только на структурированные секреты (ключи, токены, PEM-блоки), а `gotreesitter` анализирует реальные узлы AST и не даёт ложных срабатываний на строковые литералы и комментарии.

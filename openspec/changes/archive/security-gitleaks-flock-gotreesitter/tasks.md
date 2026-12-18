# Задачи реализации

## R1: Единый детектор секретов `internal/security/` на `gitleaks/v8` и интеграция в `desk` и `hook`

- [ ] Подключить `github.com/zricethezav/gitleaks/v8 v8.30.1` в `go.mod` и `go.sum`.
- [ ] Создать пакет `internal/security/` (`detector.go`, `detector_test.go`) с однократной инициализацией детектора через `sync.Once`, потокобезопасными `ScanString` / `HasSecrets` / `Redact` и маскированием без вывода сырых секретов.
- [ ] Подключить `internal/security` в `internal/desk/search.go`, `internal/desk/mcp.go`, `internal/desk/work.go`, `internal/desk/question.go`, `internal/desk/seed.go` для блокировки секретов в поиске, заметках, письмах и MCP (`sdd_propose_note`, `sdd_search_context`) и маскирования утечек в результатах поиска.
- [ ] Подключить `internal/security` в `internal/hook/` (`protocol.go`, `secrets.go`, `policy.go`, `lifecycle.go`) для блокировки секретов в командах и содержимом инструментов на этапе `PreToolUse` поверх проверки путей и glob-шаблонов.
- [ ] Добавить тесты в `internal/security/detector_test.go`, `internal/desk/secret_guard_test.go`, `internal/desk/search_test.go`, `internal/desk/mcp_test.go` и `internal/hook/*_test.go` и прогнать `go test -race ./internal/security/... ./internal/desk/... ./internal/hook/...`.

## R2: Блокировки `gofrs/flock` и атомарная запись `google/renameio/v2`

- [ ] Подключить `github.com/gofrs/flock v0.13.2` и `github.com/google/renameio/v2 v2.0.2` в `go.mod` и `go.sum`.
- [ ] Перевести кросс-worktree блокировку `<git-common-dir>/ctx-merge.lock` в `internal/gitcheck/fastforward.go` с `syscall.Flock` на `gofrs/flock` (`TryLockContext`) с поддержкой отмены контекста.
- [ ] Перевести блокировку и запись курсоров чтения в `cmd/ctx-agent/cursor.go` на `gofrs/flock` и `renameio/v2`.
- [ ] Перевести `atomicWriteFile` в `cmd/ctx-agent/init.go` (используемую в `init.go` и `setup.go`) на `renameio/v2`.
- [ ] Обновить и дополнить тесты в `internal/gitcheck/fastforward_test.go`, `cmd/ctx-agent/cursor_test.go`, `cmd/ctx-agent/setup_test.go` и прогнать `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...`.

## R3: Мультиязычный AST Test-Weakening Guard на `odvcencio/gotreesitter`

- [ ] Подключить `github.com/odvcencio/gotreesitter v0.59.0` в `go.mod` и `go.sum`.
- [ ] Создать `internal/gitcheck/testguard_treesitter.go` с AST-анализаторами TypeScript/TSX/JavaScript (`test`/`it`, `.skip`/`xit`/`xtest`/`describe.skip`/`todo`, `expect`/`assert`) и Python (`def test_*`, `@pytest.mark.skip*`/`@unittest.skip*`/`pytest.skip`/`self.skipTest`, `assert`/`self.assert*`/`pytest.raises`), игнорирующими комментарии и строковые литералы и работающими fail-closed при ошибках синтаксиса.
- [ ] Подключить классификатор поддерживаемых тестовых файлов (Go, TS/TSX, JS/JSX, Python) в `internal/gitcheck/testguard.go` для обоих режимов (`CheckTestWeakening` и `CheckWorktreeTestWeakening`).
- [ ] Добавить тесты в `internal/gitcheck/testguard_test.go` на удаление тестов, добавление skip, уменьшение проверок, отсутствие ложных срабатываний на строковые литералы и комментарии для TS/JS и Python, а также проверить `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...` и `ctx-agent spec validate security-gitleaks-flock-gotreesitter`.

## Утверждённые пути записи

- **R1**: `openspec/changes/security-gitleaks-flock-gotreesitter/`, `go.mod`, `go.sum`, `internal/security/`, `internal/desk/search.go`, `internal/desk/search_test.go`, `internal/desk/mcp.go`, `internal/desk/mcp_test.go`, `internal/desk/work.go`, `internal/desk/question.go`, `internal/desk/seed.go`, `internal/desk/secret_guard_test.go`, `internal/hook/protocol.go`, `internal/hook/protocol_test.go`, `internal/hook/secrets.go`, `internal/hook/secrets_test.go`, `internal/hook/policy.go`, `internal/hook/policy_test.go`, `internal/hook/lifecycle.go`, `internal/hook/lifecycle_test.go`
- **R2**: `go.mod`, `go.sum`, `internal/gitcheck/fastforward.go`, `internal/gitcheck/fastforward_test.go`, `cmd/ctx-agent/cursor.go`, `cmd/ctx-agent/cursor_test.go`, `cmd/ctx-agent/init.go`, `cmd/ctx-agent/setup.go`, `cmd/ctx-agent/setup_test.go`
- **R3**: `go.mod`, `go.sum`, `internal/gitcheck/testguard.go`, `internal/gitcheck/testguard_treesitter.go`, `internal/gitcheck/testguard_test.go`

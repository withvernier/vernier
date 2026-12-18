# Задачи

## Реализация

### R1 — AST-анализатор ослабления тестов в `internal/gitcheck/`
Утверждённые пути записи:
- `openspec/changes/ast-test-weakening-guard/`
- `internal/gitcheck/testguard.go`
- `internal/gitcheck/testguard_test.go`

- [ ] Реализовать в `internal/gitcheck/testguard.go` анализатор на чистом `go/ast` (`AnalyzeTestPair`, `CheckTestWeakening`, `CheckWorktreeTestWeakening`), выявляющий `test_deleted`, `test_skipped` и `assertions_reduced` (сокращение в 2+ раза или до 0) с файлами, именами функций, строками, 1-уровневым учётом локальных helper-функций и детерминированным `Digest`.
- [ ] Покрыть все три вида нарушений, рефакторинг, добавление новых тестов и режим рабочей копии юнит-тестами в `internal/gitcheck/testguard_test.go`.

### R2 — Интеграция Test-Weakening Guard в `submit`, фиксация `check_outcome` и L3-подтверждение в `internal/desk/`
Утверждённые пути записи:
- `internal/desk/extensions.sql`
- `internal/desk/state.sql`
- `internal/desk/testguard.go`
- `internal/desk/testguard_test.go`
- `internal/desk/work.go`

- [ ] Добавить в `internal/desk/extensions.sql` и `state.sql` неизменяемую таблицу `test_guard_outcome` и отображение статуса проверки в снимке состояния.
- [ ] Подключить `CheckTestWeakening` в `internal/desk/testguard.go` и `work.go` при `submit`: при нарушении без утверждённого L3 для точного `Digest` сохранять failed `check_outcome` и `test_guard_outcome` без потери при откате и отклонять подачу с указанием файла, функции и строки; при наличии L3 для этого `Digest` разрешать подачу и фиксировать ссылку на решение L3.
- [ ] Покрыть отказ, сохранение failed `check_outcome`, разблокировку через L3 и отказ при смене `Digest` интеграционными тестами в `internal/desk/testguard_test.go`.

### R3 — Подкоманда `ctx-agent test-guard` для локальной проверки и `Stop`-хука
Утверждённые пути записи:
- `cmd/ctx-agent/main.go`
- `cmd/ctx-agent/test_guard.go`
- `cmd/ctx-agent/test_guard_test.go`

- [ ] Добавить подкоманду `ctx-agent test-guard [-base SHA] [-head SHA | -worktree]` в `cmd/ctx-agent/test_guard.go` и `main.go` с JSON-выводом и ненулевым кодом возврата при ослаблении тестов.
- [ ] Добавить тесты CLI в `cmd/ctx-agent/test_guard_test.go`.

## Проверка

- [ ] Прогнать `go test -race ./internal/gitcheck/... ./internal/desk/... ./cmd/ctx-agent/...`.
- [ ] Проверить `ctx-agent spec validate ast-test-weakening-guard`.

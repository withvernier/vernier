## ADDED Requirements

### Requirement: Кросс-worktree блокировка слияния на базе gofrs/flock

Компонент gitcheck SHALL использовать библиотеку `github.com/gofrs/flock` для эксклюзивной блокировки файла `<git-common-dir>/ctx-merge.lock` в `internal/gitcheck/fastforward.go` с поддержкой отмены контекста (`TryLockContext`) и гарантированным освобождением блокировки на macOS и Linux без прямых вызовов `syscall.Flock`.

#### Scenario: Параллельные локальные слияния сериализуются через gofrs/flock

- **WHEN** два параллельных вызова локального слияния выполняются для одного репозитория из разных worktree или горутин
- **THEN** второй вызов ожидает освобождения `<git-common-dir>/ctx-merge.lock` через `gofrs/flock` и выполняет проверку актуальных вершин строго после завершения первого

#### Scenario: Истечение контекста прерывает ожидание занятого merge-lock

- **WHEN** файл `<git-common-dir>/ctx-merge.lock` удерживается другим процессом и контекст вызова отменяется
- **THEN** `TryLockContext` немедленно завершается с ошибкой контекста без утечки файлового дескриптора и без изменения ссылок Git

### Requirement: Мультиязычный AST-контроль ослабления тестов (Go, TypeScript/JavaScript и Python)

Компонент gitcheck SHALL анализировать изменения тестовых файлов Go (`go/ast`), TypeScript/TSX/JavaScript и Python (`github.com/odvcencio/gotreesitter`) в `internal/gitcheck/testguard.go`, выявляя удаление тестов (`test_deleted`), добавление пропусков (`test_skipped`) и сокращение числа утверждений (`assertions_reduced`) без ложных срабатываний на строковые литералы и комментарии.

#### Scenario: Удаление теста, добавление skip или сокращение expect в TypeScript/JavaScript фиксируется по AST

- **WHEN** в тестовом файле `*.test.ts`, `*.test.tsx` или `*.test.js` удаляется блок `test`/`it`, добавляется `test.skip`/`it.skip`/`describe.skip`/`xit`/`test.todo` или уменьшается количество вызовов `expect`/`assert`
- **THEN** `CheckTestWeakening` и `CheckWorktreeTestWeakening` возвращают `passed: false` с точными находками и детерминированным SHA-256 `digest`

#### Scenario: Ослабление Python-тестов выявляется по AST

- **WHEN** в файле `test_*.py` или `*_test.py` удаляется `def test_*`, добавляется декоратор `@pytest.mark.skip`/`@unittest.skip` или вызов `pytest.skip`/`self.skipTest`, либо сокращается число операторов `assert` / вызовов `self.assert*` / `pytest.raises`
- **THEN** анализатор фиксирует соответствующие нарушения `test_deleted`, `test_skipped` или `assertions_reduced`

#### Scenario: Строковые литералы и комментарии не вызывают ложных срабатываний

- **WHEN** в тестовом файле TypeScript/JavaScript или Python удаляются или изменяются комментарии или строковые литералы, содержащие подстроки `expect(`, `test.skip(`, `assert ` или `pytest.skip(`
- **THEN** AST-анализатор `gotreesitter` игнорирует литералы и комментарии и не формирует ложных нарушений

#### Scenario: Синтаксическая ошибка в тестовом файле обрабатывается fail-closed

- **WHEN** изменяемый тестовый файл TypeScript/JavaScript или Python содержит синтаксическую ошибку и дерево разбора `gotreesitter` помечено как ошибочное
- **THEN** проверка завершается ошибкой и не пропускает изменение как валидное

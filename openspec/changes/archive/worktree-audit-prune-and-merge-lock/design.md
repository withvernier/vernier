# Архитектура аудита worktree и блокировки слияния через flock

## Компоненты C4 и границы

- **`gitcheck` (`internal/gitcheck/worktree_ops.go`, `internal/gitcheck/fastforward.go`)**:
  - `worktree_ops.go` (новый файл на `main`) — read-only инспекция `git worktree list --porcelain -z`, проверка чистоты рабочего дерева (`git status --porcelain=v2`), проверка включения `HEAD` в целевую ветку (`merge-base --is-ancestor`), определение возраста последнего коммита/активности, классификатор `ClassifyStaleWorktrees` и функция `PruneSafeWorktrees`.
  - `fastforward.go` — получение пути `<git-common-dir>` через `git rev-parse --path-format=absolute --git-common-dir` и захват эксклюзивной файловой блокировки `syscall.Flock` на `<git-common-dir>/ctx-merge.lock` на всё время проверки вершин и транзакции `git update-ref --stdin` в `FastForward`.
- **`agent` (`cmd/ctx-agent/worktree.go`, `cmd/ctx-agent/main.go`)**:
  - `worktree.go` (новый файл на `main`) — разбор подкоманды `ctx-agent worktree audit [-stale-after 72h] [-prune]`, определение репозитория и целевой ветки, вызов `gitcheck.ClassifyStaleWorktrees` и (при `-prune`) удаление только элементов `SafeToPrune`, сериализация структурированного JSON-отчёта.
  - `main.go` — регистрация подкоманды `worktree` и обновление `usage`.

## Классификатор `ClassifyStaleWorktrees`

Для каждого связанного (linked) worktree из `git worktree list --porcelain -z`:
1. **Основное дерево (main worktree)** и worktree на целевой ветке `r.Branch` всегда пропускаются (никогда не попадают в `SafeToPrune`).
2. **Недоступные / prunable записи** (каталог уже удалён с диска) классифицируются отдельно с явной причиной (`missing_dir`), безопасной для `git worktree prune` только если ветка не заблокирована.
3. **Заблокированные (`locked`)** деревья всегда попадают в `NeedsAttention` с причиной `locked`.
4. **Проверка состояния дерева**: выполняется `git -C <wt> status --porcelain=v2 --untracked-files=normal` (с отключёнными фильтрами и хуками `core.hooksPath=/dev/null`). Если есть любые изменённые, индексированные или неотслеживаемые файлы (`dirty == true`) — строго `NeedsAttention` с причиной `dirty`.
5. **Проверка слияния**: проверяется `r.Contains(ctx, headSHA, targetHeadSHA)` (`git merge-base --is-ancestor <head> <target>`). Если коммит `HEAD` не входит в целевую ветку (`merged == false`) — строго `NeedsAttention` с причиной `unmerged`.
6. **Проверка порога `staleAfter`** (по умолчанию `72h`): вычисляется возраст последнего коммита/изменения worktree (максимум между временем коммита `HEAD` и mtime каталога/файлов статуса). Если возраст меньше `staleAfter`, дерево считается активным (`active`, не попадает в `SafeToPrune`). Если `staleAfter == 0` (например, в тестах или при явном `-stale-after 0s`), порог возраста не блокирует классификацию чистых смерженных деревьев.
7. В **`SafeToPrune`** попадают ТОЛЬКО связанные незаблокированные worktree, которые одновременно:
   - чистые (`!dirty`);
   - полностью смерженные в целевую ветку (`merged`);
   - старше порога `staleAfter` (или `staleAfter <= 0`);
   - не совпадают с текущим рабочим каталогом вызывающего процесса.
8. В **`NeedsAttention`** попадают устаревшие (или проблемные) worktree, у которых `dirty`, `unmerged`, `locked` или ошибка чтения состояния (fail-closed: любая ошибка проверки Git переводит дерево в `NeedsAttention`, но никогда в `SafeToPrune`).

## Безопасное удаление (`-prune`)

- Выполняется `git worktree remove <path>` БЕЗ флага `--force` для каждого дерева из `SafeToPrune` (повторная проверка чистоты непосредственно перед удалением и отказ при гонке).
- Ветка удаляется опционально только через безопасный `git branch -d <branch>` (никогда `-D`), если она больше не привязана ни к одному worktree.
- Результат возвращает списки `safe_to_prune`, `needs_attention`, `pruned` и `errors` (частичная ошибка на одном дереве не скрывает отчёт по остальным).

## Кросс-worktree блокировка `flock` в `FastForward`

1. Перед проверкой вершин (`checkTips`) в `FastForward` вычисляется общий каталог Git: `git rev-parse --path-format=absolute --git-common-dir` (единый для основного репозитория и всех linked worktrees).
2. Открывается файл `<git-common-dir>/ctx-merge.lock` с правами `0600` (`O_CREATE|O_RDWR`).
3. Захватывается эксклюзивная блокировка `syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)` в цикле с коротким ожиданием (например, 20ms) и проверкой `ctx.Done()`, чтобы уважать таймаут/отмену контекста без зависания горутины.
4. После захвата выполняется вся последовательность `FastForward`: проверка `checkTips`, валидация цепочки коммитов, транзакция `git update-ref --stdin`.
5. В `defer` гарантированно вызываются `syscall.Flock(fd, syscall.LOCK_UN)` и `f.Close()`. Сам lock-файл не удаляется (`unlink` ломает взаимное исключение на inode при параллельных открытиях!).

## Граничные случаи

- **Запуск `audit -prune` изнутри worktree, который сам является кандидатом**: текущий каталог (`cwd`) защищён и не удаляется.
- **Detached HEAD в worktree**: проверяется `merge-base --is-ancestor <HEAD> <target>` и чистота; если `HEAD` не в целевой ветке — `NeedsAttention` (`unmerged`).
- **Параллельные `FastForward` с одним `TargetHead`**: первый успешно двигает ветку, второй после освобождения `flock` перечитывает вершины в `checkTips` и чисто получает ошибку устаревшей вершины ветки без повреждения refs.
- **Таймаут ожидания `flock`**: при занятой блокировке дольше контекста возвращается понятная ошибка таймаута, а не дедлок.

## План проверки

1. Тесты в `internal/gitcheck/worktree_ops_test.go`:
   - репозиторий с 3 связанными worktree: (1) смерженное чистое, (2) грязное (с незакоммиченным изменением/untracked файлом), (3) несмерженное (с новым коммитом);
   - `ClassifyStaleWorktrees` помещает в `SafeToPrune` только (1), а (2) и (3) — в `NeedsAttention` с причинами `dirty` и `unmerged`;
   - `PruneSafeWorktrees` удаляет строго (1) и оставляет (2) и (3) нетронутыми;
   - проверка порога `staleAfter`, `locked` и защиты основного worktree.
2. Тесты в `internal/gitcheck/fastforward_test.go`:
   - удержание внешнего `flock` на `<git-common-dir>/ctx-merge.lock` блокирует `FastForward` до освобождения (или возвращает ошибку при отмене контекста);
   - два параллельных вызова `FastForward` сериализуются через `flock` без гонок (`go test -race`).
3. Тесты в `cmd/ctx-agent/worktree_test.go`:
   - `ctx-agent worktree audit` (read-only) и `ctx-agent worktree audit -stale-after 0s -prune` на тестовом репозитории с 3 worktree.
4. Прогон `go test -race ./internal/gitcheck/... ./cmd/ctx-agent/...` и `ctx-agent spec validate worktree-audit-prune-and-merge-lock`.

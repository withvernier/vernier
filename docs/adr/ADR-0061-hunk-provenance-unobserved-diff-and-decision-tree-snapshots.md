---
status: proposed
affects_c4: [gitcheck, desk, desk-transaction, desk-orchestration, desk-shared, model, coordinator, ui-api, ui-desk]
capabilities: [work-review, worktree-git, desk-workbench, coordinator-waves]
---

# ADR-0061: Происхождение hunk, детектор `unobserved_diff` и неизменяемые снимки деревьев решений

> Развивает [ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0002](ADR-0002-part-review.md), [ADR-0005](ADR-0005-versioned-contracts.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md), [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md) и [ADR-0049](ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md); дорожная карта Фаз 2–3 согласована с [ADR-0062](ADR-0062-private-operator-hunk-notes-and-structural-run-lease.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md).

## Контекст

При многоитерационном ревью одной части (`submit` -> `return` или `return_merge` -> повторный `submit`) `DiffSheet` в Sliding Desk показывает полный дифф предъявленного коммита относительно `base_sha`. Оператор не может детерминированно увидеть точную дельту между своим предыдущим решением и новым предъявлением, а также быстро отличить файлы, чьё содержимое изменилось после прошлого решения, от неизменённых файлов.

Аудит контура диффов, снимков ревью и наблюдаемости агентов выявил пять взаимосвязанных ограничений:

1. **Отсутствие неизменяемого снимка дерева и blob OID на момент предъявления.** В `review_request` хранится JSONB-карта коммитов (`commits`), но не фиксируются `base_tree_sha`, `head_tree_sha` и полные Git blob OID изменённых файлов. После rebase, повторного возврата из очереди слияния (`return_merge`) или сборки мусора Git-веток невозможно воспроизвести точное состояние дерева решения без обращения к живому worktree.
2. **Ограничения `gitcheck.Repository.DiffPatch`.** Реализация в `internal/gitcheck/diff_patch.go` разрешает только `^{commit}` и не поддерживает сравнение объектов деревьев (`^{tree}`). При совпадении `base == head` условие `if rb != resolvedHead` сбрасывало `resolvedBase` в пустую строку и проваливалось в `git show head`, возвращая полный патч коммита вместо пустого диффа.
3. **Нет детерминированной атрибуции происхождения hunk-ов и детектора `unobserved_diff`.** Между `EpisodeTrace` ([ADR-0049](ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md)) и финальным диффом отсутствует связка на уровне файлов/hunk-ов, позволяющая отличить правки после наблюдения от слепых правок (`blind_edit`), перенесённых неизменных фрагментов и необъяснённых расхождений (`unobserved_diff`).
4. **Потеря сигнала `TPBlindEdit` в ретроспективе.** В `projectEpisodeRetrospective` (`internal/desk/orchestration/coordination/coordinator_episode_retrospective.go`) ветка `switch tp.Kind` отбрасывала поворотные точки `coordinator.TPBlindEdit` через `default: continue`.
5. **Смежные дефекты гигиены комментариев к диффу.** В `normalizeDiffComments` (`internal/desk/transaction/work.go`) вызов `CheckNoSecrets` проверял `filePath` и `body`, но пропускал `line_key`; в `reviewFallbackCommitSHA` (`internal/desk/transaction/work_submit.go`) выбор fallback SHA выполнялся итерацией по Go-map в недетерминированном порядке.

## Решение

### 1. Неизменяемый снимок дерева решения (`review_request_git_snapshot`)

В PostgreSQL (миграция `059_review_request_git_snapshot.sql`) вводится append-only таблица `review_request_git_snapshot`, защищённая триггером `immutable` (`reject_edit()`), по одной записи на `(request_id, repo)`:

| Поле | Семантика |
| --- | --- |
| `request_id` | Внешний ключ на `review_request(id)`. |
| `repo` | Ключ репозитория задачи. |
| `base_sha`, `head_sha` | Разрешённые полные SHA базового и предъявленного коммитов. |
| `base_tree_sha`, `head_tree_sha` | Точные Git `tree_sha` базового и предъявленного состояний (не зависят от метаданных коммита и истории веток). |
| `file_blobs` | Канонический JSONB-массив/карта изменённых файлов с полными 40-символьными Git blob OID (`old_oid`, `new_oid`, `status`) из `DiffFileBlobs`. |
| `created_at` | Серверная временная метка фиксации снимка. |

Правила записи и чтения:
- Снимок записывается атомарно внутри транзакции `submit` (`internal/desk/transaction/work_submit.go`) и переносится/фиксируется при возврате из очереди слияния `return_merge` (`internal/desk/transaction/work_return_merge.go`, через `internal/desk/transaction/git_snapshot.go`).
- Серверные SQL-проекции (`internal/desk/state.sql`, `internal/desk/state_summary.sql`, `internal/desk/sql/queries/mail_work.sql`) отдают `git_snapshot` вместе с историей и текущей частью без запуска Git-подпроцессов на чтении состояния.
- Исторические запросы без строки в `review_request_git_snapshot` деградируют штатно (`gitSnapshot == undefined`), сохраняя полную обратную совместимость.

### 2. Сравнение деревьев (`tree-diff`), исправление `base == head` и `DiffFileBlobs`

В пакете `internal/gitcheck` (`diff_patch.go`, `tree.go`) закрепляются три инварианта:

1. **Поддержка коммитов и деревьев в `DiffPatch`.** Входные `base` и `head` разрешаются с проверкой типа объекта (`commit` или `tree` через `rev-parse --verify`). Если переданы два дерева (например, `prev.head_tree_sha` и `curr.head_tree_sha`), выполняется `git diff --no-ext-diff --no-textconv --no-color --no-renames --unified=3 <base_tree> <head_tree> --`.
2. **Точный пустой результат при `base == head`.** Когда `base != ""` и разрешённые объекты совпадают (`resolvedBase == resolvedHead`, включая сравнение дерева с самим собой или двух коммитов с одинаковым SHA), `DiffPatch` немедленно возвращает `DiffPatch{Base: resolvedBase, Head: resolvedHead, Files: []PatchFile{}}` без отката на `git show`.
3. **Хелпер `DiffFileBlobs`.** Новая функция выполняет `git diff-tree` / `git diff --raw --full-index --no-renames` и возвращает детерминированный, отсортированный по пути список изменённых файлов с полными blob OID (`old_oid`, `new_oid`, `status`), используемый при сохранении `review_request_git_snapshot` и пофайловом сравнении снимков за `O(F)`.

### 3. Происхождение hunk (`Hunk Provenance`) и детектор `unobserved_diff`

Над неизменяемыми снимками деревьев (`review_request_git_snapshot` и двухуровневым sub-commit слоем `run_write_blob_snapshot` + чекпойнтный `run_live_snapshot` по [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)) и детерминированным `EpisodeTrace` ([ADR-0049](ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md)) вводится модель происхождения изменений (эпистемический класс `observed_fact`):

| Метка происхождения | Детерминированное условие |
| --- | --- |
| `agent_observed` | Файл прочитан в наблюдаемой трассе запуска (`coverage == full`) до записи и изменён зарегистрированным инструментом записи агента (подтверждено O(1) `run_write_blob_snapshot` на `PostToolUse` / `EventToolEnd`). |
| `blind_edit` | Зафиксирована правка файла без предварительного чтения (`coordinator.TPBlindEdit`). Поворотные точки `TPBlindEdit` сохраняются в `projectEpisodeRetrospective` и не отбрасываются при сериализации. |
| `carried_over` | Blob OID файла в текущем `review_request_git_snapshot` полностью совпадает с `new_oid` предыдущего снимка решения по той же части. |
| `human_direct` | Прямая правка человека с серверной атрибуцией `origin = human_direct` / `actor_kind = operator` (управляемое действие «Открыть в редакторе» с атомарным `hold` и чекпоинтами `WorktreeTreeSHA` до/после `hold` по [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md), режим `Pair / Live Thread` / `vrn pair` или подтверждённый серверный коммит человека), не классифицируемая как `unobserved_diff` и не загрязняющая агентский `EpisodeTrace`. |
| `unobserved_diff` | Изменение присутствует в `head_tree_sha` (или в `decision_delta` / `run_live_snapshot`), но не подтверждено ни наблюдаемыми операциями записи агента в `EpisodeTrace` / `run_write_blob_snapshot`, ни серверным фактом `human_direct` (`actor_kind = operator`) (например, внешняя правка в обход `hold`, неперехваченная shell-модификация, скрытый rebase или изменение после последнего оценённого `tree_sha`). |

Детектор `unobserved_diff` работает строго по фактам Git (`review_request_git_snapshot`, `run_write_blob_snapshot`, `run_live_snapshot`, `DiffFileBlobs`), серверным фактам правок `human_direct` и событиям харнесса (`EpisodeTrace`), не вызывает LLM и при неполном покрытии трассы (`coverage != full`) явно маркирует недостаточность наблюдения (`not_observed` / `unknown` по [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md)), не порождая ложных обвинений.

### 4. `decision_delta` и маркер `stale`-файлов в `DiffSheet` (без слежки по ADR-0048)

В Web UI (`web/src/api/desk/types.ts`, `snapshot-work.ts`, `web/src/features/stream/stream-diff-comments.tsx`, `stream-diff-pane.tsx`, `web/src/features/desk/sheets/diff-flow-labels.ts`, `diff-flow-order.ts`, `diff-flow-outline.tsx`, `diff-sheet.tsx`):

- **Целевой дифф `decision_delta`.** Когда у текущей части есть `gitSnapshot.headTreeSha` и у предыдущего решённого запроса той же части (например, возвращённого с ревью) есть `prev.gitSnapshot.headTreeSha`, `collectEntityDiffTargets` формирует дополнительный таргет вида `decision_delta` с `base = prev.headTreeSha` и `head = current.headTreeSha`. Оператор в один клик переключается между полным диффом от `base_sha` и точной дельтой от прошлого решения.
- **Детерминированный маркер `stale`-файлов (`computeStaleFileSet`).** Множество `stale`-файлов вычисляется строго сравнением `file_blobs` текущего снимка с предыдущим снимком решения (или снимком комментированного запроса): файл помечается как `stale`, если его blob OID изменился после предыдущего решения и требует повторного внимания, тогда как неизменённый blob сохраняет актуальность прошлого контекста.
- **Отображение и локализация.** Подписи архитектурного потока, `decision_delta` и маркера `stale` выносятся в отдельный модуль `web/src/features/desk/sheets/diff-flow-labels.ts` на все 9 поддерживаемых локалей (`en`, `ru`, `de`, `es`, `fr`, `ja`, `ko`, `pt-BR`, `zh-CN`) и отображаются в `DiffFlowOutline` и `DiffSheet` поверх [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md).
- **Инвариант *No Human Surveillance* ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).** Ни `decision_delta`, ни `computeStaleFileSet` **не** фиксируют и не интерпретируют клики, прокрутку, время чтения файлов или факт «просмотра» файла человеком. Источником истины служат исключительно серверные факты: неизменяемые снимки `review_request_git_snapshot` и записанные решения `decision`.

### 5. Исправления гигиены в Фазе 1

- `projectEpisodeRetrospective` (`internal/desk/orchestration/coordination/coordinator_episode_retrospective.go`) сохраняет поворотные точки `coordinator.TPBlindEdit` с проверкой путей через `retainedEpisodePaths`.
- `normalizeDiffComments` (`internal/desk/transaction/work.go`) включает `line_key` в срез полей, проверяемых через `CheckNoSecrets`.
- `reviewFallbackCommitSHA` (`internal/desk/transaction/work_submit.go`) сортирует ключи карты `commits` перед выбором fallback SHA, гарантируя детерминированность при нескольких репозиториях.

## Этапы внедрения

| Этап | Область | Критерий готовности |
| --- | --- | --- |
| **Фаза 1 (VRN-1198)** | `DiffPatch` (деревья + фикс `base == head`), `DiffFileBlobs` (`--full-index`), миграция `059_review_request_git_snapshot.sql`, SQL-проекции и `dbgen`, сохранение снимков на `submit` и `return_merge`, `TPBlindEdit` в ретроспективе, `CheckNoSecrets` для `line_key`, детерминированный fallback SHA, `gitSnapshot`, `decision_delta`, `computeStaleFileSet`, `diff-flow-labels.ts` (9 локалей) и маркер `stale` в `DiffFlowOutline`/`DiffSheet`. | Все целевые Go- и Web-тесты, `go run ./cmd/vrn agent spec validate`, `arch check -reflexion -strict` и `arch check -erosion` зелёные; исторические задачи без снимков рендерятся без регрессий. |
| **Фаза 2 (согласовано с [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md))** | Двухуровневый sub-commit слой снимков (Уровень 1: дешёвый O(1) `git hash-object` в `run_write_blob_snapshot` на `PostToolUse` / `EventToolEnd`; Уровень 2: чекпойнтный `WorktreeTreeSHA` в `run_live_snapshot` и `refs/vernier/live/<run_id>` по событиям тестов/`hold`/запросу/`pre_submit` с GC, узкий интерфейс бэкенда снимков для будущего `jj`), сопоставитель происхождения на уровне hunk-ов (`HunkProvenance`) и детектор `unobserved_diff` поверх `EpisodeTrace` + `review_request_git_snapshot` + `run_write_blob_snapshot` / `run_live_snapshot` в `internal/gitcheck/factsheet`, а также hunk-бейджи происхождения и переходы между чекпоинтами в `DiffSheet` и структурированном live-стриме. | Детерминированная классификация `agent_observed` / `blind_edit` / `carried_over` / `human_direct` / `unobserved_diff` с честной деградацией `not_observed` при `coverage != full`, воспроизводимые `tree..tree` чекпоинты в `local` и C1 (`refs/vernier/live/<run_id>` + GC) и нулевая слежка за человеком. |
| **Фаза 3 (согласовано с [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md) и [ADR-0062](ADR-0062-private-operator-hunk-notes-and-structural-run-lease.md))** | Интеграция управляемого действия «Открыть в редакторе» с атомарным `hold` (`origin = human_direct` / `actor_kind = operator`, чекпоинты `WorktreeTreeSHA` до/после `hold`, инвалидация прежних `A0`-доказательств и короткая строка факта в `dynamic_tail` с сохранением `StablePrefixSHA` / `INV-002`); поставка снимков, `decision_delta` и `HunkProvenance` как машинного grounding-контекста в Read-only Review Subthread; опциональный адаптер бэкенда снимков `jj` поверх общего контракта `tree_sha` и `file_blobs`. | Правки `human_direct` после снятия `hold` не вызывают ложного `unobserved_diff`, не загрязняют `EpisodeTrace` и обязательно перепроверяются оракулом `A0`; `StablePrefixSHA` остаётся инвариантным; Review Subthread разделяет `observed_fact` и `agent_hypothesis` без прав записи; ядро остаётся полностью независимым от `jj`. |

## Альтернативы и последствия

| Вариант | Причина отклонения | Выбранный подход |
| --- | --- | --- |
| Хранить только `head_sha` и пересчитывать дифф между запросами по коммитам на лету | Ломается после rebase/GC веток, зависит от состояния worktree и не даёт дешёвого пофайлового сравнения `file_blobs` при рендеринге списка файлов. | Неизменяемая таблица `review_request_git_snapshot` с `base_tree_sha`, `head_tree_sha` и `file_blobs` (`--full-index`). |
| Хранить пометку «файл просмотрен человеком» в `localStorage` или на сервере по событиям прокрутки | Нарушает принцип *No Human Surveillance* ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)) и подменяет объективные факты кода поведенческой телеметрией. | Вычислять `decision_delta` и `computeStaleFileSet` строго из серверных снимков деревьев и зафиксированных решений. |
| Вычислять происхождение hunk-ов с помощью LLM-ревьюера | Недетерминировано, добавляет задержку и подвержено галлюцинациям по путям и строкам. | Детерминированное сопоставление `EpisodeTrace` + `DiffFileBlobs` + `review_request_git_snapshot`. |

**Последствия:**
- **Положительные:** оператор видит точную дельту между решениями (`decision_delta`) и изменившиеся файлы (`stale`) без слежки за своими действиями; снимки решений неизменяемы и устойчивы к rebase; закрыты баги `base == head`, потери `TPBlindEdit`, секретов в `line_key` и недетерминированного fallback SHA.
- **Компромиссы:** увеличивается объём метаданных в БД на одну компактную JSONB-запись `file_blobs` на запрос ревью; для задач, созданных до миграции 059, `decision_delta` активируется со следующего `submit`.

## Проверка

- `internal/gitcheck/diff_patch_test.go` — сравнение деревьев (`tree..tree`), пустой дифф при `base == head`, `DiffFileBlobs` с полными 40-символьными OID.
- `internal/desk/transaction/git_snapshot_test.go` — атомарная запись `review_request_git_snapshot` на `submit` и `return_merge`, неизменяемость таблицы, проверка `CheckNoSecrets` на `line_key`, детерминированный `reviewFallbackCommitSHA`.
- `internal/desk/orchestration/coordination/` — сохранение `coordinator.TPBlindEdit` в `projectEpisodeRetrospective`.
- `web/test/stream-contracts.test.ts`, `web/src/features/stream/stream-diff-pane.test.tsx`, `web/src/features/desk/sheets/diff-flow-order.test.tsx` — маппинг `gitSnapshot`, генерация `decision_delta`, расчёт `computeStaleFileSet`, 9 локалей `diff-flow-labels.ts` и отображение маркера `stale` в `DiffFlowOutline`/`DiffSheet`.
- Структуру записи и ссылки на компоненты C4 и OpenSpec проверяет `go run ./cmd/vrn agent spec validate`.

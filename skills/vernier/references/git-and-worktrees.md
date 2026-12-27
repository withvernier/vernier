# Git, Worktrees, планирование и кооперация

## Worktrees, ветки и синхронизация

- Для независимой части бери текущую вершину целевой ветки (`main`). Для зависимой части предварительно проверь приёмку каждого родителя вне цели; не начинай от возвращённого результата.
- **Безопасный bootstrap на `main`/`master` (`isSafeWorktreeBootstrap`):** без активного запуска `PreToolUse` разрешает ровно два шаблона:
  1. **Одна standalone-команда** `git worktree add [-b <branch>|--detach|--track|--no-track|--lock] .worktrees/<name> [<ref>]` (без `&&`, `$()`, редиректов и env-присваиваний; путь строго внутри `.worktrees/<name>`).
  2. **Пара команд** `cd .worktrees/<name> && vrn agent start ...` (без `$()`, редиректов и env-присваиваний).
  Не объединяй `git worktree add ... && cd ...` в одну команду и не вызывай `../../bin/vrn` из worktree (используй `vrn agent` из `PATH` или абсолютный путь).
- **Стекирование веток (`stack_base` и `Vernier stack v1`):**
  1. `vrn agent next VRN-N` вычисляет `stack_base` (`part`, `branch`, `sha`, `extra_parents`, `command`, `hint`) для принятых невлитых предшественников. Кросс-задачный стекинг разрешается автоматически на задачи в `merge_due` (все части `accepted`) либо по явному `-depends VRN-M:R1`.
  2. Для одиночного родителя создай ветку и worktree от принятого `<R1_SHA>` и зарегистрируй запуск `vrn agent start VRN-N -rev N -part R2`.
  3. Для diamond-зависимостей (`>= 2` принятых родителей) планировщик и `coord.MaterializeStack` собирают детерминированный бесконтактный join-коммит **`Vernier stack v1`** (`Vernier Stack <stack@vernier.local>`, timestamp первичного родителя, отсортированные `parents[1:]`, проверяемый `Engine.VerifiedStack` без мутации `main` или индекса). Выполняй команды из `stack_base.command` (с учётом standalone `git worktree add` на `main`) и не переписывай join-коммит вручную.
  4. **Не делай `git merge main` внутри запуска `R2` от старого `<R1_SHA>`**: при `submit` сервер сверяет `CheckDiff(base, HEAD)` по точным деревьям, и файлы из `main` окажутся вне `-path`. Если `main` не переносил файлы `R2`, коммить `R2` прямо поверх `<R1_SHA>` (A4 сам выполнит бесконтактный 3-way merge).
  5. Если `main` уже отрефакторил файлы `R2`, пересобери задачу от актуального `main` обновлённым планом с объединёнными путями `R1 ∪ R2` на свежей базе `main`.
- `worktree audit [-stale-after 1h] [-branch NAME]` — read-only проверка состояния Git worktree (дефолт `1h` при доступном Desk; `72h` — fail-closed порог при недоступном Desk; команда `vrn worktree prune` доступна только оператору).
- `start VRN-N -rev N -part R1 [-holder AGENT]` -- привязывает запуск к отдельной рабочей ветке и каталогу. **Всегда вызывай `vrn agent start` до коммитов и `git cherry-pick`** на ветке (иначе `start` отклонит непринятый коммит с ошибкой `нет приёмки коммита`). При `resume` продолжай существующий запуск, при `locate_checkout` перейди в привязанную копию.
- `stop VRN-N -rev N -run ID [-holder AGENT]` -- явная остановка своего активного запуска.
- **Чистое обновление базы (`main` ушёл вперёд во время запуска):** не выполняй сырой `git rebase main` под активным запуском (`submit` проверяет `CheckDiff(run.BaseSha, HEAD)` и отклонит разошедшуюся базу). Используй чистую последовательность: сохрани правки (коммит/stash) -> `vrn agent stop` -> `git reset --hard main` -> `vrn agent start` (новый `run`) -> перенеси правки (`git cherry-pick` / `stash pop`).
- `merge-sync [-target main] [-dir .] [--continue | --abort]` -- безопасное вливание целевой ветки в текущий worktree при отставании или запросе синхронизации из Sliding Desk. После ручного разрешения конфликтов вызови `merge-sync --continue`, для отката -- `merge-sync --abort`. Не переписывай принятые коммиты (никакого rebase/force-push поверх принятых SHA).

## Структурное 3-way слияние, BLRD и `BisectBatch` (`ADR-0038`, `ADR-0041`, `ADR-0043`)

- **Opt-in `mergiraf` (`ADR-0041`):** переменная окружения **`VRN_STRUCTURAL_MERGE=1`** (и опциональный **`VRN_MERGIRAF_BIN`**) включает fail-closed синтаксически-осведомлённое разрешение 3-way конфликтов в `internal/gitcheck/merge/structural.go` и `structural_optin.go`. При отсутствии бинарника, неподдерживаемом расширении, таймауте или невалидном выводе сервер безопасно откатывается к стандартному конфликту `git merge-tree` и фиксирует атомарные метрики (`attempts`, `resolved`, `fallbacks`, `errors`).
- **BLRD и `POST /api/git/merge-batch/plan` (`ADR-0038`, `ADR-0043`):** операторский read-only эндпоинт оценивает профиль риска пачки (`EvaluateBatchRisk` -> `BatchRiskProfile`) и детерминированно делит кандидаты на безопасные подпачки (`PartitionSafeBatches` по лимитам риска, числа файлов и размера пачки) для предпросмотра в `BatchMergeDialog` Sliding Desk (для `agent` — `403 Forbidden`).
- **Спекулятивная бисекция батча (`BisectBatch`, `ADR-0038`):** при отказе объединённого батча `internal/desk/merge/bisect.go` изолирует ломающие кандидаты (`Culprits`) за `O(log N)` проб со строгим инвариантом **`probe(ctx, Passed) == true`**; конфликты взаимодействия между здоровыми подпачками выделяются в `Sequential` (`InteractionConflict: true`).

## Интерактивный режим `vrn pair` (только оператор) и волны `vrn agent wave`

- **`vrn pair` (операторский fast-track, `ADR-0017`, недоступен агенту — HTTP `403` для `X-VRN-Actor: agent`)**:
  - `vrn pair start --title "TITLE" --paths "a,b" [--branch NAME] [--holder NAME]` — создаёт (или переиспользует) изолированный worktree, синтетический план и активный запуск с `session_mode="pair"` без полного круга A1–A3.
  - `vrn pair finish [--run ID] [--summary "TEXT"] [--sha SHA] [--auto-merge] [--checks-passed=true] [--escalate]` — прогоняет `CheckDiff`, `test-guard`, `Reflexion` и оценку риска. Автоматически **эскалирует в A2/A3 Sliding Desk** (`status: "escalated"`), если затронуты защищённые контракты (`openspec/*`, `docs/adr/*`), объём `> 400` строк или `RiskHigh`, не пройден `test-guard`/`checks`/`reflexion`, либо выставлен `--escalate`; при активном IFC taint возвращает `403` (`ErrTaintBlocked`). Флаг `--auto-merge` разрешён только для чистого fast-forward при `status: "accepted"`.
  - `vrn pair abort [--run ID]` — останавливает парную сессию без слияния.
- **Монотонные волны Progent (`vrn agent wave spawn|status`, `ADR-0011` + `ADR-0017`)**:
  - `vrn agent wave spawn --parent-run ID (--workers JSON | --workers-file PATH|-)` — дробит активный родительский запуск (обычный или `pair`) на до 32 дочерних воркеров со **строго монотонным сужением `allowed_paths`** (каждый путь воркера обязан лежать строго внутри `scope` родителя) и **попарно непересекающимися worktree/ветками/путями**.
  - `vrn agent wave status <wave_id>` (или `--wave <wave_id>`) — возвращает статусы всех воркеров волны и сводку taint по всей линии (`lineage`).
  - **Lineage-scoped IFC taint**: taint любого воркера или родителя распространяется на связанную линию запусков (`parent_run_id` / `wave_id`) до явного `endorse_run`, не замораживая посторонние независимые задачи в проекте.

## Догфудинг и локальные Git-хуки (`vrn init --git-hooks`, `make dogfood`)

- `vrn init --git-hooks` (вызывается оператором; входит в `make dogfood` вместе с `make build`, `vrn setup --install-bin` и `vrn doctor`) идемпотентно ставит:
  - нативный Antigravity `.agents/hooks.json` с корневой группой `"vernier"` (`SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`, строгий protojson) и `.codex/hooks.json` в формате Codex;
  - управляемые Git-хуки `.git/hooks/pre-commit` (блокировка прямого коммита в `main`/`master` без операторского `VRN_ALLOW_DIRECT_MAIN=1` и сканирование staged diff на секреты) и `.git/hooks/pre-push` (блокировка push в `main`/`master` и `openspec.CheckReflexion`).
- **Сборка Web UI и обновление навыка**: собранный Web UI генерируется в gitignored `internal/desk/ui/dist/` (не включай `internal/desk/ui/` в `-path` UI-задач и не коммить бандлы — `make build`, `make dogfood`, `make macos-app` и `make release` автоматически выполняют `make web-build`). В проектах оператор обновляет навык через `vrn setup --diff` / `vrn setup` (3-way автообновление без `--force`), а свежесть проверяется через `vrn doctor`.

## Обновление плана: `-replace` против `-impact R<N>`

- **`plan ... -replace`** используй **только** для замены ещё не утверждённого плана, находящегося в `plan_review`.
- При изменении утверждённого плана отправь **все строки** в прежнем порядке, без `-replace`. При смене `-spec`, `-change` (OpenSpec) или `-pdf` опускание `-impact` инвалидирует все части `R1..Rk` (`materialImpact`); повторяемый флаг `-impact R<N>` сужает инвалидацию только на указанные части. Проверь сохранность остальных частей по [порядку ниже](#сужение-путей).

## Границы записи (`check-write -all` и trailing `/`)

- В плане `plan` каждый каталог в `-path` **обязан оканчиваться на `/`** (например, `internal/agentcli/`), а файл указывается точным путём; glob-шаблоны (`*`, `**`) запрещены.
- До отправки плана сравни пути с другими частями, активными запусками и невлитыми результатами. Когда состав изменений известен заранее, указывай **точные пути файлов** (`src/foo.go`, `test/foo.test.tsx`) вместо широких каталогов -- это сразу разводит параллельные волны и избавляет от лишних раундов `narrow_scope`. Включай тесты, новые файлы и общие артефакты сборки.
- `PreToolUse` уже контролирует `allowed_paths` детерминированно на каждый вызов инструментов записи. Предпочитай один вызов **`check-write -all`** (автоматически берёт все `Paths` утверждённой части) или явный batch `-path`:
  ```text
  vrn agent check-write VRN-N -run ID -part R1 -all
  vrn agent check-write VRN-N -run ID -part R1 -path PATH1 -path PATH2 [...]
  ```
- Передавай все затрагиваемые пути в одном вызове (при переименовании — оба имени). Повторяй `check-write` только если добавляются пути вне уже проверенного набора или изменились `run`/план. Записывай файлы только после `allowed: true`; при отказе или потере связи оставь файлы нетронутыми и проверь `next VRN-N`.

## Планирование параллелизма (`schedule.compatible`)

Сначала проверь общий `brief`. В `schedule.active` видны зарегистрированные запуски, в `schedule.compatible` — совместимые кандидаты на этот момент. Порядок по номеру задачи не задаёт приоритет. После назначения сверяй `task`, `part`, `run` и `holder`. Один лишь запуск диалога с агентом не подтверждает начало работы в Vernier.

Если часть попала в `schedule.waiting`, проверь **все** `reasons[]`. У `path_conflict` различай `owner.kind`.

| Причина | Следующее действие |
|---|---|
| `compatible_part` | Планировщик выбрал другую часть в текущую подборку. Она ещё не заняла файлы. Если она поручена и готова, возьми её. Иначе проверь возможность сужения путей. |
| `active_run` или `holder_busy` | Сверь исполнителя и запуск. Не создавай второй запуск той же части. Выбери независимую часть для свободного исполнителя. |
| `pending_result` | По `show`, `next` и `merges` уточни, ждёт ли результат ревью, проверки или включения в целевую ветку. Учитывай `warnings` и `dirty`. |
| `dependency` или `critical_a3` (legacy `critical_l3`) | Проверь состояние предшественника или запроса A3. Продвигай разрешённые независимые части. Не меняй пути ради обхода зависимости или решения. |

При неизвестной причине сверь `context` и `next`. Запись по ожидающей части не начинай. Если между выбором и `start` получен `409`, перечитай историю, `brief` и `context`. Проверь, не состоялся ли запуск, и заново выбери действие.

### Сужение путей

1. Сверь критерий, реализацию, тесты и результаты сборки с путями обеих частей. Если обе меняют один файл или состав изменений неизвестен, сохрани границы и выбери другую работу.
2. Если конфликт вызван только каталогом, сравни полный список нужных файлов со всеми пересечениями. Например, при занятом `internal/desk/ui/` часть, меняющая лишь `internal/desk/orchestration/integration/merge.go` и `internal/desk/transaction/run.go`, может запросить эти два пути вместо `internal/desk/`. Если ей нужна пересборка UI, конфликт остаётся.
3. Возьми последний утверждённый план из `show` и `review`. Сохрани тексты, источники, порядок, зависимости, входы, проверки и вложения. Для сужения R3 замени только её `-path` и предложи полный `plan` с `-impact R3` на свежей ревизии. Если такой проект плана уже ждёт решения, следи за ним без повторной отправки.
4. Дождись A2 через `wait -request ID`. После одобрения проверь версию, статус, номер ревью и SHA ранее принятых частей. При расхождении останови зависимую работу. Заново проверь `brief` и `context` и только для совместимой части переходи к `start` и `check-write`.

## Кооперация агентов (`consult` и `handoff`)

- `consult VRN-N [-part R1] [-to AGENT] [-rev N -body TEXT [-reply LETTER] [-holder AGENT]]` — точечная консультация с другим агентом по задаче.
- Передача запуска без накопления дрейфа (clean-slate handoff):
  - `handoff show VRN-N -run ID -part R1 -to AGENT [-holder AGENT]`
  - `handoff offer VRN-N -rev N -run ID -part R1 -to AGENT [-holder AGENT] [-body TEXT]`
  - `handoff watch -handoff ID [-timeout 2m]`
  - `handoff accept VRN-N -rev N -handoff ID -holder AGENT -accept [-body TEXT]`
  - `handoff decline VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]`
  - `handoff cancel VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]`

## Команды цикла задачи и навигации

- `proposal -rev N -title TEXT -body TEXT [-row TEXT ...] [-path PATH ...] [-check SCENARIO ...]` — новая просьба без номера задачи (никогда не упоминай `VRN-N` в теле нового предложения; флаги `-row/-path/-check` добавляют инлайн-черновик `` ```vrn-plan ``).
- `ask VRN-N -rev N [-part R1] -title TEXT -body TEXT -option A -option B [-recommend A] [-recommend-reason TEXT] [-affects VRN-M[=OPTION][:REASON] ...]` — вопрос A1 с вариантами, опциональной рекомендацией воркера (проверяется на совпадение с `-option`) и последствиями (уточнение не заменяет приёмку).
- `plan VRN-N -rev N -row TEXT [-source ID] [-path PATH ...] [-depends REF ...] [-input VRN-M:R1 ...] [-check SCENARIO ...] [-spec FILE.md | -change SLUG [-draft DIR]] [-pdf NAME.pdf ...] [-impact R1 ...] [-replace]` — план A2. Повторяй критерии в прежнем порядке, `-source` и `-path` указывай после соответствующего `-row`.
- `critical VRN-N -rev N -part R2 -change TEXT -body CONSEQUENCES` — запрос решения A3 с остановкой зависимой работы до одобрения (операторский при `a0–a2`; делегируется Координатору при явном выборе оператором `control_level = a3 | a4` и 100% зелёных `A0`; изменение самого `control_level` строго операторское, `403` для агентов).
- `progress VRN-N -rev N -body TEXT [-part R1 | -reply LETTER]` — отчёт о существенных фактах или ответ в ветке.
- `check VRN-N -rev N -check ID (-pass | -fail) [-body TEXT] [-digest SHA256]` — отчёт по объявленной входной проверке.
- `submit VRN-N -rev N -part R1 -body TEXT [-run ID] [-sha SHA] [-holder AGENT] [-evidence FILE.json|-] [-no-push] [-issue KEY -jira-body TEXT]` — сдача одного коммита на приёмку (`-no-push` отключает push `refs/vernier/runs/<id>` в `--mode=remote`); успешная подача завершает запуск.
- `wave spawn --parent-run ID (--workers JSON | --workers-file PATH)` и `wave status <wave_id>` — запуск и мониторинг подворкеров с монотонным сужением Progent `scope`.
- Навигация, внимание и диагностика: `brief [-ready|-compact|-schedule|-full]`, `next VRN-N [-compact]`, `show (VRN-N|MAIL-N|review-N) [-compact]`, `review REQUEST`, `thread LETTER`, `search QUERY`, `attention list|resolve`, `friction list [-status] [-category] [-severity] [-task] [-limit]`, `uri parse|format|validate|normalize`, `journal list|show|search`, `merge-checks list [-repo KEY]`. Для чтения тела из stdin используй `-body -`.

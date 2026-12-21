---
status: accepted
affects_c4: [agent, desk, desk-orchestration, desk-transaction, desk-shared, gitcheck, ui-api, ui-desk, security]
capabilities: [agent-inbox, worktree-git, work-review, mail, spec-governance]
---

# ADR-0017: Настоящий догфудинг (Antigravity `agy` protojson и Git-хуки), операторский `ctx pair` и внеполосный наблюдатель `main`

> **Уточнение (ADR-0018 и ADR-0029):** после ребрендинга [ADR-0018](ADR-0018-vernier-rebrand.md) действуют `vrn` (вместо `ctx`), `VRN_*` (вместо `CTX_*`), `.vrn/` (вместо `.ctx/`) и корневой ключ `"vernier"` в `.agents/hooks.json` (вместо `"ctx-next"`); шкала гейтов `L1–L4` переведена в `A1–A4` ([ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)); обработчик `hook_events.go` перенесён в подпакет `internal/agentcli/hooks/`.

## В трёх правилах (объяснение за 60 секунд)

Гарнесс, который сам себя обходит во время ежедневной разработки, проверяет только синтетические тесты, но не реальную работу с кодом. Настоящий догфудинг CTX Next держится на трёх простых правилах:

1. **Никакой «тихой записи в `main`» — защита работает и в хуках IDE (`agy`), и в Git-хуках.** Файл `.agents/hooks.json` говорит на реальном protojson-протоколе Antigravity (`ctx-next` → `SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`), неактивный `work_run` на ветке `main`/`master` больше не пропускает мутации (`fail-closed`), а локальные `pre-commit`/`pre-push` дублируют защиту от прямых коммитов, секретов и расхождений `Reflexion` AST.
2. **Быстрая парная работа без ритуала L1–L3 открывается оператором через `ctx pair` с монотонными волнами Progent.** Когда разработчик и агент чинят код вместе вживую, оператор (никогда не сам агент) открывает парную сессию в изолированном worktree с узким начальным `scope`; при расширении задачи scope может расширяться только явно и с учётом taint/2D-IFC, а коммиты и Stop-gate остаются обязательными.
3. **Прямые коммиты в `main` не теряются для графа реальности.** Внеполосный наблюдатель Git (`OOB Git Watcher`) отслеживает перемещение `HEAD` в целевой ветке и фиксирует «неучтённые» коммиты, которые пришли в обход `ctx merge`, чтобы `RealityGraph`, дрейф спецификаций и радар коллизий всегда оставались честными.

### Короткий пример из жизни

1. Разработчик запускает `make dogfood` — бинарник `ctx` собирается, устанавливается в `PATH`, обновляет нативный `.agents/hooks.json`, ставит управляемые `.git/hooks/{pre-commit,pre-push}` и проходит `ctx doctor`.
2. Агент в `agy` без активной задачи пытается поправить файл прямо в `main` через `edit_file` — `PreToolUse` возвращает строгий protojson `{"decision":"deny","reason":"..."}` (или `ask` при операторском `CTX_HOOK_UNBOUND_MAIN=ask`), при этом чтение (`read_file`, `grep_search`, `git status`) работает свободно.
3. Оператор запускает `ctx pair start` (или штатную задачу `ctx agent start`): работа идёт в чистом worktree с контролем секретов, периметра `.git/hooks/*` и `Reflexion` AST на `Stop` и `pre-push`.
4. Если оператор всё же делает аварийный хотфикс напрямую в `main` с явным `CTX_ALLOW_DIRECT_MAIN=1`, внеполосный наблюдатель замечает новый `HEAD` и помечает затронутые C4-компоненты и ADR для сверки дрейфа.

## Контекст

Попытка перевести разработку самого `sdd-harness-next` на собственный гарнесс вскрыла три системных дефекта, из-за которых агенты и операторы обходили CTX Next в ежедневной работе:

1. **Несовпадение протокола Antigravity (`agy`) со строгим protojson:**
   - Генератор `ctx init` писал `.agents/hooks.json` в формате Codex (`{"hooks": {"UserPromptSubmit": [...]}}`) вместо нативной схемы Antigravity (`{"ctx-next": {"PreInvocation": [...], "PreToolUse": [{"matcher": "run_command|edit_file|write_file", ...}]}}`).
   - Входящий JSON от `agy` передаёт `conversationId`, вложенный `toolCall: {"name": "...", "args": {"Path": "...", "CommandLine": "..."}}`, `continuationActive` и `invocationNum`, тогда как `ParseInput` искал плоские `sessionId` / `toolName` / `toolInput`, теряя пути `edit_file`/`write_file` и команды `run_command`.
   - Исходящий JSON `formatAgyOutput` добавлял поля `"decision"` и `"injectSteps": ["..."]` во все события, хотя строгий protojson-парсер Antigravity принимает для `SessionStart`/`PreInvocation` только `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}`, для `PreToolUse` только `{"decision":"allow|deny|ask","reason":"..."}`, для `PostToolUse` только `{}`, а для `Stop` только `{"decision":"continue","reason":"..."}` или `{}`.
2. **Дыра `fail-open` на ветке `main` без активного запуска (`hook_events.go`):**
   - Когда агент находился в корне репозитория на ветке `main` без активного `work_run` (`runErr != nil`) и без явных флагов `-task`/`-run`, `hookPreToolCheck` возвращал `Allowed: true`. Любая запись файлов или мутирующая shell-команда в `main` проходила без контроля scope и без worktree-изоляции.
   - Файлы `.git/hooks/*` и переменные аварийного обхода (`CTX_ALLOW_DIRECT_MAIN`, `CTX_HOOK_UNBOUND_MAIN`) не входили в защищаемый периметр агента (`internal/hook/policy.go`).
3. **Трение между полным L1–L3 конвейером и живой парной разработкой + «слепые» прямые коммиты:**
   - Для быстрых правок в паре с оператором полный цикл «письмо → план → ревью плана → запуск → ревью части» создавал избыточную задержку, провоцируя разработчиков отключать хуки и коммитить прямо в `main`.
   - При любом прямом коммите в `main` (хотфикс, ручной мердж, релизный тэг) `ctx-desk` и граф реальности ([ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md)) не получали события о сдвиге `main`.

```mermaid
flowchart LR
  subgraph IDE["Antigravity agy / Codex"]
    AGY["PreToolUse / PreInvocation / Stop\n(строгий protojson)"]
  end

  subgraph Git["Локальный Git"]
    GH["pre-commit / pre-push\n(ctx hook --harness git)"]
    OOB["OOB Git Watcher\n(прямые коммиты в main)"]
  end

  subgraph Policy["Политика и периметр"]
    GUARD["Fail-closed Unbound-Main Guard\n+ .git/hooks/* периметр"]
    PAIR["Операторский ctx pair\n(монотонные волны Progent)"]
    ARCH["Stop-gate + Reflexion AST"]
  end

  AGY --> GUARD
  AGY --> ARCH
  GH --> GUARD
  GH --> ARCH
  PAIR --> GUARD
  OOB --> ARCH
```

## Решение

### 1. Настоящий догфудинг: нативный протокол `agy`, Git-хуки и `fail-closed` на `main`

- **Строгий protojson для `agy` (`internal/hook/protocol.go`):**
  - `ParseInput` разбирает реальные поля Antigravity (`conversationId`, `toolCall.name`, `toolCall.args`, `CommandLine`, `Path`/`TargetFile`/`AbsolutePath`, `continuationActive`, `invocationNum`) с обратной совместимостью для плоского формата.
  - `formatAgyOutput` выдаёт строго валидный для каждого события protojson:
    - `SessionStart`: `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}` либо `{}` при отсутствии контекста.
    - `PreInvocation` (`before_turn`): `{}` при `invocationNum > 0` или пустом контексте; иначе `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}` (без `"decision"`).
    - `PreToolUse`: `{"decision":"allow"}`, `{"decision":"deny","reason":"..."}` или `{"decision":"ask","reason":"..."}` (без `"injectSteps"`).
    - `PostToolUse`: `{}` (без `"decision"` и `"injectSteps"`).
    - `Stop`: `{"decision":"continue","reason":"..."}` при блокировке Stop-gate, иначе `{}`.
- **Нативный `.agents/hooks.json` и установка Git-хуков (`ctx init --git-hooks`, `make dogfood`):**
  - `ctx init` генерирует для `agy` нативный `.agents/hooks.json` с корневым ключом `"ctx-next"` (`SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`), аккуратно мигрируя устаревшую обёртку `"hooks"` с сохранением пользовательских записей, при этом `.codex/hooks.json` остаётся в формате Codex.
  - Флаг `ctx init --git-hooks` идемпотентно устанавливает управляемый блок `# BEGIN ctx-next managed hook` ... `# END ctx-next managed hook` в `pre-commit` и `pre-push` (через `git rev-parse --git-path hooks`, с правами `0755` и сохранением существующих хуков пользователя), вызывая `ctx hook --harness git --event pre_commit|pre_push`.
  - В `internal/hook/protocol.go` добавляется `HarnessGit` (`"git"`) с событиями `pre_commit` и `pre_push` (выход `0` при разрешении, выход `1` + `stderr` при отказе). `pre_commit` блокирует коммит в `main`/`master` (если оператор не задал `CTX_ALLOW_DIRECT_MAIN=1`) и сканирует staged-дифф на секреты (`CheckContentSecrets`); `pre_push` блокирует push в `main`/`master` и запускает `openspec.CheckReflexion` при наличии `openspec/architecture.yaml`.
  - `ctx init` создаёт стартовый `.ctx/checks.json` при его отсутствии, а `DefaultArchCheck` в Stop-gate дополнительно прогоняет `openspec.CheckReflexion` для непустого списка C4-компонентов.
  - `ctx doctor` проверяет нативную схему `.agents/hooks.json` (`"ctx-next"` с `PreInvocation` и `PreToolUse`) и статус `.git/hooks/{pre-commit,pre-push}`.
  - В `Makefile` добавляется цель `make dogfood` (`build` → `./bin/ctx setup --install-bin` → `./bin/ctx init --git-hooks` → `./bin/ctx doctor`).
- **Закрытие дыры `fail-open` на `main` и защита периметра:**
  - В `hookPreToolCheck` (`internal/agentcli/hook_events.go`): внутри связанного проекта (`isBoundProjectWorktree`) при отсутствии активного `work_run` и нахождении на целевой ветке (`main`/`master`) разрешаются только read-only инструменты (`read_file`, `view_file`, `grep_search`, `list_dir` и т.д.) и read-only shell-команды (`PhaseReview`). Любые мутирующие инструменты и команды отклоняются (`deny`) с подсказкой открыть `ctx pair start` или `ctx agent start` (либо переводятся в `ask` при операторском `CTX_HOOK_UNBOUND_MAIN=ask`).
  - В `internal/hook/policy.go` каталог `.git/hooks/` добавлен в `CheckHarnessPerimeterPath`, а любые shell-команды агента, содержащие `CTX_ALLOW_DIRECT_MAIN` или `CTX_HOOK_UNBOUND_MAIN`, безусловно отклоняются с правилом `harness_perimeter_denied`.

### 2. Операторский `ctx pair` и монотонные волны Progent

- Для живой парной разработки вводится облегчённый контур **`ctx pair`** (строго операторская команда; агент не имеет права запускать или расширять её самостоятельно, в полном соответствии с [ADR-0006](ADR-0006-hooks-and-cli-split.md)):
  - Оператор запускает `ctx pair start` — создаётся короткоживущий worktree и привязка `work_run` с начальным списком путей `scope` (волна 0), без обязательного прохождения полного L2-согласования плана, но с сохранением изоляции worktree, проверки секретов, периметра и Stop-gate.
  - Расширение `scope` в ходе парной сессии происходит **монотонными волнами (Progent waves)**: каждый следующий набор путей утверждается оператором, не ослабляет 2D-IFC taint-ограничения ([ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)) и фиксируется в журнале `ctx-desk` для последующего слияния и ретроспективного аудита.
  - Закрытие парной сессии (`ctx pair finish` / `ctx merge`) проходит ту же проверку чистого дерева, `Reflexion` AST и `Stop-gate`, что и штатная задача.

### 3. Внеполосный наблюдатель `main` (`Out-of-Band Direct-to-Main Git Watcher`)

- Для честности графа знаний при операторских хотфиксах (`CTX_ALLOW_DIRECT_MAIN=1`), ручных мерджах и внешних `git pull` вводится внеполосный наблюдатель (`OOB Git Watcher`):
  - При обновлении `HEAD` целевой ветки, не связанном с записью `merge` в `ctx-desk`, наблюдатель фиксирует диапазон коммитов `prev_sha..head_sha`, изменённые файлы и затронутые C4-компоненты.
  - Неучтённые коммиты отображаются в ленте событий и запускают пересчёт событийного дрейфа `drift_suspect` ([ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md)) для затронутых ADR и спецификаций OpenSpec, не блокируя работу оператора задним числом.

## Сохранение архитектурных инвариантов

| Базовый ADR | Ключевой инвариант | Как сохраняется в ADR-0017 |
|---|---|---|
| [ADR-0002](ADR-0002-part-review.md) | Части работы и приёмка привязаны к версиям и проверяемым путям | Парные волны `ctx pair` сохраняют явный `scope` путей и проверяемый результат перед слиянием; штатный L1–L3 конвейер не меняется |
| [ADR-0003](ADR-0003-worktree-boundary.md) | Граница worktree: агент не пишет напрямую в `main` | Дыра `fail-open` в `hookPreToolCheck` закрыта; `pre-commit`/`pre-push` дублируют запрет записи в `main`/`master`; `ctx pair` также работает в worktree |
| [ADR-0005](ADR-0005-versioned-contracts.md) | Версионированные контракты и воспроизводимые проверки | `Stop-gate` и `pre-push` прогоняют `openspec.Load` и `openspec.CheckReflexion`; `.ctx/checks.json` версионирует проверки |
| [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) | 2D-IFC taint, монотонный `PreToolUse` и защита периметра | Агент не может модифицировать `.git/hooks/*` или передавать `CTX_ALLOW_DIRECT_MAIN`/`CTX_HOOK_UNBOUND_MAIN`; волны `ctx pair` не снимают taint |
| [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) | Риск-пропорциональный контроль без лишнего трения | Низкорисковые парные правки идут через операторский `ctx pair` вместо отключения хуков, сохраняя высокую видимость рисков в Desk |
| [ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md) | Событийный дрейф графа от реальных изменений в Git | Внеполосный наблюдатель `main` подаёт реальные прямые коммиты в модель дрейфа и не даёт графу «ослепнуть» |

## Альтернативы и последствия

- **Оставить единый формат `.agents/hooks.json` и `.codex/hooks.json` через `{"hooks": ...}`** — отвергнуто: Antigravity (`agy`) ожидает верхнеуровневые группы с `PreInvocation` и строгим protojson, поэтому «единый» формат тихо ломал хуки в `agy`.
- **Полагаться только на IDE-хуки без Git-хуков** — отвергнуто: терминальные сессии, сторонние скрипты и ручные `git commit` обходят IDE-хуки; дублирование в `pre-commit`/`pre-push` создаёт второй эшелон обороны.
- **Полностью запретить прямые коммиты в `main` даже для оператора** — отвергнуто: в аварийных ситуациях оператору нужен явный, аудируемый побег (`CTX_ALLOW_DIRECT_MAIN=1`), который закрыт для агентов через `PreToolUse` и виден внеполосному наблюдателю.
- **Последствия:**
  - Репозитории со старым `.agents/hooks.json` (`{"hooks": ...}`) должны выполнить `ctx init` (или `make dogfood`) для автоматической миграции на `"ctx-next"`; `ctx doctor` явно диагностирует устаревшую схему.
  - Все три этапа реализации завершены и приняты в кодовой базе: (1) нативный протокол `agy`, `HarnessGit`, `fail-closed` на `main`, `ctx init --git-hooks`, `Reflexion` в `Stop-gate` и `make dogfood`; (2) операторский `ctx pair start|finish|abort` (с автоматической эскалацией L2/L3 и `--auto-merge` для чистого fast-forward), монотонные волны Progent `ctx agent wave spawn|status` и lineage-scoped IFC taint; (3) серверный OOB Git Watcher (`WalkFirstParentCommits`, `harness_merge_log`, `POST /api/oob/{id}/check-drift`) и отображение `Git · main` в Sliding Desk (Task Picker, `Сегодня`, `RealityGraph` и Collision Radar).
  - Дополнительно весь SQL-слой `internal/desk` переведён на типобезопасную кодогенерацию `sqlc` (`sqlc.yaml`, `internal/desk/sql/{migrations,queries}/*.sql` → `make sqlc` → `internal/desk/dbgen/`) с AST-стражем `TestNoInlineSQLInDeskGoFiles`, исключающим сырой inline SQL в `internal/desk/*.go`.

## Проверка

1. **Протокол `agy` и `HarnessGit`:** юнит-тесты `internal/hook/protocol_test.go` проверяют разбор `conversationId`/`toolCall`/`Path`/`CommandLine`/`invocationNum`/`continuationActive`, строгий protojson вывод для всех 5 событий `agy` (без лишних полей) и коды выхода `0`/`1` для `HarnessGit`.
2. **Периметр и `fail-closed` на `main`:** тесты `internal/hook/policy_test.go` и `internal/agentcli/hook_test.go` подтверждают запрет редактирования `.git/hooks/*`, запрет `CTX_ALLOW_DIRECT_MAIN`/`CTX_HOOK_UNBOUND_MAIN` в командах агента, `deny`/`ask` на мутации в несвязанной ветке `main` при разрешении read-only операций.
3. **Установка, `Stop-gate` и `doctor`:** тесты `internal/agentcli/init_test.go`, `internal/agentcli/doctor_test.go`, `internal/hook/stopgate_test.go` и `cmd/vrn-agent/hook_test.go` проверяют идемпотентность `ctx init --git-hooks`, миграцию `.agents/hooks.json`, проверку `Reflexion` в `DefaultArchCheck`/`pre_push` и диагностику `ctx doctor`.
4. **`ctx pair`, волны Progent и lineage-scoped IFC taint:** тесты `internal/desk/transaction/pair_test.go`, `internal/desk/transaction/wave_test.go` и `internal/desk/transaction/taint_test.go` проверяют операторскую границу `403` на `/api/pair/*`, автоматическую эскалацию (защищённые контракты, высокий риск, `test-guard`, `reflexion`), монотонное сужение `allowed_paths`, попарную непересекаемость worktree и lineage-scoped taint без заморозки чужих задач.
5. **OOB Git Watcher, UI и `sqlc`:** тесты `internal/gitcheck/commits_test.go`, `internal/desk/orchestration/integration/oob_git_test.go`, `internal/desk/orchestration/coordination/sql_hygiene_test.go`, `web/test/use-desk-data.test.ts` и `web/test/reality-graph.test.ts` проверяют `WalkFirstParentCommits`, нулевые ложные срабатывания для слияний харнесса (`harness_merge_log`), расчёт дрейфа `POST /api/oob/{id}/check-drift`, проекцию `Git · main` в UI/Collision Radar и запрет inline SQL (`TestNoInlineSQLInDeskGoFiles`).

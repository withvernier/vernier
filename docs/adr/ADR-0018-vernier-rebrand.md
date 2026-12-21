---
status: accepted
affects_c4: [agent, desk, gitcheck, ui-kit, ui-api, ui-hq, ui-desk, macos-shell, model, security, spec-catalog, eval, jira]
capabilities: [agent-inbox, context-sources, mail, spec-governance, work-review, worktree-git]
---

# ADR-0018: Полный жёсткий ребрендинг системы в Vernier (`vrn`) без legacy-алиасов

> **Уточнение (ADR-0029):** упомянутая в описании Decision Cockpit шкала гейтов согласования `L0–L4` заменена на `A0–A4` в [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) (`L0–L2` зарезервированы за `--tier` раскрытия контекста).
>
> **Уточнение (ADR-0047):** исторический компонент `ctx-compare` выведен из репозитория в рамках Wave 0 по [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md).

## В трёх правилах (объяснение за 60 секунд)

1. **Единый продуктовый бренд — Vernier (`vrn`).** Система переименовывается из рабочего имени `CTX Next` (`sdd-harness-next`) в **Vernier** — от шкалы нониуса, которая скользит вдоль основной шкалы и без иллюзий сверяет замысел (`OpenSpec` / `ADR` / `C4`) с реальностью кода (`Git` / `AST Reflexion`). Подсистемы сохраняют свои имена: рабочий стол **Sliding Desk**, контур решений **Decision Cockpit (L0–L4)** и движок связей **RealityGraph**.
2. **Жёсткий срез без legacy-алиасов.** Все пользовательские, протокольные и инженерные идентификаторы переводятся на `vrn` / `vernier` / `VRN-*` синхронно: CLI (`vrn`, `vrn-desk`, `vrn-agent`, `vrn-compare`), Go-модуль (`module vernier`), каталог данных (`~/.vernier`, `~/.vernier-demo`), переменные окружения (`VRN_*`), HTTP-заголовки (`X-VRN-*`), префикс задач (`VRN-N`), хуки (`.agents/hooks.json` → `"vernier"`, `.codex`, Git-хуки), навык (`skills/vernier/`) и ссылки GitHub (`withvernier/vernier`).
3. **Сохранность данных через явную SQL-миграцию и поэтапный cutover.** Внутри `internal/desk/sql/migrations/` добавляется миграция, переводящая сохранённые строковые ссылки и ключи `CTX-N` → `VRN-N` в PostgreSQL 17 (через `sqlc`), а локальное переключение догфудинга выполняется оператором один раз после L4-слияния (`make dogfood`, перенос `~/.ctx-next` → `~/.vernier`, запуск `vrn desk start`).

## Контекст

Рабочее имя `CTX Next` (`sdd-harness-next`) возникло на этапе прототипирования как альтернатива внешнему `CTX Hub` ([ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0006](ADR-0006-hooks-and-cli-split.md)). По мере развития проекта до 17 ADR, 11 C4-компонентов, Sliding Desk, 2D-IFC, OOB Git Watcher и `RealityGraph` старое имя создаёт три проблемы:

1. **Смешение с внешним `CTX Hub`:** однокоренное имя `ctx` / `CTX Next` путает локальный SDD-харнесс с внешним сервисом `CTX Hub` (который остаётся лишь внешним коннектором в компоненте сравнения снимков).
2. **Отсутствие продуктовой идентичности:** репозиторий `sdd-harness-next` и CLI `ctx` не отражают эстетику **Quiet Luxury** и центральную метафору системы — точный скользящий прибор сверки замысла с кодом.
3. **Накопление переходного технического долга:** поддержание двойных бинарников (`ctx` / `ctx-agent` / `ctx-next`), двойных заголовков и двойных переменных окружения усложняет хуки безопасности, аудит периметра и документацию.

## Рассмотренные варианты

| Вариант | Суть | Решение |
| :--- | :--- | :--- |
| **`reg` (от RealityGraph)** | 3-буквенный CLI от названия графа | Отклонено: жёсткие коллизии с Windows `reg.exe` / Docker Registry / regex, занятость бренда `RealityGraph` в AR/AI и сужение бренда до одного графа. |
| **`mb` (от MagicBullet)** | 2-буквенный CLI | Отклонено: противоречит анти-магической детерминированной философии системы, конфликтует с MB (мегабайты) и брендом Magic Bullet. |
| **Realis (`realis`)** | Эпистемический бренд от *realis mood* | Сильный альтернативный вариант, но 6-буквенный CLI длиннее в ежедневном наборе и создаёт лёгкую тавтологию с `RealityGraph`. |
| **Vernier (`vrn`) — жёсткий срез** | Инженерный бренд + 3-буквенный CLI `vrn` + префикс `VRN-N` без legacy | **Выбрано:** идеальное совпадение с Sliding Desk и AST Reflexion, короткий CLI `vrn`, чистый префикс `VRN-N`, свободная ниша среди AI coding CLI и отсутствие тавтологии с `RealityGraph`. |

## Решение

### 1. Карта переименования (без legacy-алиасов)

| Слой | Было (`CTX Next`) | Стало (`Vernier`) |
| :--- | :--- | :--- |
| Продуктовый бренд | `CTX Next` | **Vernier** |
| Go-модуль (`go.mod`) | `sdd-harness-next` | `vernier` |
| Репозиторий и Pages | `sdd-harness-next` | `withvernier/vernier` |
| CLI-бинарники (`cmd/`) | cmd/ctx, cmd/ctx-desk, cmd/ctx-agent, cmd/ctx-next | `cmd/vrn`, `cmd/vrn-desk`, `cmd/vrn-agent`, cmd/vrn-compare |
| Префикс задач | `CTX-N` | `VRN-N` (включая SQL-миграцию `015_rebrand_vrn_task_keys.sql`) |
| Каталоги данных | `~/.ctx-next`, `~/.ctx-next-demo` | `~/.vernier`, `~/.vernier-demo` |
| HTTP-заголовки | `X-CTX-Desk`, `X-CTX-Actor` | `X-VRN-Desk`, `X-VRN-Actor` |
| Переменные окружения | `CTX_PORT`, `CTX_DESK_BIN`, `CTX_NEXT_*`, `CTX_ALLOW_DIRECT_MAIN`, `CTX_HOOK_UNBOUND_MAIN` | `VRN_PORT`, `VRN_DESK_BIN`, `VRN_*`, `VRN_ALLOW_DIRECT_MAIN`, `VRN_HOOK_UNBOUND_MAIN` |
| Хуки и правила | `.agents/hooks.json` (`"ctx-next"`), `~/.codex/rules/ctx.rules`, `.ctx` | `.agents/hooks.json` (`"vernier"`), `~/.codex/rules/vrn.rules`, `.vrn` |
| Встроенный навык | `skills/ctx-next/` | `skills/vernier/` |
| Печатные PDF (`output/pdf/`) | `ctx-*.pdf` | `vernier-*.pdf` |

*(Внешняя система `CTX Hub` в internal/ctx и cmd/vrn-compare сохраняет своё историческое имя как сторонний источник данных.)*

### 2. Архитектура бренда

- **Vernier** (`vrn`) — имя продукта и CLI.
- **Sliding Desk** — рабочее пространство скользящих листов (`web/` → `internal/desk/ui/`), дополненное минималистичным SVG-знаком нониуса (две смещённые риски шкалы).
- **Decision Cockpit** — модель градуированного участия **L0–L4**.
- **RealityGraph** — единый двунаправленный граф реальности ([ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)).

### 3. Поэтапная реализация и сопутствующие догфудинг-фиксы

1. **R1 (Контракт):** `ADR-0018`, реестр ADR и OpenSpec `openspec/changes/archive/rebrand-vernier/`.
2. **R2 (Go-ядро, CLI, БД, хуки, OpenSpec/C4):** полный перенос Go-кода, `sqlc`-миграция `CTX-N` → `VRN-N`, обновление `openspec/architecture.yaml`, `openspec/specs/`, `skills/vernier/`, CI/Docker/Makefile/scripts + разрешение безопасного bootstrap `git worktree add` в `PreToolUse` для штатного старта задач из корня репозитория.
3. **R3 (Web UI, OpenAPI/Orval, E2E):** ребрендинг `web/` и `e2e/`, SVG-знак нониуса, перегенерация OpenAPI/Orval и `internal/desk/ui/`, фикс отображения кнопки L4-слияния поверх OOB `Git · main` и добавление действия снятия случайного утверждения (`claim`).
4. **R4 (Документация, VitePress и PDF):** обновление `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `docs/`, портала `docs-site/` (`make pages`) и печатных PDF (`make pdfs`, `make test-pdfs`).

## Последствия

- **Breaking change для локальных установок:** после L4-слияния оператор однократно переносит каталог данных (`mv ~/.ctx-next ~/.vernier`), запускает `make dogfood` (ставит `vrn`, `vrn-desk`, навык `vernier`, обновляет `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`) и поднимает `vrn-desk` (`./start.command`), при старте которого автоматически накатывается SQL-миграция `015_rebrand_vrn_task_keys.sql`.
- **Чистота кодовой базы:** отсутствие legacy-алиасов исключает дублирование логики аутентификации (`X-VRN-*`), хуков безопасности (`VRN_ALLOW_DIRECT_MAIN`) и парсеров задач (`VRN-\d+`).
- **Исторические ADR (`ADR-0001..ADR-0017`):** не переписываются задним числом как исторические записи, а связываются с данным решением; актуальная документация, OpenSpec и C4-манифест переходят на Vernier.

## Способ проверки

1. `make sqlc`, `make test-go` (включая `TestNoInlineSQLInDeskGoFiles` и тест SQL-миграции `015_rebrand_vrn_task_keys.sql`), `make test-pages`.
2. `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.
3. `make test-web` и визуальная проверка **Vernier Sliding Desk** в headless Chrome (`1440px`/`1024px`/`390px`, light/dark).
4. `make pages` (`ignoreDeadLinks: false`), `make pdfs` и `make test-pdfs`.
5. Отсутствие непреднамеренных остатков `X-CTX-`, `CTX_PORT`, `CTX_DESK_BIN`, `~/.ctx-next`, cmd/ctx и `sdd-harness-next` вне исторических ADR/архивов и коннектора внешнего `CTX Hub`.

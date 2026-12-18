# Руководство для разработчиков (CONTRIBUTING)

Спасибо за интерес к **Vernier** — локальному Spec-Driven Development (SDD) harness и Sliding Desk Decision Cockpit для агентной разработки. Этот документ описывает настройку среды, рабочий процесс внутри Vernier, правила OpenSpec/ADR, кодогенерацию OpenAPI/Orval и обязательные гейты качества.

Подробные инженерные руководства собраны в [`docs/dev/index.md`](docs/dev/index.md).

## Требования к окружению

| Инструмент | Минимальная / рекомендуемая версия | Зачем нужен |
| :--- | :--- | :--- |
| **Go** | **1.26.10+** (см. [`go.mod`](go.mod)) | Сборка `vrn`, `vrn-agent`, `vrn-desk`, `vrn-compare`, экспорт OpenAPI, генератор портала `pagesgen` и запуск Go-тестов с `-race`. |
| **PostgreSQL** | **17** (`pg_config`, `initdb`, `pg_ctl` в `PATH`) | Локальная БД экземпляра `vrn-desk` и интеграционные тесты (`TestDeskPostgres`). |
| **Bun** | **1.2+** | Сборка Sliding Desk UI (`web/` на Vite 6 + React 19 + Tailwind v4), TypeScript typecheck, Orval-генерация API, `bun test` и сборка VitePress-портала (`docs-site/`). |
| **Git** | **2.38+** | Worktree-изоляция, сверка `tree_sha` и бесконтактный 3-way `git merge-tree`. |

> [!TIP]
> На macOS (Homebrew) добавьте бинарники PostgreSQL 17 в `PATH`:
> `export PATH="/opt/homebrew/opt/postgresql@17/bin:$PATH"` (Apple Silicon) или `/usr/local/opt/postgresql@17/bin`.

## Сборка и проверки

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# 1. Собрать бинарники bin/vrn, bin/vrn-agent и bin/vrn-desk
make build

# 2. Запустить полный набор проверок (Go -race, pagesgen, web tsc + vite build)
make test

# 3. Пересобрать Sliding Desk UI (web/ -> internal/desk/ui/)
make web-build

# 4. Перегенерировать OpenAPI 3.1 и клиент Orval при изменении Go API
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api

# 5. Собрать документацию GitHub Pages (VitePress + Mermaid)
make pages
```

Для локального запуска Почты в режиме разработки используйте `vrn desk start` или `go run ./cmd/vrn-desk -project -repo .` (подробнее в [`docs/dev/development.md`](docs/dev/development.md)).

## Работа внутри Vernier

Разработка самого репозитория следует тому же SDD-процессу, который реализует Vernier:

### 1. Изолированные Git worktree

Каждая задача ведётся в отдельной ветке `feat/vrn-N` и изолированном рабочем дереве `.worktrees/vrn-N` от актуального `main`:

```sh
git worktree add -b feat/vrn-N .worktrees/vrn-N main
vrn worktree audit
```

Не ведите разработку нескольких задач в одном рабочем дереве и не переключайте целевую ветку `main` одновременно с подтверждением слияния в Почте.

### 2. Жизненный цикл задачи `vrn agent`

Полный цикл выполнения части плана `R1..Rk`:

```text
brief -> proposal -> plan -> start -> check-write -> evaluate -> submit -evidence -> L2 review -> L4 merge
```

1. **Ориентация (`brief`, `next`, `context`):** агент читает очередь задач и актуальный контекст с курсором `--since`.
2. **Предложение (`proposal`):** при появлении новой работы формируется предложение для решения человека в Почте.
3. **План (`plan`, гейт L2):** задаётся состав частей `R1..Rk`, проверяемые критерии, объявленные входы (`-input`), обязательные проверки (`-check`), при необходимости OpenSpec change (`-change <slug>`) и точный список разрешённых путей записи (`-path`).
4. **Старт (`start`):** открывается активный запуск (`work_run`) для конкретной части, ветки и worktree.
5. **Контроль записи (`check-write`):** перед любой записью в файл инструмент или хук `pre_tool` вызывает `vrn agent check-write` — сервер сверяет путь с утверждённой областью запуска и отсутствием `taint`.
6. **Независимая проверка (`evaluate`, гейт L0):** `vrn agent evaluate` запускает команды проверки во временном read-only detached worktree по точному `tree_sha` и формирует `evidence_sha256`.
7. **Предъявление (`submit -evidence`):** результат привязывается к точному `HEAD` коммиту и доказательствам сценариев. Сервер проверяет реальный diff через `gitcheck.CheckDiff`.
8. **Приёмка (L2) и локальное слияние (L4):** разработчик принимает части результата в Почте `vrn-desk` и подтверждает fast-forward или бесконтактный 3-way merge в целевую ветку.

### 3. Строгая область записи и правило завершающего `/`

- **Файлы** указываются точным относительным путём от корня репозитория (например, `CONTRIBUTING.md`, `docs/go.md`).
- **Каталоги** ОБЯЗАТЕЛЬНО указываются с завершающим `/` (например, `docs/dev/`, `web/src/`, `scripts/pagesgen/`). Без завершающего `/` путь трактуется как конкретный файл, а не префикс каталога.
- Изменения вне утверждённых путей отклоняются на этапе `pre_tool` / `check-write` и блокируют `submit` при серверной сверке Git-diff.
- Агентам запрещено изменять файлы периметра harness (`.agents/hooks.json`, `.codex/hooks.json`, `.codex/rules/vrn.rules`, установленные навыки) и вызывать операторские команды (`vrn setup`, `vrn init`, `vrn hook`, `vrn backup`, `vrn desk`, `vrn worktree prune`).

### 4. Конвенции OpenSpec и ADR

- Базовые спецификации возможностей живут в [`openspec/specs/`](openspec/README.md) (`spec.md` с требованиями `### Requirement:` и сценариями `#### Scenario:`).
- Предлагаемые изменения спецификаций оформляются в `openspec/changes/<slug>/`.
- Манифест архитектуры C4 и трассы код → тест описаны в [`openspec/architecture.yaml`](openspec/architecture.yaml).
- Архитектурные решения фиксируются в [`docs/adr/ADR-NNNN-*.md`](docs/adr/README.md) (18 ADR) с YAML frontmatter (`status`, `affects_c4`, `capabilities`).
- После изменения спецификаций, ADR или трасс обязательно проверяйте каталог:

```sh
vrn agent spec validate
vrn agent arch trace ADR-0006
vrn agent arch check
```

## Гейты качества и архитектурные бюджеты

Перед подачей результата (и перед коммитом) должны быть пройдены все релевантные проверки:

| Проверка | Команда | Порог / критерий прохождения |
| :--- | :--- | :--- |
| **Go unit & integration + race** | `go vet ./... && go test -race ./...` | 0 ошибок, 0 data races (для `TestDeskPostgres` нужен `pg_config`). |
| **Pages generator** | `go vet -tags pagesgen ./scripts/... && go test -race -tags pagesgen ./scripts/...` | 100% PASS, 0 битых ссылок, 0 устаревших ссылок. |
| **Web UI TypeScript, сборка и тесты** | `cd web && ./node_modules/.bin/tsc --noEmit && bun run build && bun test` | 0 ошибок компиляции TypeScript, чистая сборка Vite 6 в `internal/desk/ui/`, все unit-тесты (включая `reality-graph.test.ts`) зелёные. |
| **Синхронизация OpenAPI / Orval** | `go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api` | При любом изменении маршрутов/схем Huma v2 спецификация `web/openapi.json` и клиент `web/src/api/generated/` перегенерированы. |
| **Архитектура C4 & OpenSpec** | `vrn agent arch check` | 0 нарушений зависимостей C3, все трассы и OpenSpec валидны. |
| **Бюджет эрозии кода** | `vrn agent arch check -erosion` | **≤ 600 строк/файл**, **≤ 120 строк/функция**, **≤ 15% clone ratio** (окно 6 строк) в продуктовом Go-коде. |
| **Защита тестов (AST)** | `vrn agent test-guard -base main -worktree` | `findings: []` — запрещено удалять тесты, добавлять `t.Skip*`/`.skip` или сокращать проверки вдвое. |
| **Doc-gardening аудит** | `vrn doctor -garden` | Read-only аудит свежести OpenSpec, ADR, C4 и документации. |
| **Сборка VitePress-портала** | `make pages` | 0 dead links (`ignoreDeadLinks: false`), 0 предупреждений Vue-компилятора, создан `.nojekyll`. |

### Обязательная визуальная проверка в headless Chrome (CDP)

Любые изменения в **Web UI (`web/`)** или **документационном портале (`docs-site/`, `scripts/pagesgen/`, `docs/dev/`)** требуют реальной визуальной верификации в headless Chrome через CDP:

1. Соберите артефакт (`make web-build && make build` для UI или `make pages` для портала).
2. Поднимите локальный сервер на временном порту (например, `127.0.0.1:18803`) и снимите скриншоты ключевых экранов в **тёмной и светлой темах** на десктопе (`1440×900`) и мобильном/узком вьюпорте (`390×844` / `520×920`).
3. Визуально проверьте отсутствие горизонтального переполнения (`scrollWidth <= innerWidth`), корректный рендеринг SVG/Mermaid-диаграмм и кривых `DeskFlowLines`, контраст текста и отсутствие консольных ошибок.
4. Остановите временный сервер и не коммитьте сгенерированные артефакты (`docs-site/content`, `docs-site/.vitepress/dist`, `docs-site/node_modules`).

Подробные команды и рецепты разработки — в [`docs/dev/development.md`](docs/dev/development.md) и [`docs/dev/web-ui.md`](docs/dev/web-ui.md).

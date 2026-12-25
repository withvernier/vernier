# Повседневный цикл разработки

Это практическое руководство по локальной настройке окружения, сборке, тестированию, генерации OpenAPI/Orval, визуальной проверке и поддержанию здоровья кодовой базы Vernier.

## 1. Настройка PostgreSQL 17

`vrn-desk` и интеграционные тесты (`TestDeskPostgres`) автоматически инициализируют изолированный кластер PostgreSQL 17 в локальном каталоге данных и используют утилиты `pg_config`, `initdb` и `pg_ctl` из `PATH`. Системный демон PostgreSQL запускать не требуется.

### macOS (Homebrew)

```sh
brew install postgresql@17

# Apple Silicon:
export PATH="/opt/homebrew/opt/postgresql@17/bin:$PATH"
# Intel Mac:
# export PATH="/usr/local/opt/postgresql@17/bin:$PATH"

pg_config --version   # PostgreSQL 17.x
```

### Ubuntu / Debian (репозиторий PGDG)

```sh
sudo apt-get update
sudo apt-get install -y postgresql-17 libpq-dev
export PATH="/usr/lib/postgresql/17/bin:$PATH"

pg_config --version   # PostgreSQL 17.x
```

> [!NOTE]
> Если `pg_config` недоступен в `PATH` (или указан флаг `-short`), `TestDeskPostgres` пропускается. Перед сдачей изменений в `internal/desk` обязательно убедитесь, что `pg_config` виден и интеграционные тесты PostgreSQL реально прошли (`PASS`).
>
> Для ускорения локальных и CI-прогонов тестовый harness (`internal/desk/desktest/`) поддерживает общий кластер PostgreSQL 17 через переменную окружения `VRN_TEST_PG_SOCKET` (каталог Unix-сокета запущенного PG17): при её установке каждый пакет создаёт изолированную БД внутри общего кластера вместо запуска отдельного `initdb`/`pg_ctl`.

## 2. Цели `Makefile`

| Команда | Что делает |
| :--- | :--- |
| `make build` | Собирает `web-build`, затем `bin/vrn`, `bin/vrn-agent` и `bin/vrn-desk` с `-trimpath -ldflags="-s -w"`. |
| `make sqlc` | Генерирует типобезопасный SQL-слой `internal/desk/dbgen/` из `internal/desk/sql/queries/*.sql`. |
| `make generate-api` | Экспортирует `web/openapi.json` и перегенерирует клиент Orval (`web/src/api/generated/`). |
| `make web-build` | Устанавливает зависимости основного Sliding Desk UI (`web/`, `bun install --frozen-lockfile`) и собирает Vite 6 бандл прямо в `internal/desk/ui/`. |
| `make dogfood` | Собирает бинарники, устанавливает `vrn` и навыки, запускает `vrn init --git-hooks`, `vrn doctor` и синхронизирует `Vernier.app` (macOS). |
| `make macos-install` / `macos-sync` / `macos-dmg` | Сборка, быстрое in-place обновление (`~5 с`) и упаковка `.dmg` приложения `Vernier.app` (macOS). |
| `make lint` / `lint-diff` / `lint-critical` | Запускает `golangci-lint run ./...` по Go-кодовой базе (`lint-diff` проверяет только изменения от `LINT_BASE=main`, `lint-critical` включает `bodyclose,errcheck,ineffassign`). Для фронтенда отдельно используется `cd web && bun run lint:check` (`biome check`). |
| `make test-go` | Выполняет `go vet ./...` и `go test -race -timeout 25m ./...`. |
| `make test-pages` | Выполняет `go vet -tags pagesgen ./scripts/...` и `go test -race -tags pagesgen ./scripts/...`. |
| `make test-web` | При необходимости устанавливает зависимости и запускает `tsc --noEmit`, `bun test` (включая `i18n-parity.test.ts` и `sheet-scroll-preservation.test.tsx`) и `bun run build` в каталоге `web/`. |
| `make test` | Последовательно запускает `test-go`, `test-pages` и `test-web`. |
| `make test-t0` | Быстрые модульные тесты без Git, PostgreSQL и Bun. |
| `make test-t1` | T0 и тесты отдельных компонентов, включая индексатор и координатор. |
| `make test-t2` | Все пакеты Go, включая тесты с Git и PostgreSQL. |
| `make test-t3` | Полный `make test` с vet, детектором гонок, Pages и веб-проверками. |
| `make health BASE=main` | Строгая сверка архитектуры, сравнение эрозии с указанным коммитом и тесты T1. |
| `make spec-validate` | Проверяет `openspec/`, ADR-медиацию (`23/23` компонентов) и ADR в `docs/adr/` через `go run ./cmd/vrn agent spec validate`. |
| `make arch-check` | Выполняет строгий `vrn agent arch check -reflexion -strict` и проверку бюджета эрозии `vrn agent arch check -erosion`. |
| `make pages` | Генерирует контент VitePress (`scripts/gen_pages.go -format vitepress`), собирает сайт (`docs-site/.vitepress/dist`) и создаёт `.nojekyll`. |
| `make pdfs` / `make test-pdfs` | Сборка печатных PDF-руководств (`output/pdf/`) и проверка свежести `docs/diagrams/atlas.html` (`python3 docs/print/check_guides.py`). |
| `make release` | Кросс-компиляция релизных бинарников в `dist/$(VERSION)/` с `checksums.txt` и установочными скриптами. |
| `make clean` | Удаляет временные артефакты и каталоги сборки (`bin`, `dist`, `macos/build`, `internal/desk/ui/dist`, `docs-site/content`, `docs-site/.vitepress/{cache,dist,generated-sidebar.json}`). |

Без аргументов `make` запускает сборку. Для отдельного запуска уровней проверки подходит и `make -f mk/test.mk test-t1`. Состав пакетов задан в `mk/test.mk`. Для полного прогона Go в T2 и T3 лимит на пакет составляет 25 минут.

Перед сдачей ветки укажите в `BASE` ветку или SHA до начала изменений. Если база не задана или Git не может найти коммит, `make health` остановится до проверок. Для оценки всего накопленного долга запустите отдельно `vrn agent arch check -erosion`.

### Как выбрать проверки для изменения

```sh
go run ./cmd/vrn agent code impact internal/schedule/schedule.go
```

В JSON поле `write_candidates` предлагает пути для изменения. Сверьте их с утвержденным планом. В `read_context` перечислены связанные исходники, в `verification_targets` приведены целевые проверки, а в `contract_dependencies` указаны связанные ADR и спецификации. Несколько записей могут указывать на один тест по разным причинам. Поле `impacted_tests` включает также более широкие совпадения по пакету.

Проверьте `coverage` перед выбором тестов. При `walk_incomplete` обход не завершен, `partial_parses` учитывает частично разобранные файлы, а `output_truncated` указывает на ограничение выдачи. Пропуски отражены в `skipped_files`, исключенный сгенерированный код учитывается отдельно в `excluded_generated`. При неполном покрытии дополните целевые проверки тестами затронутого пакета.

## 3. Локальный запуск `vrn-desk`

```sh
# Рабочий экземпляр для текущего репозитория (http://127.0.0.1:8791/, БД в ~/.vernier)
go run ./cmd/vrn-desk -project -repo .

# Или через собранный CLI:
make build
./bin/vrn desk start
./bin/vrn open inbox

# Учебный (demo) экземпляр на отдельном порту (http://127.0.0.1:8792/, БД в ~/.vernier-demo)
go run ./cmd/vrn-desk -port 8792
```

Полезные флаги `vrn-desk`:
- `--mode=local|remote` (или `VRN_MODE`) — локальный loopback-режим по умолчанию либо fail-closed удалённый сервер ([ADR-0050](../adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md));
- `-listen <addr>` и `-public-host <host>` — сетевой интерфейс и ожидаемый заголовок `Host` (в `--mode=remote` или Docker);
- `-database-url <dsn>` (или `VRN_DATABASE_URL` / `DATABASE_URL`) — внешний PostgreSQL 17+ с TLS ([ADR-0051](../adr/ADR-0051-external-postgresql-and-headless-server-deployment.md));
- `-branch <name>` — целевая ветка вместо `main`;
- `-data <dir>` — отдельный каталог данных для второго репозитория;
- `-port <N>` — порт HTTP-сервера (по умолчанию `8791`).

Настройка локальной политики команд проверки для 3-way слияния (`~/.vernier/merge-checks/<project>.json`) описана в [`merge-checks.md`](merge-checks.md).

## 4. Тестирование Go (`-race`)

```sh
# Полный прогон с детектором гонок
go vet ./...
go test -race -timeout 25m ./...

# Точечный прогон отдельного пакета с выводом
go test -race -count=1 -v ./internal/desk -run TestDeskPostgres
go test -race -count=1 -v ./internal/hook
go test -race -count=1 -v ./internal/eval

# Генератор портала (требует build tag pagesgen)
go vet -tags pagesgen ./scripts/...
go test -race -v -tags pagesgen ./scripts/...
```

## 5. Разработка Web UI (`web/`) и кодогенерация OpenAPI / Orval

Основной фронтенд Sliding Desk написан на **React 19**, **TypeScript 5.7**, **Vite 6**, **Tailwind CSS v4 (OKLCH)**, **`@base-ui/react`**, **`motion`** и **TanStack Query + Orval**. При сборке он компилируется в `internal/desk/ui/` и встраивается в бинарник `vrn-desk` через `//go:embed ui`.

```sh
cd web
bun install --frozen-lockfile
./node_modules/.bin/tsc --noEmit && bun run lint:check && bun run build
bun test
# Точечная проверка паритета 9 локалей UI (ADR-0028):
bun test test/i18n-parity.test.ts
```

### Синхронизация OpenAPI 3.1, клиента Orval и встроенного UI

При любом изменении Huma v2 эндпоинтов или JSON-моделей в `internal/desk/` (или структур `internal/openspec/`, входящих в `/api/knowledge`) перегенерируйте спецификацию OpenAPI и TypeScript-клиент одной командой из корня репозитория:

```sh
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

Проверить актуальность `web/openapi.json`, клиента Orval (`web/src/api/generated/`) и встроенного бандла (`internal/desk/ui/`) **без перезаписи файлов рабочей копии** можно командой:

```sh
sh scripts/check-ui-build.sh --all
# Или по отдельности: --openapi, --orval, --ui (по умолчанию без флагов проверяется --ui)
```

Для живой разработки с HMR используйте `cd web && bun run dev` (порт `5179`): прокси в [`web/vite.config.ts`](../../web/vite.config.ts) автоматически подставляет `Authorization: Bearer <token>` из `~/.vernier/operator.token` (или `$VRN_DATA_DIR/operator.token`) для запросов `/api` и `/files` к локальному `vrn-desk`. После `bun run build` вернитесь в корень репозитория и выполните `make build`, чтобы обновить встроенные ассеты в бинарнике `vrn-desk`.

## 6. Сборка и предпросмотр VitePress-портала (`docs-site/`)

```sh
# Полная генерация контента из openspec/, docs/adr/, docs/dev/ и продакшн-сборка
make pages

# Интерактивный dev-сервер (после генерации контента)
go run -tags pagesgen ./scripts/gen_pages.go \
  -format vitepress \
  -out docs-site/content \
  -sidebar docs-site/.vitepress/generated-sidebar.json
cd docs-site && bun run dev
```

В `docs-site/.vitepress/config.mts` включён строгий режим **`ignoreDeadLinks: false`**: любая битая внутренняя ссылка или неэкранированный псевдо-HTML тег вроде `<dir>` вне блока кода остановит `make pages`.

## 7. Визуальная проверка в headless Chrome (CDP)

После изменений в `web/` или `docs-site/` обязательно проверяйте реальный рендеринг в headless Chrome на десктопе (`1440×900`, тёмная и светлая темы) и узком экране (`520×920` / `390×844`):

```sh
# Пример: раздать собранный VitePress dist под base-префиксом /vernier/
python3 -c '
import http.server, os, shutil, tempfile
root = tempfile.mkdtemp(prefix="vrn-pages-")
os.symlink(os.path.abspath("docs-site/.vitepress/dist"), os.path.join(root, "vernier"))
os.chdir(root)
http.server.ThreadingHTTPServer(("127.0.0.1", 18803), http.server.SimpleHTTPRequestHandler).serve_forever()
' &
SRV_PID=$!

# Снять скриншот через headless Chrome (macOS)
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --headless=new --disable-gpu --window-size=1440,900 \
  --screenshot=/tmp/dev-index.png \
  "http://127.0.0.1:18803/vernier/dev/"

kill "$SRV_PID"
```

Для проверки тёмной/светлой темы, SVG-рендеринга Mermaid / `DeskFlowLines` и отсутствия горизонтального переполнения (`document.documentElement.scrollWidth <= window.innerWidth`) используйте CDP (`--remote-debugging-port`) с управлением классом `dark` и чтением `console` / `Runtime.evaluate`.

## 8. Здоровье кодовой базы: `doctor -garden`, `arch check -erosion` и `test-guard`

```sh
# Аудит свежести OpenSpec, ADR, C4 и документации (read-only)
vrn doctor -garden

# Проверка архитектурных связей C3/C4, ADR-медиации и OpenSpec (строгий reflexion ratchet)
vrn agent spec validate
vrn agent arch check
vrn agent arch check -reflexion -strict

# Проверка свежести интерактивного атласа docs/diagrams/atlas.html и PDF-руководств
python3 docs/print/check_guides.py

# Полная строгая проверка бюджета эрозии: <= 600 строк/файл (Go/TS/TSX), <= 120 строк/функция (Go/TS/TSX), <= 15% clone ratio (Go)
# Показывает разбивку main/test и исключает сгенерированный код (sqlc, Orval, @generated, .d.ts)
vrn agent arch check -erosion

# Режим сравнения с базовым коммитом (ratchet, как в CI): блокирует новые и выросшие нарушения
# (включая file_lines и func_lines для модулей/компонентов/функций web/src/**/*.{ts,tsx}),
# пропускает сокращение старого долга и выводит остаток отдельно в baseline_violations
vrn agent arch check -erosion -base main

# Единый локальный/CI quality gate: строгий reflexion + erosion ratchet + актуальность OpenAPI/Orval/UI
sh scripts/check-quality.sh --base main

# AST-проверка защиты тестов от ослабления (Go, TS/JS, Python)
vrn agent test-guard -base main -worktree

# Изолированный read-only прогон проверок по точному tree_sha
vrn agent evaluate -ref HEAD -cmd "go test -race ./internal/..."

# Офлайн-анализ повторяющихся циклов вызовов и отказов (подробнее: docs/dev/loop-miner.md)
go run ./scripts/loopmine provider_jsonl=run-a.jsonl episode_trace=run-b.json
```

Подробнее об офлайн-анализе логов провайдеров и `EpisodeTrace` см. в [`loop-miner.md`](loop-miner.md).

В `checks.garden.recommendations` каждая запись содержит состояние (`status`), относительный путь к источнику (`source`), основание (`reason`) и следующий шаг (`next_step`).

- `active` означает, что в чеклисте OpenSpec есть открытые пункты или ADR находится в статусе `draft`.
- `archive_candidate` означает, что все пункты `tasks.md` отмечены. Перед переносом в архив подтвердите завершение работы и включение требований в базовые спецификации.
- `decision_pending` указывает на ADR в статусе `proposed`. `recorded` указывает на ADR с зафиксированным состоянием решения.
- `insufficient_data` означает, что доступного чеклиста с пунктами или распознанного статуса ADR нет.

Поле `needs_archiving` сохраняет прежний смысл и показывает наличие каталогов изменений вне архива. Для выбора кандидатов на архивирование используйте рекомендации. Команда выполняет только чтение.

Все проверки при сбое возвращают структурированный JSON-блок `remediation` (`violation`, `rule_id`, `allowed_boundary`, `remediation_hint`, `next_cmd`).

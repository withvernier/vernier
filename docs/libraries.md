# Библиотеки и зависимости Vernier

Актуальный стек зависимостей зафиксирован в [`go.mod`](../go.mod), [`web/package.json`](../web/package.json) и [`docs-site/package.json`](../docs-site/package.json). При выборе библиотек проект придерживается принципа минимальных, предсказуемых зависимостей без ORM и тяжёлых фреймворков.

## Go-зависимости (`go.mod`, Go 1.26)

| Область | Библиотека и версия | Назначение |
| :--- | :--- | :--- |
| **HTTP и OpenAPI 3.1** | [`chi/v5`](https://pkg.go.dev/github.com/go-chi/chi/v5) `v5.5.0`, [`huma/v2`](https://pkg.go.dev/github.com/danielgtaylor/huma/v2) `v2.41.0` | Маршрутизация `vrn-desk`, типизированные контракты JSON, генерация `/api/openapi.json` (`scripts/gen_openapi.go`) и ошибки RFC 9457 `problem+json`. |
| **PostgreSQL 17 и миграции** | [`pgx/v5`](https://pkg.go.dev/github.com/jackc/pgx/v5) `v5.13.0`, [`goose/v3`](https://pkg.go.dev/github.com/pressly/goose/v3) `v3.30.2` | Транзакции через `pgx.BeginFunc` с явной блокировкой `desk_meta FOR UPDATE` и версионированные Go-миграции схемы (`internal/desk/migrations.go`). |
| **SSE и MCP** | [`tmaxmax/go-sse`](https://pkg.go.dev/github.com/tmaxmax/go-sse) `v0.12.0`, [`modelcontextprotocol/go-sdk`](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk) `v1.9.0` | Живой поток `/api/events` (отдельные каналы `events:operator` и `events:agent`, replay-буфер на 128 событий) и stateless Streamable HTTP MCP на `/mcp`. |
| **CLI, логи и конфиги** | [`alecthomas/kong`](https://pkg.go.dev/github.com/alecthomas/kong) `v1.17.0`, [`rs/zerolog`](https://pkg.go.dev/github.com/rs/zerolog) `v1.33.0`, [`gopkg.in/yaml.v3`](https://pkg.go.dev/gopkg.in/yaml.v3) `v3.0.1` | Декларативное дерево команд `vrn` / `vrn agent`, структурированное логирование, разбор `openspec/architecture.yaml` и frontmatter ADR. |
| **Безопасность и AST** | [`gitleaks/v8`](https://pkg.go.dev/github.com/zricethezav/gitleaks/v8) `v8.30.1`, [`gotreesitter`](https://pkg.go.dev/github.com/odvcencio/gotreesitter) `v0.59.0` | Детекция и редактирование секретов (`internal/security`) и многоязычный AST-анализ `test-guard` для TypeScript/JS и Python (Go разбирается стандартным `go/ast`). |
| **Сравнение и ФС** | [`go-udiff`](https://pkg.go.dev/github.com/aymanbagabas/go-udiff) `v0.4.2`, [`gofrs/flock`](https://pkg.go.dev/github.com/gofrs/flock) `v0.13.2`, [`renameio/v2`](https://pkg.go.dev/github.com/google/renameio/v2) `v2.0.2` | Построчный diff версий OpenSpec, файловые блокировки для worktree/coedit и атомарная запись файлов конфигурации. |
| **Устойчивый поиск** | [`OpenViking/sdk/go`](https://pkg.go.dev/github.com/volcengine/OpenViking/sdk/go) `v0.0.7`, [`sony/gobreaker/v2`](https://pkg.go.dev/github.com/sony/gobreaker/v2) `v2.4.0`, [`cenkalti/backoff/v5`](https://pkg.go.dev/github.com/cenkalti/backoff/v5) `v5.0.3` | Семантический поиск с circuit breaker, экспоненциальным backoff и локальным Okapi BM25 fallback (`internal/viking`). |

### Принципы работы с PostgreSQL 17

- Одна транзакция на команду, проверку `desk_meta.rev` и запись решения.
- Единый порядок блокировки задач и запросов для всех писателей (`SELECT ... FOR UPDATE`).
- Для согласованного чтения нескольких таблиц в одном снимке используется `READ ONLY REPEATABLE READ`; решение о записи всегда перепроверяет актуальность версии.
- В проекте не используются ORM, второй источник данных в SQLite и внешний движок процессов — правило актуальности решения остаётся проверяемой функцией над фактами БД.

## Веб-клиент Sliding Desk (`web/package.json`)

Основной фронтенд собирается через **Vite 6** + **Bun** в статические файлы `internal/desk/ui/{index.html,app.js,style.css,mark.svg,assets/*}` без внешних CDN и шрифтов и встраивается в бинарник `vrn-desk` через `//go:embed ui`:

| Пакет | Версия | Назначение |
| :--- | :--- | :--- |
| `react`, `react-dom` | `^19.0.0` | UI-компоненты Sliding Desk (`web/src/`). |
| `vite`, `@vitejs/plugin-react` | `^6.2.0`, `^4.3.4` | Сборка продакшн-бандла в `internal/desk/ui/` и HMR-сервер (`bun run dev`) с автоматическим прокси `Authorization: Bearer` на `vrn-desk`. |
| `tailwindcss`, `@tailwindcss/vite` | `^4.0.0` | Стилизация, палитра Quiet Luxury **OKLCH** (`src/styles/globals.css`), светлая и тёмная темы. |
| `@base-ui/react`, `class-variance-authority`, `clsx`, `tailwind-merge` | `^1.0.0`, `^0.7.1`, `^2.1.1`, `^3.7.3` | Доступные базовые примитивы UI (диалоги, меню, вкладки, тултипы) в `web/src/components/ui/`. |
| `motion` | `^15.0.2` | Физические пружины и переходы скользящих листов (`src/lib/motion.ts`), поддержка `prefers-reduced-motion`. |
| `@tanstack/react-query`, `orval` | `^5.66.0`, `^7.8.0` | Кеширование состояния `/api/*` и кодогенерация типизированного TypeScript-клиента (`src/api/generated/`) из `web/openapi.json`. |
| `cmdk`, `sonner`, `lucide-react` | `^1.1.1`, `^2.0.3`, `^0.577.0` | Палитра команд (`⌘K`), уведомления-тосты и иконки интерфейса. |
| `react-markdown`, `remark-gfm`, `react-resizable-panels` | `^10.1.0`, `^4.0.1`, `^2.1.7` | Безопасный рендеринг Markdown-писем, спецификаций, ADR и изменяемых панелей. |
| `typescript` | `^5.7.3` | Строгая проверка типов (`./node_modules/.bin/tsc --noEmit`). |

### Сборка, тесты и синхронизация API-клиента

```sh
# Проверка типов, сборка в internal/desk/ui/ и unit-тесты (включая reality-graph.test.ts)
cd web && bun install --frozen-lockfile && ./node_modules/.bin/tsc --noEmit && bun run build && bun test

# Перегенерация OpenAPI 3.1 и клиента Orval после изменения маршрутов Huma v2
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

После изменения исходников фронтенда пересоберите встроенные ассеты и Go-бинарник из корня репозитория (`make web-build && make build`).

## Портал документации (`docs-site/package.json`)

Статический портал GitHub Pages генерируется из `openspec/`, `docs/adr/`, `docs/dev/`, `CONTRIBUTING.md` и `SECURITY.md` с помощью Go-генератора [`scripts/pagesgen/`](../scripts/pagesgen) и собирается через VitePress:

| Пакет | Версия | Назначение |
| :--- | :--- | :--- |
| `vitepress` | `^1.6.3` | Генератор статического сайта с локальным поиском, чистыми URL и строгой проверкой `ignoreDeadLinks: false`. |
| `vitepress-plugin-mermaid` | `^2.0.17` | Интеграция Mermaid-диаграмм в Markdown-страницы портала. |
| `mermaid` | `^11.4.1` | Клиентский рендеринг C4-графов (`flowchart LR`) и диаграмм жизненного цикла (`sequenceDiagram`). |

Сборка выполняется одной командой `make pages` из корня репозитория.

## Поиск OpenViking и локальный fallback

По умолчанию поиск локальный (включая гибридный полнотекстовый индекс PostgreSQL `search_chunks` с `pg_trgm`). Для поиска по смыслу [`internal/viking`](../internal/viking) выбирает один из двух способов подключения при старте сервера. Локальный поиск и BM25 fallback остаются доступны при сетевой ошибке; почтовый ящик автоматически в индекс не передаётся.

### Через существующий CTX Hub

Скрипт `start.command` при наличии установленного CTX по умолчанию выбирает `sdd-harness` для рабочей почты. Чтобы при следующем запуске оставить только локальный поиск, выполните `VRN_NEXT_OV_URL= VRN_NEXT_OV_HUB_REPO= ./start.command` после остановки экземпляра. При прямом запуске `vrn-desk` настройки берутся только из окружения.

Если на машине работает авторизованный `vrn search`, оставьте `VRN_NEXT_OV_URL` пустым и задайте `VRN_NEXT_OV_HUB_REPO=sdd-harness`. Адаптер [`internal/viking/hub.go`](../internal/viking/hub.go) вызывает `vrn search` в режиме `semantic`, ограничивает область `viking://resources/git/sdd-harness/`, возвращает до 8 совпадений с таймаутом 5 секунд и лимитом JSON 1 МиБ. Не включайте секреты или личную переписку в поисковый запрос.

```sh
go test -count=1 -tags livehub -run '^TestHubLive$' -v ./internal/viking
```

### Прямое подключение OpenViking

При непустом `VRN_NEXT_OV_URL` приоритет получает Go SDK OpenViking `v0.0.7`. Задайте HTTPS или локальный HTTP, область в `VRN_NEXT_OV_SCOPE` (например, `viking://resources/project/`) и при необходимости `VRN_NEXT_OV_KEY`, `VRN_NEXT_OV_ACCOUNT` и `VRN_NEXT_OV_USER`. Ключ в браузер не передаётся. Запросы защищены circuit breaker и таймаутом 2,5 секунды; без внешнего доступа оба пути проверяются командой `go test -race -count=1 ./internal/viking`.

## Кандидаты по мере расширения

| Условие | Выбор | Ограничение |
| :--- | :--- | :--- |
| Типизированная генерация SQL | [`sqlc`](https://docs.sqlc.dev/en/v1.30.0/howto/transactions.html) `v1.30.0` | Передавать активную транзакцию через `WithTx`; проверку актуальности и прав оставлять явной в SQL. |
| Расширение внешнего Go API-клиента | [`oapi-codegen`](https://github.com/oapi-codegen/oapi-codegen#how-can-i-reduce-whats-generated) | Генерировать только используемые операции из OpenAPI, сохраняя лимит тела до разбора. |
| Фоновая публикация материалов | [`River`](https://pkg.go.dev/github.com/riverqueue/river#Client.InsertTx) | Создавать задание в одной транзакции с решением; индексация остаётся производной. |
| Property-based тестирование | [`rapid`](https://pkg.go.dev/pgregory.net/rapid) (только тесты) | Генерация цепочек подач, возвратов и повторов решений с автоматическим сокращением контрпримеров. |

# Библиотеки и зависимости Vernier

Актуальный стек зависимостей зафиксирован в [`go.mod`](../go.mod), [`web/package.json`](../web/package.json) и [`docs-site/package.json`](../docs-site/package.json). При выборе библиотек проект придерживается принципа минимальных, предсказуемых зависимостей без ORM и тяжёлых фреймворков.

## Go-зависимости (`go.mod`, Go 1.26)

| Область | Библиотека и версия | Назначение |
| :--- | :--- | :--- |
| **HTTP и OpenAPI 3.1** | [`chi/v5`](https://pkg.go.dev/github.com/go-chi/chi/v5) `v5.5.0`, [`huma/v2`](https://pkg.go.dev/github.com/danielgtaylor/huma/v2) `v2.41.0` | Маршрутизация `vrn-desk`, типизированные контракты JSON, генерация `/api/openapi.json` (`scripts/gen_openapi.go`) и ошибки RFC 9457 `problem+json`. |
| **PostgreSQL 17 и миграции** | [`pgx/v5`](https://pkg.go.dev/github.com/jackc/pgx/v5) `v5.13.0`, [`goose/v3`](https://pkg.go.dev/github.com/pressly/goose/v3) `v3.30.2`, `sqlc` (`internal/desk/dbgen/`) | Транзакции через `pgx.BeginFunc` с явной блокировкой `desk_meta FOR UPDATE`/`FOR SHARE`, 38 версионированных миграций (`internal/desk/sql/migrations/` `000..015` + `extra/016..037`) и типобезопасные запросы `sqlc` (`make sqlc`). |
| **SSE и MCP** | [`tmaxmax/go-sse`](https://pkg.go.dev/github.com/tmaxmax/go-sse) `v0.12.0`, [`modelcontextprotocol/go-sdk`](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk) `v1.9.0` | Живой поток `/api/events` (отдельные каналы `events:operator` и `events:agent`, replay-буфер на 128 событий), операторский стрим `/api/coordinator/chief/stream` и stateless Streamable HTTP MCP на `/mcp`. |
| **CLI, логи и конфиги** | [`alecthomas/kong`](https://pkg.go.dev/github.com/alecthomas/kong) `v1.17.0`, [`rs/zerolog`](https://pkg.go.dev/github.com/rs/zerolog) `v1.33.0`, [`knadh/koanf/v2`](https://pkg.go.dev/github.com/knadh/koanf/v2) `v2.4.1`, [`gopkg.in/yaml.v3`](https://pkg.go.dev/gopkg.in/yaml.v3) `v3.0.1` | Декларативное дерево команд `vrn` / `vrn agent`, структурированное логирование, разбор конфигураций, `openspec/architecture.yaml` и frontmatter ADR. |
| **Безопасность, shell и AST** | [`gitleaks/v8`](https://pkg.go.dev/github.com/zricethezav/gitleaks/v8) `v8.30.1`, [`gotreesitter`](https://pkg.go.dev/github.com/odvcencio/gotreesitter) `v0.59.0`, [`mvdan.cc/sh/v3`](https://pkg.go.dev/mvdan.cc/sh/v3) `v3.12.0` | Детекция и редактирование секретов (`internal/security`), многоязычный AST-анализ (`internal/langast`, `test-guard` для Go/TS/JS/Python) и разбор shell-команд в хуках. |
| **Сравнение, пути и ФС** | [`go-udiff`](https://pkg.go.dev/github.com/aymanbagabas/go-udiff) `v0.4.2`, [`go-gitdiff`](https://pkg.go.dev/github.com/bluekeyes/go-gitdiff) `v0.8.1`, [`doublestar/v4`](https://pkg.go.dev/github.com/bmatcuk/doublestar/v4) `v4.9.1`, [`fsnotify`](https://pkg.go.dev/github.com/fsnotify/fsnotify) `v1.8.0`, [`gofrs/flock`](https://pkg.go.dev/github.com/gofrs/flock) `v0.13.2`, [`renameio/v2`](https://pkg.go.dev/github.com/google/renameio/v2) `v2.0.2` | Построчный diff OpenSpec и Git-патчей, сопоставление glob-шаблонов путей, наблюдение за файловой системой, блокировки worktree/coedit и атомарная запись конфигов. |
| **Встроенный RAG, BM25 и устойчивость** | [`kljensen/snowball`](https://pkg.go.dev/github.com/kljensen/snowball) `v0.10.0`, [`sony/gobreaker/v2`](https://pkg.go.dev/github.com/sony/gobreaker/v2) `v2.4.0`, [`cenkalti/backoff/v5`](https://pkg.go.dev/github.com/cenkalti/backoff/v5) `v5.0.3` | Гибридный локальный RAG на PostgreSQL 17, локальный Okapi BM25 fallback, стемминг, чанкинг, проверка provenance и валидация запросов/URI (`internal/rag`), circuit breaker и backoff для сетевых адаптеров (`internal/research` / опциональных эмбеддеров). Внешний SDK OpenViking и пакет `viking` полностью удалены по [ADR-0026](adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md). |
| **HTML-документация** | [Goldmark](https://pkg.go.dev/github.com/yuin/goldmark) `v1.8.7` | В `scripts/pagesgen` разбирает Markdown, таблицы, списки задач и зачёркивание для HTML. Генератор сохраняет якоря, переписывает ссылки репозитория и экранирует HTML. Сборка VitePress использует собственный рендерер. |
| **Тестирование** | [`go-cmp/cmp`](https://pkg.go.dev/github.com/google/go-cmp/cmp) `v0.7.0`, [`pgregory.net/rapid`](https://pkg.go.dev/pgregory.net/rapid) `v1.2.0`, [`go.uber.org/goleak`](https://pkg.go.dev/go.uber.org/goleak) `v1.3.0` | В тестах `cmp.Diff(want, got)` показывает отличия структур и коллекций (`-want +got`), различая `nil` и пустую коллекцию. Property-based тестирование конечных автоматов и детекция утечек горутин. |

### Принципы работы с PostgreSQL 17

- Одна транзакция на команду, проверку ревизии (`desk_meta.rev` или задачной `updated_rev` + живые Git-пины при слиянии) и запись решения.
- Единый порядок блокировки задач и запросов для всех писателей (`SELECT ... FOR UPDATE`, либо короткий `FOR SHARE` при перепроверке слияния без удержания БД-блокировки на время запуска Git).
- Все продуктовые SQL-запросы в `internal/desk` оформляются в `internal/desk/sql/queries/*.sql` и генерируются через `sqlc` в `internal/desk/dbgen/` (инвариант проверяется AST-тестом `TestNoInlineSQLInDeskGoFiles`).
- В проекте не используются ORM, второй источник данных в SQLite и внешний движок процессов -- правило актуальности решения остаётся проверяемой функцией над фактами БД.

## Веб-клиент Sliding Desk (`web/package.json`)

Основной фронтенд собирается через **Vite 6** + **Bun** в статические артефакты сборки `internal/desk/ui/dist/` (`index.html`, `boot-init.js`, `app.js`, `style.css`, `mark.svg`, `assets/*`) без внешних CDN и шрифтов и встраивается в бинарник `vrn-desk` через `//go:embed`:

| Пакет | Версия | Назначение |
| :--- | :--- | :--- |
| `react`, `react-dom` | `^19.0.0` | UI-компоненты Sliding Desk (`web/src/`). |
| `vite`, `@vitejs/plugin-react` | `^6.2.0`, `^4.3.4` | Сборка продакшн-бандла в `internal/desk/ui/` и HMR-сервер (`bun run dev`) с автоматическим прокси `Authorization: Bearer` на `vrn-desk`. |
| `tailwindcss`, `@tailwindcss/vite` | `^4.0.0` | Стилизация, палитра Quiet Luxury **OKLCH** (`src/styles/globals.css`), светлая и тёмная темы. |
| `@base-ui/react`, `class-variance-authority`, `clsx`, `tailwind-merge` | `^1.0.0`, `^0.7.1`, `^2.1.1`, `^3.7.3` | Доступные базовые примитивы UI (диалоги, меню, вкладки, тултипы) в `web/src/components/ui/`. |
| `motion` | `^15.0.2` | Физические пружины и переходы скользящих листов (`src/lib/motion.ts`), поддержка `prefers-reduced-motion`. |
| `@tanstack/react-query`, `@tanstack/react-virtual`, `orval` | `^5.66.0`, `^3.15.3`, `^7.8.0` | Кеширование состояния `/api/*`, виртуализация длинных списков и кодогенерация типизированного TypeScript-клиента (`src/api/generated/`) из `web/openapi.json`. |
| `zustand`, `zod` | `^5.1.0`, `^4.6.7` | Локальное клиентское состояние UI и рантайм-валидация схем. |
| `react-hotkeys-hook` | `^5.4.0` | Хук `useHotkeys` управляет горячими клавишами Desk, графа и листов. При вводе текста обычные команды отключены. Поиск по ⌘K или Ctrl+K и закрытие оверлея по Escape учитывают открытые диалоги. |
| `sonner`, `lucide-react` | `^2.0.3`, `^0.577.0` | Уведомления-тосты и иконки интерфейса (зависимость `cmdk` удалена в пользу собственного `CommandPalettePanel`). |
| `react-markdown`, `remark-gfm`, `dompurify`, `lowlight`, `remend`, `mermaid` | `^10.1.0`, `^4.0.1`, `^3.5.1`, `3.3.0`, `^1.5.2`, `^12.4.1` | Безопасный рендеринг, санитизация, потоковое восстановление и подсветка Markdown-писем, спецификаций, ADR и встроенных диаграмм. |
| `typescript`, `@biomejs/biome` | `^5.7.3`, `2.6.11` | Строгая проверка типов (`tsc --noEmit`) и линтинг/форматирование (`bun run lint:check`). |

### Сборка, тесты и синхронизация API-клиента

```sh
# Проверка типов, сборка в internal/desk/ui/ и unit-тесты (включая i18n-parity.test.ts и reality-graph.test.ts)
cd web && bun install --frozen-lockfile && ./node_modules/.bin/tsc --noEmit && bun run build && bun test

# Перегенерация OpenAPI 3.1 и клиента Orval после изменения маршрутов Huma v2
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

После изменения исходников фронтенда пересоберите встроенные ассеты и Go-бинарник из корня репозитория (`make web-build && make build`).

## Портал документации (`docs-site/package.json`)

Статический портал GitHub Pages генерируется из `openspec/`, `docs/adr/`, `docs/dev/`, `docs/en/`, `docs/guide/`, `docs/concepts/`, `CONTRIBUTING.md` и `SECURITY.md` с помощью Go-генератора [`scripts/pagesgen/`](../scripts/pagesgen) и собирается через VitePress:

| Пакет | Версия | Назначение |
| :--- | :--- | :--- |
| `vitepress` | `^1.6.3` | Генератор статического сайта с локальным поиском, чистыми URL, локалями (`ADR-0028`) и строгой проверкой `ignoreDeadLinks: false`. |
| `vitepress-plugin-mermaid` | `^2.0.17` | Интеграция Mermaid-диаграмм в Markdown-страницы портала. |
| `mermaid` | `^11.4.1` | Клиентский рендеринг C4-графов (`flowchart LR`) и диаграмм жизненного цикла (`sequenceDiagram`). |

Сборка выполняется одной командой `make pages` из корня репозитория.

## Встроенный гибридный RAG в PostgreSQL 17 и локальный BM25 fallback (`ADR-0026`)

Внешний OpenViking SDK (`github.com/volcengine/OpenViking/sdk/go`), адаптер CTX Hub и отдельный пакет `viking` полностью удалены из кодовой базы (Этапы 1 и 2 [ADR-0026](adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)). Весь поиск работает локально без внешних поисковых демонов:

- **`internal/rag` и маршруты `/api/rag/*`:** встроенный гибридный RAG на PostgreSQL 17 (`rag_sources`, `rag_documents`, `rag_chunks`, полнотекстовый поиск и триграммы `pg_trgm` + опциональный локальный dense-эмбеддер / `llama.cpp` runtime и reranker), а также общие типы поиска (`rag.Hit`, `SearchResult`), строгая валидация запросов и URI `vernier://resources/` (с обратной совместимостью dual-accept для legacy `viking://`) против path traversal (`internal/rag/search_types.go`), локальный Okapi BM25 fallback (`internal/rag/bm25.go`), чанкинг документов (`internal/rag/doc_chunker.go`), вспомогательный HTTP-эмбеддер и гибридное RRF-слияние (`internal/rag/http_embedder.go`, `internal/rag/hybrid_rrf.go`) и проверка provenance (`internal/rag/provenance.go`). Поддерживает индексацию локальных источников (включая Markdown, код и офисные документы через `internal/rag/extract_office.go`), чтение фрагментов (`/api/rag/read`), поиск (`/api/rag/search`), переиндексацию (`/api/rag/reindex`) и загрузку локальной модели (`/api/rag/models/pull`, только оператор).
- **`internal/desk/orchestration/search/` и `internal/desk/knowledge/`:** для `/api/search`, `/api/find`, `/api/search/universal` и MCP `sdd_search_context` маршруты `internal/desk/orchestration/search/routes.go` и сервисы `internal/desk/knowledge/` (`search.go`, `hybrid.go`, `hybrid_index.go`, `universal_search.go`) сначала проверяют запрос на секреты (`gitleaks/v8`) и валидируют его (`rag.ValidateQuery`), затем обращаются к локальному гибридному индексу PostgreSQL 17 и при его недоступности автоматически переходят на локальный Okapi BM25 fallback по файлам целевой ветки Git.

## Кандидаты по мере расширения

| Условие | Выбор | Ограничение |
| :--- | :--- | :--- |
| Расширение внешнего Go API-клиента | [`oapi-codegen`](https://github.com/oapi-codegen/oapi-codegen#how-can-i-reduce-whats-generated) | Генерировать только используемые операции из OpenAPI, сохраняя лимит тела до разбора. |
| Фоновая публикация материалов | [`River`](https://pkg.go.dev/github.com/riverqueue/river#Client.InsertTx) | Создавать задание в одной транзакции с решением; индексация остаётся производной. |

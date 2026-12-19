# Веб-интерфейс Sliding Desk (`web/`)

**Vernier Desk** — основной локальный веб-интерфейс Почты `vrn-desk`, построенный по концепции **Sliding Panes (скользящих листов)** без боковой панели. Написан на **React 19**, **TypeScript 5.7**, **Vite 6**, **Tailwind CSS v4 (OKLCH)**, **`@base-ui/react`**, **`motion`**, **TanStack Query** и **Orval OpenAPI 3.1**. При сборке он компилируется в статические ассеты с разбиением на ленивые чанки и встраивается прямо в Go-бинарник `vrn-desk`.

## 1. Конвейер сборки и OpenAPI/Orval (`web/` → `internal/desk/ui/`)

```sh
# Проверка типов, сборка в internal/desk/ui/ и unit-тесты
cd web
bun install --frozen-lockfile
./node_modules/.bin/tsc --noEmit && bun run build
bun test
```

При изменении серверных маршрутов или моделей Huma v2 перегенерируйте спецификацию OpenAPI и клиент Orval из корня репозитория:

```sh
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

Под капотом [`web/vite.config.ts`](../../web/vite.config.ts) выпускает `internal/desk/ui/index.html`, `boot-init.js`, `app.js`, `style.css`, `mark.svg` и ленивые чанки в `assets/` без внешних шрифтов, CDN и inline `<script>` (100% соответствие строгому CSP `default-src 'self'`). В `internal/desk/http.go` директива `//go:embed ui` упаковывает всё дерево `internal/desk/ui/` и детерминированно (через `fs.WalkDir`) вычисляет хеш `uiVersion` (отдаётся в заголовке `X-VRN-UI-Version`). После правок в `web/src/` выполните `make web-build && make build` (либо `make macos-sync` / `⌘⇧B` в `Vernier.app`).

Для локальной hot-reload разработки используйте `cd web && bun run dev` (порт `5179`): прокси Vite автоматически читает `~/.vernier/operator.token` (или `$VRN_DATA_DIR/operator.token`) и подставляет заголовок `Authorization: Bearer <token>` для `/api` и `/files`. В нативном `Vernier.app` также доступен режим `-ui-dir` (`⌘,` → «Dev: отдавать UI с диска»), чтобы обновлять собранный `internal/desk/ui/` по `⌘R` без пересборки Go ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

### Ленивые чанки (Code Splitting) и очистка legacy-кода

- **Лениво загружаемые чанки (`React.lazy` / dynamic `import()`):**
  - `GraphOverlay` (`graph-overlay-*.js`) — подгружается при открытии оверлея Графа (`G`);
  - `KnowledgeNavigatorSheet` (`knowledge-sheet-*.js`) — подгружается при открытии оверлея «Знания» (`B`);
  - `DesignSystemView` (`design-system-view-*.js`) — подгружается только при переходе в просмотр дизайн-системы;
  - `data/mock-desk.ts` (`mock-desk-*.js`) — подгружается динамически только в demo-режиме, а доменные типы вынесены в [`web/src/data/mock-desk-types.ts`](../../web/src/data/mock-desk-types.ts), чтобы не раздувать live-бандл.
- **Прунинг legacy-экранов:** из кодовой базы удалены 8 мёртвых legacy-представлений (`day-view.tsx`, `left-nav-panel.tsx`, `inbox-filter-bar.tsx`, `inbox-view.tsx`, `knowledge-view.tsx`, `review-view.tsx`, `stream-workspace.tsx`, `tasks-view.tsx` — суммарно `~8.4K` строк) и неиспользуемая зависимость `react-resizable-panels`.

## 2. Эстетика Quiet Luxury (OKLCH), монохромные чипы и `@container`

Дизайн-система в [`web/src/styles/globals.css`](../../web/src/styles/globals.css) использует перцептивно равномерную палитру **OKLCH** без тяжёлых теней и визуального шума:

- **Warm Alabaster Light:** тёплое архитектурное полотно `--canvas: oklch(0.978 0.002 85)` с точечной сеткой `.coss-dot-grid`, белые листы `--surface: oklch(1 0 0)` с тонкими 1px границами `--border: oklch(0.908 0.004 85)`.
- **Smoked Graphite Dark (`.dark`):** сбалансированный тёмный графит `--canvas: oklch(0.168 0.004 265)`, листы `--surface: oklch(0.214 0.005 265)`, полупрозрачные границы `oklch(1 0 0 / 10.5%)` и тёплый текст `--foreground: oklch(0.918 0.004 85)` без сплошных чёрных кнопок.
- **Стандарт монохромных чипов Quiet Luxury:** служебные и верификационные чипы (`✓ код`, `✓ HTTP+SSE`, `✓ embed`, `◇ HTTP/SQL`, счётчики, статусы «Паспорта решения») оформлены на нейтральных токенах (`--surface-subtle`, `--border-subtle`, `--muted-foreground`) с точечным цветовым глифом или индикатором, без цветовой «радуги». Семантические тона **A1 (Sky)**, **A2 (Violet)**, **A3 (Amber)**, **A4 (Emerald)** и **C4 (`--c4-*`)** применяются дозированно, а **единственный тревожный терракотовый маркер `≠`** (`--danger-fg`) зарезервирован для расхождений и критических отказов.
- **Адаптивные листы на `@container`:** контейнеры листов (`sliding-desk.tsx`, `sheet-views.tsx`, `c4-node-sheet.tsx`) используют CSS Container Queries (`@container` с брейкпоинтами вроде `@[480px]:grid-cols-2`), поэтому карточки контрактов, «Паспорт решения» и панели перестраиваются от фактической ширины самого листа, а не от ширины окна браузера.

## 3. Архитектура Sliding Desk и ключевые модули

| Модуль (`web/src/`) | Назначение |
| :--- | :--- |
| **`app.tsx`** | Корневой контейнер Desk: маршруты листов (`trails`), deep-links (`?open=...` и `#task-N`/`#msg-N`/`#review-N`/`#day`), верхние стеклянные островки (кнопки 5 оверлеев `O` · `S` · `B` · `G` · `⌘K`, разделитель и `+ Задача`), глобальные RU/EN хоткеи с приоритетом `Dialog > Overlay > Desk` и ленивая загрузка `DesignSystemView`. |
| **`features/desk/desk-overlay-stage.tsx`** | Единая сцена **5 безрамочных размытых оверлеев** (`expose`, `today`, `knowledge`, `graph`, `search`) поверх стола: focus-trap, единый `Esc`, переключение между оверлеями и `React.lazy` для `GraphOverlay` и `KnowledgeNavigatorSheet`. |
| **`features/desk/sliding-desk.tsx`** | Горизонтальный холст скользящих листов (`@container`): «Поток», цепочка открытых листов с нумерованными корешками и закреплением Якоря (`sheets[0]`, `⋯ +N`), правая колонка **Связи** (`RealityGraph`), скролл-фейды и диалог подтверждения утверждения (`A` / `Ф`) при `high-risk` или непройденном `test-guard`. |
| **`features/desk/desk-flow-lines.tsx`** | Живые SVG-кривые Безье от активного листа к связанным листам и карточкам колонки «Связи»: точка-хаб на кромке, sky-arch дуги при перекрытии якорного листа, маска видимости (`visibleRight`) и резонансная подсветка при наведении. |
| **`features/desk/flow-geometry.ts`** | Чистая математика маршрутизации `DeskFlowLines` (`SheetHorizontalBounds`, `GutterEndpoints`, sky-arch расчёт, сопоставление тонов и целевых ID); покрыта юнит-тестами [`web/test/desk-flow-geometry.test.ts`](../../web/test/desk-flow-geometry.test.ts). |
| **`features/desk/stream-sheet.tsx`** | Лист **Поток реальности**: контуры **Ждут решения** (A1–A4), **Внешние сигналы** (карантинные письма, чаты по [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) и внеполосные прямые коммиты `Git · main` по [ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)) и **Недавно в main** (подтверждённые изменения в Git). |
| **`features/desk/sheet-views.tsx`** | Содержимое скользящих листов (`@container`): `EntitySheet` (карточка задачи, баннер карантинного триажа с **Task Picker** для привязки к задаче, кнопка проверки дрейфа `POST /api/oob/{id}/check-drift` для сигналов `Git · main`, inline-лента `claims` с Подтвердить/Оспорить, треды `По веткам / По времени`), `DiffSheet`, `SpecSheet` и `DocSheet` со структурированным **«Паспортом решения»** для ADR/OpenSpec. |
| **`features/desk/c4-node-sheet.tsx`** | Интерактивная 3-эшелонная SVG-карта C4 (`Client → Core → Storage`) и лист компонента (`kind: "c4"`, `--c4-*`): направленные карточки контрактов (`⇄ Двунаправленные`, `← Входящие`, `→ Исходящие`), 2-строчные описания, монохромные чипы статусов мультисигнального `Reflexion` и `@container`-сетка. |
| **`features/desk/knowledge-sheet.tsx`** | Ленивый оверлей **Знания** (`B` / `И`): каталог OpenSpec, ADR, карта C4, гибридный поиск и зоны контекста. |
| **`features/desk/graph-overlay.tsx`** | Ленивый двухлинзовый оверлей **Граф (`G` / `П`)**: «Горизонт стола» ↔ «Карта слоёв» по **`V` / `М`** (без перехвата `Tab`), Lit Desk Spine, hover-капсулы двунаправленных рёбер, `click` / `Shift+Click`. |
| **`components/dice/selection-toolbar.tsx`** | Плавающая панель при выделении фрагмента письма или внешнего сигнала: **Проверить**, **В план** (`POST /api/claims` + `/draft`) и **Оспорить** (`POST /api/claims/{id}/evidence`), плюс замечания к ревью. |
| **`features/desk/sliding/desk-sheets.ts`, `desk-task-footer.tsx`** | Геометрия и расширенные ширины листов по умолчанию (`ADR-0025`: `stream` `380px`, `knowledge` `460px`, `c4` `700px`, `entity`/`spec`/`doc`/`today` `760px`, `diff` `860px`; wide-режим до `960px`/`1120px`) и подвал задачи с явным состоянием слияния со спиннером при вызове `POST /api/git/merge`. |
| **`features/coordinator/use-chief-stream.ts`, `control-level-switcher.tsx`, `gate-decision-card.tsx`, `autonomy-dial-card.tsx`** | Живой SSE-чат Chief Coordinator (`/api/coordinator/chief/stream` с переподключением по `after_seq`, редьюсером шагов/дельт и отменой хода через `POST /api/coordinator/chief/turns/{id}/cancel`), переключатель `Control Level` (`a0\|a1\|a2\|a4`, без `A3`) и видимые карточки `gate_decision` с Override / Veto / Undo в 1 клик ([ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)). |
| **`lib/i18n/` (`locales/*.json`, `index.ts`)** | Типизированная локализация UI на **9 языках** (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`, [ADR-0028](../adr/ADR-0028-i18n-and-multilingual-docs.md)) с автоматическим паритет-гейтом полноты ключей и плейсхолдеров в [`web/test/i18n-parity.test.ts`](../../web/test/i18n-parity.test.ts). |
| **`lib/use-sheet-scroll.ts`** | Сохранение и восстановление `scrollTop` для каждого `sheetId` (LRU до 120 листов) при сворачивании/разворачивании и защита от непроизвольного сброса прокрутки в начало в `WKWebView` при живых SSE-обновлениях (`ResizeObserver`/`MutationObserver`, окно пользовательского намерения `400ms`, покрыто `web/test/sheet-scroll-preservation.test.tsx`). |
| **`lib/vernier-insights/` (`paths.ts`, `collisions.ts`, `calibration.ts`, `causal-waves.ts`)** | Честный детектор коллизий потока: `collectEntityPaths` исключает пути уже принятых частей (сохраняя их только для задач на слиянии без оставшихся активных частей), `detectStreamCollisions` требует точного совпадения файла (`exactFileOverlap`) для OOB-коммитов и `MAIL-*`, пропускает пары OOB-vs-OOB и ранжирует `active_run` выше `oob_overlap` и `planned_overlap`. |
| **`lib/reality-graph.ts`** | Чистое детерминированное ядро двунаправленного графа реальности ([ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0016](../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md), [ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)): 5 слоёв контекста, 4 эпистемических уровня (`≠`/`✓`/`◇`/`?`), `Graph Firewall`, анти-хаб прунинг, структурные рёбра `git_oob_watcher` (`signal → C4/OpenSpec/ADR`), Collision Radar (`concurrent_touch` включая OOB-коммиты против активных задач) и охлаждение конфликтов; покрыто тестами `lib/reality-graph.test.ts` и `web/test/reality-graph.test.ts`. |
| **`lib/use-scroll-fade.ts`, `lib/keyboard.ts`, `lib/motion.ts`** | Динамический scroll-fade по осям X/Y, физическая нормализация EN/RU хоткеев (`normalizeShortcutKey`) и пресеты пружин `motion`. |
| **`data/mock-desk-types.ts`, `data/mock-desk.ts`** | Разделённые типовые контракты (`mock-desk-types.ts`, включая `oob_commits` и `session_mode`) и лениво подгружаемый demo-набор (`mock-desk.ts`). |
| **`api/use-desk-data.ts`, `api/generated/`** | Адаптер данных (`useGetState`, `useGetKnowledge`, `useGetDaySummary`, `useGetClaims`) поверх сгенерированного клиента **Orval**, проекция `channel="git"` → `Git · main`, `oob_commits`, `session_mode` и живой SSE-слушатель `attachDeskSSE` (`event: update` + `onmessage`, debounce `200ms`, селективная инвалидация `state` и `knowledge` при `git`/`catalog`/`knowledge`/`merge`); покрыт тестами `web/test/use-desk-data.test.ts`. |

## 4. Двунаправленный `RealityGraph`, 5 оверлеев и Collision Radar (`ADR-0014`–`ADR-0016`)

| Слой | Реализация в кодовой базе |
| :--- | :--- |
| **Графовое ядро и бэкенд-мост (`ADR-0014`, `ADR-0016` Stage 1)** | • Чистый модуль [`web/src/lib/reality-graph.ts`](../../web/src/lib/reality-graph.ts) и юнит-тесты [`reality-graph.test.ts`](../../web/src/lib/reality-graph.test.ts): 8 типов узлов / 5 слоёв (`boundary`, `intent`, `work`, `proof`, `signal`), 4 эпистемических уровня (`conflict ≠`, `verified ✓`, `declared ◇`, `inferred ?`), `Graph Firewall` (нулевой 2-hop пробой через `untrusted`/`inferred`), анти-хаб демпфирование, архив закрытых задач, радар параллельных коллизий `concurrent_touch` и приоритет живых конфликтов над охлаждёнными `stale_input`.<br>• Серверное расширение `Checklist.adrs` и `Checklist.capabilities` в [`internal/openspec/library.go`](../../internal/openspec/library.go) и мультисигнальный `openspec.CheckReflexionFS` в [`internal/openspec/reflexion.go`](../../internal/openspec/reflexion.go).<br>• Экспорт OpenAPI/Orval для `/api/claims` и `/api/ingest` (`web/openapi.json`, `web/src/api/generated/desk.ts`, `useGetClaims`) и живая SSE-инвалидация `event: update` с дебаунсом в [`web/src/api/use-desk-data.ts`](../../web/src/api/use-desk-data.ts). |
| **Entry-Agnostic Sliding Desk, 5 оверлеев и C4 (`ADR-0015`)** | • Единая безрамочная сцена [`web/src/features/desk/desk-overlay-stage.tsx`](../../web/src/features/desk/desk-overlay-stage.tsx) объединяет 5 размытых оверлеев (`O` Exposé, `S` Сегодня, `B` Знания, `G` Граф, `⌘K` Единый поиск и команды).<br>• Правый рельс «Связи» в [`web/src/features/desk/sliding-desk.tsx`](../../web/src/features/desk/sliding-desk.tsx) работает напрямую на `selectForwardHorizon` (`Работа \| Архитектура`, `cap = 7`, `Архив (N)`), без фейковых fallback-карточек.<br>• Закрепление Якоря (`sheets[0]` + `⋯ +N`) и URL deep-links `?open=c4:desk` / `?open=adr:ADR-0014` / `?open=spec:mail` + `#task-N`/`#msg-N`/`#review-N`/`#day` в [`web/src/app.tsx`](../../web/src/app.tsx).<br>• Интерактивная 3-эшелонная SVG-карта C4 и лист [`web/src/features/desk/c4-node-sheet.tsx`](../../web/src/features/desk/c4-node-sheet.tsx) с направленными карточками контрактов (`⇄`/`←`/`→`), 2-строчными описаниями и монохромными чипами.<br>• Двухлинзовый [`web/src/features/desk/graph-overlay.tsx`](../../web/src/features/desk/graph-overlay.tsx): «Горизонт стола» ↔ «Карта слоёв» по **`V` / `М`** (без перехвата `Tab`), Lit Desk Spine, hover-капсулы рёбер и `click` / `Shift+Click`. |

## 5. Внешние сигналы, OOB Git Watcher (`Git · main`) и утверждения (`ADR-0013`, `ADR-0017`)

Интерфейс придерживается принципа **«три правила, три действия, ноль обязательной ручной разметки»**:

1. Любое внешнее письмо (`.eml`, `POST /api/ingest`), сообщение от коллеги/чужого ИИ или прямой коммит в `main` в обход `POST /api/git/merge` (**OOB Git Watcher**, метка **`Git · main`**) отображается в контуре **Внешние сигналы** с прозрачной меткой источника (`sender_kind`/`channel`) и баннером **«Карантин входящего сообщения»** (**Task Picker** «Привязать к `VRN-N`», «Создать задачу», «Оставить в карантине / отклонить»).
2. Для внеполосных коммитов `Git · main` карточка предоставляет кнопку проверки дрейфа (`POST /api/oob/{id}/check-drift`, возвращающую `reflexion_ok`, `divergences`, `stale_claims` и `active_task_overlaps`), оверлей **«Сегодня» (`S`)** (`features/stream/stream-today.tsx`) показывает сводный блок OOB-коммитов, а **`RealityGraph`** строит структурные рёбра `git_oob_watcher` к затронутым C4/OpenSpec/ADR и рёбра коллизий `concurrent_touch` в Collision Radar.
3. Оператор не обязан заранее классифицировать сообщения — достаточно выделить нужную цитату и нажать в [`SelectionToolbar`](../../web/src/components/dice/selection-toolbar.tsx) **Проверить**, **В план** (`POST /api/claims` + `/draft`) или **Оспорить** (`POST /api/claims/{id}/evidence`), либо подтвердить/оспорить утверждение прямо в inline-ленте `claims` на листе задачи.
4. Если утверждение (`claim`) противоречит коду, тестам или OpenSpec, на карточке, в inline-ленте и в заголовке листа появляется единый терракотовый маркер **`≠`**.

## 6. Визуальная верификация

Проверка `desk-browser` в CI открывает встроенную сборку Desk на синтетических
фикстурах Playwright в светлой и тёмной темах при ширинах 390, 1024 и 1440 px.
Артефакт `desk-browser-report` содержит HTML-отчёт, снимки, результаты axe и трассы
упавших тестов. [Локальный запуск и карта сценариев](../../e2e/README.md).

После изменений UI обязательно:
1. Выполните `cd web && ./node_modules/.bin/tsc --noEmit && bun run build && bun test`, затем `make build` в корне репозитория, чтобы обновить встроенные ассеты `internal/desk/ui/`.
2. Проверьте рендеринг в **headless Chrome (CDP)** в светлой и тёмной темах (`1440×900` и `520×920`): ровность SVG-кривых `DeskFlowLines`, scroll-fade / right-edge fade, отсутствие перекрытий на сложенных корешках, работу всех 5 оверлеев и чистоту консоли браузера.

# Веб-интерфейс Sliding Desk (`web/`)

**Vernier Desk** — основной локальный веб-интерфейс Почты `vrn-desk`, построенный по концепции **Sliding Panes (скользящих листов)** без боковой панели. Написан на **React 19**, **TypeScript 5.7**, **Vite 6**, **Tailwind CSS v4 (OKLCH)**, **`@base-ui/react`**, **`motion`**, **TanStack Query** и **Orval OpenAPI 3.1**. Для безопасного рендеринга и подсветки Markdown/кода используются **`dompurify`**, **`lowlight`** и **`remend`** (зависимость `cmdk` удалена; командная палитра и универсальный поиск работают на собственном компоненте `CommandPalettePanel`). При сборке интерфейс компилируется в статические ассеты с разбиением на ленивые чанки и встраивается прямо в Go-бинарник `vrn-desk`.

## 1. Конвейер сборки и OpenAPI/Orval (`web/` -> `internal/desk/ui/`)

```sh
# Проверка типов, сборка в internal/desk/ui/dist/ и unit-тесты
cd web
bun install --frozen-lockfile
./node_modules/.bin/tsc --noEmit && bun run build
bun test
```

При изменении серверных маршрутов или моделей Huma v2 перегенерируйте спецификацию OpenAPI и клиент Orval из корня репозитория:

```sh
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api
```

Под капотом [`web/vite.config.ts`](../../web/vite.config.ts) собирает артефакты в подкаталог `dist/` внутри `internal/desk/ui/` (`internal/desk/ui/dist/index.html`, `boot-init.js`, `app.js`, `style.css`, `mark.svg` и ленивые чанки в `assets/` — артефакты сборки не коммитятся в Git) без внешних шрифтов, CDN и inline `<script>` (100% соответствие строгому CSP `default-src 'self'`). В `internal/desk/` директива `//go:embed` упаковывает собранное дерево и детерминированно (через `fs.WalkDir`) вычисляет хеш `uiVersion` (отдаётся в заголовке `X-VRN-UI-Version`). После правок в `web/src/` выполните `make web-build && make build` (либо `make macos-sync` / `⌘⇧B` в `Vernier.app`).

Для локальной hot-reload разработки используйте `cd web && bun run dev` (порт `5179`): прокси Vite автоматически читает `~/.vernier/operator.token` (или `$VRN_DATA_DIR/operator.token`) и подставляет заголовок `Authorization: Bearer <token>` для `/api` и `/files`. В нативном `Vernier.app` также доступен режим `-ui-dir` (`⌘,` -> «Dev: отдавать UI с диска»), чтобы обновлять собранный UI по `⌘R` без пересборки Go ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

### Ленивые чанки (Code Splitting) и гидратация данных

- **Облегчённый снимок и ленивая гидратация (`mode=summary` + `useHydratedSheetEntity`):** начальная загрузка стола использует `GET /api/state?mode=summary` (без тяжёлых тел переписки и вложений). При открытии листа задачи, письма или ревью хук `useHydratedSheetEntity` (`web/src/api/desk/detail.ts`) лениво подгружает полные данные через `GET /api/tasks/{id}`, `GET /api/letters/{id}` и `GET /api/reviews/{id}`. Живой SSE-слушатель (`web/src/api/desk/sse.ts`) передаёт `minRev` при инвалидации, чтобы не пропускать свежие серверные ревизии и избегать лишних повторных запросов.
- **Лениво загружаемые чанки (`React.lazy` / dynamic `import()`):**
  - `GraphOverlay` (`graph-overlay-*.js`) — подгружается при открытии оверлея Графа (`G`);
  - `KnowledgeNavigatorSheet` (`knowledge-sheet-*.js`) — подгружается при открытии оверлея «Знания» (`B`);
  - `AgentChatOverlay` (`agent-chat-overlay-*.js`) — подгружается при открытии оверлея чата Chief Coordinator (`M`/`S`);
  - `DesignSystemView` (`design-system-view-*.js`) — подгружается только при переходе в просмотр дизайн-системы;
  - `data/mock-desk.ts` (`mock-desk-*.js`) — подгружается динамически только в demo-режиме, а доменные типы вынесены в [`web/src/data/mock-desk-types.ts`](../../web/src/data/mock-desk-types.ts), чтобы не раздувать live-бандл.

## 2. Эстетика Quiet Luxury (OKLCH), монохромные чипы и `@container`

Дизайн-система в [`web/src/styles/globals.css`](../../web/src/styles/globals.css) использует перцептивно равномерную палитру **OKLCH** без тяжёлых теней и визуального шума:

- **Warm Alabaster Light:** тёплое архитектурное полотно `--canvas: oklch(0.978 0.002 85)` с точечной сеткой `.coss-dot-grid`, белые листы `--surface: oklch(1 0 0)` с тонкими 1px границами `--border: oklch(0.908 0.004 85)`.
- **Smoked Graphite Dark (`.dark`):** сбалансированный тёмный графит `--canvas: oklch(0.168 0.004 265)`, листы `--surface: oklch(0.214 0.005 265)`, полупрозрачные границы `oklch(1 0 0 / 10.5%)` и тёплый текст `--foreground: oklch(0.918 0.004 85)` без сплошных чёрных кнопок.
- **Стандарт монохромных чипов Quiet Luxury:** служебные и верификационные чипы (`код`, `HTTP+SSE`, `embed`, `HTTP/SQL`, счётчики, статусы «Паспорта решения») оформлены на нейтральных токенах (`--surface-subtle`, `--border-subtle`, `--muted-foreground`) с точечным цветовым индикатором, без цветовой «радуги». Семантические тона **A1 (Sky)**, **A2 (Violet)**, **A3 (Amber)**, **A4 (Emerald)** и **C4 (`--c4-*`)** применяются дозированно, а **единственный тревожный терракотовый маркер `!=` / `≠`** (`--danger-fg`) зарезервирован для расхождений и критических отказов.
- **Адаптивные листы на `@container`:** контейнеры листов (`sliding-desk.tsx`, `sheet-views.tsx`, `c4-node-sheet.tsx`) используют CSS Container Queries (`@container` с брейкпоинтами вроде `@[480px]:grid-cols-2`), поэтому карточки контрактов, «Паспорт решения» и панели перестраиваются от фактической ширины самого листа, а не от ширины окна браузера.

## 3. Архитектура Sliding Desk и ключевые модули

| Модуль (`web/src/`) | Назначение |
| :--- | :--- |
| **`app.tsx`** | Корневой контейнер Desk: маршруты листов (`trails`), deep-links (`?open=...` и `#task-N`/`#msg-N`/`#review-N`), верхние стеклянные островки (кнопки оверлеев `O` Exposé, `M`/`S` Чат, `B` Знания, `G` Граф, `⌘K` Поиск, кнопка настроек `GlobalSettingsDialog` и `+ Задача`), глобальные RU/EN хоткеи с приоритетом `Dialog > Overlay > Desk` и ленивая загрузка `DesignSystemView`. |
| **`features/desk/desk-overlay-stage.tsx`** | Единая сцена безрамочных размытых оверлеев поверх стола: `expose` (`O`), `chat` (`M`/`S`, заменил отдельный оверлей «Сегодня» в основной навигации), `knowledge` (`B`), `graph` (`G`), `search` (`⌘K`), с focus-trap, единым `Esc` и `React.lazy` для тяжёлых сцен. |
| **`features/desk/sliding-desk.tsx`** | Горизонтальный холст скользящих листов (`@container`): «Поток», цепочка открытых листов с нумерованными корешками и закреплением Якоря (`sheets[0]`, `... +N`), правая колонка **Связи** (`RealityGraph`), скролл-фейды и диалог подтверждения утверждения (`A` / `Ф`) при `high-risk` или непройденном `test-guard`. |
| **`features/desk/desk-flow-lines.tsx`, `features/desk/flow/sheet-wire-routes.ts`, `features/desk/flow-geometry.ts`** | Живые SVG-кривые Безье от активного листа к связанным листам и карточкам колонки «Связи»: точка-хаб на кромке, маска видимости (`visibleRight`) и резонансная подсветка при наведении. Маршрутизация (`sheet-wire-routes.ts`, `ghost-wire-routes.ts`) прокладывает связи **строго через открытые промежутки** между листами (`allowOverlapArch: false`, без верхних sky-arch дуг поверх контента); чистая геометрия покрыта тестами [`web/test/desk-flow-geometry.test.ts`](../../web/test/desk-flow-geometry.test.ts). |
| **`features/desk/stream-sheet.tsx`** | Лист **Поток реальности**: контуры **Ждут решения** (A1-A4), **Внешние сигналы** (карантинные письма, чаты по [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) и внеполосные прямые коммиты `Git · main` по [ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)) и **Недавно в main** (подтверждённые изменения в Git). |
| **`features/desk/sheets/entity-sheet.tsx`, `features/desk/sheets/diff-sheet.tsx`, `features/desk/sheet-views.tsx`** | Содержимое скользящих листов (`@container`) с ленивой гидратацией `useHydratedSheetEntity`: `EntitySheet` организован вокруг **5 сворачиваемых карточек** (`DisclosureSection` для обзора/замечаний, черновика замечаний, подзадач, Git-влияния и утверждений `claims`, плюс баннер карантина с **Task Picker**, проверка дрейфа `POST /api/oob/{id}/check-drift` и треды); `DiffSheet` получил очищенную компактную шапку `DiffSheetHeader` (счётчики файлов/строк/замечаний и управление листом); `SpecSheet` и `DocSheet` показывают «Паспорт решения» для ADR/OpenSpec. |
| **`features/desk/c4-node-sheet.tsx`** | Интерактивная 3-эшелонная SVG-карта C4 (`Client -> Core -> Storage`) и лист компонента (`kind: "c4"`, `--c4-*`): направленные карточки контрактов (двунаправленные, входящие, исходящие), 2-строчные описания, монохромные чипы статусов мультисигнального `Reflexion` и `@container`-сетка. |
| **`features/desk/knowledge-sheet.tsx`** | Ленивый оверлей **Знания** (`B` / `И`): каталог OpenSpec, ADR, карта C4, гибридный поиск, встроенный RAG и зоны контекста. |
| **`features/desk/graph-overlay.tsx`** | Ленивый двухлинзовый оверлей **Граф (`G` / `П`)**: «Горизонт стола» <-> «Карта слоёв» по **`V` / `М`** (без перехвата `Tab`), Lit Desk Spine, hover-капсулы двунаправленных рёбер, `click` / `Shift+Click`. |
| **`components/dice/selection-toolbar.tsx`** | Плавающая панель при выделении фрагмента письма или внешнего сигнала: **Проверить**, **В план** (`POST /api/claims` + `/draft`) и **Оспорить** (`POST /api/claims/{id}/evidence`), плюс замечания к ревью. |
| **`features/desk/sliding/desk-sheets.ts`, `desk-task-footer.tsx`** | Геометрия и расширенные ширины листов по умолчанию (`ADR-0025`: `stream` `380px`, `knowledge` `460px`, `c4` `700px`, `entity`/`spec`/`doc` `760px`, `diff` `860px`; wide-режим до `960px`/`1120px`) и подвал задачи с явным состоянием слияния со спиннером при вызове `POST /api/git/merge`. |
| **`features/coordinator/agent-chat-overlay.tsx`, `chat-live-agents-dock.tsx`, `agent-chat-sessions-rail.tsx`, `use-chief-stream.ts`** | Живой SSE-чат Chief Coordinator (`/api/coordinator/chief/stream` с переподключением по `after_seq`, редьюсером шагов/дельт и отменой хода через `POST /api/coordinator/chief/turns/{id}/cancel`): док активных агентов `ChatLiveAgentsDock` расположен снизу прямо над полем ввода, а боковая лента `ChatSessionsRail` группирует сессии по дням и поддерживает поиск. |
| **`features/coordinator/global-settings-dialog.tsx`, `control-level-switcher.tsx`, `gate-decision-card.tsx`, `autonomy-dial-card.tsx`** | `GlobalSettingsDialog` открывается по кнопке настроек в топбаре (заменил прежний выдвижной `ChatSettingsDrawer`). Переключатель `ControlLevelSwitcher` отображает 5 кумулятивных позиций `A0..A4` с явным разделением ролей (обязательные машинные проверки `A0`, `A3` у оператора на `a0..a2` и делегирование при явном выборе `a3`/`a4`, авто-слияние `A4` с окном вето) и видимыми карточками `gate_decision` с Override / Veto / Undo в 1 клик ([ADR-0029](../adr/ADR-0029-control-level-and-a0-a4-gates.md)). |
| **`features/onboarding/onboarding-dialog.tsx`, `onboarding-step-panels.tsx`** | 4-вкладочный мастер настройки `OnboardingDialog` (`appearance`, `environment`, `repo`, `quickstart`, [ADR-0030](../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md)): выбор темы и начального `control_level`, установка CLI/навыков, dry-run и инициализация репозитория, быстрый старт. |
| **`lib/i18n/` (`locales/*.json`, `index.ts`)** | Типизированная локализация UI на **9 языках** (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`, [ADR-0028](../adr/ADR-0028-i18n-and-multilingual-docs.md)) с автоматическим паритет-гейтом полноты ключей и плейсхолдеров в [`web/test/i18n-parity.test.ts`](../../web/test/i18n-parity.test.ts). |
| **`lib/use-sheet-scroll.ts`** | Сохранение и восстановление `scrollTop` для каждого `sheetId` (LRU до 120 листов) при сворачивании/разворачивании и защита от непроизвольного сброса прокрутки в начало в `WKWebView` при живых SSE-обновлениях (`ResizeObserver`/`MutationObserver`, окно пользовательского намерения `400ms`, покрыто `web/test/sheet-scroll-preservation.test.tsx`). |
| **`lib/vernier-insights/` (`paths.ts`, `collisions.ts`, `calibration.ts`, `causal-waves.ts`)** | Честный детектор коллизий потока: `collectEntityPaths` исключает пути уже принятых частей (сохраняя их только для задач на слиянии без оставшихся активных частей), `detectStreamCollisions` требует точного совпадения файла (`exactFileOverlap`) для OOB-коммитов и `MAIL-*`, пропускает пары OOB-vs-OOB и ранжирует `active_run` выше `oob_overlap` и `planned_overlap`. |
| **`lib/reality-graph.ts`** | Чистое детерминированное ядро двунаправленного графа реальности ([ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0016](../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md), [ADR-0017](../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)): 5 слоёв контекста, 4 эпистемических уровня, `Graph Firewall`, анти-хаб прунинг, структурные рёбра `git_oob_watcher` (`signal -> C4/OpenSpec/ADR`), Collision Radar (`concurrent_touch` включая OOB-коммиты против активных задач) и охлаждение конфликтов; покрыто тестами `lib/reality-graph.test.ts` и `web/test/reality-graph.test.ts`. |
| **`lib/use-scroll-fade.ts`, `lib/keyboard.ts`, `lib/motion.ts`** | Динамический scroll-fade по осям X/Y, физическая нормализация EN/RU хоткеев (`normalizeShortcutKey`) и пресеты пружин `motion`. |
| **`data/mock-desk-types.ts`, `data/mock-desk.ts`** | Разделённые типовые контракты (`mock-desk-types.ts`, включая `oob_commits` и `session_mode`) и лениво подгружаемый demo-набор (`mock-desk.ts`). |
| **`api/use-desk-data.ts`, `api/desk/detail.ts`, `api/desk/sse.ts`, `api/generated/`** | Адаптер данных (`useGetState` в режиме `mode=summary`, `useHydratedSheetEntity`, `useGetKnowledge`, `useGetDaySummary`, `useGetClaims`) поверх сгенерированного клиента **Orval**, проекция `channel="git"` -> `Git · main`, `oob_commits`, `session_mode` и живой SSE-слушатель `attachDeskSSE` (`event: update` + `onmessage`, `minRev`, debounce `200ms`, селективная инвалидация `state` и `knowledge`); покрыт тестами `web/test/use-desk-data.test.ts`. |

## 4. Двунаправленный `RealityGraph`, оверлеи и Collision Radar (`ADR-0014`-`ADR-0016`)

| Слой | Реализация в кодовой базе |
| :--- | :--- |
| **Графовое ядро и бэкенд-мост (`ADR-0014`, `ADR-0016` Stage 1)** | - Чистый модуль [`web/src/lib/reality-graph.ts`](../../web/src/lib/reality-graph.ts) и юнит-тесты [`reality-graph.test.ts`](../../web/src/lib/reality-graph.test.ts): 8 типов узлов / 5 слоёв (`boundary`, `intent`, `work`, `proof`, `signal`), 4 эпистемических уровня (`conflict`, `verified`, `declared`, `inferred`), `Graph Firewall` (нулевой 2-hop пробой через `untrusted`/`inferred`), анти-хаб демпфирование, архив закрытых задач, радар параллельных коллизий `concurrent_touch` и приоритет живых конфликтов над охлаждёнными `stale_input`.<br>- Серверное расширение `Checklist.adrs` и `Checklist.capabilities` в [`internal/openspec/library.go`](../../internal/openspec/library.go) и мультисигнальный `openspec.CheckReflexionFS` в [`internal/openspec/reflexion.go`](../../internal/openspec/reflexion.go).<br>- Экспорт OpenAPI/Orval для `/api/state`, `/api/tasks/{id}`, `/api/claims`, `/api/ingest`, `/api/onboarding/*` (`web/openapi.json`, `web/src/api/generated/desk.ts`) и живая SSE-инвалидация `event: update` с `minRev` и дебаунсом в [`web/src/api/desk/sse.ts`](../../web/src/api/desk/sse.ts). |
| **Entry-Agnostic Sliding Desk, оверлеи и C4 (`ADR-0015`)** | - Единая безрамочная сцена [`web/src/features/desk/desk-overlay-stage.tsx`](../../web/src/features/desk/desk-overlay-stage.tsx) объединяет размытые оверлеи (`O` Exposé, `M`/`S` Чат Chief Coordinator, `B` Знания, `G` Граф, `⌘K` Единый поиск и команды).<br>- Правый рельс «Связи» в [`web/src/features/desk/sliding-desk.tsx`](../../web/src/features/desk/sliding-desk.tsx) работает напрямую на `selectForwardHorizon` (`Работа \| Архитектура`, `cap = 7`, `Архив (N)`), без фейковых fallback-карточек.<br>- Закрепление Якоря (`sheets[0]` + `... +N`) и URL deep-links `?open=c4:desk` / `?open=adr:ADR-0014` / `?open=spec:mail` + `#task-N`/`#msg-N`/`#review-N` в [`web/src/app.tsx`](../../web/src/app.tsx).<br>- Интерактивная 3-эшелонная SVG-карта C4 и лист [`web/src/features/desk/c4-node-sheet.tsx`](../../web/src/features/desk/c4-node-sheet.tsx) с направленными карточками контрактов, 2-строчными описаниями и монохромными чипами.<br>- Двухлинзовый [`web/src/features/desk/graph-overlay.tsx`](../../web/src/features/desk/graph-overlay.tsx): «Горизонт стола» <-> «Карта слоёв» по **`V` / `М`** (без перехвата `Tab`), Lit Desk Spine, hover-капсулы рёбер и `click` / `Shift+Click`. |

## 5. Внешние сигналы, OOB Git Watcher (`Git · main`) и утверждения (`ADR-0013`, `ADR-0017`)

Интерфейс придерживается принципа **«три правила, три действия, ноль обязательной ручной разметки»**:

1. Любое внешнее письмо (`.eml`, `POST /api/ingest`), сообщение от коллеги/чужого ИИ или прямой коммит в `main` в обход `POST /api/git/merge` (**OOB Git Watcher**, метка **`Git · main`**) отображается в контуре **Внешние сигналы** с прозрачной меткой источника (`sender_kind`/`channel`) и баннером **«Карантин входящего сообщения»** (**Task Picker** «Привязать к `VRN-N`», «Создать задачу», «Оставить в карантине / отклонить»).
2. Для внеполосных коммитов `Git · main` карточка предоставляет кнопку проверки дрейфа (`POST /api/oob/{id}/check-drift`, возвращающую `reflexion_ok`, `divergences`, `stale_claims` и `active_task_overlaps`), а **`RealityGraph`** строит структурные рёбра `git_oob_watcher` к затронутым C4/OpenSpec/ADR и рёбра коллизий `concurrent_touch` в Collision Radar.
3. Оператор не обязан заранее классифицировать сообщения — достаточно выделить нужную цитату и нажать в [`SelectionToolbar`](../../web/src/components/dice/selection-toolbar.tsx) **Проверить**, **В план** (`POST /api/claims` + `/draft`) или **Оспорить** (`POST /api/claims/{id}/evidence`), либо подтвердить/оспорить утверждение прямо в inline-ленте `claims` на листе задачи.
4. Если утверждение (`claim`) противоречит коду, тестам или OpenSpec, на карточке, в inline-ленте и в заголовке листа появляется единый терракотовый маркер расхождения (`≠`).

## 6. Визуальная верификация

Проверка `desk-browser` в CI открывает встроенную сборку Desk на синтетических
фикстурах Playwright в светлой и тёмной темах при ширинах 390, 1024 и 1440 px.
Артефакт `desk-browser-report` содержит HTML-отчёт, снимки, результаты axe и трассы
упавших тестов. [Локальный запуск и карта сценариев](../../e2e/README.md).

После изменений UI обязательно:
1. Выполните `cd web && ./node_modules/.bin/tsc --noEmit && bun run build && bun test`, затем `make build` в корне репозитория, чтобы обновить встроенные ассеты в `internal/desk/ui/dist/`.
2. Проверьте рендеринг в **headless Chrome (CDP)** в светлой и тёмной темах (`1440x900` и `520x920`): ровность SVG-кривых `DeskFlowLines` в открытых промежутках (без перекрытий листов), scroll-fade / right-edge fade, отсутствие перекрытий на сложенных корешках, работу оверлеев (`O`, `M`/`S`, `B`, `G`, `⌘K`), `GlobalSettingsDialog`, `OnboardingDialog` и чистоту консоли браузера.

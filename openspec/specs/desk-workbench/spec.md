# desk-workbench Specification

## Purpose

Рабочее пространство Sliding Desk (веб-приложение / PWA и нативная оболочка `Vernier.app` в режимах `local` и `remote`): HTTP/HTTPS API Huma v2 / OpenAPI 3.1 / SSE и компактная проекция `state_summary.sql`, аутентификация и RBAC в `remote` ([ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md), [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)), 5 бесрамочных оверлеев `DeskOverlayStage`, 12 OKLCH-тем, 9 локалей, глубокие ссылки, канонические листы и нити `DeskFlowLines`, Control Bar и 1-клик обратимость, `TodayShiftOverlay`, 4 режима `GraphOverlay`, Archify и виртуальный Working-Set View ([ADR-0045](../../../docs/adr/ADR-0045-working-set-dual-projection-graph.md)), `Architectural Flow Order` и баннер `Intent vs. Diff Drift` ([ADR-0034](../../../docs/adr/ADR-0034-human-oversight-and-diff-flow.md)), честная фильтрация коллизий Stream, упаковка Docker и устойчивость `Vernier.app` с тёмной подложкой Spotlight.

## Requirements

### Requirement: Контракт Huma v2, OpenAPI 3.1 и живые события SSE

Сервер `vrn-desk` (в режимах `local` и `remote`) SHALL публиковать типизированный HTTP/HTTPS API на Huma v2 со схемой OpenAPI 3.1 и строгой проверкой неизвестных полей, доставлять живые обновления Почте и CLI-наблюдателям по SSE (`go-sse`) после фиксации транзакций PostgreSQL и сверки Git, а в режиме `remote` поддерживать same-origin HTTPS сессии, прекращение реконнекта SSE на `401`/`403` и устойчивые WAN-дедлайны длинных операций согласно [ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md) и [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md).

#### Scenario: Схема OpenAPI 3.1 и строгий контракт API

- **WHEN** клиент запрашивает спецификацию OpenAPI 3.1 или отправляет тело с неизвестным полем
- **THEN** сервер отдаёт актуальную схему OpenAPI 3.1, а некорректный запрос отклоняется со структурированной ошибкой
- Test: `internal/desk/http_test.go#TestOpenAPI31AndNonJSONRoutes`
- Test: `internal/desk/http_test.go#TestStrictUnknownFieldsAndErrorMapping`

#### Scenario: Живые события SSE после коммита и сверки Git

- **WHEN** в PostgreSQL фиксируется изменение или фоновая сверка Git обнаруживает обновление ветки
- **THEN** брокер SSE доставляет подписчикам событие с актуальной ревизией без разрыва длинного соединения
- Test: `internal/desk/orchestration/integration/sse_test.go#TestEventsPostgresPostCommitAndGitWatch`
- Test: `internal/desk/orchestration/integration/sse_test.go#TestEventBrokerPublishReplayHeartbeatShutdown`

#### Scenario: Клиентская обработка event: update и последовательное продвижение rev в пакетных решениях

- **WHEN** клиент Почты получает именованные кадры `event: update` (игнорируя `kind=connected`), сглаживает всплески и отправляет пакетное решение `decideItems`
- **THEN** обновления `/api/knowledge` выполняются в рамках выбранного проекта, а ревизия `rev` последовательно продвигается после каждого шага пакета по ответу сервера с инкрементным фоллбеком
- Test: `web/test/use-desk-data.test.ts#handles named event: update frames, ignores kind=connected, debounces bursts, and scopes /api/knowledge`
- Test: `web/test/use-desk-data.test.ts#advances rev sequentially across batch decideItems (server rev + increment fallback)`

### Requirement: Компактная проекция state_summary.sql и rev-кэш singleflight для GET /api/state?mode=summary

Компоненты `model`, `desk` и `desk-orchestration` SHALL обслуживать `GET /api/state?mode=summary` через компактный SQL-запрос `state_summary.sql` с rev-keyed `singleflight` кэшем, ограниченным вытеснением и изоляцией отмены запросов, сохраняя смысловую эквивалентность полной проекции и паритет безопасности для актора `agent`.

#### Scenario: Эквивалентность state_summary.sql, singleflight-кэш по rev и изоляция отмены

- **WHEN** несколько клиентов одновременно запрашивают `GET /api/state?mode=summary` на одной ревизии, один из клиентов отменяет запрос либо ревизия проекта увеличивается
- **THEN** `state_summary.sql` совпадает по сводным полям с полной проекцией, `singleflight` объединяет запросы одной ревизии без срыва соседей при отмене, а изменение `rev` инвалидирует кэш
- Test: `internal/desk/orchestration/mail/state_test.go#TestStateCacheSingleflightAndRevInvalidation`
- Test: `internal/desk/orchestration/mail/state_test.go#TestStateCacheBoundedEvictionAndCancelIsolation`
- Test: `internal/desk/api_state_slim_test.go#TestStateSlimSummaryAndBackwardCompat`
- Test: `internal/desk/api_state_slim_test.go#TestStateSummarySQLEquivalence`

### Requirement: Sliding Desk, пять бесрамочных оверлеев, единый композер, 12 OKLCH-тем и 9 локалей

Веб-интерфейс Почты SHALL работать в архитектуре Sliding Desk с пятью бесрамочными оверлеями `DeskOverlayStage` (`Обзор O`, `Чат с агентом M`, `Сегодня S` на базе `TodayShiftOverlay`, `Знания B`, `Граф G`; глобальный поиск обслуживается нативным macOS Spotlight через `window.__vernierSpotlight`), единым нижним композером с сохранением черновика по проекту, нормализацией горячих клавиш EN/RU, 12 OKLCH-темами (5 светлых + 7 тёмных) и 9 локалями.

#### Scenario: Пять бесрамочных размытых оверлеев и раскладки EN/RU

- **WHEN** разработчик открывает оверлеи `DeskOverlayStage` (`Обзор O`, `Чат с агентом M`, `Сегодня S`, `Знания B`, `Граф G`) с клавиатуры в английской или русской раскладке
- **THEN** все пять бесрамочных размытых панелей `DeskOverlayStage` рендерятся поверх стола, а сочетания клавиш нормализуются одинаково для EN и RU раскладок
- Test: `web/test/ui-smoke.test.tsx#renders all 5 blurred DeskOverlayStage panels (expose, today, knowledge, graph, search)`
- Test: `web/test/ergonomics-and-theme.test.ts#normalizes keyboard shortcuts identically across English and Russian layouts`

#### Scenario: Единый композер задачи с сохранением черновика

- **WHEN** разработчик набирает и отправляет сообщение в задаче и перезагружает вкладку
- **THEN** черновик ответа сохраняется в пределах проекта и очищается после опустошения или отправки
- Test: `web/test/thread.test.ts#persists reply drafts per project across simulated reload and clears empty drafts`

#### Scenario: 12 OKLCH-тем (5 светлых + 7 тёмных), 9 локалей и метки A0–A4

- **WHEN** пользователь выбирает одну из 12 OKLCH-тем (5 светлых и 7 тёмных) или 9 локалей, либо просматривает приоритеты гейтов A0–A4 и возраст ожидания
- **THEN** поверхность и токены C4/гейтов/риска заданы в перцептивной шкале OKLCH во всех светлых и тёмных темах, а 9 локалей и 12 тем доступны без устаревших терминов L0–L4
- Test: `web/test/ergonomics-and-theme.test.ts#defines OKLCH perceptual surface ladder and C4 tokens in both light and dark modes`
- Test: `web/test/ergonomics-and-theme.test.ts#formats wait age urgency and exposes semantic L1-L4 and risk tokens`
- Test: `web/test/onboarding.test.tsx#renders all 9 locales, all 12 themes, A0/A1/A2 selector, locked A3 invariant, and zero L0-L4 gate terms`

### Requirement: Глубокие ссылки, канонические листы и нити DeskFlowLines

Sliding Desk SHALL поддерживать прямые URL-ссылки `?open=` и хэш-переходы (`#task-N`, `#VRN-N`, `#msg-N`, `#review-N`, `#day`), открывать канонические листы C4, ADR и OpenSpec без подмены отсутствующих документов и прокладывать соединительные нити `DeskFlowLines` (горизонтальный канал или sky-arch при перекрытии) между связанными листами.

#### Scenario: Глубокие ссылки ?open= и хэш-адресация (#task-N, #msg-N, #review-N, #day)

- **WHEN** пользователь открывает адрес с `?open=...` или хэш `#task-280`, `#VRN-280`, `#msg-42`, `#review-7`, `#day`
- **THEN** Почта детерминированно разбирает ссылку на соответствующий лист или оверлей «Сегодня» и сериализует открытый стек листов обратно в `?open=`
- Test: `web/test/navigation-and-search.test.ts#parses and resolves hash deep links (#task-280, #VRN-280, #day, #msg-42, #review-7)`
- Test: `web/test/navigation-and-search.test.ts#serializes desk sheets cleanly to ?open= query values`

#### Scenario: Канонические листы C4, ADR и OpenSpec без подмены документа

- **WHEN** пользователь открывает лист компонента C4, ADR, OpenSpec или ссылку на отсутствующий документ
- **THEN** каждый тип листа сопоставляется с точным узлом графа без кросс-подмены, `C4NodeSheet` показывает границы, контракты и кодовый слой, а `DocSheet` отображает честное пустое состояние при отсутствии файла
- Test: `web/test/navigation-and-search.test.ts#maps exact C4, ADR, and OpenSpec sheets to distinct graph nodes without cross-source substitution`
- Test: `web/test/ui-smoke.test.tsx#renders C4NodeSheet with component boundaries, contracts, and code layer`
- Test: `web/test/ui-smoke.test.tsx#renders honest missing-doc empty state in DocSheet without substituting another document`

#### Scenario: Маршрутизация нитей DeskFlowLines при переупорядочении листов

- **WHEN** связанные листы стоят рядом после переупорядочения либо между ними находится промежуточный лист
- **THEN** соседние листы соединяются горизонтальной кривой через свободный промежуток, а при препятствии автоматически применяется sky-arch со смещением перекрывающихся дуг
- Test: `web/test/desk-flow-geometry.test.ts#routes reordered adjacent sheets horizontally across the open gutter instead of forcing a sky-arch`
- Test: `web/test/desk-flow-geometry.test.ts#falls back to sky-arch for reordered sheets when an intervening sheet obstructs the gutter`
- Test: `web/test/desk-flow-geometry.test.ts#staggers concurrent overlap arch x1 offsets by +8px per source and clamps apexY >= 4`

### Requirement: Прозрачность и обратимость в один клик в Control Bar, чате, потоке и EntitySheet

Компоненты `ui-desk`, `ui-hq`, `ui-api`, `ui-kit` и `macos-shell` SHALL отображать операторский переключатель уровня контроля в верхней панели с уровнями `A0 | A1 | A2 | A3 | A4` и пометкой обязательности проверок `A0`, встроенные карточки `gate_decision` в чате Chief Coordinator, а также бейджи авторства `coordinator:chief` с действиями Override, Veto и Undo в один клик в ленте Stream и `EntitySheet`.

#### Scenario: Карточка делегированного решения с бейджем авторства и 1-клик Override, Veto и Undo

- **WHEN** Chief Coordinator выполняет карточку `gate_decision` (`status == "auto_executed"`) либо `A4`-слияние переходит в `veto_pending` / `merged`
- **THEN** чат Координатора показывает встроенную карточку `gate_decision` с обоснованием и флагом `followed_recommendation`, а элементы в Stream и `EntitySheet` отображают бейдж `coordinator:chief` с рабочими кнопками Override, Veto и Undo
- Test: `web/test/control-level-and-gate-decisions.test.tsx#renders auto_executed gate_decision cards in Chat and HQ Cards with gate badge, rationale, and 1-click Override`
- Test: `web/test/control-level-and-gate-decisions.test.tsx#wires Veto for veto_pending A4 cards, Undo for merged A4 cards, and hides buttons once overridden`

#### Scenario: Переключатель уровня контроля в верхней панели и отправка PUT /api/coordinator/autonomy

- **WHEN** оператор открывает переключатель Control Level в верхней панели Sliding Desk и выбирает уровень контроля
- **THEN** переключатель отображает допустимые уровни и инвариант обязательных машинных проверок `A0` и отправляет `PUT /api/coordinator/autonomy` с каноническим `control_level`
- Test: `web/test/control-level-and-gate-decisions.test.tsx#renders A0/A1/A2/A4 options, omits A3 from selector, shows A3 human-only note, and mutates control_level`

### Requirement: Оверлей «Сегодня» (TodayShiftOverlay) и временная шкала активности GET /api/reports/activity-timeline

Компоненты `desk-orchestration`, `ui-api` и `ui-desk` SHALL предоставлять маршрут `GET /api/reports/activity-timeline` (окна `1h`, `6h`, `12h`, `24h`) и оверлей «Сегодня» (`TodayShiftOverlay`), отображающий ступенчатый SVG-график параллелизма агентов и плотности коммитов с 60 FPS скраббером, почасовую таблицу поставки и карточку трений смены.

#### Scenario: Сборка данных activity-timeline и рендеринг TodayShiftOverlay со скраббером и трениями

- **WHEN** сервер обрабатывает `GET /api/reports/activity-timeline`, а `TodayShiftOverlay` и `buildActivityTimeline` вычисляют пересекающиеся и открытые запуски, плотность коммитов и трения смены
- **THEN** API возвращает согласованные интервалы запусков, коммиты и события трений, а `TodayShiftOverlay` рендерит ступенчатый график, скраббер, почасовую таблицу и карточку трений с точным расчётом пикового и эффективного параллелизма
- Test: `internal/desk/orchestration/reports/activity_timeline_test.go#TestParseActivityWindow`
- Test: `internal/desk/orchestration/reports/activity_timeline_test.go#TestReadActivityTimelineEmptyAndSyntheticGitRepo`
- Test: `web/src/lib/activity-timeline.test.ts#computes overlapping runs, active open runs (end_ts=null), peak concurrency, and effective parallelism`
- Test: `web/src/lib/activity-timeline.test.ts#renders TodayShiftOverlay with chart, scrubber, hourly delivery table, and shift friction card`

### Requirement: Architectural Flow Order и баннер Intent vs. Diff Drift в дифф-листах Sliding Desk (ADR-0034)

Компоненты `ui-desk` и `ui-kit` SHALL упорядочивать файлы в `DiffSheet` по архитектурному потоку `contracts -> domain -> adapters -> tests -> other` с подгруппами C4-подсистем, переключателем `flow | alpha` и скрытием механического шума (`*.sql.go`, `api/generated/`, lock-файлы), а также отображать локализованный на 9 языков баннер `DiffDriftBanner` (`Intent vs. Diff Drift`) с выделением внеплановых критичных путей `highRiskOutOfPlan` и отсутствием ложных тревог при пустом плане согласно [ADR-0034](../../../docs/adr/ADR-0034-human-oversight-and-diff-flow.md).

#### Scenario: Сортировка файлов диффа по архитектурным слоям, C4-подгруппам и скрытие шума

- **WHEN** `orderDiffFiles` и `DiffFlowOutline` обрабатывают набор изменённых файлов контрактов, домена, адаптеров, тестов и сгенерированного шума в режимах `flow` и `alpha`
- **THEN** режим `flow` упорядочивает файлы строго по `contracts -> domain -> adapters -> tests -> other` с группировкой по подсистемам C4, режим `alpha` сохраняет лексикографический порядок, а фильтр шума скрывает сгенерированные артефакты
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#classifies files across contracts, domain, adapters, tests, and other layers`
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#orders files by contracts -> domain -> adapters -> tests -> other in flow mode and alphabetically in alpha mode`
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#renders DiffFlowOutline with layer headers in flow mode and hides generated noise when enabled`

#### Scenario: Анализ Intent vs. Diff Drift, критичные зоны и 9 локалей

- **WHEN** `analyzeIntentDrift` и `DiffDriftBanner` сверяют пути диффа с точными путями, каталогами и glob-шаблонами плана либо получают пустой список `plannedPaths`
- **THEN** при наличии плана баннер показывает `inPlan`, `outOfPlan`, `missingFromDiff` и критичные внеплановые пути `highRiskOutOfPlan` со всеми 9 локалями, а при пустом плане рендерит нейтральную сводку слоёв без ложных тревог
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#supports exact paths, directory prefixes, globs, high-risk zones, and missing planned files`
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#handles empty plannedPaths without false drift alarms`
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#provides complete non-empty labels for all 9 supported locales`
- Test: `web/src/features/desk/sheets/diff-flow-order.test.tsx#renders high-risk drift state with expandable out-of-plan paths and missing planned paths`

### Requirement: Четыре режима GraphOverlay и инструменты обзора архитектуры Archify

Компоненты `ui-api` и `ui-desk` SHALL предоставлять 4 режима `GraphOverlay` (`horizon | waves | layers | http`), инструменты обзора архитектуры Archify (Upstream/Downstream BFS `computeReachability`, Route Probe `A -> B` через `findShortestRoute`, пресеты `Kind Lens`, отображение всех 24 компонентов C4 без обрезки на 12) и просмотр закреплённых фрагментов кода через `GET /api/git/file`.

#### Scenario: Reachability BFS, Route Probe, Kind Lens и полная раскладка 24 компонентов C4

- **WHEN** пользователь запускает Upstream/Downstream BFS, поиск кратчайшего маршрута `A -> B`, фильтр `Kind Lens` или стратифицированную раскладку для 24 C4-компонентов
- **THEN** алгоритмы графа возвращают точные расстояния и рёбра без зацикливания, `Kind Lens` сохраняет только рёбра между видимыми узлами, а раскладка рендерит все 24 компонента C4 без усечения
- Test: `web/src/lib/reality-graph/query.test.ts#traverses upstream, downstream, and both directions with exact hop distances and counts`
- Test: `web/src/lib/reality-graph/query.test.ts#finds shortest directed route, falls back to undirected when needed, and reports missing routes`
- Test: `web/src/lib/reality-graph/query.test.ts#filters nodes and keeps only edges with both endpoints visible across presets`
- Test: `web/src/lib/reality-graph/query.test.ts#renders all 24 C4 components in selectStratifiedGraph without truncating at 12`

### Requirement: Честная фильтрация коллизий в ленте Stream

Лента Stream в Sliding Desk SHALL исключать пути уже принятых частей из расчёта коллизий между задачами (сохраняя их для ожидающего слияния A4), сопоставлять внеполосные OOB-коммиты строго по точному совпадению файлов (исключая закрытые OOB и пары MAIL-vs-MAIL) и ранжировать живые `active_run` коллизии `VRN-*` выше `oob_overlap`.

#### Scenario: Исключение принятых частей, точный файловый OOB и приоритет active_run

- **WHEN** UI вычисляет коллизии в ленте Stream для задач с уже принятыми частями, OOB-коммитов `Git · main` и активных запусков `VRN-*`
- **THEN** принятые части не создают ложных коллизий между задачами, `oob_overlap` срабатывает только по точному совпадению файлов активных OOB-коммитов, а `active_run` коллизии `VRN-*` ранжируются выше `MAIL-*` `oob_overlap`
- Test: `web/test/stream-collisions-and-dot.test.tsx#excludes already-accepted parts from collectEntityPaths even when e.paths was flattened`
- Test: `web/test/stream-collisions-and-dot.test.tsx#keeps honest exact-file oob_overlap and ignores resolved or MAIL-vs-MAIL OOB pairs`
- Test: `web/test/stream-collisions-and-dot.test.tsx#ranks live VRN-* active_run collisions above MAIL-* oob_overlap in stream map, blockers, and row alarm`
- Test: `web/test/stream-collisions-and-dot.test.tsx#ignores accepted part paths when checking collisions between two VRN-* tasks`

### Requirement: Проверять вёрстку Почты в браузере перед выпуском

Проверка Почты SHALL воспроизводить состояния пяти разделов, результата и слияния в двух темах без доступа к рабочему проекту.

#### Scenario: Смена макета

- **WHEN** ширина пересекает границу макета
- **THEN** нет горизонтального переполнения документа и перекрытия области чтения навигацией
- Test: `internal/openspec/refresh_test.go#TestBrowserAndBackgroundKnowledge`
- Test: `web/test/desk-flow-geometry.test.ts#clamps tucked neighbors cleanly during drag without creating a bogus 640px cutout`

#### Scenario: Возврат к решению

- **WHEN** в мобильной Почте открыта переписка R2 и выполнен возврат
- **THEN** виден исходный результат и восстановлена позиция чтения
- Test: `internal/openspec/refresh_test.go#TestBrowserAndBackgroundKnowledge`
- Test: `web/test/navigation-and-search.test.ts#parses and resolves hash deep links (#task-280, #VRN-280, #day, #msg-42, #review-7)`

#### Scenario: Контраст

- **WHEN** открыт экран в светлой или тёмной теме
- **THEN** результаты проверки доступности и снимок доступны для разбора
- Test: `web/test/ergonomics-and-theme.test.ts#defines OKLCH perceptual surface ladder and C4 tokens in both light and dark modes`
- Test: `internal/openspec/refresh_test.go#TestBrowserAndBackgroundKnowledge`

### Requirement: Сохранение операторских cookie, изоляция localStorage по projectKey и восстановление macOS-оболочки

В режиме `local` (с сохранением 100% обратной совместимости) компоненты `desk`, веб-интерфейс Sliding Desk (`ui-desk` и `ui-kit`) и нативная оболочка macOS (`macos/Sources/DeskProcessLifecycle.swift` с `DeskProcessManager`/`DeskLifecyclePolicy` и `macos/Sources/VernierApp.swift` с `SMAppService`) SHALL обеспечивать детерминированный `sessionSecret` как `HMAC-SHA256(operatorToken, "vernier-session-secret-v1")`, изоляцию рабочих ключей `localStorage` в пространстве `vrn-workspace-v2:<projectKey>:*`, отслеживание падения управляемого `vrn-desk` через `terminationHandler` с ограниченным exponential backoff, реакцию на `NSWorkspace.didWakeNotification` и опциональный автозапуск. В режиме `remote` (`--mode=remote`) автовыдача операторской cookie на `GET /` MUST быть отключена fail-closed в пользу OIDC/OAuth2 `user_session` cookie (`HttpOnly; Secure; SameSite=Lax`), `localStorage` скоупится по `origin + projectId`, локальные инструменты скрываются по серверным `capabilities`, Web UI предоставляется как PWA, а `Vernier.app` поддерживает Dual-Mode `DeskTarget` (одновременные Local и Remote окна с macOS Keychain, `ASWebAuthenticationSession`, `WKWebsiteDataStore(forIdentifier:)`, mTLS и разделением `isTrustedDeskOrigin`/`isTrustedLocalLoopbackOrigin`) согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md).

#### Scenario: Сохранение валидности cookie оператора после рестарта vrn-desk и сброс при ротации токена

- **WHEN** `vrn-desk` перезапускается с тем же файлом `operator.token` и браузер отправляет ранее выданную операторскую cookie
- **THEN** сервер принимает cookie без `403 Forbidden`, а при изменении `operator.token` на диске старая cookie немедленно отклоняется со статусом `403`
- Test: `internal/desk/orchestration/coordination/principal_test.go#TestOperatorSessionSecretSurvivesRestartWithout403`

#### Scenario: Изоляция состояния UI между двумя проектами и восстановление после сна macOS

- **WHEN** пользователь переключается между двумя разными `projectKey` либо выводит macOS из сна при открытом `Vernier.app`
- **THEN** `vrn-workspace-v2:<projectKey>:*` не смешивает черновики и скрытые утверждения разных проектов, а `DeskProcessManager`/`DeskLifecyclePolicy` проверяет здоровье `vrn-desk` и переподключает WebView/SSE
- Test: `web/test/workspace-storage.test.ts#preserves drafts and filters through quota errors and retries without crossing workspaces`
- Test: `macos/Tests/DeskProcessTests.swift#testPostmasterAndSafetyHelpers`

### Requirement: Упаковка Vernier в Docker с безопасной привязкой к loopback (local) и headless HTTPS-развёртыванием (remote)

Проект SHALL предоставлять воспроизводимую Docker-упаковку (`Dockerfile`, `.dockerignore`, `docker-compose.yml`) для запуска `vrn-desk` с PostgreSQL 17 от непривилегированного пользователя: в режиме `local` сохраняется 100% обратная совместимость с `-listen 0.0.0.0 -public-host 127.0.0.1:8791`, опциональным локальным сервисом `ollama` и строгой проверкой `Host`/`Origin` на loopback-адресе, а в режиме `remote` (`--mode=remote`) поддерживаются 12-factor конфигурация, `--public-url https://...`, `TrustedProxies` с разбором `X-Forwarded-Proto/Host/For`, внешний PostgreSQL 17 по `DATABASE_URL` с TLS, дисковый `VRN_TMPDIR` и топология 1 инстанс на проект за reverse-proxy (`/p/<slug>/`) согласно [ADR-0050](../../../docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md).

#### Scenario: Запуск в Docker с привязкой к loopback и опциональным Ollama

- **WHEN** `vrn-desk` запускается с `-listen 0.0.0.0 -public-host 127.0.0.1:8791` внутри контейнера с публикацией порта `127.0.0.1:8791:8791`
- **THEN** сервер принимает запросы с `Host: 127.0.0.1:8791`, отклоняет посторонние заголовки `Host`, а конфигурация Compose описывает том данных и опциональный профиль `semantic` с сервисом `ollama`
- Test: `cmd/vrn-desk/main_test.go#TestDockerLoopbackHostHeaderAndPackagingFiles`

### Requirement: Виртуальный Working-Set View (Dual Projection) поверх RealityGraph (ADR-0045)

Компоненты `ui-api` (`web/src/lib/reality-graph/working-set.ts`) и `ui-desk` (`web/src/features/desk/graph-overlay.tsx`, `web/src/features/desk/graph-overlay-controls.tsx`) SHALL строить детерминированную BFS-проекцию `computeWorkingSetProjection` от выбранного узла или активных незакрытых задач с автоматическим 2-м шагом включения смежных `adr` и `openspec` для затронутых `c4_component`, фильтровать граф через `filterGraphToWorkingSet` без мутации исходного `RealityGraph`, отображать в `GraphArchifyToolbar` переключатель Working Set и кликабельный бейдж скрытых фоновых узлов и обеспечивать полную локализацию на 9 языках согласно [ADR-0045](../../../docs/adr/ADR-0045-working-set-dual-projection-graph.md).

#### Scenario: BFS-фокусировка с 2-м шагом ADR/OpenSpec, автовыбор активных задач и немутируемость графа

- **WHEN** `computeWorkingSetProjection` и `filterGraphToWorkingSet` вызываются для выбранной задачи, пустого списка seeds при наличии активных задач, циклического графа либо `hops = 0`
- **THEN** проекция детерминированно включает seeds, 1-hop соседей и смежные `adr`/`openspec` затронутых C4-компонентов (или автовыбирает активные незакрытые задачи), а отфильтрованный граф сохраняет только внутренние рёбра рабочего набора без изменения исходного `RealityGraph`
- Test: `web/src/lib/reality-graph/working-set.test.ts#focuses on selected task, its 1-hop neighbors, and 2nd-step ADR/OpenSpec of touched C4 components`
- Test: `web/src/lib/reality-graph/working-set.test.ts#auto-selects active non-archived non-closed tasks/work when seedNodeIds is empty`
- Test: `web/src/lib/reality-graph/working-set.test.ts#handles hops=0, cycles, duplicate seeds, and unknown seed IDs deterministically`
- Test: `web/src/lib/reality-graph/working-set.test.ts#preserves only internal working-set edges and does not mutate the original graph`

#### Scenario: Локализация 9 языков и переключатель Working Set со счётчиком скрытых узлов в GraphOverlay

- **WHEN** `WORKING_SET_DICTIONARY` проверяется по всем 9 локалям, а пользователь включает и отключает Working Set в `GraphArchifyToolbar` и `GraphOverlay`
- **THEN** все 9 локалей содержат непустые строки с плейсхолдером `{count}`, переключатель сворачивает фоновые узлы с показом кликабельного бейджа скрытых узлов и возвращает полный граф по повторному нажатию
- Test: `web/src/lib/reality-graph/working-set.test.ts#provides complete localized strings across all 9 locales without missing placeholders`
- Test: `web/src/lib/reality-graph/working-set.test.ts#renders working-set toggle and hidden background badge in GraphArchifyToolbar and GraphOverlay`

### Requirement: Тёмная подложка .hudWindow и адаптивный тинт нативного macOS Spotlight

Компонент `macos-shell` (`macos/Sources/VernierSearchPreview.swift`) SHALL использовать материал `.hudWindow` с `blendingMode = .behindWindow` и 9-slice `maskImage` в `SearchBackdrop`, применять адаптивный полупрозрачный тинт `windowBackgroundColor` и границу `separatorColor` с учётом `effectiveAppearance` (`darkAqua` и `aqua`) и увеличивать плотность заливки в режимах `highContrast` и `opaque`.

#### Scenario: Проверка материала .hudWindow, адаптивного тинта и режимов контраста в SearchBackdrop

- **WHEN** `VernierSpotlight` подготавливает окно поиска и `SearchBackdrop.setContrast` переключает обычный, высококонтрастный и непрозрачный режимы в светлой и тёмной темах macOS
- **THEN** `SearchBackdrop` использует `.hudWindow` с `blendingMode = .behindWindow` и `state = .active`, в обычном режиме применяет ненулевой полупрозрачный тинт (`0 < alpha < 1`), усиливает его при `highContrast`, выставляет `alpha == 1` при `opaque` и сохраняет видимую границу в `.aqua` и `.darkAqua`
- Test: `macos/Tests/SpotlightTests.swift#testBackdrop`

### Requirement: Explicit local operator trace import

Vernier SHALL expose `vrn trace import --source codex|agy|claude|cursor|opencode|auto` through operator help and completion. The command SHALL verify the authenticated local Desk binding to the current Git repository before reading harness logs. `auto` SHALL run supported adapters in a stable order within bounded work limits. The typed Desk `POST /api/trace/import` operation SHALL authorize only verified operators in local mode, verify the client repository identity against the selected Desk checkout, and derive project scope and external provenance on the server.

#### Scenario: Operator imports supported sources into the selected local project

- **GIVEN** a verified local operator in the Git repository selected by Desk
- **WHEN** the operator invokes `vrn trace import --source auto` with supported fixtures
- **THEN** the CLI sends bounded, sanitized episodes to local Desk in deterministic order
- **AND** it reports imported, duplicate and skipped results with redacted English diagnostics
- Test: `cmd/vrn/trace_import_test.go#TestTraceImportOperatorHelpCompletionAndAgentAliases`
- Test: `cmd/vrn/trace_import_test.go#TestTraceImportAutoUsesAllSupportedSourcesInOrder`
- Test: `cmd/vrn/trace_import_test.go#TestTraceImportRetryAfterPartialBatchUsesScrubbedStableEpisodes`
- Test: `internal/desk/trace_import_http_test.go#TestTraceImportHTTPOpenAPIUsesTypedBatch`

#### Scenario: Unauthorized caller or repository mismatch

- **WHEN** an agent alias invokes the command, an agent, connector or anonymous caller calls the API, or the API is used in remote mode
- **THEN** access is denied and no rows are written
- **AND** a CLI binding mismatch stops discovery before log reads, while an API repository mismatch stops persistence
- Test: `cmd/vrn/trace_import_test.go#TestTraceImportOperatorHelpCompletionAndAgentAliases`
- Test: `cmd/vrn/trace_import_test.go#TestTraceImportRejectsDeskMismatchBeforeAdapterReads`
- Test: `internal/desk/trace_import_http_test.go#TestTraceImportHTTPRejectsUnauthorizedAndForeignCheckout`

### Requirement: Repository admission before session payload access

The importer SHALL prove session ownership from bounded source metadata and canonical `projectid` verification before opening session payloads, decoding tool bodies or querying tool rows. It SHALL accept linked worktrees that share the current Git common directory and reject unrelated repositories, aliases escaping allowed source roots, and missing, malformed, conflicting or oversized ownership metadata. A path prefix, origin URL or directory encoding alone SHALL be insufficient proof. SQLite reads SHALL preserve source files and sidecars and skip layouts that cannot be read safely without source writes.

#### Scenario: Only the current Git repository reaches the payload reader

- **GIVEN** fixtures for the selected checkout, its linked worktree, a nested repository, a sibling, a same-origin clone and a source symlink escape
- **WHEN** their bounded ownership metadata is evaluated
- **THEN** the selected checkout and linked worktree reach the payload reader
- **AND** the nested, sibling, clone and escaping fixtures produce only redacted skip diagnostics without session payload access
- Test: `plugins/trace-import/trace_import_scope_test.go#TestTraceImportScopeGatesFilePayload`
- Test: `plugins/trace-import/trace_import_scope_test.go#TestTraceImportScopeRequiresExactCommonDirectory`
- Test: `plugins/trace-import/trace_import_scope_test.go#TestTraceImportScopePinsAdmittedFile`

#### Scenario: Ownership or SQLite snapshot cannot be verified

- **WHEN** ownership metadata is missing, malformed, conflicting or oversized, or an active or incompatible SQLite source lacks a safe read-only snapshot
- **THEN** the affected session is skipped without reading its payload
- **AND** the source database and sidecars remain byte-identical and no source file is created
- Test: `plugins/trace-import/trace_import_scope_test.go#TestTraceImportScopeRejectsInvalidOwnershipWithRedactedDiagnostics`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLitePreservesSource`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLiteRejectsSidecars`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLiteRejectsExclusiveWriter`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLiteInvalidatesSnapshotWhenWALAppears`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLiteRejectsUnusableSourcesWithoutCreatingFiles`

### Requirement: Fixture-backed harness formats

Adapters SHALL support only the layouts and structured tool outcomes demonstrated by synthetic fixtures. Codex SHALL support rollout JSONL and supported `thread_history_1.sqlite` projections. `agy` and Claude Code SHALL support verified JSONL tools. Cursor SHALL support fixture-backed `state.vscdb` workspace and global layouts. OpenCode SHALL support fixture-backed `opencode.db` layouts. Unknown layouts SHALL be skipped.

#### Scenario: Codex representations overlap or lack ownership

- **GIVEN** verified rollout metadata and a verified SQLite thread for the same Codex session
- **WHEN** both representations are discovered
- **THEN** the session is retained once with deterministic precedence
- **AND** a foreign rollout header stops reading before the first event and a SQLite-only thread without verifiable repository metadata is skipped before tool items are queried
- Test: `plugins/trace-import/trace_import_codex_test.go#TestCodexTraceRolloutAndSQLiteShareSession`
- Test: `plugins/trace-import/trace_import_codex_test.go#TestCodexTraceSQLiteQueriesOnlyVerifiedThreads`
- Test: `plugins/trace-import/trace_import_codex_test.go#TestCodexTraceForeignHeaderStopsBeforeEvents`
- Test: `plugins/trace-import/trace_import_codex_test.go#TestCodexTraceMalformedPartialAndDuplicateEvents`
- Test: `plugins/trace-import/trace_import_codex_test.go#TestCodexTraceDuplicateRolloutsSuppressAmbiguousSession`

#### Scenario: JSONL discovery hints are insufficient

- **WHEN** an `agy` conversation lacks an unambiguous workspace mapping, or a Claude project directory matches only by its encoding without verified local `cwd` metadata
- **THEN** the importer skips the session before decoding its tool events
- **AND** user history does not create episodes and admitted Claude sessions retain only linked tool calls and results
- Test: `plugins/trace-import/trace_import_agy_test.go#TestAgyTraceImportRequiresIndependentWorkspaceMapping`
- Test: `plugins/trace-import/trace_import_agy_test.go#TestAgyTraceImportRejectsMissingOrAmbiguousIndex`
- Test: `plugins/trace-import/trace_import_claude_test.go#TestClaudeTraceImportVerifiesCwdAndKeepsLinkedTools`
- Test: `plugins/trace-import/trace_import_claude_test.go#TestClaudeTraceImportAcceptsLinkedWorktreeFromCwd`

#### Scenario: SQL payload queries are scoped to admitted sessions

- **GIVEN** workspace and global Cursor index entries and OpenCode session and project metadata
- **WHEN** the importer resolves local repository membership
- **THEN** it queries tool rows or parts only for verified session IDs
- **AND** Cursor remote or ambiguous workspace roots, orphaned global entries and OpenCode ownership conflicts produce no payload query
- Test: `plugins/trace-import/trace_import_cursor_test.go#TestCursorTraceImportQualifiesWorkspaceAndGlobalIndexBeforeReadingTools`
- Test: `plugins/trace-import/trace_import_cursor_test.go#TestCursorTraceImportRejectsAmbiguousIndexWithoutToolReads`
- Test: `plugins/trace-import/trace_import_cursor_test.go#TestCursorTraceLocalFileRejectsRemoteAndAmbiguousURIs`
- Test: `plugins/trace-import/trace_import_opencode_test.go#TestOpenCodeTraceImportQueriesOnlyAdmittedSession`
- Test: `plugins/trace-import/trace_import_sqlite_test.go#TestTraceSQLiteRejectsUnsupportedSchema`

### Requirement: Canonical scrubbed external episodes

The CLI and Desk SHALL use the same strict `EpisodeTrace` projection from ADR-0049. It SHALL encode bounded, deterministic traces of at most 8192 bytes using conservative coverage, locally generated identifiers and allowlisted source-proven outcomes. Free text, credentials, tokens, PII and raw paths SHALL be absent from canonical bytes, diagnostics and persisted rows. Desk SHALL reject malformed, oversized or noncanonical submissions using bounded redacted errors before persistence.

#### Scenario: Unsupported content cannot become a trace fact

- **GIVEN** equivalent tool-event inputs containing repeated, malformed or unsupported records and seeded secrets, tokens and PII
- **WHEN** valid evidence is projected to compact episodes
- **THEN** equivalent evidence produces byte-identical encoding within the byte cap even for multibyte inputs
- **AND** unsupported events cannot create test, revert, abandoned-edit, blind-edit or final-diff facts
- **AND** excluded content is absent from the encoding and diagnostics
- Test: `internal/coordinator/episode_import_test.go#TestProjectImportedEpisodeDeterministic`
- Test: `internal/coordinator/episode_import_test.go#TestProjectImportedEpisodeScrubsAndCompactsByBytes`
- Test: `internal/coordinator/episode_import_test.go#TestImportedEpisodeByteBudgetAtMaximumCounterWidths`
- Test: `internal/coordinator/episode_import_test.go#TestValidateImportedEpisodeJSONRejectsNoncanonicalContent`
- Test: `internal/desk/trace_import_http_test.go#TestTraceImportHTTPRedactsInvalidRequests`

### Requirement: Idempotent storage and report-only external provenance

Desk SHALL store episodes in PostgreSQL 17 `coordinator_journal` with a distinct external kind, trusted project scope, harness source, untrusted external provenance and observed time. It SHALL deduplicate atomically by project, source and hashed session ID, with a canonical scrubbed trace digest fallback when no stable session identifier is available. Imported rows SHALL be excluded from general journal reads, pinning, grounding and prompt context.

#### Scenario: Partial retry and concurrent import do not double count

- **WHEN** a verified operator retries a partial import or submits the same episode concurrently
- **THEN** at most one row is stored per project, source and hashed session ID or canonical digest fallback
- **AND** the API identifies imported and duplicate counts without exposing identifiers or raw input
- Test: `internal/desk/trace_import_storage_test.go#TestImportedEpisodeJournalIsolationPG17`
- Test: `internal/desk/trace_import_storage_test.go#TestImportedEpisodeDeduplicationPG17`
- Test: `internal/desk/trace_import_http_test.go#TestTraceImportHTTPPersistsCanonicalEpisodesAndDeduplicatesRetries`

### Requirement: Selected-project reporting of external friction

The existing optimization metrics friction summary SHALL report per-source external episode counts, observed test failures and other allowlisted friction outcomes filtered in SQL by selected Desk project and observed time for the Today Shift window. Reporting SHALL expose only aggregates and exclude session IDs, text and actor fields. External episodes SHALL be excluded from native runner and dispatch totals, A0, Hedwig, friction corroboration and human scoring.

#### Scenario: Today Shift shows external-only and mixed windows

- **GIVEN** deduplicated native and external observations across projects and time windows
- **WHEN** the operator changes the Today Shift window
- **THEN** the panel shows each source's external counts for the selected project and window, including windows with external activity alone
- **AND** native coverage and dispatch totals retain their own values
- **AND** empty, demo and older responses without an external breakdown retain their existing behavior
- Test: `internal/desk/imported_friction_test.go#TestImportedFrictionOptimizationPG17`
- Test: `web/src/features/desk/today-shift-agent-health.test.tsx#shows imported episodes and observed friction for the selected window alongside native health`

## Invariants

### Invariant: INV-007 Девятилокальный паритет i18n и WCAG AA+ контрастность 12 OKLCH-тем
- Property: Продакшен-код UI не содержит ветвлений `locale === "ru"` и сохраняет 100% паритет ключей и плейсхолдеров локалей, а все 12 светлых и тёмных OKLCH-тем обеспечивают контрастность WCAG AA+ (`>= 4.5:1`) для всех семантических пар.
- Test: `web/test/i18n.test.ts`
- Test: `web/test/theme-semantic-harmony.test.ts`

### Invariant: INV-008 Защита истории Chief Coordinator и архивных карточек от гонок
- Property: Устаревший ответ предыдущей сессии Chief Coordinator никогда не перетирает состояние активной сессии, архивная сессия с нулём карточек никогда не подставляет живые карточки, а сбой отмены хода восстанавливает возможность повтора.
- Test: `web/test/chief-history-and-cancel.test.tsx`

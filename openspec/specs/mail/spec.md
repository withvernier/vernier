# mail Specification

## Purpose

В Почте разработчик связывает обращения с задачами и отвечает в нужной ветке. Исторические материалы: [входящие](../../../docs/specs/inbox.md), [чтение задачи и переписка](../../../docs/specs/task-reader.md). Правила относятся к локальному проекту одного пользователя. Ответ остаётся в проекте.

## Requirements

### Requirement: Переживание перезагрузки незавершённой командой в Почте

Почта SHALL сохранять идентификатор незавершённой команды в текущей вкладке до получения ответа и позволять запросить исход той же команды после потери связи.

#### Scenario: Восстановление команды после перезагрузки

- **WHEN** вкладка перезагружается после записи идентификатора команды действия или слияния в sessionStorage
- **THEN** Почта восстанавливает идентификатор и вид операции для проверки статуса без новой отправки действия
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`
- Test: `web/test/thread.test.ts#persists reply drafts per project across simulated reload and clears empty drafts`

#### Scenario: Неопределённый результат остаётся открытым

- **WHEN** сервер возвращает reserved или uncertain при проверке статуса
- **THEN** клиент не считает команду завершённой, а при succeeded или failed показывает подтверждённый исход
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`
- Test: `web/test/ergonomics-and-theme.test.ts#attaches X-VRN-Desk header, detects UI version drift, and throws typed DeskApiError`

### Requirement: Ревизия нового предложения

Для нового предложения без связи с задачей или исходным письмом Desk SHALL принимать ревизию от 1 до текущей ревизии проекта включительно.

#### Scenario: Другая задача изменилась перед отправкой

- **WHEN** после чтения ревизии изменился план другой задачи и клиент передал прочитанную ревизию в `receive` для нового предложения
- **THEN** Desk создаёт письмо и возвращает его идентификатор
- Test: `internal/desk/transaction/rev_floor_test.go#TestProposalRevFloorAllowsOlderGlobalRevAndRejectsInvalid`

#### Scenario: Недопустимая ревизия или устаревший ответ

- **WHEN** ревизия нового предложения меньше 1 или больше текущей либо клиент отвечает на это письмо с ревизией до его создания
- **THEN** Desk возвращает HTTP 409
- Test: `internal/desk/transaction/rev_floor_test.go#TestProposalRevFloorAllowsOlderGlobalRevAndRejectsInvalid`

### Requirement: Привязка обращения и решение по предложению

Desk SHALL привязывать новое письмо без явной связи к существующей задаче, если в теме и тексте до цитаты указан только её номер. При неоднозначности Desk SHALL оставить предложение на рассмотрение.

#### Scenario: Повтор одного номера

- **WHEN** тема и тело письма содержат один и тот же известный номер VRN-N
- **THEN** письмо связано с этой задачей, его исходная отметка приватности сохранена
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Два разных номера

- **WHEN** тема указывает на VRN-102, а текст на VRN-103
- **THEN** письмо остаётся в состоянии pending без привязки к задаче
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Создание задачи по предложению

- **WHEN** разработчик принимает предложение и создаёт рабочую задачу
- **THEN** исходное предложение доступно в задаче, а спецификацию ещё предстоит подготовить
- Test: `web/test/stream-contracts.test.ts#preserves pending proposals and tasks without plans with accurate state metadata`

### Requirement: Переписка по веткам

Почта SHALL сохранять связь ответа с конкретным родительским письмом при смене порядка просмотра. Desk SHALL сохранять тред, задачу и приватность родителя при записи ответа.

#### Scenario: Две ветки в одном обсуждении

- **WHEN** пользователь переключается между порядком по веткам и порядком по времени
- **THEN** первое представление группирует потомков рядом с родителем, второе сохраняет хронологию писем
- Test: `web/test/thread.test.ts#reply trees keep branches together and flat mode follows mail order`

#### Scenario: Ответ пытаются перенести в другую задачу

- **WHEN** запрос указывает родительское письмо и задачу, отличную от задачи родителя
- **THEN** Desk отклоняет ответ и сохраняет прежнюю переписку
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Привязка после появления частного ответа

- **WHEN** пользователь создаёт задачу из корня треда с ранее полученным личным ответом
- **THEN** ответ связан с той же задачей и остаётся личным, его потомок наследует эту отметку
- Test: `internal/desk/http_test.go#TestDeskPostgres`

### Requirement: Повторный импорт локальных писем

Desk SHALL импортировать поддерживаемые файлы EML из подключённого каталога как личные карантинные сообщения (`status=pending`, `integrity=untrusted`) без скрытой автопривязки к задаче и исключать дубли по идентификатору письма.

#### Scenario: Ответ прочитан раньше корня в одной партии

- **WHEN** при обходе каталога ответы встречаются раньше исходного письма с номером задачи
- **THEN** после импорта вся цепочка сохраняет общий тред и родительскую связь каждого ответа, все письма остаются в карантине (`status=pending`, личные, без автопривязки к задаче), а для корневого письма в `message_provenance` сохраняется `suggested_task_id` с `integrity=untrusted` и `confidentiality=private`
- Test: `internal/desk/orchestration/intake/import_test.go#TestImportMail`

#### Scenario: Повторный импорт изменённого файла

- **WHEN** повторно прочитан файл с уже импортированным Message-ID и новой темой
- **THEN** существующая запись и ревизия проекта сохраняются, новое письмо не появляется
- Test: `internal/desk/orchestration/intake/import_test.go#TestImportMail`

### Requirement: Граница видимости

Почта SHALL исключать личные письма из общего обсуждения и защищать их содержание при отображении результатов локального поиска.

#### Scenario: Смешанный тред в задаче

- **WHEN** в выборке есть ответы из двух задач и личные письма
- **THEN** обсуждение задачи показывает её публичные сообщения под соответствующими корнями
- Test: `web/test/thread.test.ts#task stream groups replies under their root and hides private letters from participant summaries`

#### Scenario: Совпадение с личным текстом

- **WHEN** запрос локального поиска совпадает с личным фрагментом
- **THEN** предварительный просмотр скрывает этот фрагмент
- Test: `internal/desk/orchestration/search/search_test.go#TestSearchNeverLeaksMailOrMutatesApprovedPlan`
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchEmbedderFailureFallsBackToLexicalAndExcludesPrivateData`

### Requirement: Контракт Huma v2, OpenAPI 3.1 и живые события SSE

Локальный сервер `vrn-desk` SHALL публиковать типизированный HTTP API на Huma v2 со схемой OpenAPI 3.1 и строгой проверкой неизвестных полей, а также доставлять живые обновления Почте и CLI-наблюдателям по SSE (`go-sse`) после фиксации транзакций PostgreSQL и сверки Git.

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

### Requirement: Sliding Desk, пять бесрамочных оверлеев, единый композер, 12 OKLCH-тем и 9 локалей

Веб-интерфейс Почты SHALL работать в архитектуре Sliding Desk с пятью бесрамочными оверлеями `DeskOverlayStage` (`Обзор O`, `Чат с агентом M`, `Сегодня S` на базе `TodayShiftOverlay`, `Знания B`, `Граф G`; веб-оверлей «Поиск ⌘K» удалён в `535f44d`, а глобальный поиск обслуживается нативным macOS Spotlight через `window.__vernierSpotlight`), единым нижним композером с сохранением черновика по проекту, нормализацией горячих клавиш EN/RU, 12 OKLCH-темами (5 светлых + 7 тёмных) и 9 локалями.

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

Почта SHALL поддерживать прямые URL-ссылки `?open=` и хэш-переходы (`#task-N`, `#VRN-N`, `#msg-N`, `#review-N`, `#day`), открывать канонические листы C4, ADR и OpenSpec без подмены отсутствующих документов и прокладывать соединительные нити `DeskFlowLines` (горизонтальный канал или sky-arch при перекрытии) между связанными листами.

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

### Requirement: Внешнее происхождение, карантинный триаж и утверждения (claims) в Почте

Почта SHALL отображать живое происхождение внешних писем и баннер карантинного триажа в листе сущности, сохранять все внешние и ожидающие ветки сверх архива закрытых задач, связывать утверждения (`claims`) с задачами и архитектурными узлами под защитой `Graph Firewall`, а также подсвечивать параллельные файловые коллизии (`concurrent_touch`), охлаждённые конфликты и 7-дневный TTL пользовательских троп.

#### Scenario: Живое происхождение, карантин и сохранение внешних веток сверх архива

- **WHEN** сервер возвращает сообщения с `provenance`, флагами `quarantined`, `obsolete`, `superseded_by` и более 40 закрытыми архивными ветками
- **THEN** клиент проецирует все метаданные происхождения, карантина и `result_risk` и сохраняет все внешние и ожидающие треды поверх лимита архива
- Test: `web/test/use-desk-data.test.ts#maps live provenance, quarantined, obsolete, superseded_by, result_risk, risks['task:id'], and ADR-0002 L2 labels`
- Test: `web/test/use-desk-data.test.ts#preserves all external and pending threads beyond 40 closed archive threads`

#### Scenario: Не-задачные утверждения (claims), Graph Firewall и двухлинзовый граф

- **WHEN** утверждение привязано к C4-компоненту, ADR или возможности OpenSpec либо поступает недоверенный внешний сигнал
- **THEN** `RealityGraph` строит каскадные переходы и структурные мосты `plan`/`diff`/`c4`/`adr`/`openspec`, а `Graph Firewall` запрещает недоверенным сигналам порождать транзитивные 2-hop мосты
- Test: `web/test/reality-graph.test.ts#cascades non-task Claim sheetTarget across c4_components, adrs, capabilities and links empty-scope claims via origin_message_id / topic_key`
- Test: `web/test/reality-graph.test.ts#emits touches_component from planId and bridges plan/diff <-> task <-> c4/claim/unblocks and adr <-> openspec <-> c4_component`
- Test: `web/src/lib/reality-graph.test.ts#enforces Graph Firewall (untrusted external signal cannot create 2-hop bridges)`

#### Scenario: Радар параллельных коллизий, охлаждение конфликтов и 7-дневный TTL троп

- **WHEN** две активные задачи пересекаются по точным файлам, существуют одновременно живой конфликт и `stale_input`, либо пользователь возвращается к сохранённой тропе
- **THEN** граф выпускает ребро `concurrent_touch` (игнорируя закрытые задачи), ставит живые конфликты строго выше `stale_input`, очищает тропы старше 7 дней и вычисляет дельту обновлений по `lastSeenRev`
- Test: `web/test/reality-graph.test.ts#emits concurrent_touch warning conflict between active tasks sharing exact files while ignoring closed tasks and generic dirs`
- Test: `web/test/reality-graph.test.ts#ranks live contradicted and concurrent_touch conflicts strictly ahead of stale_input claims in Ghost Rail and Stratified Layer Map`
- Test: `web/test/reality-graph.test.ts#prunes persisted trails older than 7 days and computes lastSeenRev hasTrailUpdates`

### Requirement: Независимое восстановление команд

Почта SHALL хранить незавершённые команды по проекту и идентификатору и сверять их без повторной отправки.

#### Scenario: Два запроса

- **WHEN** второй запрос завершился и страница перезагружена
- **THEN** первый запрос остаётся доступным в своём проекте
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`

#### Scenario: Скрытие уведомления

- **WHEN** уведомление свернули и открыли снова
- **THEN** можно проверить статус без повторной отправки, неподтверждённые команды сохраняются
- Test: `internal/desk/transaction/commands_test.go#TestIdempotentCommandsLifecycle`

#### Scenario: Сбой чтения после записи

- **WHEN** запись прошла, обновление завершилось ошибкой
- **THEN** повторяется только чтение, подтверждение Git требует доказательства
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeRecoversProof`
- Test: `web/test/ergonomics-and-theme.test.ts#attaches X-VRN-Desk header, detects UI version drift, and throws typed DeskApiError`

### Requirement: Обсуждение конкретной версии результата

Почта SHALL различать темы обсуждения по части и версии. Возврат сохраняет место чтения и состояние решения в пределах текущей сессии.

#### Scenario: Два независимых формата

- **WHEN** у одной задачи есть переписка CSV по R1 и Excel по R2, человек открыл R2
- **THEN** видны доступные темы R2 соответствующей версии, без сведений о скрытых письмах
- Test: `web/test/stream-contracts.test.ts#keeps live review evidence pinned to its own task without leaking to sibling tasks`
- Test: `web/test/thread.test.ts#task stream groups replies under their root and hides private letters from participant summaries`

#### Scenario: Нет однозначной темы

- **WHEN** совпадений несколько или нет привязанного обсуждения
- **THEN** пользователь выбирает из совпадений или видит отдельно обозначенные публичные темы задачи
- Test: `web/test/navigation-and-search.test.ts#extracts multiple task, ADR, and OpenSpec references separately without collapsing to the first`

#### Scenario: Переход из очереди

- **WHEN** человек открыл обсуждение и вернулся к решению
- **THEN** восстановлены положение, фильтр и черновик. Для новой версии открывается сверка без отправки старого решения
- Test: `web/test/thread.test.ts#persists reply drafts per project across simulated reload and clears empty drafts`
- Test: `web/test/navigation-and-search.test.ts#parses and resolves hash deep links (#task-280, #VRN-280, #day, #msg-42, #review-7)`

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

### Requirement: Внеполосные сигналы Git · main (OOB Git Watcher), проверка дрейфа и Collision Radar

Сервер `vrn-desk` SHALL отслеживать прямые коммиты в целевую ветку, выполненные в обход локального слияния A4 `vrn`, инициализируя курсор при первом запуске без исторического спама, фиксировать затронутые C4/OpenSpec/ADR и пересечения с активными задачами, предоставлять маршрут `POST /api/oob/{id}/check-drift` и передавать сигналы `channel="git"` в Почту Sliding Desk (`Git · main`, Task Picker, Поток, структурные рёбра `git_oob_watcher` и `concurrent_touch` в `RealityGraph` и Collision Radar) согласно [ADR-0017](../../../docs/adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md).

#### Scenario: Первичная инициализация курсора, фиксация прямого коммита и POST /api/oob/{id}/check-drift

- **WHEN** OOB Git Watcher впервые инициализирует курсор на существующем репозитории, а затем в целевую ветку поступает прямой коммит вне `harness_merge_log` и вызывается `POST /api/oob/{id}/check-drift`
- **THEN** первый запуск не создаёт исторического спама, последующий прямой коммит фиксируется как внеполосный сигнал `Git · main` с расчётом затронутых C4/OpenSpec/ADR и пересечений с активными задачами, а `/api/oob/{id}/check-drift` возвращает `reflexion_ok`, `divergences`, `stale_claims` и `active_task_overlaps` для оператора и агента
- Test: `internal/desk/orchestration/integration/oob_git_test.go#TestOOBFirstRunCursorNoHistoricalSpam`
- Test: `internal/desk/orchestration/integration/oob_git_test.go#TestOOBDirectCommitImpactDriftAndResolution`

#### Scenario: Проекция Git · main в Почте и рёбра OOB / Collision Radar в RealityGraph

- **WHEN** клиент Sliding Desk получает внеполосный сигнал `channel="git"` и записи `oob_commits` с путями и расхождениями
- **THEN** адаптер `use-desk-data` отображает метку `Git · main`, проецирует `oob_commits` и `session_mode` активного запуска для Потока, а `RealityGraph` выпускает структурные рёбра `git_oob_watcher` к затронутым C4/OpenSpec/ADR и рёбра `concurrent_touch` в Collision Radar против пересекающихся активных задач
- Test: `web/test/use-desk-data.test.ts#maps channel='git' to 'Git · main' / branch, projects oob_commits (paths, discrepancy), and propagates active run session_mode`
- Test: `web/test/reality-graph.test.ts#emits structural git_oob_watcher signal->C4/OpenSpec/ADR edges and concurrent_touch Collision Radar edges against overlapping active tasks`

### Requirement: Граница происхождения входящих сообщений и карантин внешних ответов

Desk SHALL принимать внешние обращения через `POST /api/ingest` и импорт `.eml` с записью неизменяемой `message_provenance` (`sender_kind`, `sanitized_blob_sha256`, `original_sha256`, дедупликацией по `(external_id, external_revision)`), редактировать секреты до записи в `desk_blobs`, очищать скрытые символы Zero-Width/BiDi/Tag с сохранением структурированных `audit_findings` и удерживать внешние `untrusted`-ответы в уже привязанных цепочках в карантине без автопривязки к `message_task` или `letter_criterion`.

#### Scenario: Ingest с редактированием секретов, санитизация EML и карантин внешнего ответа в цепочке

- **WHEN** поступает внешнее сообщение через `POST /api/ingest`, импортируется `.eml` с опасными символами или секретами, либо приходит внешний `untrusted`-ответ в уже привязанный тред задачи
- **THEN** Desk сохраняет неизменяемое происхождение и очищенный blob без секретов, фиксирует `audit_findings`, сохраняет родителя и `suggested_task_id`, но оставляет внешнее письмо и внешний ответ в карантине без автоактивации задачи или критерия
- Test: `internal/desk/orchestration/intake/provenance_claims_test.go#TestADR0013FailClosedAuthProjectionsBlobsAndSSE`
- Test: `internal/desk/orchestration/intake/import_test.go#TestImportMail`
- Test: `internal/desk/orchestration/intake/import_test.go#TestSanitizeImportedEMLQuarantinesDangerousMail`
- Test: `internal/desk/transaction/criterion_test.go#TestLetterCriterionPrivacyEMLAndNoAutoApprove`

### Requirement: Брендинг Vernier Sliding Desk, ключи задач VRN-N и разделение A4-слияния и карантина

Веб-интерфейс и сервер SHALL использовать бренд **Vernier Sliding Desk**, идентификаторы задач `VRN-N` (с идемпотентной SQL-миграцией `015_rebrand_vrn_task_keys.sql`), передавать флаг `cleanup_worktree` и обнаруживать `409`-конфликты при пакетном A4-слиянии, не помечать существующие рабочие задачи как карантинные из-за прикреплённых внешних писем и поддерживать снятие оспоренного утверждения с заменой активного `contradicts`-свидетельства.

#### Scenario: Ключи VRN-N, разделение карантина и A4-слияния, снятие противоречия утверждения

- **WHEN** Desk мигрирует проект, клиент выполняет A4-слияние с `cleanup_worktree`, открывает задачу с прикреплённым внешним письмом или снимает оспоренное утверждение
- **THEN** задачи используют ключи `VRN-N`, существующая задача не блокируется карантином внешнего письма, A4-слияние передаёт `cleanup_worktree` и обрабатывает `409`, а снятие противоречия замещает активное `contradicts`-свидетельство перед добавлением `supports`
- Test: `internal/desk/http_test.go#TestDeskPostgres`
- Test: `web/test/use-desk-data.test.ts#forwards cleanup_worktree in executeDecideItemsBatch L4 merge payloads and detects 409 conflicts`
- Test: `web/test/use-desk-data.test.ts#supersedes active contradicts evidence before posting supports when clearing a contradicted claim`
- Test: `web/test/use-desk-data.test.ts#never marks existing tasks quarantined even when attached letters carry untrusted/pending provenance, and parses lowercase vrn-plan JSON`

### Requirement: Постоянный ID проекта и переход между проверенными локальными проектами

Desk SHALL хранить раздельные постоянные идентификаторы `project_id` и `repository_id` в PostgreSQL (сохраняя их при обновлении схемы и цикле `BackupCreate`/`BackupRestore`), проверять явный локальный реестр запущенных проектов и верифицировать `project_id` целевого экземпляра при переходе между проектами.

#### Scenario: Сохранность project_id/repository_id и проверка назначения локального проекта

- **WHEN** схема проекта обновляется или восстанавливается из резервной копии, либо клиент запрашивает реестр локальных проектов и проверяет целевой адрес проекта
- **THEN** постоянные `project_id` и `repository_id` сохраняются, неверный checkout отклоняется, а переход проверяет совпадение `project_id` на целевом порту
- Test: `internal/desk/project_identity_test.go#TestProjectIdentityUpgrade`
- Test: `internal/desk/project_identity_test.go#TestProjectIdentityRestore`
- Test: `internal/desk/orchestration/branches/project_directory_test.go#TestLocalProjectDirectory`
- Test: `internal/desk/orchestration/branches/project_directory_test.go#TestProjectDestination`

### Requirement: Устойчивый расчёт разблокировки по вариантам ответа

Desk SHALL рассчитывать разблокируемые задачи и причины отдельно по каждому варианту ответа A1 с сохранением порядка, вычислять итоговое число разблокировок по лучшему варианту и исключать задачи, удерживаемые другими активными блокерами.

#### Scenario: Разблокировка по вариантам ответа и исключение задач с другими блокерами

- **WHEN** вопрос A1 имеет несколько вариантов с разными списками зависимых задач и часть задач имеет дополнительные блокеры
- **THEN** для каждого варианта сохраняются точные причины и порядок, сводный счётчик отражает максимальный вариант, а задачи с прочими блокерами не засчитываются как разблокированные
- Test: `internal/desk/orchestration/mail/unblocks_options_test.go#TestUnblocksOptionReasons`
- Test: `internal/desk/orchestration/mail/unblocks_options_test.go#TestUnblocksOptionUnion`
- Test: `internal/desk/orchestration/mail/unblocks_test.go#TestUnblocksScenarioAndBlockers`
- Test: `internal/desk/orchestration/mail/unblocks_test.go#TestUnblocksOptionDependentAndMultiPartResult`

### Requirement: Явное утверждение плана при принятии предложения и автоприём доверенных A1-предложений

Desk SHALL утверждать план в команде `take` только при явном `approve_plan=true`, а при `chief_enabled == false` и `control_level >= a1` SHALL автоматически принимать доверенные локальные низкорисковые A1-предложения (и автоутверждать приложенный зелёный черновик плана при `control_level >= a2`), сохраняя вопросы `ask` и недоверенные/периметровые предложения fail-closed.

#### Scenario: Раздельное принятие и утверждение плана, доверие к письму, явные строки, группы и предпросмотр Desk

- **WHEN** пользователь принимает предложение с доверенным публичным черновиком без approve_plan
- **THEN** план поступает на отдельное ревью, и интерфейс не обещает автоматического утверждения
- **AND** false пропускает встроенный черновик, прямые строки без явного согласия требуют ревью, а true позволяет совместное утверждение
- **AND** группа, приватное письмо или недоверенный источник не дают утверждать встроенный черновик даже при true
- Test: `internal/desk/orchestration/intake/proposal_plan_test.go#TestProposalPlanOneClickTake`
- Test: `internal/desk/orchestration/intake/proposal_plan_test.go#TestProposalPlanUntrustedTakeDoesNotAutoApprove`

#### Scenario: Автоприём доверенных локальных A1-предложений при chief_enabled=false и гейтах a1/a2

- **WHEN** `chief_enabled == false` и поступает доверенное локальное низкорисковое A1-предложение на `control_level == a1` либо `a2`, а также недоверенное/периметровое предложение или вопрос `ask`
- **THEN** на `a1` доверенное предложение принимается автоматически с черновиком плана в ревью, на `a2` приложенный зелёный черновик плана автоутверждается, а недоверенные/периметровые предложения и вопросы `ask` остаются в ожидании
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestProposalAutoAcceptA1AndA2Gates`

### Requirement: Structured Worker Recommendations on vrn agent ask

Components `agent`, `desk`, and `model` SHALL support optional `-recommend` and `-recommend-reason` flags on `vrn agent ask`, validating that `-recommend` matches one of the declared `-option` values before persisting the recommendation on the question item.

#### Scenario: Valid worker ask recommendation is stored and surfaced
- **WHEN** a worker runs `vrn agent ask` with `-option "Option A"`, `-option "Option B"`, `-recommend "Option A"`, and `-recommend-reason "Matches existing schema"`
- **THEN** the CLI and Desk accept the command, persist `recommended_option` and `recommended_reason`, and expose both fields to Chief Coordinator and the Sliding Desk UI
- Test: `internal/agentcli/cmd_ask_test.go#TestAskRecommendFlagsValidationAndPayload`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestAskRecommendPersistenceAndValidation`

#### Scenario: Mismatched -recommend option is rejected before mutation
- **WHEN** a worker runs `vrn agent ask` with `-recommend "Option C"` that is not present in the declared `-option` list
- **THEN** the command fails with a validation error and creates no question letter in Desk
- Test: `internal/agentcli/cmd_ask_test.go#TestAskRecommendFlagsValidationAndPayload`
- Test: `internal/desk/orchestration/coordination/autonomy_control_test.go#TestAskRecommendPersistenceAndValidation`

### Requirement: Full Visibility and 1-Click Reversibility Across Control Bar, Chat, Stream, and EntitySheet

Components `ui-desk`, `ui-hq`, `ui-api`, `ui-kit`, and `macos-shell` SHALL render the Operator-only top-bar Control Level switcher exposing all 5 levels (`A0 | A1 | A2 | A3 | A4`) with the mandatory `A0` machine-checks invariant, inline `gate_decision` cards in Chief Coordinator chat, and Coordinator attribution badges with 1-click Override, Veto, and Undo controls on Task Stream and EntitySheet items.

#### Scenario: Delegated decision renders attribution badge and 1-click Override control
- **WHEN** Chief Coordinator executes an `A1` or `A2` `gate_decision` card (`status == "auto_executed"`)
- **THEN** Chief chat displays the inline `gate_decision` card with rationale and `followed_recommendation` status, and the corresponding Task Stream and EntitySheet entries display the `coordinator:chief` attribution badge with a 1-click Override action
- Test: `web/test/control-level-and-gate-decisions.test.tsx#renders auto_executed gate_decision cards in Chat and HQ Cards with gate badge, rationale, and 1-click Override`
- Test: `web/test/control-level-and-gate-decisions.test.tsx#wires Veto for veto_pending A4 cards, Undo for merged A4 cards, and hides buttons once overridden`

#### Scenario: Top-bar Control Level switcher exposes all 5 levels A0-A4 and mandatory A0 invariant
- **WHEN** the Operator views the Sliding Desk top bar and selects any level in the `A0 | A1 | A2 | A3 | A4` switcher
- **THEN** the switcher exposes all 5 levels `A0`, `A1`, `A2`, `A3`, and `A4` alongside the mandatory `A0` machine-checks note and sends `PUT /api/coordinator/autonomy` with the chosen canonical `control_level`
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

### Requirement: Четыре режима GraphOverlay и инструменты обзора архитектуры Archify

Компоненты `ui-api` и `ui-desk` SHALL предоставлять 4 режима `GraphOverlay` (`horizon | waves | layers | http`), инструменты обзора архитектуры Archify (Upstream/Downstream BFS `computeReachability`, Route Probe `A -> B` через `findShortestRoute`, пресеты `Kind Lens`, отображение всех 24 компонентов C4 без обрезки на 12) и просмотр закреплённых фрагментов кода через `GET /api/git/file`.

#### Scenario: Reachability BFS, Route Probe, Kind Lens и полная раскладка 24 компонентов C4

- **WHEN** пользователь запускает Upstream/Downstream BFS, поиск кратчайшего маршрута `A -> B`, фильтр `Kind Lens` или стратифицированную раскладку для 24 C4-компонентов
- **THEN** алгоритмы графа возвращают точные расстояния и рёбра без зацикливания, `Kind Lens` сохраняет только рёбра между видимыми узлами, а раскладка рендерит все 24 компонента C4 без усечения
- Test: `web/src/lib/reality-graph/query.test.ts#traverses upstream, downstream, and both directions with exact hop distances and counts`
- Test: `web/src/lib/reality-graph/query.test.ts#finds shortest directed route, falls back to undirected when needed, and reports missing routes`
- Test: `web/src/lib/reality-graph/query.test.ts#filters nodes and keeps only edges with both endpoints visible across presets`
- Test: `web/src/lib/reality-graph/query.test.ts#renders all 24 C4 components in selectStratifiedGraph without truncating at 12`

### Requirement: Компактная проекция state_summary.sql и rev-кэш singleflight для GET /api/state?mode=summary

Компоненты `model`, `desk` и `desk-orchestration` SHALL обслуживать `GET /api/state?mode=summary` через компактный SQL-запрос `state_summary.sql` с rev-keyed `singleflight` кэшем, ограниченным вытеснением и изоляцией отмены запросов, сохраняя смысловую эквивалентность полной проекции и паритет безопасности для актора `agent`.

#### Scenario: Эквивалентность state_summary.sql, singleflight-кэш по rev и изоляция отмены

- **WHEN** несколько клиентов одновременно запрашивают `GET /api/state?mode=summary` на одной ревизии, один из клиентов отменяет запрос либо ревизия проекта увеличивается
- **THEN** `state_summary.sql` совпадает по сводным полям с полной проекцией, `singleflight` объединяет запросы одной ревизии без срыва соседей при отмене, а изменение `rev` инвалидирует кэш
- Test: `internal/desk/orchestration/mail/state_test.go#TestStateCacheSingleflightAndRevInvalidation`
- Test: `internal/desk/orchestration/mail/state_test.go#TestStateCacheBoundedEvictionAndCancelIsolation`
- Test: `internal/desk/api_state_slim_test.go#TestStateSlimSummaryAndBackwardCompat`
- Test: `internal/desk/api_state_slim_test.go#TestStateSummarySQLEquivalence`

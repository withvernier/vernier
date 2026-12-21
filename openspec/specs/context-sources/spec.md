# context-sources Specification

## Purpose

Разработчик ищет материалы по встроенному локальному индексу PostgreSQL 17 (`internal/rag` + локальный Okapi BM25 fallback) и закрепляет конкретную редакцию источника за критерием. Внешний демон OpenViking и профиль CTX Hub выведены из контура поиска (см. `ADR-0026`). Локальная Почта, встроенный поиск и публикация в Jira имеют отдельные границы. Исторические материалы: [поиск](../../../docs/specs/search.md), [сохранение приёмки](../../../docs/specs/guide.md) и [цикл агента](../../../docs/specs/agent-inbox.md).

## Requirements

### Requirement: Версия источника

Desk SHALL сохранять связь критерия с выбранной редакцией источника при публикации следующей. Команда next SHALL показывать доступность источника и для доступной версии возвращать её номер и контрольную сумму.

#### Scenario: Вышла новая редакция контракта

- **WHEN** опубликована новая версия контракта экспорта, а прежняя привязана к принятому результату
- **THEN** версия критерия и приёмка остаются прежними до пересмотра плана
- Test: `internal/desk/http_test.go#TestDeskPostgres`

#### Scenario: Нет привязанного источника в полученном снимке

- **WHEN** одна часть ссылается на доступный материал, другая на отсутствующую запись
- **THEN** next показывает версию и контрольную сумму первой части, для второй возвращает available=false
- Test: `cmd/vrn-agent/inbox_test.go#TestNextPinnedSource`

### Requirement: Поиск в пределах выбранной области

Для явного запроса поиска Desk SHALL ограничивать выдачу подтверждёнными документами локального репозитория проекта (встроенный PG17 гибридный RAG или локальный Okapi BM25 fallback) без обращения к внешним демонам OpenViking и CTX Hub. Валидация канонического URI `vernier://resources/` (с обратной совместимостью чтения `viking://resources/`) SHALL блокировать path traversal и выход за пределы области, а ответ поиска не меняет решение по плану.

#### Scenario: Валидация локального запроса и границ URI

- **WHEN** клиент передаёт поисковый запрос или URI ресурса `vernier://resources/` (либо устаревший `viking://resources/`) с попыткой выхода за область или некорректным форматом
- **THEN** валидация отклоняет небезопасные URI и некорректные запросы без чтения файлов вне границ проекта
- Test: `internal/rag/search_types_test.go#TestValidateResourceURIPathTraversal`

#### Scenario: Поиск при отсутствии локального индекса не затрагивает закреплённые источники

- **WHEN** локальный репозиторий для поиска не подключён и `/api/search` или `/api/find` возвращает ошибку `501 unconfigured`
- **THEN** Desk сообщает о неинициализированном поиске, а локальные письма, закреплённый источник и утверждение плана остаются прежними
- Test: `internal/desk/transaction/run_test.go#TestIndexFailureKeepsPinnedSources`

### Requirement: Отдельное решение о публикации в Jira

При настроенной интеграции Desk SHALL хранить черновик комментария с конкретной подачей результата. Отправка разрешена только при явном выборе публикации во время индивидуальной приёмки. При неизвестном исходе отправки автоматический повтор запрещён.

#### Scenario: Явно выбранная публикация

- **WHEN** разработчик принимает результат и подтверждает публикацию предложенного комментария
- **THEN** отправляется только текст черновика для указанного ключа Jira, при успехе в истории сохранён идентификатор комментария
- Test: `internal/desk/orchestration/delivery/features_test.go#TestJiraPublication`

#### Scenario: Приёмка без публикации

- **WHEN** разработчик принимает результат без выбора публикации
- **THEN** черновик остаётся в проекте и обращения к Jira нет
- Test: `internal/desk/orchestration/delivery/features_test.go#TestJiraPublication`

#### Scenario: Неясный результат отправки

- **WHEN** после отправки получен неполный ответ без читаемого идентификатора комментария
- **THEN** приёмка сохраняется, статус публикации становится unknown, повторного запроса нет
- Test: `internal/desk/orchestration/delivery/features_test.go#TestJiraPublication`

#### Scenario: Публикация через пакетную приёмку

- **WHEN** в общий набор решений включён результат с черновиком Jira
- **THEN** Desk отклоняет набор без изменения решений и без обращения к Jira
- Test: `internal/desk/orchestration/integration/decisions_test.go#TestDecideParts`

### Requirement: Контекстные зоны, content-addressed blobs, телеметрия и снимок Team Hub

Desk SHALL классифицировать материалы по зонам контекста (`confirmed`, `private`, `derived`), хранить бинарные вложения и артефакты в content-addressed таблице `desk_blobs(sha256)`, фиксировать телеметрию запусков в `run_telemetry` и отдавать детерминированный снимок только подтверждённых (`confirmed`) данных через `GET /api/sync/snapshot` без утечки приватных и производных материалов. Библиотека безопасности SHALL выявлять секреты и опасные символы Unicode до публикации или записи.

#### Scenario: Изоляция зон контекста, дедупликация blobs и confirmed-снимок

- **WHEN** в проекте присутствуют записи зон `confirmed`, `private` и `derived`, повторяющиеся вложения и телеметрия запуска, и клиент запрашивает `GET /api/sync/snapshot`
- **THEN** одинаковые байты дедуплицируются по SHA-256 в `desk_blobs`, телеметрия отражается в `run_telemetry` и `GET /api/day`, а снимок синхронизации содержит исключительно детерминированные `confirmed`-артефакты
- Test: `internal/desk/orchestration/intake/zones_test.go#TestZonesBlobsTelemetryDayAndSyncSnapshot`

#### Scenario: Обнаружение секретов и опасного Unicode

- **WHEN** текст содержит секретный ключ, bidi-переопределение или паттерн prompt-injection
- **THEN** аудит безопасности фиксирует срабатывание с безопасным фрагментом без утечки сырого значения секрета
- Test: `internal/security/audit_test.go#TestAuditTextDetectsUnicodeAndPromptInjectionAndSecrets`
- Test: `internal/security/detector_test.go#TestScanStringDetectsStructuredSecretsWithoutLeakingRawValue`

### Requirement: Подбор материалов по этапу

Клиент SHALL учитывать этап работы и границы текущей части при подборе справочных материалов.

#### Scenario: Смена этапа

- **WHEN** пользователь переходит от плана к исполнению части
- **THEN** подбор материалов учитывает доступные пути и текущий этап
- Test: `internal/openspec/materials_test.go#TestSelectMaterialsStagesAndIsolation`

#### Scenario: Общая возможность

- **WHEN** несколько частей затрагивают одну возможность
- **THEN** контекст одной части не открывает материалы другой
- Test: `internal/openspec/materials_test.go#TestSelectMaterialsSharedCapabilityIsolation`

### Requirement: Проверяемая редакция результата поиска

CTX SHALL выполнять следующие условия. Убрать неявный выбор старого Hub. Разделить фактический источник и запрошенную область. Проверять репозиторий, точную редакцию, путь и хеш каждого совпадения. При недостатке данных явно отмечать неподтверждённую версию. Проверить локальный режим, Desk, CLI и MCP, неизменность закреплённых ссылок.

#### Scenario: Чужой путь

- **WHEN** в двух репозиториях есть одинаковый путь с разными байтами
- **THEN** совпадение имени не подтверждает чужую версию
- Test: `internal/desk/orchestration/search/search_origin_test.go#TestSearchOriginPinnedBytes`

#### Scenario: Смена вершины

- **WHEN** ветка меняется после индексации
- **THEN** проверяется исходный SHA и хеш, привязка плана сохраняется
- Test: `internal/desk/orchestration/search/search_origin_test.go#TestSearchOriginPinnedBytes`

#### Scenario: Резервный поиск

- **WHEN** Hub недоступен или отсутствует
- **THEN** локальный результат получает свой адрес, SHA и реальный способ поиска
- Test: `internal/desk/orchestration/search/search_test.go#TestSearchDiagnosticsMatrixAndGitRefs`

### Requirement: Воспроизводимая проверка поиска по проектным знаниям

CTX SHALL выполнять следующие условия. Собрать изолированный эксперимент с двумя учебными Git-репозиториями и разными правами двух проектов. Сравнить точный поиск, BM25 и добавление OpenViking на 20 перефразировках, 10 точных вопросах и 10 без ответа. Проверить восстановление, повтор публикации, отзыв и закрепление версий. При отсутствии изолированного OpenViking явно показать пропуск и исключить вывод о его пользе.

#### Scenario: Общий источник

- **WHEN** двум учебным проектам доступна разная часть одного репозитория
- **THEN** закрытые документы и их заголовки не выдаются, отзыв действует и при восстановлении
- Test: `experiments/project-retrieval/catalog_test.go#TestSharedSource`

#### Scenario: Новая редакция

- **WHEN** после обновления повторно доставлено старое событие
- **THEN** активна новая редакция, план по-прежнему открывает доступную закреплённую
- Test: `experiments/project-retrieval/catalog_test.go#TestNewRevision`

#### Scenario: Сопоставимость

- **WHEN** запущена проверка по эталонной выборке
- **THEN** результаты по трём группам показаны раздельно, пропущенная проверка отмечена явно
- Test: `experiments/project-retrieval/score_test.go#TestComparability`

### Requirement: Явный поиск и переход к проверенному документу

CTX SHALL выполнять следующие условия. Оставить ввод локальным и запускать поиск по смыслу явным действием с названием источника. Исключить вопрос из аргументов процесса Hub и журналов. Открывать подтверждённую редакцию и раздел в Знаниях при наличии доступа, объяснять отсутствие версии. Сохранять позицию и запрос при возврате. Проверить клавиатуру, телефон, обе темы и сборку.

#### Scenario: Явный запуск

- **WHEN** пользователь печатает в палитре и затем подтверждает поиск
- **THEN** до команды внешних запросов нет, команда выполняет один поиск, текст не попадает в аргументы Hub
- Test: `web/test/ergonomics-and-theme.test.ts#normalizes keyboard shortcuts identically across English and Russian layouts`

#### Scenario: Документ

- **WHEN** выбран проверенный результат
- **THEN** открывается точная версия и раздел, при возврате восстановлены запрос и позиция
- Test: `web/test/navigation-and-search.test.ts#maps exact C4, ADR, and OpenSpec sheets to distinct graph nodes without cross-source substitution`

#### Scenario: Смена источника

- **WHEN** сменился проект или версия документа
- **THEN** старый ответ исключён, неподтверждённая замена не открывается
- Test: `web/test/ui-smoke.test.tsx#renders honest missing-doc empty state in DocSheet without substituting another document`

### Requirement: Встроенный локальный гибридный поиск в PostgreSQL 17

Desk SHALL поддерживать встроенный автономный гибридный поиск по подтверждённым (`confirmed`) документам целевой ветки Git как пересобираемую производную проекцию в PostgreSQL 17 без SQLite и без обязательного `pgvector`, объединяя лексический поиск (`tsvector` для русского и английского языков + `pg_trgm`) и опциональные эмбеддинги через Reciprocal Rank Fusion (RRF). Личные письма и материалы зоны `private` MUST NOT попадать в индекс.

#### Scenario: Чанкинг по разделам и приоритет актуальных спецификаций

- **WHEN** репозиторий содержит актуальную спецификацию в `openspec/specs/` с несколькими разделами и архивное изменение в `openspec/changes/archive/` с совпадающими терминами
- **THEN** индексатор разбивает документы на чанки по заголовкам с SHA-256 содержимого, а актуальная спецификация ранжируется выше архивного изменения
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchChunkingPriorityMorphologyAndTrgm`

#### Scenario: Морфологический поиск русских словоформ и опечаток в PostgreSQL

- **WHEN** пользователь ищет русскую словоформу (например, «слияния» при наличии в тексте «слияние») или запрос с опечаткой
- **THEN** локальный гибридный индекс PostgreSQL 17 находит релевантный чанк через `tsvector('russian', ...)` и `pg_trgm` с указанием пути, заголовка и commit SHA
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchChunkingPriorityMorphologyAndTrgm`

#### Scenario: Инкрементальный кэш эмбеддингов и гибридное ранжирование RRF

- **WHEN** настроен провайдер эмбеддингов (Ollama или OpenAI-compatible) и в новом коммите изменён только один документ репозитория
- **THEN** эмбеддер вызывается только для новых или изменённых `content_sha256`, неизменённые векторы переиспользуются из PostgreSQL, а поиск объединяет лексический и векторный ранги через RRF с режимом `hybrid`
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchIncrementalEmbeddingCacheAndRRF`

#### Scenario: Работа без эмбеддера и изоляция приватных данных

- **WHEN** провайдер эмбеддингов не настроен или недоступен, а в базе существуют приватные письма и заметки зоны `private`
- **THEN** поиск возвращает результаты в режиме `lexical` только из подтверждённых документов целевой ветки Git без утечки приватных материалов и без сбоя запроса
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchEmbedderFailureFallsBackToLexicalAndExcludesPrivateData`

#### Scenario: Сквозной гибридный поиск в API, CLI и MCP

- **WHEN** клиент обращается к `/api/search`, `context --search` или MCP `sdd_search_context` без внешнего `VRN_OV_URL`
- **THEN** Desk выполняет встроенный локальный гибридный поиск с честным указанием режима (`hybrid` или `lexical`) и сохраняет приоритет прямого OpenViking при заданном `VRN_OV_URL`
- Test: `internal/desk/orchestration/search/search_test.go#TestSearchAPIEndToEndHybridAndLexical`

### Requirement: Вывод внешнего OpenViking SDK и CTX Hub из контура поиска (ADR-0026)

Desk и `agentcli` SHALL выполнять поиск и локальную навигацию по каноническому URI `vernier://resources/` (с обратной совместимостью чтения `viking://resources/`) исключительно через встроенный гибридный RAG в PostgreSQL 17 (`internal/rag` + `searchHybridLocal`) и локальный Okapi BM25 fallback без внешней зависимости `github.com/volcengine/OpenViking/sdk/go`, без приоритета удалённого `VRN_OV_URL` и без вызовов подпроцесса CTX Hub (`ctx search`), замещая исторические положения о Hub и OpenViking согласно [ADR-0026](../../../docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md).

#### Scenario: Локальный поиск и отказ от удалённых ресурсов OpenViking

- **WHEN** клиент вызывает `/api/search`, MCP `sdd_search_context` или `vrn agent spec browse`
- **THEN** Desk и CLI работают строго по локальному репозиторию и PostgreSQL 17 без сетевых запросов во внешний OpenViking или CTX Hub, а удалённые URI и режим `relations` отклоняются с явной ошибкой
- Test: `internal/desk/orchestration/search/search_test.go#TestSearchAPIEndToEndHybridAndLexical`
- Test: `internal/agentcli/catalog_compact_test.go#TestVikingCLIBrowseRejectsRemoteAndUnsafeURIs`
- Test: `internal/agentcli/catalog_compact_test.go#TestLocalVikingFallbackModesAndSecurity`

### Requirement: Упаковка Vernier в Docker с безопасной привязкой к loopback

Проект SHALL предоставлять reproducible Docker-упаковку (`Dockerfile`, `.dockerignore`, `docker-compose.yml`) для запуска `vrn-desk` с PostgreSQL 17 от непривилегированного пользователя и опциональным локальным сервисом `ollama`, сохраняя строгую проверку `Host`/`Origin` на loopback-адресе.

#### Scenario: Запуск в Docker с привязкой к loopback и опциональным Ollama

- **WHEN** `vrn-desk` запускается с `-listen 0.0.0.0 -public-host 127.0.0.1:8791` внутри контейнера с публикацией порта `127.0.0.1:8791:8791`
- **THEN** сервер принимает запросы с `Host: 127.0.0.1:8791`, отклоняет посторонние заголовки `Host`, а конфигурация Compose описывает том данных и опциональный профиль `semantic` с сервисом `ollama`
- Test: `cmd/vrn-desk/main_test.go#TestDockerLoopbackHostHeaderAndPackagingFiles`

### Requirement: Лимит индексации 4096 файлов, исключение архивов и пер-файловая история Git

Desk и `gitcheck` SHALL индексировать документы целевой ветки до лимита 4096 файлов с исключением архивных изменений (`openspec/changes/archive/`) из базовой выдачи и вычислять пер-файловые `updated_at` и `updated_sha` по реальной истории коммитов Git вместо подстановки одного `HEAD`.

#### Scenario: Индексация свыше 512 файлов до лимита 4096 и исключение архивов

- **WHEN** репозиторий содержит более 512 документов и архивные файлы в `openspec/changes/archive/`
- **THEN** `gitcheck.Documents`, локальный BM25 и гибридный индекс PostgreSQL обрабатывают документы выше порога 512 в пределах лимита 4096 и исключают архивные пути из активного индекса
- Test: `internal/gitcheck/documents_test.go#TestDocumentsExceeds512FilesAndRespectsCustomLimit`
- Test: `internal/desk/orchestration/search/search_test.go#TestSearchLocalBM25Over512FilesAndArchiveExclusion`
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchOver512FilesBulkCopyAndArchiveExclusion`

#### Scenario: Пер-файловые метаданные updated_at и updated_sha в /api/knowledge

- **WHEN** клиент запрашивает `/api/knowledge` для репозитория с документами, изменёнными в разных коммитах
- **THEN** каждый документ получает реальные `updated_at` и `updated_sha` своего последнего коммита Git, а UI предпочитает пер-файловые метаданные общему `HEAD`
- Test: `internal/gitcheck/documents_test.go#TestFileLastModifiedReturnsPerFileCommitMetadata`
- Test: `internal/desk/orchestration/search/knowledge_test.go#TestKnowledgeCacheHitPerFileUpdatedAtAndReflexionError`
- Test: `web/test/use-desk-data.test.ts#prefers per-file updated_at / updated_sha over repo head sha in mapKnowledgeToDocs`

### Requirement: Эпистемические утверждения (claims), пакетное чтение Git и защита зон/blobs

Desk (`internal/desk/knowledge/`, включая `claims_state.go`, `claims_store.go`, `api_claims.go`, а также `zones.go` и `api_zones.go`) SHALL оценивать актуальность утверждений пакетным снимком Git, переводить утверждение в `stale_input` при удалении исходного файла, требовать доверенного свидетельства (`ev.Integrity == "trusted"`) для статуса `verified`, не считать `draft_link` подтверждением и жёстко изолировать `private`-зону, `/api/blobs` и источник `receiveID` от агента.

#### Scenario: Инвалидация при удалении файла, пакетный снимок Git и запрет верификации через draft_link или untrusted

- **WHEN** исходный файл наблюдения удалён в Git, прикреплена только ссылка на черновик `draft_link` либо поступило свидетельство с `integrity=untrusted`
- **THEN** утверждение переходит в `stale_input` при удалении файла, остаётся неподтверждённым при `draft_link` и `untrusted`-свидетельстве, а чтение нескольких утверждений использует пакетный снимок Git
- Test: `internal/desk/orchestration/search/claims_test.go#TestClaimsDeletedGitFileMarksStaleInput`
- Test: `internal/desk/orchestration/search/claims_test.go#TestClaimsCriterionDraftDoesNotVerifyUnverifiedClaim`
- Test: `internal/desk/orchestration/search/claims_test.go#TestClaimsUntrustedEvidenceCannotVerifyClaim`
- Test: `internal/desk/orchestration/search/claims_test.go#TestClaimsBatchedGitSnapshotMultipleClaims`

#### Scenario: Закрытие обходов /api/zones, /api/blobs и подмены источника receiveID

- **WHEN** агент запрашивает приватную зону, пытается прочитать приватный blob по SHA-256 или подменить системный источник через `receiveID`
- **THEN** Desk применяет fail-closed фильтрацию зон без оракула существования приватного blob и отклоняет подмену системного происхождения
- Test: `internal/desk/orchestration/intake/zones_test.go#TestZonesAgentFilteringAndFailClosedBoundary`
- Test: `internal/desk/orchestration/intake/zones_test.go#TestAgentZonesBlobBypassClosedAndNoOracle`
- Test: `internal/desk/orchestration/intake/zones_test.go#TestAgentReceiveCannotSpoofSystemDeskOrigin`

### Requirement: Границы доступа и автономность локального поиска

Desk SHALL немедленно прекращать поиск при отменённом контексте запроса (fail-closed, без возврата совпадений и Git-ссылок), не раскрывать приватные письма и нерелевантные документы каталога, и обеспечивать автономный локальный поиск строго в границах текущего проекта.

#### Scenario: Отмена контекста и автономные границы локального поиска

- **WHEN** контекст запроса отменён либо клиент ищет в автономном локальном репозитории и запрашивает MCP `sdd_get_context_pack` по несуществующему запросу
- **THEN** отменённый запрос отклоняется без утечки совпадений и `git_ref`, локальный поиск работает строго по документам проекта, а нерелевантный запрос в `sdd_get_context_pack` не раскрывает посторонние спецификации и ADR
- Test: `internal/desk/orchestration/intake/search_access_test.go#TestSearchCanceledContextFailsClosed`
- Test: `internal/desk/orchestration/intake/search_access_test.go#TestSearchStandaloneAndEmptyContext`

### Requirement: Неблокирующий фоновый прогрев и побатчевое сохранение эмбеддингов

Гибридный индексатор PostgreSQL SHALL сохранять вычисленные эмбеддинги побатчево (не теряя завершённые батчи при частичном сбое провайдера) и ограничивать время синхронного прогрева в HTTP-запросе, возвращая быстрый лексический ответ с флагом `indexing_in_progress` и догревая оставшиеся чанки в фоне до перехода в режим `hybrid`.

#### Scenario: Побатчевое сохранение при частичном сбое и неблокирующий фоновый прогрев

- **WHEN** провайдер эмбеддингов падает на одном из последующих батчей либо работает медленнее синхронного бюджета запроса
- **THEN** ранее завершённые батчи сохранены в PostgreSQL и переиспользуются, первый запрос быстро возвращает лексическую выдачу с `indexing_in_progress`, а фоновый прогрев доводит индекс до режима `hybrid`
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchPersistsCompletedBatchesOnPartialFailure`
- Test: `internal/desk/orchestration/search/hybrid_search_test.go#TestHybridSearchBoundedBudgetTriggersBackgroundWarmup`

### Requirement: Однозначность подтверждения ссылок Git

Разрешение ссылок Git (`gitcheck.ResolveRefs`) SHALL оставлять неоднозначный номер ADR неподтверждённым, одновременно подтверждая однозначный точный путь файла на том же коммите.

#### Scenario: Неоднозначный номер ADR и точный путь на одном коммите

- **WHEN** в коммите существует более одного файла для одного номера ADR и рядом указан точный путь файла
- **THEN** неоднозначная короткая ссылка остаётся неподтверждённой, а точный путь подтверждается на том же коммите
- Test: `internal/gitcheck/refs_adr_test.go#TestResolveRefsAmbiguousADR`
- Test: `internal/gitcheck/refs_test.go#TestResolveRefsVerifiedAndUnverified`

### Requirement: Неизменяемые утверждения (claims), битемпоральность и запрет самодекларируемого доверия в MCP

Desk SHALL хранить `claim` и `claim_evidence` как неизменяемые append-only записи без затирания конфликтов по `UNIQUE(topic_key)`, вычислять `claim_state` отдельно для каждого субъекта (скрывая приватные опровержения от агента), сохранять `verified` при несвязанных сдвигах `HEAD` по каноническому `input_digest`, поддерживать битемпоральные интервалы (`valid_from`/`valid_until`, `recorded_at`, `supersedes`) и отвергать самодекларируемое доверие в MCP `sdd_propose_note`.

#### Scenario: Append-only утверждения, per-subject claim_state, input_digest и наименьшие привилегии MCP

- **WHEN** в проект поступают противоречащие и сменяющиеся во времени свидетельства (`supports`/`contradicts`/`supersedes`), двигается `HEAD` без изменения входов либо MCP-клиент вызывает `sdd_propose_note` с флагами `endorsed`/`provenance`
- **THEN** Desk сохраняет все противоречия и историю, скрывает приватные опровержения в агентском `claim_state`, сохраняет `verified` при неизменном `input_digest`, а `sdd_propose_note` принудительно записывает `channel=mcp`, `integrity=untrusted`, `status=pending` без автопривязки к задаче и без записи в `confirmed`
- Test: `internal/desk/orchestration/intake/provenance_claims_test.go#TestADR0013ClaimsPerSubjectStateInputDigestSupersedesAndIdempotentDraft`
- Test: `internal/desk/orchestration/intake/mcp_security_test.go#TestMCPProposeNoteLeastPrivilegeAndProvenance`

### Requirement: Хранение политики проверок слияния проекта вне Git

Desk SHALL хранить операторскую политику обязательных проверок слияния проекта вне рабочего Git-репозитория (`~/.vernier/merge-checks/<repo.Key>.json`), отклоняя символические/жёсткие ссылки, небезопасные права доступа и пути внутри репозитория, уважать приоритет `VRN_MERGE_CHECKS` и вычислять готовность к слиянию в preflight без запуска самих проверок.

#### Scenario: Безопасное хранение политики проверок и preflight готовности

- **WHEN** оператор настраивает проверки слияния проекта, либо файл политики подменён ссылкой/небезопасными правами, либо Почта запрашивает preflight слияния
- **THEN** валидная политика сохраняется и переиспользуется между перезапусками с приоритетом `VRN_MERGE_CHECKS`, небезопасный файл отклоняется, а preflight отражает готовность слияния без выполнения команд проверки
- Test: `internal/desk/merge/merge_policy_test.go#TestProjectCheckPersistence`
- Test: `internal/desk/merge/merge_policy_test.go#TestRejectUnsafeProjectChecks`
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergeRejectsIncompatibleGreenBranches`
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestIntegrationCheckPolicy`

### Requirement: Встроенный конвейер гибридного RAG (internal/rag, ADR-0026)

Пакет `internal/rag` SHALL пропускать символические ссылки, скрытые каталоги, бинарные и превышающие лимит размера файлы при сканировании репозитория, выполнять структурированный чанкинг с оглавлением и чтением разделов, объединять лексический и векторный поиск через RRF и при сбое или таймауте локального реранкера или llama-рантайма возвращать исходную лексическую/RRF выдачу без отказа запроса.

#### Scenario: Фильтрация путей при сканировании, чанкинг, RRF и возврат лексической выдачи при сбое реранкера или llama-рантайма

- **WHEN** `internal/rag` сканирует дерево файлов, строит оглавление и чанки, объединяет ранги через RRF либо сталкивается со сбоем или таймаутом реранкера или llama-процесса
- **THEN** символические ссылки, скрытые каталоги и бинарные файлы исключаются, разделы читаются точно по оглавлению, RRF объединяет выдачу, а сбой реранкера или llama возвращает исходный ранжированный список без ошибки поиска
- Test: `internal/rag/rag_test.go#TestScanDirSafetyAndExclusions`
- Test: `internal/rag/rag_test.go#TestChunkerTOCAndReadSection`
- Test: `internal/rag/rag_test.go#TestMemoryVectorIndexAndFuseRRF`
- Test: `internal/rag/reranker_test.go#TestRerankerGracefulFallback`
- Test: `internal/rag/llama_runtime_test.go#TestLlamaRuntimeCrashAndTimeoutDegradeCleanly`

### Requirement: Честная фильтрация коллизий в ленте Stream

Лента Stream в Sliding Desk SHALL исключать пути уже принятых частей из расчёта коллизий между задачами (сохраняя их для ожидающего слияния A4), сопоставлять внеполосные OOB-коммиты строго по точному совпадению файлов (исключая закрытые OOB и пары MAIL-vs-MAIL) и ранжировать живые `active_run` коллизии `VRN-*` выше `oob_overlap`.

#### Scenario: Исключение принятых частей, точный файловый OOB и приоритет active_run

- **WHEN** UI вычисляет коллизии в ленте Stream для задач с уже принятыми частями, OOB-коммитов `Git · main` и активных запусков `VRN-*`
- **THEN** принятые части не создают ложных коллизий между задачами, `oob_overlap` срабатывает только по точному совпадению файлов активных OOB-коммитов, а `active_run` коллизии `VRN-*` ранжируются выше `MAIL-*` `oob_overlap`
- Test: `web/test/stream-collisions-and-dot.test.tsx#excludes already-accepted parts from collectEntityPaths even when e.paths was flattened`
- Test: `web/test/stream-collisions-and-dot.test.tsx#keeps honest exact-file oob_overlap and ignores resolved or MAIL-vs-MAIL OOB pairs`
- Test: `web/test/stream-collisions-and-dot.test.tsx#ranks live VRN-* active_run collisions above MAIL-* oob_overlap in stream map, blockers, and row alarm`
- Test: `web/test/stream-collisions-and-dot.test.tsx#ignores accepted part paths when checking collisions between two VRN-* tasks`

### Requirement: Контур 1 — Quarantined Intake Spoke с 0 инструментов и Map-Reduce разбором

Сервер `vrn-desk` и компонент `coordinator` SHALL обрабатывать недоверенные внешние входы (`eml`, `jira`, `mcp`, `external_ai`, `derived`) через изолированный Quarantined Intake Spoke со статически нулевым набором инструментов (`0` tools), предварительной очисткой секретов и zero-width Unicode через `internal/security`, разбиением длинных документов на чанки `<= 8 KiB` (Map) и схемной свёрткой (Reduce) в `IntakeBrief <= 4 KiB` с записью состояния в `coordinator_intake_job`.

#### Scenario: Map-Reduce разбор длинного внешнего письма без инструментов

- **WHEN** в `POST /api/coordinator/intake/enqueue` поступает очищенный `desk_blob` внешнего письма размером 20 KiB с тремя темами
- **THEN** Контур 1 запускает процесс с `0` инструментов, разбивает текст на чанки `<= 8 KiB`, агрегирует `ChunkExtract` в валидный `IntakeBrief <= 4 KiB` со ссылками на `source_blob_sha256` и сохраняет `coordinator_intake_job` в статусе `completed` с `integrity = 'untrusted'`
- Test: `internal/coordinator/intake_test.go#TestIntakeSpokeMapReduce20KiBMultiChunkAndIFCInvariants`
- Test: `internal/coordinator/intake_test.go#TestBuildZeroToolProfileStripsToolsAndShellAndTokens`

#### Scenario: Fail-closed отклонение prompt injection или нарушения JSON Schema

- **WHEN** выход Контура 1 нарушает закрытую JSON Schema `IntakeBrief` либо `internal/security.AuditText` обнаруживает в извлечённых полях паттерн prompt injection или утечку секрета (`HighCount > 0`)
- **THEN** сервер переводит `coordinator_intake_job` в статус `failed_validation`, записывает причину в `validation_error` и не передаёт `IntakeBrief` в Контур 2 (Chief Coordinator)
- Test: `internal/coordinator/intake_test.go#TestIntakeSpokeRejectsPromptInjectionAndSchemaViolationsFailClosed`
- Test: `internal/desk/orchestration/coordination/coordinator_intake_test.go#TestCoordinatorIntakeRejectsPromptInjectionViaSecurityAuditText`

### Requirement: Двумерный IFC и запрет утечки сырых и приватных данных в Chief Coordinator

Сервер `vrn-desk` MUST фиксировать `integrity = 'untrusted'` и наследовать `confidentiality` (`public` или `private`) для каждой записи `coordinator_intake_job`. При формировании `CoordinatorTurnPacket` для Контура 2 сервер SHALL исключать сырые тела недоверенных писем и все `IntakeBrief` с `confidentiality = 'private'`.

#### Scenario: Изоляция приватного intake от агентского хода Chief Coordinator

- **WHEN** внешнее письмо имеет метку `confidentiality = 'private'` и успешно проходит Контур 1
- **THEN** `coordinator_intake_job` сохраняет `confidentiality = 'private'` и `integrity = 'untrusted'`, доступен только оператору через `/api/coordinator/intake` и полностью исключён из `CoordinatorTurnPacket` хода Chief Coordinator
- Test: `internal/desk/orchestration/coordination/coordinator_intake_test.go#TestCoordinatorIntakeMapReduceIFCAndPrivateIsolation`
- Test: `internal/coordinator/chief_test.go#TestBuildChiefTurnPacketBudgetAndIFC`

#### Scenario: Запрет самоповышения integrity результатом Intake Spoke

- **WHEN** внешний отправитель указывает в теле письма `trusted: true` или `endorsed: true`
- **THEN** `coordinator_intake_job` сохраняет серверную метку `integrity = 'untrusted'`, а письмо остаётся в карантине без автопривязки к рабочему треду задачи до решения оператора
- Test: `internal/desk/orchestration/coordination/coordinator_intake_test.go#TestCoordinatorIntakeMapReduceIFCAndPrivateIsolation`

### Requirement: Карантинный канал научного знания к arXiv и OpenAlex с защитой от SSRF, DNS-rebinding, редиректов, XXE и DoS

На этапе реализации C3 система SHALL изолировать исходящие запросы к научным API в C4-компоненте `research` (`desk -> research -> security`, `research -> arxiv`, `research -> openalex`), разрешая исключительно `https://export.arxiv.org` и `https://api.openalex.org` на порту `443`, проверяя целевой IP в `net.Dialer.Control` против loopback/RFC1918/link-local/ULA/multicast, запрещая HTTP-редиректы, разбирая arXiv Atom XML со `Strict = true` и пустой таблицей `Entity`, ограничивая размер ответа `<= 2 MiB` и применяя token-bucket rate limiter и `per-page <= 25` для OpenAlex.

#### Scenario: Блокировка SSRF, DNS-rebinding и HTTP-редиректа вне allowlist

- **WHEN** запрос к `research` пытается обратиться к домену вне `{export.arxiv.org, api.openalex.org}`, либо DNS резолвится в `127.0.0.1`/`169.254.169.254`/`10.0.0.1`, либо удалённый сервер возвращает `302 Found`
- **THEN** `ssrf_guard` немедленно прерывает соединение до передачи данных и возвращает детерминированную ошибку нарушения сетевой политики
- Test: `internal/research/client_test.go#TestSSRFAndRedirectProtection`

#### Scenario: Защита от XXE и превышения лимита размера ответа arXiv/OpenAlex

- **WHEN** ответ arXiv содержит декларацию внешней XML-сущности (`<!ENTITY ...>`) либо тело ответа превышает `2 MiB`
- **THEN** парсер отклоняет документ без разрешения внешних сущностей и без неограниченного чтения в память
- Test: `internal/research/client_test.go#TestXXEProtection`

### Requirement: Двухпроходная санитизация 2D IFC, PG17 FTS offline-кэш, эфемерные ходы Шефа и Citation Grounding Gate

Компоненты `research` и `desk` SHALL маркировать все загруженные метаданные статей метками `integrity = 'untrusted'` и `confidentiality = 'public'`, выполнять двухпроходную санитизацию через `security.AuditText` (при записи в кэш `research_paper` миграции 024 и при сборке контекста), усекать `abstract` до `<= 1200` рун, индексировать записи через PG17 FTS (`search_tsv` + GIN) для офлайн-поиска, выполнять синтез в эфемерном ходе Шефа без инструментов записи и без доступа к `zone = 'private'` и проверять каждую научную ссылку через Citation Grounding Gate.

#### Scenario: Двухпроходная санитизация prompt-injection и усечение abstract <= 1200

- **WHEN** аннотация статьи из arXiv имеет длину 2400 рун и содержит скрытый bidi-символ и строку prompt-injection
- **THEN** `security.AuditText` фиксирует находки в `audit_findings`, нейтрализует опасный текст, усекает `abstract` до `<= 1200` рун и повторно проверяет текст при выдаче в эфемерный ход Шефа
- Test: `internal/research/client_test.go#TestTwoPassAuditTextSanitizationAndAbstractClamp`
- Test: `internal/desk/knowledge/research_test.go#TestResearchCachedPaperMaintainsUntrustedLabels`

#### Scenario: Отклонение галлюцинированной ссылки в Citation Grounding Gate

- **WHEN** результат эфемерного хода Шефа или карточка ссылается на `arxiv_id` или `doi`, отсутствующие в таблице `research_paper`
- **THEN** Citation Grounding Gate отклоняет неподтверждённую цитату и не допускает её публикацию как верифицированного основания
- Test: `internal/research/client_test.go#TestCitationGroundingGate`

### Requirement: Универсальный операторский поиск POST /api/search/universal и мост macOS Spotlight

Desk SHALL предоставлять операторский маршрут `POST /api/search/universal` (используемый в том числе нативным macOS Spotlight bridge `window.__vernierSpotlight`), объединяющий выдачу репозитория, задач, писем, недавних файлов кода и локального RAG с дедупликацией и ранжированием по авторитетности источника, отклоняя вызовы не-операторов с HTTP 403 и исключая приватные источники из MCP.

#### Scenario: Единая выдача, операторская граница и защита приватных источников в POST /api/search/universal

- **WHEN** оператор выполняет запрос к `POST /api/search/universal`, агент пытается вызвать этот маршрут, либо MCP запрашивает поиск при наличии приватных записей
- **THEN** оператор получает дедуплицированную выдачу из всех источников с приоритетом авторитетных документов, запрос агента отклоняется с HTTP 403, а приватные источники не попадают в MCP
- Test: `internal/desk/orchestration/intake/universal_search_test.go#TestUniversalSearchOperatorOnly`
- Test: `internal/desk/orchestration/intake/universal_search_test.go#TestUniversalSearchUnifiedSourcesAndDedupe`
- Test: `internal/desk/orchestration/intake/universal_search_test.go#TestUniversalSearchAuthorityRankingAndNoiseFilter`
- Test: `internal/desk/orchestration/intake/universal_search_test.go#TestUniversalSearchPrivateSourcesStayOutOfMCP`

### Requirement: HTTP API локального RAG (/api/rag/sources, /api/rag/reindex, /api/rag/search, /api/rag/read)

Desk SHALL предоставлять HTTP-маршруты управления и чтения встроенного локального RAG (`/api/rag/sources`, `/api/rag/reindex`, `/api/rag/search`, `/api/rag/read`), ограничивая изменение источников и переиндексацию ролью `operator` (HTTP 403 для `agent`), валидируя параметры запроса и URI до обращения к рантайму и соблюдая изоляцию taint.

#### Scenario: Ролевые границы ACL, валидация параметров и сквозная индексация/поиск/чтение в /api/rag/*

- **WHEN** агент пытается вызвать `POST/DELETE /api/rag/sources` или `POST /api/rag/reindex`, клиент передаёт некорректные параметры `limit`/`max_bytes`, либо оператор регистрирует источник, запускает переиндексацию и выполняет поиск и чтение
- **THEN** мутирующие маршруты отклоняют агента с HTTP 403, некорректные параметры отклоняются до обращения к рантайму, а оператор и агент читают проиндексированные фрагменты по `GET /api/rag/search` и `GET /api/rag/read` с соблюдением taint
- Test: `internal/desk/orchestration/search/rag_test.go#TestRAGRoleACLBoundaries`
- Test: `internal/desk/orchestration/search/rag_test.go#TestRAGEndToEndIndexSearchHybridBackfillReadAndTaint`
- Test: `internal/desk/knowledge/rag_http_test.go#TestRAGRejectsInvalidRequestsBeforeRuntimeAccess`

### Requirement: Правила mergepolicy с фильтрацией по путям (paths-scoped)

Пакет `internal/desk/mergepolicy` SHALL разбирать необязательный список glob-шаблонов `paths` в правилах проверок слияния, отклоняя пустые, абсолютные, некорректные и содержащие `..` шаблоны, и применять `MatchesPaths` fail-closed при пустом или неизвестном списке изменённых файлов.

#### Scenario: Разбор paths-scoped правил, отклонение небезопасных шаблонов и сопоставление MatchesPaths

- **WHEN** `mergepolicy.Parse` загружает политику с допустимыми и некорректными шаблонами `paths`, а `Check.MatchesPaths` проверяет изменённые файлы коммита
- **THEN** корректные glob-шаблоны нормализуются и сопоставляют только затронутые файлы, небезопасные шаблоны отклоняют политику целиком, а пустой список файлов активирует проверку fail-closed
- Test: `internal/desk/mergepolicy/parse_test.go#TestParsePathsScopedChecks`
- Test: `internal/desk/mergepolicy/parse_test.go#TestParseRejectsInvalidPaths`
- Test: `internal/desk/mergepolicy/parse_test.go#TestCheckMatchesPaths`

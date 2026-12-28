# spec-governance Specification

## Purpose

Владелец проверяет требования и решения, которые действовали при утверждении плана. Номер изменения связывает заявку Vernier (`VRN-N`), проектные ADR и компоненты C4. Связанные решения описаны в [ADR-0005](../../../docs/adr/ADR-0005-versioned-contracts.md).

## Requirements

### Requirement: Проверка связей каталога

Клиент SHALL проверять связь возможности с компонентом, ссылку ADR на C4 и наличие именованного теста для каждого сценария действующего требования.

#### Scenario: Ссылка потеряла цель

- **WHEN** ссылка в трассе указывает на отсутствующий символ или компонент
- **THEN** проверка останавливается с указанием места ошибки
- Test: `internal/openspec/architecture_test.go#TestArchitecture`

#### Scenario: Сценарий не проверяем

- **WHEN** в базовом требовании нет сценария с проверкой или указан отсутствующий тест
- **THEN** проверка отклоняет документ
- Test: `internal/openspec/bundle_test.go#TestRequirements`

### Requirement: EARS-линтер проверяемости требований и локальные usage-спеки по C4-компоненту

Библиотека `internal/openspec` и клиент `vrn agent` SHALL проверять проверяемость формулировок требований и сценариев в `spec validate` (EARS-линтер с возвратом структурированного `remediation` при обнаружении расплывчатых слов, заглушек или пустых клауз `WHEN`/`THEN` и сохранением совместимости с действующим каталогом) и SHALL автоматически подгружать локальные usage-спеки зависимостей (`Huma v2`, `sqlc`, `React 19`, `Tailwind v4` и проектные `openspec/usage/<slug>.md`) в `context` по выбранным C4-компонентам.

#### Scenario: EARS-линтер отклоняет непроверяемые формулировки в spec validate

- **WHEN** в требовании или сценарии `WHEN`/`THEN` используется непроверяемая расплывчатая формулировка, открытый список или заглушка без измеримого порога
- **THEN** `LintFileEARS` и `spec validate` возвращают ошибку с кодом `spec.ears-*` и контрактом `remediation`, тогда как действующий каталог и формулировки с измеримыми порогами проходят проверку
- Test: `internal/openspec/ears_test.go#TestLintFileEARSRejectsVagueAndUntestableFormulations`
- Test: `internal/openspec/ears_test.go#TestLintFileEARSAllowsMeasurableBoundsAndInlineCode`
- Test: `internal/openspec/ears_test.go#TestLintCatalogEARSCurrentRepository`

#### Scenario: Подбор локальных usage-спеков зависимостей по C4-компоненту

- **WHEN** `context` или `Library.SelectUsageSpecs` собирает материалы для выбранного C4-компонента (`desk`, `model`, `ui-desk` или пользовательского компонента с `openspec/usage/<slug>.md`)
- **THEN** в `materials.usage_specs` попадают только релевантные этому компоненту usage-спеки (с приоритетом проектного `openspec/usage/<slug>.md` над встроенным шаблоном) без утечки зависимостей других компонентов
- Test: `internal/openspec/usage_test.go#TestBuiltinUsageSpecsValidAndMappedToVernierComponents`
- Test: `internal/openspec/usage_test.go#TestSelectUsageSpecsRepoOverrideAndCustomComponent`
- Test: `internal/openspec/usage_test.go#TestLoadValidatesRepoUsageSpecs`

### Requirement: Материалы одного изменения

Клиент и Desk SHALL связывать предложение, требования, выбранные ADR и манифест C4 с одной задачей. Инженерный журнал и план исполнения могут меняться в разрешённых путях.

#### Scenario: Версия плана доступна в Почте

- **WHEN** пользователь читает план OpenSpec
- **THEN** видны тексты закреплённых документов, статусы ADR и компоненты C4
- Test: `web/src/lib/reality-graph.test.ts#builds deterministic C4, ADR, OpenSpec, Reflexion, and longest-prefix path edges`

#### Scenario: Подменена задача или решение

- **WHEN** предложение содержит другой номер задачи, отсутствующий ADR или повтор его номера
- **THEN** комплект не подаётся на согласование
- Test: `internal/openspec/bundle_test.go#TestBundle`

### Requirement: Повторная проверка в Git

Desk SHALL сравнивать материалы плана с файлами именно предъявленного коммита до создания запроса на приёмку.

#### Scenario: Восстановление только в редакторе

- **WHEN** текст принятого ADR отличается в коммите, но в рабочем каталоге исправлен
- **THEN** подача отклоняется, исходный снимок сохраняется и запуск остаётся открыт
- Test: `internal/desk/transaction/openspec_test.go#TestOpenSpecSubmission`

#### Scenario: Материалы совпали

- **WHEN** коммит содержит согласованные документы и остальные проверки пройдены
- **THEN** сервер разрешает предъявить результат, решение о приёмке принимает разработчик
- Test: `internal/desk/transaction/openspec_test.go#TestOpenSpecSubmission`

### Requirement: Консолидация базовых спецификаций и режим doctor -garden

Команда `vrn doctor -garden` SHALL выполнять read-only проверку свежести знаний: подсчитывать незаархивированные дельты в `openspec/changes/`, находить ADR в статусе `proposed` и выявлять пакеты `internal/*`, отсутствующие в `openspec/architecture.yaml`.

#### Scenario: Проверка свежести знаний через doctor -garden

- **WHEN** разработчик или агент запускает `vrn doctor -garden`
- **THEN** команда возвращает структурированный JSON-раздел `garden` со списками незаархивированных changes, proposed ADR и непокрытых пакетов без изменения файлов на диске
- Test: `internal/agentcli/doctor_test.go#TestDoctorGardenFreshnessReport`

### Requirement: Одна ветка обновлений знаний

Desk SHALL присоединять очередное обновление к существующему открытому обсуждению проекта.

#### Scenario: Повторное обновление

- **WHEN** есть предложение или открытая задача об обновлении знаний
- **THEN** создание дубликата исключено
- Test: `internal/desk/orchestration/delivery/refresh_test.go#TestRefreshDeduplicatesPendingProposalAndOpenTask`

#### Scenario: Закрытая задача

- **WHEN** в проекте остались закрытые задачи обновления знаний
- **THEN** новое письмо не присоединяется к закрытой задаче
- Test: `internal/desk/orchestration/delivery/refresh_test.go#TestRefreshSkipsClosedKnowledgeTasks`

### Requirement: Сверка знаний по объединённым обсуждениям

Каталог SHALL сохранять связь действующего требования с исходными планами и проверками. Архивирование письма или изменения само по себе не подтверждает перенос требования.

#### Scenario: Несколько писем
- **WHEN** одно изменение встречается несколько раз
- **THEN** в реестре одно изменение с воспроизводимым источником
- Test: `internal/openspec/refresh_test.go#TestPromotedKnowledgeRegistry`

#### Scenario: Пересмотрено поведение
- **WHEN** несколько решений описывают разные варианты навигации
- **THEN** зафиксирован актуальный вариант, старые решения прослеживаются
- Test: `internal/openspec/refresh_test.go#TestPromotedKnowledgeRegistry`

#### Scenario: Нет подтверждения
- **WHEN** сценарий не имеет подтверждения в коде и тестах
- **THEN** пробел сохранён в реестре и не объявлен действующим требованием
- Test: `internal/openspec/refresh_test.go#TestPromotedKnowledgeRegistry`

### Requirement: Сверка обновления знаний перед включением

Каталог SHALL включать проверенные требования самой сверки знаний и сохранять сигнал о реальном расхождении.

#### Scenario: Сверка уже учтена
- **WHEN** оба требования перенесены в основной каталог
- **THEN** по этим изменениям нет нового запроса на обновление
- Test: `internal/openspec/refresh_test.go#TestPromotedKnowledgeGaps`

#### Scenario: Реальный пробел
- **WHEN** из каталога исключено требование сверки
- **THEN** система указывает пропущенное требование
- Test: `internal/openspec/refresh_test.go#TestPromotedKnowledgeGaps`

### Requirement: Связь принятых изменений Почты с проверками

Каталог SHALL сохранять связь обсуждений, оценки риска и проверки слияния с проверяемыми сценариями после включения кода в main.

#### Scenario: Сверка после слияния
- **WHEN** изменения Почты и их проверки перенесены в каталог
- **THEN** перенесённые требования не вызывают повторного запроса на сверку
- Test: `internal/openspec/refresh_test.go#TestIntegratedMailKnowledge`

### Requirement: Связать проверки интерфейса и фонового слияния с каталогом

Каталог SHALL указывать проверяемые сценарии вёрстки, оценки объёма и фонового слияния для принятых изменений.

#### Scenario: Сверка включённых изменений
- **WHEN** проверенные требования включены в основной каталог
- **THEN** по четырём изменениям не возникает повторного предложения, пропуск требования снова виден
- Test: `internal/openspec/refresh_test.go#TestBrowserAndBackgroundKnowledge`

### Requirement: Связать требования поиска и Docker-упаковки с основным каталогом

Каталог SHALL фиксировать требования проверяемых редакций, воспроизводимого сравнения, явного запуска поиска, встроенного гибридного поиска и Docker-упаковки со ссылками на реальные тесты, исключая повторное открытие тех же пробелов знаний.

#### Scenario: Сверка знаний поиска и гибридного индекса
- **WHEN** все требования четырёх принятых изменений поиска перенесены в `openspec/specs/context-sources/spec.md` со ссылками на существующие тесты
- **THEN** `KnowledgeGaps` не сообщает пробелов по этим изменениям, а удаление перенесённого требования вновь делает пробел видимым
- Test: `internal/openspec/refresh_test.go#TestSearchAndHybridKnowledge`

### Requirement: Многосигнальная проверка Software Reflexion (CheckReflexionFS) на закоммиченном Git-дереве

Библиотека `openspec` и сервер `/api/knowledge` SHALL выполнять проверку архитектурных связей `CheckReflexionFS` по многосигнальной модели (`go_import`, `go_embed`, `http`, `sse` и семантика `via:`) на согласованном снимке закоммиченного Git-дерева (`gitcheck.SourceTreeFS`) без смешения с грязным рабочим каталогом и поддерживать строгий режим `vrn agent arch check -reflexion -strict`.

#### Scenario: Многосигнальный Reflexion (go_import, go_embed, http, sse, via) и строгая проверка репозитория

- **WHEN** `CheckReflexionFS` анализирует объявленные связи C4, включая `//go:embed` и межпроцессные маршруты `via: http` / SSE
- **THEN** анализатор различает `convergences`, `divergences`, `absences` и `uninstrumented`, корректно агрегирует многосигнальные связи `via:` и проходит строгую проверку для текущего репозитория
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionGoEmbed`
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionHTTPAndSSE`
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionViaSemanticsAndMultiViaAggregation`
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionCurrentRepo`

#### Scenario: Согласованность снимка Git через SourceTreeFS для /api/knowledge

- **WHEN** `/api/knowledge` формирует отчёт `reflexion` для целевого коммита `sha`
- **THEN** `CheckReflexionFS` читает файлы напрямую из закоммиченного дерева `gitcheck.SourceTreeFS` с исключением игнорируемых путей и сохраняет детерминированный снимок без чтения незакоммиченных правок с диска
- Test: `internal/gitcheck/documents_test.go#TestSourceTreeFSReadsCommittedSnapshotAndExcludesIgnoredPaths`
- Test: `internal/desk/orchestration/search/knowledge_test.go#TestKnowledgeReflexion`

### Requirement: Типобезопасный SQL-слой sqlc и AST-страж запрета inline SQL в internal/desk

Все SQL-запросы и миграции пакета `internal/desk/...` SHALL храниться в декларативных файлах `internal/desk/sql/migrations/*.sql`, `internal/desk/sql/migrations/extra/*.sql` (`016`–`039`) и `internal/desk/sql/queries/*.sql` и проверяться на этапе компиляции через кодогенерацию `sqlc` (`sqlc.yaml` → `make sqlc` → `internal/desk/dbgen/`). Автоматический AST-тест `TestNoInlineSQLInDeskGoFiles` SHALL запрещать добавление сырых строковых SQL-запросов и DDL во всех продакшен Go-файлах дерева `internal/desk/...`.

#### Scenario: AST-проверка отсутствия inline SQL во всём дереве internal/desk/...

- **WHEN** выполняется тест `TestNoInlineSQLInDeskGoFiles` поверх всех продакшен Go-файлов дерева `internal/desk/...`
- **THEN** AST-парсер подтверждает отсутствие строковых литералов SQL/DDL в `internal/desk/...`, гарантируя единый типобезопасный слой запросов `sqlc` (`internal/desk/dbgen/`)
- Test: `internal/desk/orchestration/coordination/sql_hygiene_test.go#TestNoInlineSQLInDeskGoFiles`

### Requirement: Портал документации VitePress из OpenSpec и ADR

Генератор портала документации (`scripts/gen_pages.go`, `make pages`, `make test-pages`) SHALL детерминированно собирать страницы портала VitePress напрямую из базовых спецификаций OpenSpec, ADR, манифеста C4 (`openspec/architecture.yaml`) и раздела документации разработчика без битых ссылок и устаревших брендовых остатков.

#### Scenario: Сборка страниц VitePress из каталога OpenSpec, ADR и dev-docs

- **WHEN** выполняется генерация портала VitePress из каталога OpenSpec, ADR и документации разработчика
- **THEN** формируются актуальные страницы возможностей OpenSpec, ADR, диаграммы C4 и раздела `dev` без пропусков и битых ссылок
- Test: `scripts/gen_pages_test.go#TestGenerateVitePressDocsFromOpenSpecAndADRs`
- Test: `scripts/gen_pages_test.go#TestGenerateVitePressDevDocsSection`
- Test: `scripts/gen_pages_test.go#TestGeneratePagesPortalFromOpenSpecAndADRs`

### Requirement: Согласованность Go-модуля vernier, манифеста C4 и каталога OpenSpec

Каталог OpenSpec, манифест C4 (`system.id: vernier`) и реестр ADR SHALL оставаться взаимно согласованными после ребрендинга в Vernier ([ADR-0018](../../../docs/adr/ADR-0018-vernier-rebrand.md)) и проходить строгую проверку каталога и Software Reflexion.

#### Scenario: Валидация каталога, манифеста C4 и Reflexion для модуля vernier

- **WHEN** выполняются проверки архитектуры C4, каталога OpenSpec и строгого Reflexion на текущем репозитории `vernier`
- **THEN** все компоненты, связи, трассы, спецификации и ADR проходят проверку без расхождений
- Test: `internal/openspec/architecture_test.go#TestArchitecture`
- Test: `internal/openspec/bundle_test.go#TestRepositoryCatalog`
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionCurrentRepo`

### Requirement: Наблюдаемость результатов индекса кода

Команды map, refs и impact SHALL возвращать в coverage состояние результата и машинные причины неполноты независимо от ограничения выдачи.

#### Scenario: Сбой разбора

- **WHEN** поиск не подтвердил находку из-за неполного разбора
- **THEN** состояние равно unknown с причиной parse_error
- Test: `internal/langast/inventory_test.go#TestObservationRequiresCompleteFile`
- Test: `internal/agentcli/code_cmd_test.go#TestCodeCLICoverage`

#### Scenario: Пустая область

- **WHEN** поиск завершен без пробелов и находок
- **THEN** состояние равно not_observed
- Test: `internal/langast/inventory_test.go#TestObservationRequiresCompleteFile`

#### Scenario: Подтвержденная находка

- **WHEN** поиск нашел результат в успешно разобранном файле
- **THEN** состояние равно observed даже при ограничении выдачи или ошибке в другом файле
- Test: `internal/langast/inventory_test.go#TestObservationRequiresCompleteFile`
- Test: `internal/agentcli/code_cmd_test.go#TestCodeCLICoverage`

### Requirement: Наблюдаемость связей Reflexion

Reflexion SHALL различать observed, not_observed и unknown. Сбой чтения, разбора или разрешения локального импорта сохраняется с причиной и примером пути в diagnostics.

#### Scenario: Наблюдаемость связей Reflexion

- **WHEN** один файл компонента содержит подтверждённый импорт, а в другом нарушен синтаксис
- **THEN** наблюдаемая связь сохраняется, а неподтверждённая связь компонента получает unknown с диагностикой parse_error
- Test: `internal/openspec/reflexion_observation_test.go#TestReflexionObservation`

### Requirement: ADR-опосредованный Reality Graph и ratchet adr_mediation

Каталог `openspec`, команды `spec validate` и `arch check -reflexion -strict`, а также `RealityGraph` в UI SHALL вычислять три состояния ADR-опосредования (`governed`, `proposed_only`, `unmediated`) для компонентов C4, пар компонент-возможность и спецификаций, блокировать появление новых неопосредованных C4-компонентов через `adr_mediation_ratchet` и различать опосредованные ADR правки от live `work_unmediated` конфликтов.

#### Scenario: Проверка adr_mediation, ratchet для новых C4-компонентов и опосредование в RealityGraph

- **WHEN** выполняются `spec validate`, `arch check -reflexion -strict` с `adr_mediation_ratchet` или построение рёбер `RealityGraph` для задач и OOB-коммитов с изменениями в `docs/adr/` и `openspec/`
- **THEN** отчёт разделяет состояния `governed`, `proposed_only` и `unmediated`, ratchet отклоняет новый C4-компонент без ADR, а UI-граф опосредует изменения через ADR и сохраняет `work_unmediated` для активных неопосредованных конфликтов
- Test: `internal/openspec/adr_mediation_test.go#TestADRMediationThreeStatesAndInactiveExclusion`
- Test: `internal/openspec/adr_mediation_test.go#TestADRMediationAllFourRuleCodes`
- Test: `internal/openspec/adr_mediation_test.go#TestCheckNewComponentADRRatchet`
- Test: `internal/openspec/adr_mediation_test.go#TestCurrentRepoADRMediation100Percent`
- Test: `web/test/reality-graph-regression.test.ts#mediates work and OOB spec edits via touchedC4Ids and docs/adr paths`
- Test: `web/test/reality-graph-regression.test.ts#keeps live work_unmediated conflict for active tasks and unmediated OOB commits`

### Requirement: Детерминированный экспорт OpenSpec, ADR и C4 в портал VitePress
Генератор документации SHALL экспортировать актуальные файлы `openspec/architecture.yaml`, `openspec/specs/*/spec.md` и `docs/adr/*.md` в формат Markdown и структуру навигации VitePress без искажения inline-кода и с автоматической C4-диаграммой Mermaid.

#### Scenario: Экспорт репозитория в VitePress содержит все C4-компоненты, спецификации и ADR
- **WHEN** выполняется генерация портала VitePress через `scripts/gen_pages.go` (`make pages` / `make test-pages`)
- **THEN** генерируются главная страница, разделы `architecture/`, `specs/`, `adr/`, `guide/` и `generated-sidebar.json`, включающие все 24 компонента C4, 8 спецификаций OpenSpec, 45 ADR и блок Mermaid-диаграммы, без битых ссылок на отсутствующие релизные бинарники.
- **Test**: `scripts/gen_pages_test.go#TestGenerateVitePressDocsFromOpenSpecAndADRs`
- Test: `scripts/pagesgen/pagesgen_test.go#TestGenerateVitePressDiataxisSectionsAndGettingStartedFallback`
- Test: `scripts/pagesgen/vitepress_i18n_test.go#TestGenerateVitePressMultilingualLocalesFromRepo`

### Requirement: Полиглотный слой internal/langast для C4 traces, CheckTest, Reflexion и Erosion

Компонент `spec-catalog` SHALL предоставлять единый pure-Go слой `internal/langast` на базе `gotreesitter` (без CGO) для языков Go, TypeScript, TSX, JavaScript, JSX, Java 21, Kotlin, Swift, Python и Rust, используемый в `validateTraces`, `CheckTest`, `CheckReflexionFS` и `CheckErosionFS`.

#### Scenario: Полиглотная валидация C4 traces и CheckTest для Java 21, TypeScript и Swift

- **WHEN** `openspec/architecture.yaml` и спецификации ссылаются на символы и тесты `.java` (JUnit 5 `@Test`/`@ParameterizedTest`/`@ArchTest` с учётом `@Nested` и отклонением `@Disabled`/`@Ignore`), `.ts`/`.tsx` (в любом каталоге репозитория) и `.swift`
- **THEN** `vrn agent spec validate` проверяет существование объявлений и тестов через AST-слой `internal/langast` без вызова внешних компиляторов и отклоняет отсутствующие или отключённые тесты
- Test: `internal/langast/langast_test.go#TestHasSymbolPolyglot`
- Test: `internal/langast/langast_test.go#TestHasTestJava`
- Test: `internal/langast/langast_test.go#TestHasTestTSSwiftPythonRust`

#### Scenario: Двухпроходный Java Reflexion и полиглотный Erosion без ложных срабатываний на импортах

- **WHEN** `CheckReflexionFS` и `CheckErosionFS` анализируют multi-module Java 21 / Spring / Gradle репозиторий
- **THEN** `CheckReflexionFS` разрешает явные `import`, `import static`, wildcard `.*`, same-package кросс-модульные ссылки и Spring HTTP/Kafka сигналы, не создавая рёбер на внешние библиотеки, а `CheckErosionFS` исключает `package`/`import` из clone-окон и игнорирует `build/`, `target/`, `.gradle/` и `@Generated`
- Test: `internal/openspec/reflexion_java_test.go#TestCheckReflexionJavaTwoPassImportsAndMultiModule`
- Test: `internal/openspec/reflexion_java_test.go#TestCheckReflexionJavaSpringHTTPAndKafka`
- Test: `internal/openspec/erosion_test.go#TestCheckErosionJava21SwiftAndPolyglot`
- Test: `internal/openspec/erosion_test.go#TestCheckErosionPolyglotClonesExcludeImportsAndReportLanguage`

### Requirement: Полиглотный глубокий анализ кода vrn agent code map|outline|refs|http|impact в spec-catalog без новых C4-рёбер

Компоненты `spec-catalog` (`internal/langast`) и `agent` (`internal/agentcli/code_cmd.go`) SHALL предоставлять read-only подкоманды `vrn agent code map`, `vrn agent code outline <file>`, `vrn agent code refs <symbol>`, `vrn agent code http` и `vrn agent code impact [paths|ref]` для всех поддерживаемых языков `internal/langast` (Go, TS/TSX/JS/JSX, Java 21, Kotlin, Swift, Python, Rust) поверх существующего C4-ребра `agent -> spec-catalog` без добавления новых рёбер в `openspec/architecture.yaml`.

#### Scenario: Полиглотный outline и refs по AST без ложных совпадений в комментариях

- **WHEN** выполняется `vrn agent code outline` для `.go`, `.ts` или `.java` файла и `vrn agent code refs <symbol>` по репозиторию
- **THEN** команда возвращает точные объявления с диапазонами строк и AST-ссылки, исключая упоминания внутри комментариев и строковых литералов, не нарушая `arch check -reflexion -strict`
- Test: `internal/langast/codemap_test.go#TestOutlinePolyglotGoJavaSpringAndTSX`
- Test: `internal/langast/codemap_test.go#TestFindRefsAndImpactPolyglot`
- Test: `internal/agentcli/code_cmd_test.go#TestCodeCLIMapOutlineRefsAndImpactPolyglot`

#### Scenario: Расчёт графа влияния vrn agent code impact для изменённых файлов

- **WHEN** выполняется `vrn agent code impact` для набора изменённых файлов или Git-ревизии
- **THEN** команда возвращает список затронутых экспортируемых символов, C4-компонентов и связанных тестовых файлов в пределах заданного бюджета вывода
- Test: `internal/langast/impact_test.go#TestImpactGoPackageBindings`
- Test: `internal/agentcli/code_impact_test.go#TestCodeImpactRiskpathAndForwardHorizon`
- Test: `internal/agentcli/code_cmd_test.go#TestCodeCLIMapOutlineRefsAndImpactPolyglot`

### Requirement: Декларативные миграции 016–039 через sqlc и анти-эрозийное разбиение sibling-файлов

Все дополнительные изменения схемы БД (миграции `016`–`039`) MUST размещаться в `internal/desk/sql/migrations/extra/` с декларативными запросами в `internal/desk/sql/queries/` и кодогенерацией `make sqlc` в `internal/desk/dbgen/` без inline SQL во всём дереве `internal/desk/...` (`TestNoInlineSQLInDeskGoFiles`). Все новые модули реализации MUST распределяться по sibling-файлам в пределах бюджета `arch check -erosion` (`<= 600` строк на продакшен-файл и `<= 120` строк на функцию).

#### Scenario: Проверка sqlc-гигиены и бюджета эрозии для миграций 016–039 и sibling-файлов

- **WHEN** выполняются `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`
- **THEN** каталог OpenSpec валиден без ошибок, C4-граф не содержит несогласованных рёбер, а каждый продакшен-файл укладывается в лимиты эрозии
- Test: `internal/desk/orchestration/coordination/sql_hygiene_test.go#TestNoInlineSQLInDeskGoFiles`
- Test: `internal/desk/orchestration/coordination/metrics_optimization_test.go#TestMigration021OptimizationMetricsUpgradeAndIdempotency`
- Test: `internal/desk/orchestration/coordination/friction_test.go#TestFrictionMigration023IdempotentAndConstraints`

### Requirement: Контроль глубины вложенности max_nesting в проверке эрозии (erosion)

Компонент `spec-catalog` (`internal/openspec/erosion`) SHALL вычислять максимальную глубину вложенности управляющих конструкций в функциях Go и полиглотных языков tree-sitter без завышения на цепочках `else if` и проверять соблюдение порога `max_nesting` политики эрозии.

#### Scenario: Расчёт глубины вложенности Go и tree-sitter и соблюдение политики max_nesting

- **WHEN** `CheckErosionFS` анализирует функции Go, TypeScript и других поддерживаемых языков с цепочками `else if` и глубокой вложенностью сверх `max_nesting`
- **THEN** цепочки `else if` не увеличивают глубину вложенности сверх внешнего `if`, а превышение `max_nesting` фиксируется в отчёте эрозии
- Test: `internal/openspec/erosion/nesting_test.go#TestMaxNestingGoAndTypeScript`
- Test: `internal/openspec/erosion/nesting_test.go#TestMaxNestingElseIfNotCountedAsNested`
- Test: `internal/openspec/erosion/nesting_test.go#TestMaxNestingPolyglotControlFlow`
- Test: `internal/openspec/erosion/nesting_test.go#TestErosionPolicyMaxNesting`

### Requirement: Неблокирующие структурные диагностики Reflexion (concentration и internal_leak)

Компонент `spec-catalog` (`internal/openspec/reflexion`) SHALL формировать детерминированные неблокирующие структурные диагностики `concentration` (звездообразная концентрация fan-in/fan-out) и `internal_leak` (импорт внутренних модулей компонента в обход фасада) в `ReflexionReport.StructuralDiagnostics`, не переводя `ReflexionReport.OK` в `false`.

#### Scenario: Выявление concentration и internal_leak с детерминированной сортировкой без блокировки OK

- **WHEN** граф наблюдаемых зависимостей содержит hub-компонент со star fan-in/fan-out либо кросс-компонентный импорт внутреннего подпакета Go/TypeScript
- **THEN** `CheckReflexionFS` записывает отсортированные диагностики `concentration` и `internal_leak` с примерами рёбер, сохраняя `ReflexionReport.OK == true` и не срабатывая ложно на линейной цепочке
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionConcentrationStarFanOut`
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionConcentrationStarFanInAndNoFalsePositiveOnChain`
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionInternalLeakTSAndGo`
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionStructuralDiagnosticsDeterministicOrdering`

### Requirement: Архитектурные границы владения корневого пакета Desk (ADR-0031)

Тесты архитектуры Desk (`internal/desk/archtest`) SHALL проверять соблюдение границ [ADR-0031](../../../docs/adr/ADR-0031-desk-package-boundaries.md): отсутствие глобальных `map[*App]` и `sync.Map`, удерживающих закрытые проекты, и соблюдение бюджетов корневого пакета (`<= 15` продакшен Go-файлов и `<= 30` методов на `App`).

#### Scenario: Проверка бюджетов корневого пакета internal/desk и отсутствия глобальных реестров App

- **WHEN** выполняется архитектурный тест `TestDeskRootOwnership` поверх корневого каталога `internal/desk/`
- **THEN** тест подтверждает отсутствие глобальных `map[*App]` и `sync.Map`, а число продакшен-файлов и методов `App` не превышает установленные бюджеты
- Test: `internal/desk/archtest/ownership_test.go#TestDeskRootOwnership`

### Requirement: Двухконтурная неблокирующая оценка рисков и антифрагментация в arch check (ADR-0037)

Компонент `spec-catalog` (`internal/openspec/erosion/dual_contour.go`, `internal/openspec/erosion/erosion_policy.go`, `internal/openspec/reflexion/diagnostics_structural.go`) SHALL вычислять в `CheckErosionFS` неблокирующую сводку `DualContourSummary` (`AgentRisk` с подсчётом `deep_nesting_files`, `near_limit_files`, `clone_ratio` и `HumanRisk` с `micro_files_count`, `over_fragmented_dirs`, `fragmentation_ratio` при исключении тестов, сгенерированных файлов и маркерных файлов и поддержке секции политики `erosion.anti_fragmentation`), а в `CheckReflexionFS` SHALL формировать неблокирующие диагностики `hub_autonomy_risk` и `over_fragmentation` в существующей схеме `StructuralDiagnostic` без перевода `OK` в `false` согласно [ADR-0037](../../../docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md).

#### Scenario: Расчёт DualContourSummary (AgentRisk и HumanRisk) и политики erosion.anti_fragmentation без блокировки OK

- **WHEN** `CheckErosionFS` анализирует чистый репозиторий, каталог микрофайлов, набор маркерных файлов (`doc.go`, `embed.go`, `index.ts`, `types.ts`, тесты), файлы на `>= 90%` лимита длины или вложенности `max_nesting - 1`, а `ProjectErosionBudget` загружает валидную или невалидную секцию `erosion.anti_fragmentation`
- **THEN** `DualContour` классифицирует уровни `low`/`elevated`/`high`, выявляет `over_fragmented_dirs`, не учитывает исключённые маркерные и тестовые файлы, сохраняет `ErosionReport.OK == true`, а невалидные пороги политики отклоняются с ошибкой
- Test: `internal/openspec/erosion/dual_contour_test.go#TestDualContourCleanRepoLowRisk`
- Test: `internal/openspec/erosion/dual_contour_test.go#TestDualContourOverFragmentationAndNonBlocking`
- Test: `internal/openspec/erosion/dual_contour_test.go#TestDualContourMicroFileExemptions`
- Test: `internal/openspec/erosion/dual_contour_test.go#TestDualContourAgentRiskSignalsAndNonBlocking`
- Test: `internal/openspec/erosion/dual_contour_test.go#TestDualContourAntiFragmentationPolicyAndJSON`

#### Scenario: Неблокирующие структурные диагностики hub_autonomy_risk и over_fragmentation в Reflexion

- **WHEN** `CheckReflexionFS` анализирует граф зависимостей с двусторонним хабом (`fan_in >= 3`, `fan_out >= 3`, суммарная степень `>= 7`) либо компонентом с `>= 4` путями кода и связностью `<= 1`
- **THEN** в `ReflexionReport.StructuralDiagnostics` добавляются детерминированно отсортированные записи `hub_autonomy_risk` и `over_fragmentation` в действующей схеме `StructuralDiagnostic` при сохранении `ReflexionReport.OK == true`
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionHubAutonomyRiskNonBlocking`
- Test: `internal/openspec/reflexion/diagnostics_archify_test.go#TestReflexionOverFragmentationDiagnostic`

### Requirement: Content-addressed Blob-OID LRU-кэш AST-анализа в internal/langast (ADR-0040)

Компонент `spec-catalog` (`internal/langast/blob_cache.go`, `internal/langast/outline.go`, `internal/langast/codemap.go`) SHALL предоставлять потокобезопасный ограниченный LRU-кэш `BlobOutlineCache` (ёмкость по умолчанию `4096`) с content-addressed ключом `BlobCacheKey` на базе Git SHA-256 blob OID (`GitBlobOID`), глубоким клонированием `FileOutline` и токенов идентификаторов при чтении и записи и прозрачным переиспользованием через `DefaultBlobCache` в `OutlineFile`, `BuildRepoMap` и `FindRefs` с байтово-идентичным выводом относительно холодного разбора согласно [ADR-0040](../../../docs/adr/ADR-0040-blob-oid-ast-cache.md).

#### Scenario: Совпадение формата GitBlobOID, переиспользование кэша в OutlineFile/BuildRepoMap/FindRefs и инвалидация на 1 байт

- **WHEN** `GitBlobOID`, `OutlineFileWithCache`, `BuildRepoMap` и `FindRefs` разбирают полиглотные исходники дважды подряд, а затем в одном файле изменяется 1 байт либо передаётся неподдерживаемый или синтаксически некорректный Go-файл
- **THEN** `GitBlobOID` совпадает с SHA-256 от `"blob <len>\x00" + content`, повторный прогон даёт попадания кэша с байтово-идентичным JSON и текстом, правка 1 байта вызывает ровно `1` промах и `N - 1` попаданий, а ошибки разбора не попадают в кэш
- Test: `internal/langast/blob_cache_test.go#TestGitBlobOIDMatchesGitFormat`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheOutlineHitMissAndByteIdenticalOutput`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheBuildRepoMapAndFindRefsReuse`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheOneByteChangeInvalidatesEntry`

#### Scenario: Глубокое клонирование против мутаций, вытеснение LRU и потокобезопасность под -race

- **WHEN** вызывающий код изменяет возвращённые или переданные срезы `Imports`/`Annotations`/`Symbols`/`Children`, число записей превышает `MaxEntries`, вызывается `Reset` либо `16` горутин конкурентно обращаются к `OutlineFileWithCache` и `Stats`
- **THEN** кэшированные записи остаются неизменными, при переполнении вытесняется наименее недавно использованный ключ с увеличением `Evictions`, `Reset` обнуляет счётчики, а конкурентная работа проходит без гонок данных и превышения `MaxEntries`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheMutationIsolation`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheLRUEvictionAndReset`
- Test: `internal/langast/blob_cache_test.go#TestBlobCacheConcurrentRaceSafety`

### Requirement: Декларативные инварианты INV-* в OpenSpec и проверка в Bundle.Validate (ADR-0044)

Компонент `spec-catalog` (`internal/openspec/invariants.go`, `internal/openspec/bundle.go`) SHALL разбирать декларативные блоки `### Invariant: INV-NNN <title>` функцией `ParseSpecInvariants` с игнорированием fenced code blocks, проверять в `ValidateInvariants` и `Bundle.Validate` глобальную уникальность идентификаторов `INV-NNN` (`duplicate_invariant_id`) и наличие не менее одной привязки `- Test:` или `- Property:` (`missing_invariant_verification`) для каждого объявленного инварианта, сохраняя обратную совместимость для спецификаций без инвариантов согласно [ADR-0044](../../../docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md).

#### Scenario: Разбор INV-* с пропуском fenced-блоков и обратная совместимость каталога без инвариантов

- **WHEN** `ParseSpecInvariants` и `ValidateInvariants` обрабатывают спецификацию с валидными блоками `INV-*`, заголовками внутри fenced code blocks либо документ без единого инварианта
- **THEN** парсер извлекает только реальные блоки инвариантов с их `- Test:` и `- Property:` привязками, игнорируя примеры в fenced-блоках, а спецификации без инвариантов проходят валидацию без ошибок
- Test: `internal/openspec/invariants_test.go#TestParseSpecInvariantsValidAndFenced`
- Test: `internal/openspec/invariants_test.go#TestValidateInvariantsBackwardCompatibility`

#### Scenario: Отклонение дубликатов INV-* и инвариантов без верификации в ValidateInvariants и Bundle.Validate

- **WHEN** в одной или нескольких спецификациях повторяется идентификатор `INV-NNN` либо объявлен инвариант без единой директивы `- Test:` или `- Property:`
- **THEN** `ValidateInvariants` возвращает структурированные ошибки `duplicate_invariant_id` и `missing_invariant_verification`, а `Bundle.Validate` отклоняет пакет изменения с указанием файла, строки и кода нарушения
- Test: `internal/openspec/invariants_test.go#TestValidateInvariantsDuplicateIDAndMissingVerification`
- Test: `internal/openspec/invariants_test.go#TestBundleValidateChecksInvariants`

### Requirement: Единая слоистая конфигурация runtime.yaml, ConfigSnapshot с provenance и compat-реестр env (ADR-0065)

Компонент `security` (`internal/runtimeconfig`) SHALL загружать инфраструктурную конфигурацию процесса в строгом приоритете `defaults` < `runtime.yaml` (с `projects.<id>` и `KnownFields(true)`) < зарегистрированный compat-реестр переменных окружения < явно переданные CLI-флаги, возвращать кэшированный неизменяемый `ConfigSnapshot` с `provenance` каждого поля и выполнять fail-fast валидацию без тихих откатов согласно [ADR-0065](../../../docs/adr/ADR-0065-unified-layered-configuration.md).

#### Scenario: Приоритет слоёв, кэшируемый ConfigSnapshot с provenance и compat-реестр алиасов

- **WHEN** конфигурация задаётся одновременно в `runtime.yaml` (включая `projects.<id>`), переменных окружения из compat-реестра (включая устаревшие алиасы) и CLI-флагах
- **THEN** `LoadSnapshot` применяет строгий порядок приоритета `defaults < runtime.yaml < env < flags`, фиксирует `provenance` для каждого ключа и формирует предупреждения по устаревшим и неизвестным переменным `VRN_*`
- Test: `internal/runtimeconfig/snapshot_test.go#TestUnifiedSchemaLoadSnapshotAndProvenance`
- Test: `internal/runtimeconfig/snapshot_test.go#TestCompatEnvRegistryAliasesAndAudit`
- Test: `internal/runtimeconfig/config_test.go#TestRuntimeConfigPrecedence`

#### Scenario: Fail-fast валидация субконфигов, проверка прав файла и поддержка container_mode

- **WHEN** `runtime.yaml` расположен по небезопасному пути или содержит неизвестный ключ, передано невалидное значение субконфига либо процесс запущен с `container_mode` (в том числе в `internal/coordinator`)
- **THEN** загрузка завершается ошибкой fail-fast без тихого отката к значениям по умолчанию, небезопасные пути и права отклоняются, а `container_mode` допускает безопасное чтение смонтированных файлов конфигурации без world-writable прав
- Test: `internal/runtimeconfig/snapshot_test.go#TestSubconfigFailFastValidationAndCache`
- Test: `internal/runtimeconfig/config_test.go#TestRuntimeConfigRejectsUnsafePath`
- Test: `internal/runtimeconfig/server_test.go#TestContainerModeAndConfigFile`
- Test: `internal/coordinator/config_test.go#TestConfigContainerModePermissionsSymlinksAndFailClosed`

### Requirement: Типизированный внутренний IPC-контракт процессов internal/processenv и AST-страж arch.env-hygiene (ADR-0065)

Компоненты `processenv` (`internal/processenv`) и `spec-catalog` (`internal/openspec/env_hygiene.go`) SHALL инкапсулировать сборку и разбор окружения дочерних процессов (раннеры, плагины по Zero-Trust Env Allowlist, хуки, `git`, `eval`) без мутации глобального `os.Setenv` и механически запрещать новые прямые вызовы `os.Getenv`/`os.LookupEnv`/`os.Setenv` в продакшен-коде доменных пакетов `internal/**` через AST-страж `arch.env-hygiene` с brownfield ratchet (`CompareEnvHygieneFS`).

#### Scenario: Сборка и разбор окружения раннеров, плагинов, хуков, git и eval в internal/processenv

- **WHEN** `internal/processenv` строит и разбирает окружение для раннера Координатора, out-of-process плагина, хука, `git` или `eval`
- **THEN** передаются исключительно зарегистрированные переменные контракта, Zero-Trust allowlist плагина исключает операторские и провайдерские секреты, а разбор восстанавливает типизированные параметры без использования глобального `os.Setenv`
- Test: `internal/processenv/processenv_test.go#TestRegistryAndPredicates`
- Test: `internal/processenv/processenv_test.go#TestBuildAndParseRunnerEnv`
- Test: `internal/processenv/processenv_test.go#TestBuildAndParsePluginEnvZeroTrust`
- Test: `internal/processenv/processenv_test.go#TestBuildAndParseHookGitEvalEnv`

#### Scenario: Обнаружение доменных вызовов os.Getenv/LookupEnv/Setenv и brownfield ratchet в arch.env-hygiene

- **WHEN** `arch.env-hygiene` анализирует продакшен Go-файлы в `internal/**` с разрешёнными граничными пакетами (`runtimeconfig`, `processenv`, `agentcli`, `hook`) и сравнивает текущее дерево с базовым `baseFS`
- **THEN** граничные пакеты и тестовые файлы исключаются, существующие базовые вызовы учитываются без сдвига номеров строк, а любой новый прямой вызов `os.Getenv`/`os.LookupEnv`/`os.Setenv` в доменном пакете переводит отчёт в `OK = false` с `arch.env-hygiene`
- Test: `internal/openspec/env_hygiene_test.go#TestEnvHygieneDetectsDomainCalls`
- Test: `internal/openspec/env_hygiene_test.go#TestEnvHygieneExclusions`
- Test: `internal/openspec/env_hygiene_test.go#TestEnvHygieneRatchet`
- Test: `internal/openspec/env_hygiene_test.go#TestEnvHygieneRepoSmoke`

### Requirement: Диагностика эффективной конфигурации GET /api/config/effective, vrn config и vrn doctor (ADR-0065)

Компоненты `desk` (`internal/desk/config_api.go`) и `agent` (`cmd/vrn/config_cmd.go`, `internal/agentcli/ops/`) SHALL предоставлять операторский эндпоинт `GET /api/config/effective` (с ACL `403` для агентов и коннекторов), офлайн-команды `vrn config show`/`vrn config validate` и проверку окружения в `vrn doctor` с выводом `provenance`, аудитом неизвестных/deprecated `VRN_*` и обязательной маскировкой секретных значений.

#### Scenario: Маскировка секретов, provenance, аудит VRN_* и ACL на GET /api/config/effective

- **WHEN** оператор запрашивает `GET /api/config/effective` при наличии секретных переменных (`VRN_DATABASE_URL`, ключей RAG/Rerank) и неизвестной переменной `VRN_*`, либо к эндпоинту обращается агент или коннектор
- **THEN** оператор получает эффективную конфигурацию с замаскированными секретами, картой `provenance` и результатами `env_audit`, а запросы агента и коннектора отклоняются по ACL
- Test: `internal/desk/config_api_test.go#TestConfigEffectiveEndpointRedactionProvenanceAndEnvAudit`
- Test: `internal/desk/config_api_test.go#TestConfigEffectiveEndpointACLAndFallback`

#### Scenario: Операторские команды vrn config show|validate и проверка VRN_* в vrn doctor

- **WHEN** оператор запускает `vrn config show`, `vrn config validate` или `vrn doctor` при наличии неизвестных, устаревших или невалидных переменных `VRN_*`
- **THEN** `vrn config show` маскирует секреты и показывает `provenance`, `vrn config validate` отклоняет ошибки схемы и в строгом режиме фиксирует предупреждения, а `vrn doctor` включает в отчёт диагностику неизвестных, устаревших и невалидных `VRN_*`
- Test: `cmd/vrn/config_cmd_test.go#TestConfigShowProvenanceAndSecretRedaction`
- Test: `cmd/vrn/config_cmd_test.go#TestConfigValidateSuccessStrictAndErrors`
- Test: `internal/agentcli/ops/doctor_test.go#TestDoctorCheckConfigEnvUnknownDeprecatedAndInvalid`
- Test: `internal/agentcli/ops/doctor_test.go#TestDoctorReportIncludesConfigCheck`

## Invariants

### Invariant: INV-011 Глобальная уникальность и FS-валидация декларативных инвариантов INV-*
- Property: Каждый объявленный инвариант `INV-NNN` глобально уникален в каталоге OpenSpec, содержит обязательную привязку верификации и ссылается исключительно на существующие относительные пути внутри репозитория без обхода каталогов.
- Test: `internal/openspec/invariants_test.go#TestValidateInvariantsDuplicateIDAndMissingVerification`
- Test: `internal/openspec/invariants_test.go#TestValidateInvariantsInFSExistingAndMissingPaths`

### Invariant: INV-012 Строгий Software Reflexion и эрозионный бюджет сложности и вложенности
- Property: Архитектурные зависимости кода строго соответствуют объявленному C4-графу в `CheckReflexionFS`, а продакшен-код соблюдает эрозионные пороги когнитивной сложности `max_cognitive_complexity` и глубины вложенности `max_nesting`.
- Test: `internal/openspec/erosion/complexity_test.go#TestErosionPolicyMaxCognitiveComplexity`
- Test: `internal/openspec/erosion/nesting_test.go#TestErosionPolicyMaxNesting`
- Test: `internal/openspec/reflexion_test.go#TestCheckReflexionCurrentRepo`

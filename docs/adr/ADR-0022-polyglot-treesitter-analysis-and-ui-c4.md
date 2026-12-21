---
status: accepted
affects_c4: [spec-catalog, gitcheck, ui-kit, ui-api, ui-hq, ui-desk, macos-shell, agent, desk]
capabilities: [spec-governance, worktree-git, work-review]
---

# ADR-0022: Полиглотный AST-движок на `gotreesitter` (Java 21 / Spring, Swift, TS/JS, Kotlin, Python, Rust) и C4-декомпозиция UI

> **Статус реализации и уточнение (v0.5.x):**
> - **Реализовано:** полиглотный слой `gotreesitter` (`internal/langast`), `reflexion` (`internal/openspec/reflexion/`), `erosion` (`internal/openspec/erosion/`), `test-guard` (`internal/gitcheck/testguard/`) и 5 UI C4-компонентов (`ui-kit`, `ui-api`, `ui-hq`, `ui-desk`, `macos-shell`; после [ADR-0031](ADR-0031-desk-package-boundaries.md) HTTP-связь UI с сервером проходит через `ui-api -> desk` и `ui-api -> desk-orchestration`).
> - **Перенос движков:** реализации вынесены из корневых файлов в подпакеты `internal/openspec/reflexion/`, `internal/openspec/erosion/` и `internal/gitcheck/testguard/`.
> - **Отложено / не внедрено:** поддержка Spring Boot DI в `request_trace.go` (`TraceGapAmbiguousDIWiring` в коде отсутствует; трассировка запросов поддерживает Go).

## В трёх правилах (объяснение за 60 секунд)

1. **Один pure-Go AST-слой `internal/langast` вместо разрозненных Go-парсеров и TS-регулярок.** Все сенсоры Vernier (`C4 traces`, `CheckTest`, `arch check -reflexion`, `arch check -erosion`, `test-guard`, `arch trace`) переходят на единый декларативный реестр языков поверх уже встроенного в `go.mod` `github.com/odvcencio/gotreesitter v0.59.0` (без CGO) и `SourceTreeFS`, загружающий содержимое всех поддерживаемых исходников и build-маркеров.
2. **Java 21 / Spring / Gradle поддерживается как гражданин первого класса.** `reflexion` работает в два прохода (индекс `package + FQCN -> C4-компонент` по всем модулям Gradle/Maven -> разрешение `import`, `import static`, wildcard `.*`, same-package ссылок между модулями, аннотаций `@RestController`/`@*Mapping`/`@FeignClient` и `@KafkaListener`); `erosion` исключает `package`/`import` из clone-окон и игнорирует `build/`/`target/`/`@Generated`; `test-guard` защищает JUnit 5, AssertJ, Mockito и `@ArchTest` (ArchUnit) от удаления, `@Disabled` и ослабления проверок.
3. **Фронтенд и macOS-оболочка разделяются на 5 ацикличных C4-компонентов.** Монолит `mail-ui` раскладывается на `ui-kit`, `ui-api`, `ui-hq`, `ui-desk` и `macos-shell` с жёстким однонаправленным DAG, проверяемым через `gotreesitter` TS/TSX и Swift AST.

## Контекст

Аудит `internal/openspec/` и `internal/gitcheck/` выявил семь захардкоженных ограничений под Go/TS, из-за которых Vernier не может полноценно сопровождать Java 21 / Spring / Gradle репозитории (в том числе multi-module сервисы с `-common`/`-service`, Spring Kafka, JUnit 5 и ArchUnit) и не контролирует внутренние границы собственного UI/macOS:

1. **`SourceTreeFS` (`internal/gitcheck/documents.go`):** `needsSourceTreeBody` загружает содержимое только для `go.mod`, `tsconfig*.json`, `.go`, `.ts`, `.tsx`. Все `.java`, `.swift`, `.kt`, `.py`, `.rs`, `build.gradle*`, `pom.xml` становятся 0-байтными заглушками в коммит-снимке.
2. **C4 `traces:` (`internal/openspec/architecture.go`):** `validateTraces` принимает только non-test `.go` через `goDeclaration`. При обязательной секции `traces:` ни один non-Go репозиторий не проходит `vrn agent spec validate`, а у `mail-ui` в самом Vernier нет ни одной трассы.
3. **`CheckTest` (`internal/openspec/architecture.go`):** поддерживает только `*_test.go` и Bun-тесты под `web/test/` или `web/src/` через `text/scanner`. Не резолвит JUnit 5 / ArchUnit (`*Test.java#method`, `@Nested`), XCTest, pytest и TS-тесты вне `web/`.
4. **Software Reflexion (`internal/openspec/reflexion.go`, `reflexion_typescript.go`):** разбирает только Go AST и TS регулярками (`tsFromImportRe`, `tsFetchRe`). На Java видит 0 рёбер, не связывает multi-module пакеты, `import static`, same-package ссылки и Spring/Kafka; не поддерживает Swift, Kotlin, Python и Rust; для компонентов без экстрактора выдаёт ложные `Absences` вместо `Uninstrumented`.
5. **Erosion Fitness (`internal/openspec/erosion.go`, `erosion_base.go`, `ctxignore.go`):** проверяет только Go и TS/TSX, запускает clone-detection только через `go/scanner` (`Language: "go"`), пропускает `.java`/`.swift`, не исключает `build/`/`target/`/`.gradle/`/`@Generated` и не фильтрует блоки `package`/`import` из окон клонов.
6. **AST `test-guard` (`internal/gitcheck/testguard_treesitter.go`):** покрывает Go, TS/TSX/JS и Python; Java- и Swift-тесты возвращают `langNone` и молча пропускаются (`Passed: true`).
7. **Request Trace (`internal/openspec/request_trace.go`):** поддерживает только Go struct-field DI и выдаёт `TraceGapUnsupportedStack` на Spring Boot.

Дополнительно в `openspec/architecture.yaml` весь контейнер `mailbox` объединён в один C4-компонент `mail-ui` (`code: [web/src, macos]`), что скрывает внутренние нарушения границ между дизайн-системой, API-клиентом, «Штабом» (`coordinator`), «Столом» (`desk`) и Swift-оболочкой `Vernier.app`.

Решение развивает [ADR-0005](ADR-0005-versioned-contracts.md), [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) и [ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md).

## Рассмотренные варианты

| Вариант | Суть | Решение |
| :--- | :--- | :--- |
| **Внешние компиляторы / LSP / JVM (`javac`, Soot, `tsc`)** | Вызывать внешние языковые тулчейны из `vrn` при проверках | Отклонено: тяжёлые внешние зависимости, медленный cold-start в хуках и worktree, невозможность единого автономного бинарника `vrn`. Внешние верификаторы (ArchUnit, Checkstyle, `tsc`) остаются в `vrn agent evaluate` и `merge-checks`. |
| **Набор регулярных выражений по языкам** | Расширить подход `reflexion_typescript.go` регулярками на Java/Swift/Python | Отклонено: хрупкость на многострочных аннотациях, комментариях, строковых литералах, `@Nested` и невозможность надёжного `erosion` и `test-guard` (Pruijt et al., 2017). |
| **Единый pure-Go слой `internal/langast` на `gotreesitter v0.59.0` + 5-компонентный C4 UI** | Переиспользовать уже встроенный `gotreesitter` без CGO для всех 6 сенсоров Vernier и разделить `mail-ui` на 5 C4-компонентов | **Выбрано:** нулевой CGO, миллисекундный AST-анализ по `SourceTreeFS`, единый реестр для Go/TS/TSX/JS/Java/Kotlin/Swift/Python/Rust и проверяемый DAG внутри UI. |

## Решение

### 1. Единый pure-Go слой `internal/langast` и расширение `SourceTreeFS`

- Создаётся пакет `internal/langast` в составе C4-компонента `spec-catalog` (`code: [internal/openspec, internal/langast]`), что сохраняет ацикличность связей (`gitcheck -> spec-catalog` уже объявлена в `openspec/architecture.yaml`).
- Декларативный реестр `LanguageSpec` покрывает `go`, `ts`, `tsx`, `js`, `jsx`, `java`, `kotlin`, `swift`, `python`, `rust`. Грамматики `*gotreesitter.Language` инициализируются лениво через `sync.Once`; парсер создаётся на каждый вызов с обязательным `defer tree.Release()`.
- В `internal/gitcheck/documents.go` (`SourceTreeFS`):
  - `needsSourceTreeBody` загружает содержимое всех исходников из `langast` и build-маркеров (`go.mod`, `tsconfig*.json`, `package.json`, `pom.xml`, `build.gradle`, `build.gradle.kts`, `settings.gradle*`, `pyproject.toml`, `Cargo.toml`, `Package.swift`).
  - `isExcludedSourceTreePath` и `internal/openspec/ctxignore.go` исключают `target`, `build`, `.gradle`, `out`, `generated-sources`, `.venv`, `__pycache__`, `dist`, `.build`.

### 2. Полиглотные `C4 traces:` и `CheckTest`

- `validateTraces` (`internal/openspec/architecture.go`) проверяет символы для любого поддерживаемого языка:
  - Go: функции и методы (`Func`, `Type.Method`).
  - Java / Kotlin: `Class`, `Class.method`, `Outer.Inner.method` (`class`, `record`, `interface`, `enum`, конструкторы).
  - TS / TSX / JS / JSX: `function`, `class`, `const Name = ...`, `Class.method` (включая `export`).
  - Swift: `func`, `class`, `struct`, `actor`, `enum`, `Type.method`.
  - Python / Rust: `def`/`class`/`Class.method` и `fn`/`struct`/`impl`.
- `CheckTest(root, ref)` работает через AST:
  - Go: `*_test.go#TestXxx`.
  - TS / JS (в любом каталоге репозитория): `*.test.{ts,tsx,js,jsx}` и `*.spec.{ts,tsx,js,jsx}` через `gotreesitter` (`test(...)`/`it(...)`).
  - Java (JUnit 5 / ArchUnit): `*Test.java`, `*Tests.java`, `*IT.java`, `*ArchTest.java` (и `src/test/` / `src/integrationTest/`) + `#method` или `#Nested.method`; требуется аннотация `@Test`, `@ParameterizedTest`, `@RepeatedTest`, `@TestFactory`, `@TestTemplate` или `@ArchTest` и отсутствие `@Disabled`/`@Ignore`.
  - Swift (`*Tests.swift#testXxx` / `@Test`), Python (`test_*.py`/`*_test.py`), Kotlin, Rust.
- В `validateRelations` добавляются нейтральные транспорты `via: messaging` (Kafka/очереди) и `via: bridge` (`WKWebView`/FFI), с сохранением `""`, `import`, `embed`, `http`, `runtime`.

### 3. Полиглотный Reflexion Model (двухпроходный Java + TS AST + Swift/Kotlin/Python/Rust)

- `reflexion_typescript.go` переводится с регулярных выражений на `gotreesitter` TS/TSX/JS AST (`import_statement`, `export_statement`, `import(...)`, `require(...)`, `fetch`/`deskFetch`, `new EventSource`).
- `reflexion_java.go` реализует двухпроходный анализ по Pruijt et al. (SPE 2017) и Bushong et al. (ASE 2021):
  - **Проход 1:** по всем prod `.java` (исключая `src/test/`, `src/integrationTest/`, `build/`, `target/`) строятся индексы `fqcnToComp` и `pkgToComps`, а также провайдеры HTTP (`@RestController`/`@Controller` + `@*Mapping`) и messaging (`@KafkaListener`).
  - **Проход 2:** разрешаются явные `import`, `import static`, wildcard `import pkg.*` (с сужением по `type_identifier` при разделённых пакетах между модулями `-common`/`-service`), same-package кросс-модульные ссылки и потребители HTTP (`@FeignClient`, `RestClient`/`WebClient`/`RestTemplate`). Внешние пакеты вне индекса пропускаются.
- `reflexion_swift.go` извлекает локальные `import`, HTTP-обращения `/api/*` (`via: http`) и `WKWebView` bridge (`via: bridge`); `reflexion_polyglot.go` покрывает Python, Kotlin и Rust.
- Компоненты, содержащие только неинструментированные языки, классифицируются в `Uninstrumented` (`◇`), а не в ложные `Absences` (`?`).

### 4. Полиглотный `arch check -erosion`

- `erosion.go` и `erosion_base.go` обобщаются на Java 21 (`class`, `record`, `interface`, `enum`, `method_declaration`, `constructor_declaration`, `compact_constructor_declaration`), Swift, JS/JSX, Kotlin, Python и Rust; в `ErosionMetrics` добавляется `FilesByLanguage map[string]int` (с сохранением `GoFiles` и `TSFiles`).
- Нормализованный clone-detector выносится в `internal/openspec/erosion_clone.go` на листовых токенах `gotreesitter` с обязательным исключением `package_declaration`, `import_declaration`, `import_statement` и комментариев, чтобы однотипные импорты не создавали ложный `clone_ratio` (SourcererCC, ICSE 2016).
- Автоматически пропускаются сгенерированные файлы (`@Generated`, `@jakarta.annotation.Generated`, `@javax.annotation.Generated`, `// Generated by`) и артефактные каталоги (`build/`, `target/`, `.gradle/`, `generated-sources/`); тесты разделяются по scope (`src/test/`, `src/integrationTest/`, `*Test.java`, `*IT.java`, `*ArchTest.java`, `*Tests.swift`, `test_*.py`).

### 5. Java и Swift AST `test-guard`

- В `internal/gitcheck/testguard_treesitter.go` и `testguard_java.go` добавляется защита Java (`*Test.java`, `*Tests.java`, `*IT.java`, `*ArchTest.java`, `src/test/**/*.java`) и Swift (`*Tests.swift`):
  - отслеживание удаления/переименования `@Test`, `@ParameterizedTest`, `@RepeatedTest`, `@TestFactory`, `@TestTemplate`, `@ArchTest` (включая `@Nested`);
  - детекция `test_skipped`: `@Disabled`, `@Ignore`, `@EnabledIf("false")`, `Assumptions.assume*`, `XCTSkip`, `.disabled(...)`;
  - детекция `assertions_reduced`: JUnit 5 (`assert*`, `fail`), AssertJ (`assertThat*`, `assertSoftly`), Mockito (`verify*`), MockMvc (`andExpect`), ArchUnit (`.check`), сокращение кейсов `@ValueSource`/`@CsvSource`, а также `XCTAssert*`/`#expect`/`#require`.

### 6. Разбиение контейнера `mailbox` на 5 C4-компонентов и Spring `arch trace`

- Контейнер `mailbox` раскладывается в ацикличный DAG:
  - `ui-kit` (`web/src/components`, `web/src/styles`, `web/src/types` и базовые UI-утилиты `web/src/lib/{cn,ergonomics,hover-link-store,keyboard,motion,nav-graph,plan-rows,proposal-plan-draft,thread-tree,use-scroll-fade}.ts`) — без исходящих рёбер;
  - `ui-api` (`web/src/api`, `web/src/data` и доменные клиенты/графы `web/src/lib/{browser-notifications,color-coding,reality-graph,runtime-schemas,stream-entities,stream-entity-labels,stream-items,stream-task-builder,vernier-insights}.ts`, `web/src/lib/{reality-graph,vernier-insights}`) -> `desk` (`via: http`), `ui-kit`;
  - `ui-hq` (`web/src/features/coordinator`) -> `desk` (`via: http`), `ui-api`, `ui-kit`;
  - `ui-desk` (`web/src/app`, `web/src/app.tsx`, `web/src/main.tsx`, `web/src/features/{desk,stream,inbox,task-timeline,design-system}`) -> `desk` (`via: http`), `ui-hq`, `ui-api`, `ui-kit`;
  - `macos-shell` (`macos`) -> `ui-desk` (`via: bridge`).
- Синхронно обновляются `usage_specs/{react-19,tailwind-v4}.md`, `materials_select.go`, `reflexion_test.go` и добавляются реальные TS/Swift `traces:`.
- В `request_trace.go` (этап J4) добавляется стек Spring Boot (constructor DI, `@Service`/`@Component`/`@Repository`, `@Configuration` + `@Bean`, `@RestController`, `@KafkaListener` с явным `TraceGapAmbiguousDIWiring` при неоднозначности) и автоопределение Gradle/Maven в `vrn init`.

### Поэтапное внедрение

1. **Stage 0:** фиксация ADR-0022 и архивного пакета `openspec/changes/archive/polyglot-treesitter-and-ui-c4/`.
2. **Этап J1:** пакет `internal/langast`, расширение `SourceTreeFS` и полиглот `validateTraces` / `CheckTest` / `via: messaging,bridge`.
3. **Этап J2:** полиглот `reflexion` (двухпроходный Java 21/Spring/Kafka, TS AST, Swift/Python/Kotlin/Rust, `Uninstrumented`).
4. **Этап J3:** полиглот `erosion` (с clone-detector без `package`/`import`) и Java/Swift `test-guard`.
5. **Этап J4:** C4-декомпозиция `mail-ui` на 5 компонентов с TS/Swift трассами + Spring DI в `request_trace.go` и Gradle/Maven в `vrn init`.

## Последствия

- **Положительные:**
  - Vernier становится полноценным полиглотным SDD-харнесом для Java 21 / Spring / Gradle, TypeScript/React, Swift, Kotlin, Python и Rust без CGO и внешних компиляторов.
  - Исключаются тихие слепые зоны (`SourceTreeFS` 0-byte stubs, пропущенный Java `test-guard`, регулярки в TS `reflexion`).
  - Внутри собственного UI Vernier фиксируются жёсткие C4-границы (`ui-kit` / `ui-api` / `ui-hq` / `ui-desk` / `macos-shell`).
- **Компромиссы и риски:**
  - Статический AST-анализ Java не исполняет байткод и динамическую рефлексию (`Class.forName`, runtime proxies); динамические и неоднозначные связи отражаются явно (`Uninstrumented` / `TraceGapAmbiguousDIWiring`), а байткод-инварианты по-прежнему проверяются через ArchUnit в `vrn agent evaluate`.
  - Увеличение числа поддерживаемых языков требует соблюдения бюджетов эрозии (`<= 600` строк на файл) путём вынесения языковых экстракторов в отдельные файлы (`reflexion_java.go`, `erosion_clone.go`, `testguard_java.go`).

## Проверка

1. `vrn agent spec validate` и `vrn agent arch check -reflexion -strict` — валидация ADR-0022, OpenSpec и C4-графа.
2. `go test -race ./internal/langast/... ./internal/openspec/... ./internal/gitcheck/...` — юнит- и интеграционные тесты на Java 21 (`record`, `@Nested`, `@Test`, `@ArchTest`, `@Disabled`, multi-module Gradle), TS/TSX, Swift, Kotlin, Python, Rust.
3. Живой прогон `vrn agent arch check -reflexion`, `vrn agent arch check -erosion` и `vrn agent test-guard` на реальном Java 21 / Spring / Gradle репозитории без ложных `clone_ratio` на импортах и `parse_error`.

## Исследовательские основания

- **Murphy, G. C., Notkin, D., & Sullivan, K. J. (2001).** *Software Reflexion Models: Bridging the Gap between Design and Implementation.* IEEE Transactions on Software Engineering (TSE), 27(4), 364–380 (впервые представлено на ACM FSE 1995).
- **Pruijt, L., Köppe, C., van der Werf, J. M. E. M., & Brinkkemper, S. (2017).** *The Accuracy of Dependency Analysis in Static Architecture Compliance Checking.* Software: Practice and Experience (SPE), 47(2), 273–309.
- **Chen, M., Tu, T., Zhang, H., Wen, Q., & Wang, W. (2022).** *Jasmine: A Static Analysis Framework for Spring Core Technologies.* 37th IEEE/ACM International Conference on Automated Software Engineering (ASE '22).
- **Bushong, V., Das, D., Maruf, M. A., & Cerny, T. (2021).** *Using Static Analysis to Address Microservice Architecture Reconstruction.* 36th IEEE/ACM International Conference on Automated Software Engineering (ASE '21), pp. 1199–1201.
- **Sajnani, H., Saini, V., Svajlenko, J., Roy, C. K., & Lopes, C. V. (2016).** *SourcererCC: Scaling Code Clone Detection to Big-Code.* 38th IEEE/ACM ICSE, pp. 1157–1168; эмпирика AI-дублирования кода: *GitClear AI Copilot Code Quality Reports* (2024–2025).
- **Zhong, Z., Raghunathan, A., & Carlini, N. (2025).** *ImpossibleBench: Measuring LLMs' Propensity of Exploiting Test Cases.* arXiv:2510 (ICLR).

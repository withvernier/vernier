# spec-governance Delta Specification (polyglot-treesitter-and-ui-c4)

## ADDED Requirements

### Requirement: Полиглотный слой internal/langast для C4 traces, CheckTest, Reflexion и Erosion

Компонент `spec-catalog` SHALL предоставлять единый pure-Go слой `internal/langast` на базе `gotreesitter` (без CGO) для языков Go, TypeScript, TSX, JavaScript, JSX, Java 21, Kotlin, Swift, Python и Rust, используемый в `validateTraces`, `CheckTest`, `CheckReflexionFS` и `CheckErosionFS`.

#### Scenario: Полиглотная валидация C4 traces и CheckTest для Java 21, TypeScript и Swift

- **WHEN** `openspec/architecture.yaml` и спецификации ссылаются на символы и тесты `.java` (JUnit 5 `@Test`/`@ParameterizedTest`/`@ArchTest` с учётом `@Nested` и отклонением `@Disabled`/`@Ignore`), `.ts`/`.tsx` (в любом каталоге репозитория) и `.swift`
- **THEN** `vrn agent spec validate` проверяет существование объявлений и тестов через AST-слой `internal/langast` без вызова внешних компиляторов и отклоняет отсутствующие или отключённые тесты

#### Scenario: Двухпроходный Java Reflexion и полиглотный Erosion без ложных срабатываний на импортах

- **WHEN** `CheckReflexionFS` и `CheckErosionFS` анализируют multi-module Java 21 / Spring / Gradle репозиторий
- **THEN** `CheckReflexionFS` разрешает явные `import`, `import static`, wildcard `.*`, same-package кросс-модульные ссылки и Spring HTTP/Kafka сигналы, не создавая рёбер на внешние библиотеки, а `CheckErosionFS` исключает `package`/`import` из clone-окон и игнорирует `build/`, `target/`, `.gradle/` и `@Generated`

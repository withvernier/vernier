# worktree-git Delta Specification (polyglot-treesitter-and-ui-c4)

## ADDED Requirements

### Requirement: Полиглотная загрузка SourceTreeFS и AST Test-Guard для Java и Swift

Компонент `gitcheck` SHALL загружать в `SourceTreeFS` содержимое исходных файлов всех языков из `internal/langast` и build-маркеров (`pom.xml`, `build.gradle`, `build.gradle.kts`, `settings.gradle*`, `pyproject.toml`, `Cargo.toml`, `Package.swift`), исключая артефактные каталоги (`build`, `target`, `.gradle`, `out`, `generated-sources`, `.venv`, `__pycache__`), а `test-guard` MUST проверять Java (`*Test.java`, `*Tests.java`, `*IT.java`, `*ArchTest.java`) и Swift (`*Tests.swift`) на удаление тестов, `@Disabled`/`@Ignore`/`XCTSkip` и ослабление ассертов JUnit 5, AssertJ, Mockito, MockMvc и ArchUnit.

#### Scenario: Защита Java JUnit 5 и ArchUnit тестов от ослабления в AST test-guard

- **WHEN** коммит в ветке агента удаляет метод `@Test`/`@ArchTest`, добавляет `@Disabled`/`@Ignore` или сокращает количество проверок `assertThat`/`assertEquals`/`verify`/`.check` в Java-тесте
- **THEN** `vrn agent test-guard` фиксирует нарушение (`test_deleted`, `test_skipped` или `assertions_reduced`) и требует явного L3-обоснования

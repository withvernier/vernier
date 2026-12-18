# Tasks: Полиглотный AST-движок на `gotreesitter` и C4-декомпозиция UI

## Stage 0 · ADR-0022 и OpenSpec change
- [x] Добавить `docs/adr/ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md` с научными основаниями (6 рецензируемых работ) и обновить реестр `docs/adr/README.md`.
- [x] Создать `openspec/changes/polyglot-treesitter-and-ui-c4/{proposal.md,design.md,tasks.md}` с разбиением на этапы J1–J4.
- [x] Проверить `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.

## J1 · Пакет `internal/langast`, `SourceTreeFS` и полиглот C4 `traces:` / `CheckTest`
- [ ] Создать пакет `internal/langast` поверх `gotreesitter v0.59.0` (реестр Go, TS, TSX, JS, JSX, Java, Kotlin, Swift, Python, Rust; экстракторы символов и тестов).
- [ ] Расширить `internal/gitcheck/documents.go` (`SourceTreeFS`): загрузка полиглот-исходников и build-маркеров, исключение `build/`, `target/`, `.gradle/`, `.venv/`.
- [ ] Перевести `validateTraces`, `CheckTest` и `remediation.go` на `internal/langast`; добавить `via: messaging` и `via: bridge`; зарегистрировать `internal/langast` в `spec-catalog` (`openspec/architecture.yaml`).

## J2 · Полиглот Reflexion (Java 21 / Spring / Kafka, TS AST, Swift/Kotlin/Python/Rust)
- [ ] Заменить регулярки в `internal/openspec/reflexion_typescript.go` на `gotreesitter` AST.
- [ ] Реализовать двухпроходный `internal/openspec/reflexion_java.go` (`import`, `import static`, wildcard, same-package, Spring HTTP и `@KafkaListener`).
- [ ] Добавить `reflexion_swift.go`, `reflexion_polyglot.go` (Python/Kotlin/Rust) и честную классификацию `Uninstrumented`.

## J3 · Полиглот Erosion и Java/Swift AST `test-guard`
- [ ] Обобщить `erosion.go` / `erosion_base.go` / `ctxignore.go` на Java 21, Swift, JS, Kotlin, Python, Rust; вынести полиглот clone-detector без `package`/`import` в `erosion_clone.go`.
- [ ] Добавить Java (JUnit 5, AssertJ, Mockito, MockMvc, ArchUnit `@ArchTest`) и Swift (XCTest / Swift Testing) в `internal/gitcheck/testguard_treesitter.go` и `testguard_java.go`.

## J4 · 5-компонентная C4-декомпозиция UI, Spring `arch trace` и Java `vrn init`
- [ ] Разделить `mail-ui` на `ui-kit`, `ui-api`, `ui-hq`, `ui-desk`, `macos-shell` в `openspec/architecture.yaml` с реальными TS/Swift `traces:`, обновить `usage_specs`, `materials_select.go` и `reflexion_test.go`.
- [ ] Добавить Spring Boot DI и точки входа в `internal/openspec/request_trace.go` и автоопределение Gradle/Maven в `vrn init`.
- [ ] Прогнать живую проверку `reflexion`, `erosion` и `test-guard` на реальном Java 21 / Spring / Gradle репозитории.
